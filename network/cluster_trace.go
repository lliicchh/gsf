package network

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"time"
)

// ============================================================
// 分布式追踪
// 通过 Session data 传播 traceID，配合中间件记录链路
// ============================================================

const (
	TraceIDKey  = "_trace_id"
	SpanIDKey   = "_span_id"
	TraceHeader = "_trace" // 消息 data 中可选的 trace header key
)

// GenerateTraceID 生成 16 字节 hex 编码的 traceID
func GenerateTraceID() string {
	buf := make([]byte, 16)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

// GenerateSpanID 生成 8 字节 hex 编码的 spanID
func GenerateSpanID() string {
	buf := make([]byte, 8)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

// TracingMiddleware 追踪中间件
// 为每条消息生成/传播 traceID + spanID，记录到日志
func TracingMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			// 生成 spanID
			spanID := GenerateSpanID()

			// 尝试从 session 获取已有的 traceID，没有则新建
			traceID, ok := SessionGet[string](s, TraceIDKey)
			if !ok {
				traceID = GenerateTraceID()
				s.Set(TraceIDKey, traceID)
			}
			s.Set(SpanIDKey, spanID)

			start := time.Now()
			next(s, msg)
			duration := time.Since(start)

			Logger.Debug("trace",
				slog.String("trace_id", traceID),
				slog.String("span_id", spanID),
				slog.Uint64("session_id", s.ID()),
				slog.Any("msg_type", msg.Type),
				slog.Duration("duration", duration),
			)
		}
	}
}

// GetTraceID 从 session 获取当前 traceID
func GetTraceID(s *Session) string {
	id, _ := SessionGet[string](s, TraceIDKey)
	return id
}

// GetSpanID 从 session 获取当前 spanID
func GetSpanID(s *Session) string {
	id, _ := SessionGet[string](s, SpanIDKey)
	return id
}
