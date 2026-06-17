package gsf

import (
	"log/slog"
	"sync"
)

// Session 代表一个玩家会话
// 封装底层 Conn，提供业务层友好的 API
type Session struct {
	id   uint64
	conn *Conn // TCP 连接（WS 模式下为 nil）
	srv  *Server

	// WebSocket 发送函数（WS 模式下使用）
	wsSend func(*Msg)

	// 玩家自定义数据（如 playerID、昵称、房间等）
	data sync.Map

	// 速率限制（令牌桶）
	rateLimiter *tokenBucket

	// 断线重连 token
	reconnectToken string

	// 入站业务消息串行队列:readLoop 只投递,dispatcher 在独立 goroutine 串行消费,
	// 既解除"慢 handler 卡读循环导致心跳误踢"的阻塞,又保持 per-session 处理顺序。
	inbox    chan *Msg
	quit     chan struct{}
	quitOnce sync.Once
}

func newSession(id uint64, conn *Conn, srv *Server, opts *Options) *Session {
	s := &Session{
		id:   id,
		conn: conn,
		srv:  srv,
	}

	if opts.RateLimitPerSecond > 0 {
		s.rateLimiter = newTokenBucket(opts.RateLimitPerSecond, opts.RateLimitBurst)
	}

	inboxSize := opts.InboxSize
	if inboxSize <= 0 {
		inboxSize = 256
	}
	s.inbox = make(chan *Msg, inboxSize)
	s.quit = make(chan struct{})

	return s
}

// startDispatcher 启动该会话的串行消息处理 goroutine。
// 在握手通过、读循环开始前调用一次;由 stopDispatcher 终止。
func (s *Session) startDispatcher() {
	go func() {
		for {
			select {
			case msg := <-s.inbox:
				s.srv.router.Dispatch(s, msg)
			case <-s.quit:
				return
			}
		}
	}()
}

// stopDispatcher 停止 dispatcher（幂等）。
func (s *Session) stopDispatcher() {
	s.quitOnce.Do(func() { close(s.quit) })
}

// enqueue 把入站业务消息投递到串行队列。
// 队列满说明客户端发送快于处理(慢消费者/异常),按慢客户端策略关闭连接。
func (s *Session) enqueue(msg *Msg) {
	select {
	case s.inbox <- msg:
	case <-s.quit:
		// 会话正在关闭,丢弃
	default:
		s.srv.metrics.SlowClientKicks.Add(1)
		Logger.Warn("session inbox full, closing slow client",
			slog.Uint64("session_id", s.id),
		)
		s.Close()
	}
}

func (s *Session) ID() uint64 {
	return s.id
}

func (s *Session) RemoteAddr() string {
	if s.conn != nil {
		return s.conn.RemoteAddr().String()
	}
	return "websocket"
}

// Send 发送原始消息（并发安全）
func (s *Session) Send(msg *Msg) {
	if s.wsSend != nil {
		s.wsSend(msg)
		return
	}
	if s.conn != nil {
		s.conn.Send(msg)
	}
}

// RebindConn 断线重连时重新绑定底层连接（并发安全）
func (s *Session) RebindConn(conn *Conn) {
	s.conn = conn
	s.wsSend = nil
}

// BindUID 把 uid 绑定到该会话并建立 UID→Session 索引(O(1) 查找)。
// 认证成功和断线重连都必须调用它,确保 FindSessionByUID 始终指向最新的活跃会话。
// 这是绑定 UID 的唯一入口,避免调用方漏建索引(见 removeSessionUIDIfCurrent 的对称清理)。
func (s *Session) BindUID(uid string) {
	s.Set(AuthUIDKey, uid)
	if s.srv != nil {
		s.srv.IndexSessionUID(uid, s)
	}
}

// SendProto 发送编码后的消息（protobuf 或其他 Codec 支持的格式）
func (s *Session) SendProto(msgType uint16, v any) error {
	data, err := s.srv.codec.Marshal(v)
	if err != nil {
		return err
	}
	s.Send(&Msg{Type: msgType, Data: data})
	return nil
}

// Set 存储业务数据到 session
func (s *Session) Set(key string, value any) {
	s.data.Store(key, value)
}

// Get 获取业务数据
func (s *Session) Get(key string) (any, bool) {
	return s.data.Load(key)
}

// MustGet 获取业务数据，不存在则 panic
func (s *Session) MustGet(key string) any {
	v, ok := s.data.Load(key)
	if !ok {
		panic("session: key not found: " + key)
	}
	return v
}

// Close 关闭会话
func (s *Session) Close() {
	if s.conn != nil {
		s.conn.Close()
	}
}

// Codec 获取编解码器
func (s *Session) Codec() Codec {
	return s.srv.codec
}

// Logger 获取带 session_id 和 trace_id 的子 logger
// 用于 handler 内打日志时自动携带上下文
func (s *Session) Logger() *slog.Logger {
	attrs := []any{
		slog.Uint64("session_id", s.id),
	}
	if traceID, ok := SessionGet[string](s, TraceIDKey); ok {
		attrs = append(attrs, slog.String("trace_id", traceID))
	}
	return Logger.With(attrs...)
}

// checkRateLimit 检查速率限制，返回 true 表示允许通过
func (s *Session) checkRateLimit() bool {
	if s.rateLimiter == nil {
		return true
	}
	return s.rateLimiter.allow()
}

// ReconnectToken 获取当前重连 token（空串表示未生成）
func (s *Session) ReconnectToken() string {
	return s.reconnectToken
}

// HasReconnectToken 检查是否有重连 token
func (s *Session) HasReconnectToken() bool {
	return s.reconnectToken != ""
}

// SessionGet 泛型获取 session 数据，类型安全
func SessionGet[T any](s *Session, key string) (T, bool) {
	v, ok := s.data.Load(key)
	if !ok {
		var zero T
		return zero, false
	}
	val, ok := v.(T)
	return val, ok
}
