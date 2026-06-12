package network

import (
	"sync/atomic"
	"time"
)

// Metrics 框架运行时指标
// 业务层可以定期读取并上报到 Prometheus / Grafana 等
type Metrics struct {
	// 连接
	ConnectionsTotal   atomic.Uint64 // 历史总连接数
	ConnectionsCurrent atomic.Int64  // 当前活跃连接数

	// 消息
	MessagesIn       atomic.Uint64 // 入站消息总数
	MessagesOut      atomic.Uint64 // 出站消息总数
	MessagesBytesIn  atomic.Uint64 // 入站字节总数
	MessagesBytesOut atomic.Uint64 // 出站字节总数

	// 错误
	HandshakeErrors atomic.Uint64 // 握手失败次数
	RateLimitDrops  atomic.Uint64 // 速率限制丢弃次数
	SlowClientKicks atomic.Uint64 // 慢客户端踢出次数
	PanicCount      atomic.Uint64 // handler panic 次数
	SeqMismatch     atomic.Uint64 // 序列号不匹配次数
}

// Snapshot 指标快照（用于序列化/上报）
type MetricsSnapshot struct {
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
