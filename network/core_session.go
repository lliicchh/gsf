package network

import "sync"

// Session 代表一个玩家会话
// 封装底层 Conn，提供业务层友好的 API
type Session struct {
	id   uint64
	conn *Conn

	// 玩家自定义数据（如 playerID、昵称、房间等）
	data sync.Map

	codec Codec

	// 速率限制（令牌桶）
	rateLimiter *tokenBucket
}

func newSession(id uint64, conn *Conn, codec Codec, opts *Options) *Session {
	s := &Session{
		id:    id,
		conn:  conn,
		codec: codec,
	}

	if opts.RateLimitPerSecond > 0 {
		s.rateLimiter = newTokenBucket(opts.RateLimitPerSecond, opts.RateLimitBurst)
	}

	return s
}

func (s *Session) ID() uint64 {
	return s.id
}

func (s *Session) RemoteAddr() string {
	return s.conn.RemoteAddr().String()
}

// Send 发送原始消息
func (s *Session) Send(msg *Msg) {
	s.conn.Send(msg)
}

// SendProto 发送编码后的消息（protobuf 或其他 Codec 支持的格式）
func (s *Session) SendProto(msgType uint16, v any) error {
	data, err := s.codec.Marshal(v)
	if err != nil {
		return err
	}
	s.conn.Send(&Msg{Type: msgType, Data: data})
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
	s.conn.Close()
}

// Codec 获取编解码器
func (s *Session) Codec() Codec {
	return s.codec
}

// checkRateLimit 检查速率限制，返回 true 表示允许通过
func (s *Session) checkRateLimit() bool {
	if s.rateLimiter == nil {
		return true
	}
	return s.rateLimiter.allow()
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
