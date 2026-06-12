package main

import (
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"server-base/network"
)

// ============================================================
// Gateway — 消息路由转发
//
// 架构：
//   客户端 → Gateway → 后端服务（lobby/social/match/battle）
//   后端服务响应 → Gateway → 客户端
//
// 路由规则：按消息类型范围分发
//   10~19  → lobby
//   20~29  → social (gen: AddFriend=16, FriendList=18 也归这里)
//   100~   → match
//   200~   → battle
// ============================================================

// RouteRule 路由规则
type RouteRule struct {
	MinType uint16 // 消息类型范围起始
	MaxType uint16 // 消息类型范围结束
	Service string // 目标服务名
}

// GatewayProxy Gateway 代理
type GatewayProxy struct {
	rules []RouteRule
	pool  *BackendPool
}

func NewGatewayProxy(rules []RouteRule, backends map[string][]string) *GatewayProxy {
	return &GatewayProxy{
		rules: rules,
		pool:  NewBackendPool(backends),
	}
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
func (gw *GatewayProxy) Forward(s *network.Session, msg *network.Msg) {
	service := gw.Route(msg.Type)
	if service == "" {
		network.Logger.Warn("gateway: no route for msg type",
			slog.Any("msg_type", msg.Type),
			slog.Uint64("session_id", s.ID()),
		)
		return
	}

	// 从连接池获取后端连接
	backend, err := gw.pool.Get(service)
	if err != nil {
		network.Logger.Error("gateway: backend unavailable",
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
	addrs   []string
	clients []*network.Client
	counter atomic.Uint64
}

func NewBackendPool(backends map[string][]string) *BackendPool {
	pool := &BackendPool{
		backends: make(map[string]*backendGroup),
	}

	for service, addrs := range backends {
		pool.backends[service] = &backendGroup{addrs: addrs}
	}

	return pool
}

// Get 获取一个后端连接（轮询负载均衡）
func (p *BackendPool) Get(service string) (*network.Client, error) {
	p.mu.RLock()
	group, ok := p.backends[service]
	p.mu.RUnlock()

	if !ok || len(group.addrs) == 0 {
		return nil, fmt.Errorf("no backend for service: %s", service)
	}

	// 轮询选一个
	idx := group.counter.Add(1) % uint64(len(group.addrs))

	// 懒连接
	if group.clients == nil {
		group.clients = make([]*network.Client, len(group.addrs))
	}

	client := group.clients[idx]
	if client == nil || client.IsClosed() {
		var err error
		client, err = network.Dial(group.addrs[idx])
		if err != nil {
			return nil, fmt.Errorf("connect to %s (%s): %w", service, group.addrs[idx], err)
		}
		client.Start(nil) // 启动读写循环
		group.clients[idx] = client
	}

	return client, nil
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

func registerGateway(router *network.Router) {
	fmt.Println("  注册: Gateway (消息路由转发)")

	// 路由规则：消息类型 → 后端服务
	rules := []RouteRule{
		{MinType: 10, MaxType: 15, Service: "lobby"},    // game.proto: Move/Chat/JoinRoom
		{MinType: 16, MaxType: 19, Service: "social"},   // social.proto: AddFriend/FriendList
		{MinType: 100, MaxType: 199, Service: "match"},  // 匹配
		{MinType: 200, MaxType: 299, Service: "battle"}, // 战斗
	}

	// 后端服务地址
	backends := map[string][]string{
		"lobby":  {"localhost:9100", "localhost:9101"},
		"social": {"localhost:9200"},
		"match":  {"localhost:9300"},
		"battle": {"localhost:9400", "localhost:9401", "localhost:9402"},
	}

	gw := NewGatewayProxy(rules, backends)

	// 所有业务消息走转发 + 同步等待回复
	router.SetNotFound(func(s *network.Session, msg *network.Msg) {
		ForwardAndRelay(gw, s, msg)
	})

	// Gateway 自身处理的消息
	router.Handle(5, func(s *network.Session, msg *network.Msg) {
		s.Send(&network.Msg{Type: 5, Data: []byte(`{"status":"ok","services":["lobby","social","match","battle"]}`)})
	})
}

// ============================================================
// GatewayWithCallback 带回调转发（后端响应自动回给客户端）
// ============================================================

// ForwardAndRelay 转发消息并将后端响应中继回客户端
func ForwardAndRelay(gw *GatewayProxy, s *network.Session, msg *network.Msg) {
	service := gw.Route(msg.Type)
	if service == "" {
		return
	}

	backend, err := gw.pool.Get(service)
	if err != nil {
		network.Logger.Error("gateway: backend unavailable", "service", service, "error", err)
		return
	}

	// 发送请求并同步等待响应
	// 响应消息类型通常是请求类型 + 1（约定）
	respType := msg.Type + 1
	resp, err := backend.Request(msg, respType, 3*time.Second)
	if err != nil {
		network.Logger.Warn("gateway: backend timeout",
			"service", service,
			"msg_type", msg.Type,
			"error", err,
		)
		return
	}

	// 把后端响应转发给客户端
	s.Send(resp)
}
