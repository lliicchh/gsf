package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// Gateway — 消息路由转发
//
// 架构：
//   客户端 → Gateway → 后端服务（lobby/social/match/battle）
//   后端服务响应 → Gateway → 客户端
//
// 路由规则：按消息类型范围分发（由 proto type_start/type_range 生成）
//   1000~1999 → lobby (game)
//   2000~2999 → social
//   3000~3999 → lobby (inventory)
//   4000~4999 → lobby (playerdata)
//   5000~5999 → match
//   6000~6999 → battle
// ============================================================

// RouteRule 路由规则
type RouteRule struct {
	MinType uint16 // 消息类型范围起始
	MaxType uint16 // 消息类型范围结束
	Service string // 目标服务名
}

// GatewayProxy Gateway 代理
type GatewayProxy struct {
	rules   []RouteRule
	pool    *BackendPool
	forward chan forwardReq // 有界转发队列
}

// forwardReq 转发请求
type forwardReq struct {
	s   *gsf.Session
	msg *gsf.Msg
}

func NewGatewayProxy(rules []RouteRule, backends map[string][]string, queueSize, workers int) *GatewayProxy {
	gw := &GatewayProxy{
		rules:   rules,
		pool:    NewBackendPool(backends),
		forward: make(chan forwardReq, queueSize),
	}

	// 启动固定数量的转发 worker，避免无界 goroutine
	for range workers {
		go func() {
			for req := range gw.forward {
				ForwardAndRelay(gw, req.s, req.msg)
			}
		}()
	}

	return gw
}

// Route 根据消息类型找到目标后端服务
func (gw *GatewayProxy) Route(msgType uint16) string {
	for _, rule := range gw.rules {
		if msgType >= rule.MinType && msgType <= rule.MaxType {
			return rule.Service
		}
	}
	return ""
}

// Forward 转发消息到后端服务并等待响应
func (gw *GatewayProxy) Forward(s *gsf.Session, msg *gsf.Msg) {
	service := gw.Route(msg.Type)
	if service == "" {
		gsf.Logger.Warn("gateway: no route for msg type",
			slog.Any("msg_type", msg.Type),
			slog.Uint64("session_id", s.ID()),
		)
		return
	}

	// 从连接池获取后端连接
	backend, err := gw.pool.Get(service)
	if err != nil {
		gsf.Logger.Error("gateway: backend unavailable",
			slog.String("service", service),
			slog.String("error", err.Error()),
		)
		return
	}

	// 转发请求到后端
	backend.Send(msg)

	// 等待后端响应（异步：后端的回复会通过回调转给客户端）
	// 这里的逻辑在 backend 连接的 onMessage 回调中处理
}

// ============================================================
// BackendPool 后端服务连接池
// 管理到各后端服务的持久连接
// ============================================================

type BackendPool struct {
	mu       sync.RWMutex
	backends map[string]*backendGroup // service name → 连接组
}

type backendGroup struct {
	mu      sync.Mutex
	addrs   []string
	clients []*gsf.Client
	counter atomic.Uint64
}

func NewBackendPool(backends map[string][]string) *BackendPool {
	pool := &BackendPool{
		backends: make(map[string]*backendGroup),
	}

	for service, addrs := range backends {
		pool.backends[service] = &backendGroup{
			addrs:   addrs,
			clients: make([]*gsf.Client, len(addrs)),
		}
	}

	return pool
}

// Get 获取一个后端连接（轮询负载均衡，并发安全）
func (p *BackendPool) Get(service string) (*gsf.Client, error) {
	p.mu.RLock()
	group, ok := p.backends[service]
	p.mu.RUnlock()

	if !ok || len(group.addrs) == 0 {
		return nil, fmt.Errorf("no backend for service: %s", service)
	}

	// 轮询选一个
	idx := group.counter.Add(1) % uint64(len(group.addrs))

	// 加锁保护懒连接（防止多 goroutine 同时 Dial 同一个 backend）
	group.mu.Lock()
	defer group.mu.Unlock()

	client := group.clients[idx]
	if client == nil || client.IsClosed() {
		var err error
		client, err = gsf.Dial(group.addrs[idx])
		if err != nil {
			return nil, fmt.Errorf("connect to %s (%s): %w", service, group.addrs[idx], err)
		}
		client.Start(nil)
		group.clients[idx] = client
	}

	return client, nil
}

// UpdateBackends 动态更新后端服务地址（可由 etcd watch 触发）
func (p *BackendPool) UpdateBackends(service string, addrs []string) {
	p.mu.Lock()
	old, exists := p.backends[service]
	if exists {
		// 关闭旧连接
		for _, c := range old.clients {
			if c != nil {
				c.Close()
			}
		}
	}
	p.backends[service] = &backendGroup{
		addrs:   addrs,
		clients: make([]*gsf.Client, len(addrs)),
	}
	p.mu.Unlock()

	gsf.Logger.Info("gateway: backend updated",
		slog.String("service", service),
		slog.Int("instances", len(addrs)),
	)
}

// Close 关闭所有后端连接
func (p *BackendPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, group := range p.backends {
		for _, client := range group.clients {
			if client != nil {
				client.Close()
			}
		}
	}
}

// ============================================================
// registerGateway 注册 Gateway 路由
// ============================================================

func registerGateway(router *gsf.Router) {
	fmt.Println("  注册: Gateway (消息路由转发)")

	// 全局中间件
	router.Use(gsf.AuthMiddleware())
	router.Use(gsf.PrometheusMetricsMiddleware()) // 每个 handler 的延迟统计

	// 注册认证 handler（从配置读取密钥）
	authSecret := "change-me-in-production"
	if cfg, err := LoadRawConfig("config/config.yaml"); err == nil && cfg.Security.AuthSecret != "" {
		authSecret = cfg.Security.AuthSecret
	}

	validator := gsf.NewHMACTokenValidator([]byte(authSecret))
	gsf.RegisterAuthHandler(router, validator,
		gsf.WithMaxAuthAttempts(5),
		gsf.WithDuplicateLoginHandler(func(uid string, newSession *gsf.Session) {
			// 踢掉同 UID 的旧连接
			gsf.Logger.Info("duplicate login, old session will be kicked",
				"uid", uid,
				"new_session", newSession.ID(),
			)
		}),
		gsf.WithOnAuthSuccess(func(uid string, s *gsf.Session) {
			// 生成重连 token
			if SharedReconnMgr != nil {
				SharedReconnMgr.GenerateToken(s)
			}
			// 标记 Redis 在线状态
			if SharedStore != nil {
				ctx := context.Background()
				SharedStore.SetOnline(ctx, uid, SharedInstanceID)
				SharedStore.BindSession(ctx, uid, s.ID(), SharedInstanceID)
			}
			// rorm: 上线时拉全量玩家数据进缓存
			if SharedPData != nil {
				SharedPData.LoadPlayer(context.Background(), uid)
			}
		}),
	)

	// 路由规则：消息类型 → 后端服务
	// 从 gen 包生成的 RouteXxxMin/Max 常量推导，proto 中 type_start/type_range 为唯一真实来源
	rules := []RouteRule{
		{MinType: gen.RouteGameMin, MaxType: gen.RouteGameMax, Service: "lobby"},
		{MinType: gen.RouteSocialMin, MaxType: gen.RouteSocialMax, Service: "social"},
		{MinType: gen.RouteSvcInventoryMin, MaxType: gen.RouteSvcInventoryMax, Service: "lobby"},
		{MinType: gen.RouteSvcPlayerdataMin, MaxType: gen.RouteSvcPlayerdataMax, Service: "lobby"},
		{MinType: gen.RouteSvcMatchMin, MaxType: gen.RouteSvcMatchMax, Service: "match"},
		{MinType: gen.RouteSvcBattleMin, MaxType: gen.RouteSvcBattleMax, Service: "battle"},
	}

	// 从 etcd 动态发现后端服务地址
	backends := discoverBackends()

	// 转发队列/worker 数从配置读取
	queueSize, workers := 8192, 128
	if cfg, err := LoadRawConfig("config/config.yaml"); err == nil {
		if gwCfg, ok := cfg.Services["gateway"]; ok {
			if gwCfg.ForwardQueueSize > 0 {
				queueSize = gwCfg.ForwardQueueSize
			}
			if gwCfg.ForwardWorkers > 0 {
				workers = gwCfg.ForwardWorkers
			}
		}
	}

	gw := NewGatewayProxy(rules, backends, queueSize, workers)

	// 启动 watch：后端上下线时自动更新连接池
	startBackendWatch(gw)

	// 所有业务消息走转发（已通过 AuthMiddleware 保证已认证）
	// 通过有界 worker pool 转发，防止无限 goroutine 导致 OOM
	router.SetNotFound(func(s *gsf.Session, msg *gsf.Msg) {
		select {
		case gw.forward <- forwardReq{s: s, msg: msg}:
		default:
			// 队列满，背压：丢弃消息并通知客户端
			gsf.Logger.Warn("gateway: forward queue full, dropping message",
				slog.Uint64("session_id", s.ID()),
				slog.Any("msg_type", msg.Type),
			)
		}
	})

	// Gateway 状态查询（需认证后才能访问，AuthMiddleware 已保护）
	router.Handle(7, func(s *gsf.Session, msg *gsf.Msg) {
		s.Send(&gsf.Msg{Type: 8, Data: []byte(`{"status":"ok","services":["lobby","social","match","battle"]}`)})
	})
}

// 全局 discovery 实例（Gateway 用）
var gatewayDiscovery *gsf.ServiceDiscovery

func discoverBackends() map[string][]string {
	// 尝试从 etcd 发现
	cfg, err := LoadRawConfig("config/config.yaml")
	if err == nil && cfg.Infra.Etcd.Endpoints != nil {
		sd, err := gsf.NewServiceDiscovery(cfg.Infra.Etcd.Endpoints)
		if err == nil {
			sd.Watch()
			gatewayDiscovery = sd

			// 等一下让 watch 加载完
			time.Sleep(200 * time.Millisecond)

			backends := sd.GetAllServices()
			if len(backends) > 0 {
				fmt.Printf("  发现后端服务 (etcd): %v\n", backends)
				return backends
			}
		}
	}

	// 降级：从 config 静态计算
	fmt.Println("  未发现 etcd 服务，使用静态配置")
	return buildBackendAddrs()
}

func startBackendWatch(gw *GatewayProxy) {
	if gatewayDiscovery == nil {
		return
	}
	gatewayDiscovery.SetOnChange(func(serviceType string, entries []*gsf.ServiceEntry) {
		addrs := make([]string, len(entries))
		for i, e := range entries {
			addrs[i] = e.GameAddr
		}
		gw.pool.UpdateBackends(serviceType, addrs)
	})
}

// buildBackendAddrs 根据配置文件计算后端服务地址
func buildBackendAddrs() map[string][]string {
	// 读取配置获取各服务的端口信息
	cfg, err := LoadRawConfig("config/config.yaml")
	if err != nil {
		gsf.Logger.Warn("gateway: cannot load config for backend discovery, using defaults")
		return map[string][]string{
			"lobby":  {"localhost:9100"},
			"social": {"localhost:9200"},
			"match":  {"localhost:9300"},
			"battle": {"localhost:9400"},
		}
	}

	backends := make(map[string][]string)
	for name, svc := range cfg.Services {
		if name == "gateway" || name == "dev" {
			continue
		}
		instances := svc.Instances
		if instances <= 0 {
			instances = 1
		}
		addrs := make([]string, instances)
		for i := range instances {
			addrs[i] = fmt.Sprintf("localhost:%d", svc.BasePort+i)
		}
		backends[name] = addrs
	}
	return backends
}

// ============================================================
// GatewayWithCallback 带回调转发（后端响应自动回给客户端）
// ============================================================

// ForwardAndRelay 转发消息并将后端响应中继回客户端
func ForwardAndRelay(gw *GatewayProxy, s *gsf.Session, msg *gsf.Msg) {
	service := gw.Route(msg.Type)
	if service == "" {
		return
	}

	start := time.Now()
	gsf.MetricGatewayForwards.Add(1, fmt.Sprintf(`service="%s"`, service))

	backend, err := gw.pool.Get(service)
	if err != nil {
		gsf.Logger.Error("gateway: backend unavailable", "service", service, "error", err)
		return
	}

	// 发送请求并同步等待响应
	respType := msg.Type + 1
	resp, err := backend.Request(msg, respType, 3*time.Second)
	if err != nil {
		gsf.Logger.Warn("gateway: backend timeout",
			"service", service,
			"msg_type", msg.Type,
			"error", err,
		)
		return
	}

	gsf.MetricGatewayLatency.ObserveDuration(time.Since(start), fmt.Sprintf(`service="%s"`, service))

	// 把后端响应转发给客户端
	s.Send(resp)
}

// ============================================================
// Gateway NATS 订阅 — 接收 Match 服务推送的匹配结果
//
// 链路:
//   MatchWorker 匹配成功 → NATS Publish "match.result.{uid}" → Gateway 收到
//   → 遍历本节点 sessions 找到 UID → session.Send(gen.MsgTypeMatchFoundNotify)
// ============================================================

// StartMatchResultSubscription 启动匹配结果 NATS 订阅
func StartMatchResultSubscription(server *gsf.Server) {
	cfg, err := LoadRawConfig("config/config.yaml")
	if err != nil || cfg.Infra.Nats.URL == "" {
		return
	}

	rpc, err := gsf.NewServiceRPC(cfg.Infra.Nats.URL, SharedInstanceID+"-gw-sub")
	if err != nil {
		gsf.Logger.Warn("gateway: NATS subscription failed", "error", err)
		return
	}

	// 订阅 match.result.*（通配所有 UID）
	rpc.SubscribeWithSubject("match.result.*", func(subject string, data []byte) {
		// 从 subject 提取 UID: "match.result.player-1" → "player-1"
		uid := extractUID(subject)
		if uid == "" {
			return
		}

		// 在本节点 sessions 中查找该 UID
		session := findSessionByUID(server, uid)
		if session == nil {
			return // 该玩家不在本 Gateway 节点
		}

		// 推送匹配结果给客户端
		session.Send(&gsf.Msg{Type: gen.MsgTypeMatchFoundNotify, Data: data})

		gsf.Logger.Info("gateway: match result delivered",
			"uid", uid,
			"session_id", session.ID(),
		)
	})

	fmt.Println("  NATS 匹配结果订阅已启动")
}

// extractUID 从 NATS subject 中提取 UID
// "match.result.player-1" → "player-1"
func extractUID(subject string) string {
	const prefix = "match.result."
	if len(subject) <= len(prefix) {
		return ""
	}
	return subject[len(prefix):]
}

// findSessionByUID 在 server 中通过 UID 索引查找 session（O(1)）
func findSessionByUID(server *gsf.Server, uid string) *gsf.Session {
	return server.FindSessionByUID(uid)
}

// ============================================================
// Gateway NATS 订阅 — 道具变更推送
// ============================================================

// StartItemChangeSubscription 订阅道具变更通知，推送给对应客户端
func StartItemChangeSubscription(server *gsf.Server) {
	if SharedRPC == nil {
		return
	}

	SharedRPC.SubscribeWithSubject("item.change.*", func(subject string, data []byte) {
		const prefix = "item.change."
		if len(subject) <= len(prefix) {
			return
		}
		uid := subject[len(prefix):]

		session := findSessionByUID(server, uid)
		if session == nil {
			return
		}

		session.Send(&gsf.Msg{Type: gen.MsgTypeItemChangeNotify, Data: data})
	})

	fmt.Println("  NATS 道具变更订阅已启动")
}
