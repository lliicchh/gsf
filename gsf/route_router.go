package gsf

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync/atomic"
)

// Router 消息路由器
// 使用 atomic.Pointer 实现无锁路由查表，Dispatch 热路径零锁
type Router struct {
	routes atomic.Pointer[routeTable]

	// 注册阶段使用的可变路由表（Build 后冻结）
	building    map[uint16]HandlerFunc
	middlewares []Middleware

	// 未注册消息类型的默认处理
	notFound HandlerFunc

	// panic 恢复回调
	onPanic func(s *Session, msg *Msg, err any)

	// 标记是否已经 build（frozen）
	frozen atomic.Bool
}

// routeTable 不可变路由表，运行时只读
type routeTable struct {
	handlers map[uint16]HandlerFunc
}

func NewRouter() *Router {
	r := &Router{
		building: make(map[uint16]HandlerFunc),
		notFound: func(s *Session, msg *Msg) {
			Logger.Warn("unhandled message type",
				slog.Uint64("session_id", s.ID()),
				slog.Any("msg_type", msg.Type),
			)
		},
	}
	// 初始化一个空路由表
	r.routes.Store(&routeTable{handlers: make(map[uint16]HandlerFunc)})
	return r
}

// Use 注册全局中间件（必须在 Handle 之前调用）
func (r *Router) Use(mw ...Middleware) {
	r.middlewares = append(r.middlewares, mw...)
}

// Handle 注册消息处理函数
// Handle 注册消息处理函数
// 注册时组装完整中间件链，重复注册同一个 msgType 会 panic
func (r *Router) Handle(msgType uint16, h HandlerFunc, mw ...Middleware) {
	// 冲突检测
	if _, exists := r.building[msgType]; exists {
		panic(fmt.Sprintf("gsf: duplicate handler for msg type %d", msgType))
	}

	// 路由级中间件（内层）
	wrapped := applyMiddlewares(h, mw)
	// 全局中间件（外层）
	final := applyMiddlewares(wrapped, r.middlewares)

	r.building[msgType] = final
	r.publish()
}

// Group 创建路由分组
func (r *Router) Group(mw ...Middleware) *RouterGroup {
	return &RouterGroup{
		router:      r,
		middlewares: mw,
	}
}

// SetNotFound 设置未注册消息类型的处理函数
func (r *Router) SetNotFound(h HandlerFunc) {
	r.notFound = h
}

// SetPanicHandler 设置 panic 恢复回调
func (r *Router) SetPanicHandler(fn func(s *Session, msg *Msg, err any)) {
	r.onPanic = fn
}

// publish 将 building 路由表原子发布（copy-on-write）
func (r *Router) publish() {
	newTable := make(map[uint16]HandlerFunc, len(r.building))
	for k, v := range r.building {
		newTable[k] = v
	}
	r.routes.Store(&routeTable{handlers: newTable})
}

// Dispatch 分发消息到对应 handler（无锁热路径）
func (r *Router) Dispatch(s *Session, msg *Msg) {
	table := r.routes.Load()
	h, ok := table.handlers[msg.Type]

	if !ok {
		if r.notFound != nil {
			r.notFound(s, msg)
		}
		return
	}

	r.safeCall(h, s, msg)
}

func (r *Router) safeCall(h HandlerFunc, s *Session, msg *Msg) {
	defer func() {
		if err := recover(); err != nil {
			s.srv.metrics.PanicCount.Add(1)
			if r.onPanic != nil {
				r.onPanic(s, msg, err)
			} else {
				Logger.Error("handler panic recovered",
					slog.Uint64("session_id", s.ID()),
					slog.Any("msg_type", msg.Type),
					slog.Any("error", err),
					slog.String("stack", string(debug.Stack())),
				)
			}
		}
	}()
	h(s, msg)
}

// ============================================================
// RouterGroup 路由分组
// ============================================================

type RouterGroup struct {
	router      *Router
	middlewares []Middleware
}

// Use 给分组追加中间件
func (g *RouterGroup) Use(mw ...Middleware) *RouterGroup {
	g.middlewares = append(g.middlewares, mw...)
	return g
}

// Handle 在分组内注册处理函数
func (g *RouterGroup) Handle(msgType uint16, h HandlerFunc, mw ...Middleware) {
	wrapped := applyMiddlewares(h, mw)
	grouped := applyMiddlewares(wrapped, g.middlewares)
	final := applyMiddlewares(grouped, g.router.middlewares)

	g.router.building[msgType] = final
	g.router.publish()
}
