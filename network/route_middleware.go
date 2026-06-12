package network

import (
	"log/slog"
	"time"
)

// HandlerFunc 消息处理函数签名
type HandlerFunc func(s *Session, msg *Msg)

// Middleware 中间件函数签名
// 接收下一个 handler，返回包装后的 handler
type Middleware func(next HandlerFunc) HandlerFunc

// applyMiddlewares 按顺序包装 handler
// middlewares[0] 最外层（最先执行），middlewares[last] 最内层
func applyMiddlewares(h HandlerFunc, middlewares []Middleware) HandlerFunc {
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	return h
}

// ============================================================
// 内置中间件
// ============================================================

// LogMiddleware 结构化日志中间件
func LogMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			start := time.Now()
			next(s, msg)
			Logger.Debug("message handled",
				slog.Uint64("session_id", s.ID()),
				slog.Any("msg_type", msg.Type),
				slog.Int("data_len", len(msg.Data)),
				slog.Duration("cost", time.Since(start)),
			)
		}
	}
}

// MetricsMiddleware 指标统计中间件
// onMetric 回调接收 session ID、消息类型和处理耗时
func MetricsMiddleware(onMetric func(sessionID uint64, msgType uint16, duration time.Duration)) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			start := time.Now()
			next(s, msg)
			onMetric(s.ID(), msg.Type, time.Since(start))
		}
	}
}
