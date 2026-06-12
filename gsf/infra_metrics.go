package gsf

import (
	"sync/atomic"
	"time"
)

// Metrics 框架运行时指标
type Metrics struct {
	// 服务标识（用于多实例区分）
	ServiceID string

	// 连接
	ConnectionsTotal   atomic.Uint64
	ConnectionsCurrent atomic.Int64

	// 消息
	MessagesIn       atomic.Uint64
	MessagesOut      atomic.Uint64
	MessagesBytesIn  atomic.Uint64
	MessagesBytesOut atomic.Uint64

	// 错误
	HandshakeErrors atomic.Uint64
	RateLimitDrops  atomic.Uint64
	SlowClientKicks atomic.Uint64
	PanicCount      atomic.Uint64
	SeqMismatch     atomic.Uint64
}

// Snapshot 指标快照（用于序列化/上报）
type MetricsSnapshot struct {
	ServiceID          string `json:"service_id,omitempty"`
	ConnectionsTotal   uint64 `json:"connections_total"`
	ConnectionsCurrent int64  `json:"connections_current"`
	MessagesIn         uint64 `json:"messages_in"`
	MessagesOut        uint64 `json:"messages_out"`
	MessagesBytesIn    uint64 `json:"messages_bytes_in"`
	MessagesBytesOut   uint64 `json:"messages_bytes_out"`
	HandshakeErrors    uint64 `json:"handshake_errors"`
	RateLimitDrops     uint64 `json:"rate_limit_drops"`
	SlowClientKicks    uint64 `json:"slow_client_kicks"`
	PanicCount         uint64 `json:"panic_count"`
	SeqMismatch        uint64 `json:"seq_mismatch"`
	Timestamp          int64  `json:"timestamp"`
}

// Snapshot 获取当前指标快照
func (m *Metrics) Snapshot() MetricsSnapshot {
	return MetricsSnapshot{
		ServiceID:          m.ServiceID,
		ConnectionsTotal:   m.ConnectionsTotal.Load(),
		ConnectionsCurrent: m.ConnectionsCurrent.Load(),
		MessagesIn:         m.MessagesIn.Load(),
		MessagesOut:        m.MessagesOut.Load(),
		MessagesBytesIn:    m.MessagesBytesIn.Load(),
		MessagesBytesOut:   m.MessagesBytesOut.Load(),
		HandshakeErrors:    m.HandshakeErrors.Load(),
		RateLimitDrops:     m.RateLimitDrops.Load(),
		SlowClientKicks:    m.SlowClientKicks.Load(),
		PanicCount:         m.PanicCount.Load(),
		SeqMismatch:        m.SeqMismatch.Load(),
		Timestamp:          time.Now().UnixMilli(),
	}
}
