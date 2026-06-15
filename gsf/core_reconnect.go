package gsf

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"
)

// ============================================================
// 断线重连
//
// 流程：
// 1. 玩家首次连接成功后，服务端生成 reconnect token 发给客户端
// 2. 玩家断线后，session 不立刻销毁，保留 N 秒（待重连）
// 3. 玩家重连时携带 token，服务端恢复原 session（业务数据不丢）
// 4. 超时未重连则彻底销毁 session
//
// 协议：
//   MsgTypeReconnectToken (type=8): 服务端 → 客户端，Data = token 字符串
//   MsgTypeReconnect      (type=9): 客户端 → 服务端，Data = token 字符串
// ============================================================

const (
	MsgTypeReconnectToken uint16 = 8 // 服务端下发 token
	MsgTypeReconnect      uint16 = 9 // 客户端用 token 重连
)

// ReconnectManager 断线重连管理器
type ReconnectManager struct {
	mu       sync.Mutex
	sessions map[string]*pendingSession // token → session
	timeout  time.Duration
	stopCh   chan struct{}
}

type pendingSession struct {
	session  *Session
	expireAt time.Time
}

// NewReconnectManager 创建重连管理器
func NewReconnectManager(timeout time.Duration) *ReconnectManager {
	rm := &ReconnectManager{
		sessions: make(map[string]*pendingSession),
		timeout:  timeout,
		stopCh:   make(chan struct{}),
	}
	go safeGo("reconnect.cleanupLoop", rm.cleanupLoop)
	return rm
}

// Stop 停止重连管理器
func (rm *ReconnectManager) Stop() {
	select {
	case <-rm.stopCh:
	default:
		close(rm.stopCh)
	}
}

// GenerateToken 为 session 生成重连 token 并下发给客户端
func (rm *ReconnectManager) GenerateToken(s *Session) string {
	token := generateToken()
	s.reconnectToken = token

	// 下发 token 给客户端
	s.Send(&Msg{Type: MsgTypeReconnectToken, Data: []byte(token)})

	Logger.Debug("reconnect: token generated",
		slog.Uint64("session_id", s.ID()),
	)
	return token
}

// Park 将断线的 session 暂存（等待重连）
func (rm *ReconnectManager) Park(s *Session) {
	token := s.reconnectToken
	if token == "" {
		return // 没有 token 的 session 不支持重连
	}

	rm.mu.Lock()
	rm.sessions[token] = &pendingSession{
		session:  s,
		expireAt: time.Now().Add(rm.timeout),
	}
	rm.mu.Unlock()

	Logger.Info("reconnect: session parked",
		slog.Uint64("session_id", s.ID()),
		slog.Duration("timeout", rm.timeout),
	)
}

// Restore 用 token 恢复 session
// 返回恢复的 session（nil 表示 token 无效或已过期）
func (rm *ReconnectManager) Restore(token string) *Session {
	rm.mu.Lock()
	pending, ok := rm.sessions[token]
	if ok {
		delete(rm.sessions, token)
	}
	rm.mu.Unlock()

	if !ok {
		return nil
	}

	if time.Now().After(pending.expireAt) {
		return nil // 已过期
	}

	Logger.Info("reconnect: session restored",
		slog.Uint64("session_id", pending.session.ID()),
	)
	return pending.session
}

// IsPending 检查 session 是否在等待重连
func (rm *ReconnectManager) IsPending(token string) bool {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	p, ok := rm.sessions[token]
	if !ok {
		return false
	}
	return time.Now().Before(p.expireAt)
}

// Count 当前等待重连的 session 数
func (rm *ReconnectManager) Count() int {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return len(rm.sessions)
}

func (rm *ReconnectManager) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-rm.stopCh:
			return
		case <-ticker.C:
			now := time.Now()
			rm.mu.Lock()
			for token, p := range rm.sessions {
				if now.After(p.expireAt) {
					Logger.Info("reconnect: session expired",
						slog.Uint64("session_id", p.session.ID()),
					)
					delete(rm.sessions, token)
				}
			}
			rm.mu.Unlock()
		}
	}
}

func generateToken() string {
	buf := make([]byte, 16)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}
