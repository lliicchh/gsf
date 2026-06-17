package gsf

import (
	"crypto/tls"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Hooks 生命周期钩子
type Hooks struct {
	// OnSessionCreate 连接建立时回调
	// 返回 error 可拒绝连接（如黑名单校验）
	OnSessionCreate func(s *Session) error

	// OnSessionDestroy 连接断开时回调
	OnSessionDestroy func(s *Session)

	// 集群相关：收到跨节点的房间消息时回调
	OnClusterRoomMsg func(roomID string, msg *Msg)
}

// Server 游戏服务器
type Server struct {
	listener  net.Listener
	router    *Router
	opts      *Options
	hotConfig *HotConfig
	hooks     Hooks
	codec     Codec
	metrics   *Metrics
	ipGuard   *IPGuard

	mu       sync.RWMutex
	sessions map[uint64]*Session

	// UID → Session 索引（O(1) 查找已认证玩家）
	uidMu    sync.RWMutex
	uidIndex map[string]*Session

	stopCh chan struct{}
	nextID atomic.Uint64

	// 标记是否正在关闭
	closing atomic.Bool
}

// NewServer 创建服务器
func NewServer(addr string, router *Router, opts ...Option) (*Server, error) {
	options := defaultOptions()
	for _, o := range opts {
		o(options)
	}

	if err := options.Validate(); err != nil {
		return nil, err
	}

	var listener net.Listener
	var err error

	if options.TLSConfig != nil {
		listener, err = tls.Listen("tcp", addr, options.TLSConfig)
	} else {
		listener, err = net.Listen("tcp", addr)
	}
	if err != nil {
		return nil, err
	}

	srv := &Server{
		listener:  listener,
		router:    router,
		opts:      options,
		hotConfig: NewHotConfig(options),
		codec:     DefaultCodec,
		metrics:   &Metrics{},
		sessions:  make(map[uint64]*Session),
		uidIndex:  make(map[string]*Session),
		stopCh:    make(chan struct{}),
	}

	// 初始化 IP 防护
	if options.IPGuardMaxConnPerSec > 0 {
		srv.ipGuard = NewIPGuard(options.IPGuardMaxConnPerSec, options.IPGuardBanDuration)
	}

	return srv, nil
}

// SetHooks 设置生命周期钩子
func (s *Server) SetHooks(hooks Hooks) {
	s.hooks = hooks
}

// SetCodec 设置自定义编解码器
func (s *Server) SetCodec(codec Codec) {
	s.codec = codec
}

// Metrics 获取运行时指标
func (s *Server) Metrics() *Metrics {
	return s.metrics
}

// HotConfig 获取热配置（运行时可修改）
func (s *Server) HotConfig() *HotConfig {
	return s.hotConfig
}

// IPGuard 获取 IP 防护实例（可为 nil）
func (s *Server) IPGuard() *IPGuard {
	return s.ipGuard
}

// SessionCount 当前连接数
func (s *Server) SessionCount() int {
	return int(s.metrics.ConnectionsCurrent.Load())
}

// Broadcast 广播消息给所有在线会话
// 使用快照避免长时间持锁
func (s *Server) Broadcast(msg *Msg) {
	s.mu.RLock()
	snapshot := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		snapshot = append(snapshot, sess)
	}
	s.mu.RUnlock()

	// 释放锁后再逐个发送
	for _, sess := range snapshot {
		sess.Send(msg)
	}
}

// GetSession 根据ID获取会话
func (s *Server) GetSession(id uint64) *Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessions[id]
}

// RangeSessions 遍历所有在线 session
// fn 返回 false 时停止遍历
func (s *Server) RangeSessions(fn func(*Session) bool) {
	s.mu.RLock()
	snapshot := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		snapshot = append(snapshot, sess)
	}
	s.mu.RUnlock()

	for _, sess := range snapshot {
		if !fn(sess) {
			return
		}
	}
}

// FindSessionByUID 通过 UID 查找 session（O(1) 索引查找）
// 需要先调用 IndexSessionUID 建立索引
func (s *Server) FindSessionByUID(uid string) *Session {
	s.uidMu.RLock()
	sess := s.uidIndex[uid]
	s.uidMu.RUnlock()
	return sess
}

// IndexSessionUID 将 UID 绑定到 session（认证成功后调用）
func (s *Server) IndexSessionUID(uid string, sess *Session) {
	s.uidMu.Lock()
	s.uidIndex[uid] = sess
	s.uidMu.Unlock()
}

// RemoveSessionUID 无条件移除 UID 索引（显式登出时调用）。
// 注意:会话自动清理路径请用 removeSessionUIDIfCurrent,避免误删重连后的新会话。
func (s *Server) RemoveSessionUID(uid string) {
	s.uidMu.Lock()
	delete(s.uidIndex, uid)
	s.uidMu.Unlock()
}

// removeSessionUIDIfCurrent 仅当 uid 当前索引的就是 sess 时才删除。
// 重连场景:老会话关闭时索引可能已被新会话占用,此时不能删,否则新会话会从索引消失。
func (s *Server) removeSessionUIDIfCurrent(uid string, sess *Session) {
	s.uidMu.Lock()
	if s.uidIndex[uid] == sess {
		delete(s.uidIndex, uid)
	}
	s.uidMu.Unlock()
}

// Start 启动服务器（阻塞）
func (s *Server) Start() error {
	go safeGo("heartbeatLoop", s.heartbeatLoop)

	scheme := "tcp"
	if s.opts.TLSConfig != nil {
		scheme = "tls"
	}

	Logger.Info("server started",
		slog.String("framework", Name+" "+Version),
		slog.String("addr", s.listener.Addr().String()),
		slog.String("scheme", scheme),
		slog.Int("max_connections", s.opts.MaxConnections),
	)

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stopCh:
				return nil
			default:
				Logger.Error("accept error", slog.String("error", err.Error()))
				continue
			}
		}

		if s.closing.Load() {
			conn.Close()
			continue
		}

		if s.SessionCount() >= s.opts.MaxConnections {
			conn.Close()
			Logger.Warn("max connections reached, rejecting",
				slog.String("remote", conn.RemoteAddr().String()),
			)
			continue
		}

		// IP 防护检查
		if s.ipGuard != nil && !s.ipGuard.Allow(conn) {
			conn.Close()
			continue
		}

		go safeGo("accept", func() { s.accept(conn) })
	}
}

// Stop 优雅停机
func (s *Server) Stop() {
	Logger.Info("server stopping, starting drain period",
		slog.Duration("drain_time", s.opts.ShutdownDrainTime),
	)

	s.closing.Store(true)

	// 广播关闭通知
	s.Broadcast(&Msg{Type: MsgTypeServerShutdown, Data: []byte("server shutting down")})

	// 排水等待
	time.Sleep(s.opts.ShutdownDrainTime)

	// 关闭所有会话
	close(s.stopCh)
	s.listener.Close()

	s.mu.RLock()
	for _, sess := range s.sessions {
		sess.Close()
	}
	s.mu.RUnlock()

	Logger.Info("server stopped")
}

func (s *Server) accept(conn net.Conn) {
	id := s.nextID.Add(1)
	c := newConn(id, conn, s)

	s.metrics.ConnectionsTotal.Add(1)
	s.metrics.ConnectionsCurrent.Add(1)

	// 执行握手
	if err := c.handshake(s.opts); err != nil {
		Logger.Warn("handshake failed",
			slog.Uint64("conn_id", id),
			slog.String("remote", conn.RemoteAddr().String()),
			slog.String("error", err.Error()),
		)
		c.Close()
		return
	}

	session := newSession(id, c, s, s.opts)

	s.mu.Lock()
	s.sessions[id] = session
	s.mu.Unlock()

	if s.hooks.OnSessionCreate != nil {
		if err := s.hooks.OnSessionCreate(session); err != nil {
			Logger.Warn("session rejected by hook",
				slog.Uint64("session_id", id),
				slog.String("error", err.Error()),
			)
			s.mu.Lock()
			delete(s.sessions, id)
			s.mu.Unlock()
			c.Close()
			return
		}
	}

	session.startDispatcher()
	go safeGo("writeLoop", func() { c.writeLoop(s.opts) })
	c.readLoop(session, s.opts)
}

func (s *Server) removeSession(session *Session) {
	session.stopDispatcher()

	s.mu.Lock()
	delete(s.sessions, session.ID())
	s.mu.Unlock()

	// 清理 UID 索引（仅当索引仍指向本会话,避免误删重连后的新会话）
	if uid := GetUID(session); uid != "" {
		s.removeSessionUIDIfCurrent(uid, session)
	}

	if s.hooks.OnSessionDestroy != nil {
		s.hooks.OnSessionDestroy(session)
	}

	Logger.Info("session removed",
		slog.Uint64("session_id", session.ID()),
	)
}

func (s *Server) heartbeatLoop() {
	ticker := time.NewTicker(s.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			timeout := s.hotConfig.GetHeartbeatTimeout()
			now := time.Now().UnixNano()
			deadline := now - timeout.Nanoseconds()

			// 快照 session 列表，避免长时间持锁
			s.mu.RLock()
			snapshot := make([]*Session, 0, len(s.sessions))
			for _, sess := range s.sessions {
				snapshot = append(snapshot, sess)
			}
			s.mu.RUnlock()

			// 释放锁后再操作
			for _, sess := range snapshot {
				if sess.conn == nil {
					continue
				}
				lastActive := sess.conn.lastActive.Load()
				if lastActive < deadline {
					Logger.Info("heartbeat timeout, closing session",
						slog.Uint64("session_id", sess.ID()),
					)
					sess.Close()
				}
			}

			// 动态调整 ticker 间隔
			newInterval := s.hotConfig.GetHeartbeatInterval()
			if newInterval != s.opts.HeartbeatInterval {
				ticker.Reset(newInterval)
			}
		case <-s.stopCh:
			return
		}
	}
}
