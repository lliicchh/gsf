package network

import (
	"log/slog"
	"sync/atomic"
	"time"
)

// HotConfig 可运行时热更新的配置项
// 与 Options 的区别：Options 是启动时确定的，HotConfig 可以运行时动态调整
type HotConfig struct {
	// 速率限制
	rateLimitPerSecond atomic.Int64
	rateLimitBurst     atomic.Int64

	// 心跳
	heartbeatInterval atomic.Int64 // 纳秒
	heartbeatTimeout  atomic.Int64 // 纳秒

	// 出站缓冲区
	maxOutboundBufferSize atomic.Uint64

	// 最大消息体
	maxMsgSize atomic.Uint64
}

// NewHotConfig 从 Options 创建初始热配置
func NewHotConfig(opts *Options) *HotConfig {
	hc := &HotConfig{}
	hc.rateLimitPerSecond.Store(int64(opts.RateLimitPerSecond))
	hc.rateLimitBurst.Store(int64(opts.RateLimitBurst))
	hc.heartbeatInterval.Store(opts.HeartbeatInterval.Nanoseconds())
	hc.heartbeatTimeout.Store(opts.HeartbeatTimeout.Nanoseconds())
	hc.maxOutboundBufferSize.Store(uint64(opts.MaxOutboundBufferSize))
	hc.maxMsgSize.Store(uint64(opts.MaxMsgSize))
	return hc
}

// UpdateRateLimit 运行时更新速率限制
func (hc *HotConfig) UpdateRateLimit(perSecond, burst int) {
	hc.rateLimitPerSecond.Store(int64(perSecond))
	hc.rateLimitBurst.Store(int64(burst))
	Logger.Info("hot config updated: rate limit",
		slog.Int("per_second", perSecond),
		slog.Int("burst", burst),
	)
}

// UpdateHeartbeat 运行时更新心跳参数
func (hc *HotConfig) UpdateHeartbeat(interval, timeout time.Duration) {
	hc.heartbeatInterval.Store(interval.Nanoseconds())
	hc.heartbeatTimeout.Store(timeout.Nanoseconds())
	Logger.Info("hot config updated: heartbeat",
		slog.Duration("interval", interval),
		slog.Duration("timeout", timeout),
	)
}

// UpdateMaxOutboundBufferSize 运行时更新出站缓冲区上限
func (hc *HotConfig) UpdateMaxOutboundBufferSize(size uint32) {
	hc.maxOutboundBufferSize.Store(uint64(size))
	Logger.Info("hot config updated: max outbound buffer",
		slog.Uint64("size", uint64(size)),
	)
}

// UpdateMaxMsgSize 运行时更新最大消息体
func (hc *HotConfig) UpdateMaxMsgSize(size uint32) {
	hc.maxMsgSize.Store(uint64(size))
	Logger.Info("hot config updated: max msg size",
		slog.Uint64("size", uint64(size)),
	)
}

// GetRateLimitPerSecond 获取当前速率限制
func (hc *HotConfig) GetRateLimitPerSecond() int {
	return int(hc.rateLimitPerSecond.Load())
}

// GetRateLimitBurst 获取当前突发容量
func (hc *HotConfig) GetRateLimitBurst() int {
	return int(hc.rateLimitBurst.Load())
}

// GetHeartbeatInterval 获取当前心跳间隔
func (hc *HotConfig) GetHeartbeatInterval() time.Duration {
	return time.Duration(hc.heartbeatInterval.Load())
}

// GetHeartbeatTimeout 获取当前心跳超时
func (hc *HotConfig) GetHeartbeatTimeout() time.Duration {
	return time.Duration(hc.heartbeatTimeout.Load())
}

// GetMaxOutboundBufferSize 获取当前出站缓冲区上限
func (hc *HotConfig) GetMaxOutboundBufferSize() uint32 {
	return uint32(hc.maxOutboundBufferSize.Load())
}

// GetMaxMsgSize 获取当前最大消息体
func (hc *HotConfig) GetMaxMsgSize() uint32 {
	return uint32(hc.maxMsgSize.Load())
}
