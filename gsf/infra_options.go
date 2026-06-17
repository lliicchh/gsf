package gsf

import (
	"crypto/tls"
	"fmt"
	"time"
)

// Option 配置函数
type Option func(*Options)

// Options 服务器配置
type Options struct {
	// 心跳
	HeartbeatInterval time.Duration // 心跳检测间隔
	HeartbeatTimeout  time.Duration // 超时踢人阈值

	// 连接
	MaxConnections int // 最大连接数

	// 消息
	MaxMsgSize uint32 // 单条消息最大字节数

	// 超时
	WriteTimeout time.Duration
	ReadTimeout  time.Duration

	// 出站缓冲区
	MaxOutboundBufferSize uint32 // 出站缓冲区上限（字节），超出则踢掉慢客户端

	// 速率限制
	RateLimitPerSecond int // 每秒最大消息数（0 = 不限制）
	RateLimitBurst     int // 令牌桶突发容量

	// 入站处理队列
	// 每个会话的业务消息走独立队列 + 串行 dispatcher,readLoop 只投递不阻塞,
	// 避免慢 handler 卡住读循环导致心跳误踢。队列满则视为慢客户端踢掉。
	InboxSize int // 每会话入站队列容量（<=0 用默认）

	// 优雅关闭
	ShutdownDrainTime time.Duration // 停机排水时间

	// TLS（可选）
	TLSConfig *tls.Config

	// 握手鉴权（可选）
	// 收到握手包后调用，body[2:] 为客户端附带的 auth payload（如 token）
	// 返回 error 则拒绝连接
	Authenticator func(remoteAddr string, authPayload []byte) error

	// IP 防护（可选）
	IPGuardMaxConnPerSec int           // 每个 IP 每秒最大建连数（0 = 不启用）
	IPGuardBanDuration   time.Duration // 超频后封禁时长

	// XOR 加密（可选）
	// 设置后 body 会在发送前 XOR 加密、接收后 XOR 解密
	// header 保持明文
	XORKey []byte
}

func defaultOptions() *Options {
	return &Options{
		HeartbeatInterval:     10 * time.Second,
		HeartbeatTimeout:      30 * time.Second,
		MaxConnections:        10000,
		MaxMsgSize:            64 * 1024,
		WriteTimeout:          10 * time.Second,
		ReadTimeout:           60 * time.Second,
		MaxOutboundBufferSize: 1024 * 1024, // 1MB
		RateLimitPerSecond:    0,
		RateLimitBurst:        0,
		InboxSize:             256,
		ShutdownDrainTime:     5 * time.Second,
		TLSConfig:             nil,
		Authenticator:         nil,
		IPGuardMaxConnPerSec:  0,
		IPGuardBanDuration:    5 * time.Minute,
	}
}

func WithHeartbeat(interval, timeout time.Duration) Option {
	return func(o *Options) {
		o.HeartbeatInterval = interval
		o.HeartbeatTimeout = timeout
	}
}

func WithMaxConnections(n int) Option {
	return func(o *Options) {
		o.MaxConnections = n
	}
}

func WithMaxMsgSize(size uint32) Option {
	return func(o *Options) {
		o.MaxMsgSize = size
	}
}

func WithWriteTimeout(d time.Duration) Option {
	return func(o *Options) {
		o.WriteTimeout = d
	}
}

func WithReadTimeout(d time.Duration) Option {
	return func(o *Options) {
		o.ReadTimeout = d
	}
}

func WithMaxOutboundBufferSize(size uint32) Option {
	return func(o *Options) {
		o.MaxOutboundBufferSize = size
	}
}

func WithRateLimit(perSecond, burst int) Option {
	return func(o *Options) {
		o.RateLimitPerSecond = perSecond
		o.RateLimitBurst = burst
	}
}

// WithInboxSize 设置每会话入站消息队列容量。队列满会踢掉该慢客户端。
func WithInboxSize(n int) Option {
	return func(o *Options) {
		o.InboxSize = n
	}
}

func WithShutdownDrainTime(d time.Duration) Option {
	return func(o *Options) {
		o.ShutdownDrainTime = d
	}
}

// WithTLS 启用 TLS
func WithTLS(config *tls.Config) Option {
	return func(o *Options) {
		o.TLSConfig = config
	}
}

// WithAuthenticator 设置握手鉴权函数
func WithAuthenticator(fn func(remoteAddr string, authPayload []byte) error) Option {
	return func(o *Options) {
		o.Authenticator = fn
	}
}

// WithIPGuard 启用 IP 防护
// maxConnPerSec: 每个 IP 每秒最大建连次数，超过则临时封禁
// banDuration: 封禁时长
func WithIPGuard(maxConnPerSec int, banDuration time.Duration) Option {
	return func(o *Options) {
		o.IPGuardMaxConnPerSec = maxConnPerSec
		o.IPGuardBanDuration = banDuration
	}
}

// WithXORKey 启用 XOR body 加密
func WithXORKey(key []byte) Option {
	return func(o *Options) {
		o.XORKey = key
	}
}

// Validate 校验配置合法性
// 在 NewServer 时自动调用，非法配置会返回 error
func (o *Options) Validate() error {
	if o.HeartbeatTimeout > 0 && o.HeartbeatInterval > 0 {
		if o.HeartbeatTimeout <= o.HeartbeatInterval {
			return fmt.Errorf("gsf: heartbeat_timeout (%v) must be greater than heartbeat_interval (%v)",
				o.HeartbeatTimeout, o.HeartbeatInterval)
		}
	}
	if o.MaxConnections <= 0 {
		return fmt.Errorf("gsf: max_connections must be positive, got %d", o.MaxConnections)
	}
	if o.MaxMsgSize == 0 {
		return fmt.Errorf("gsf: max_msg_size must be positive")
	}
	if o.ReadTimeout <= 0 {
		return fmt.Errorf("gsf: read_timeout must be positive")
	}
	if o.WriteTimeout <= 0 {
		return fmt.Errorf("gsf: write_timeout must be positive")
	}
	if o.RateLimitPerSecond < 0 {
		return fmt.Errorf("gsf: rate_limit_per_second cannot be negative")
	}
	if o.MaxOutboundBufferSize == 0 {
		return fmt.Errorf("gsf: max_outbound_buffer_size must be positive")
	}
	return nil
}
