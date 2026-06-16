package main

import (
	"context"
	"fmt"

	"server-base/gen"
	"server-base/gsf"

	"github.com/yourorg/pdata/pdata"
)

// RegisterService 根据服务类型注册对应的 handler
func RegisterService(serviceType string, router *gsf.Router) {
	switch serviceType {
	case "gateway":
		registerGateway(router)
	case "lobby":
		registerLobby(router)
		registerInventory(router)
		registerPlayerData(router)
	case "social":
		registerSocial(router)
	case "match":
		registerMatch(router)
	case "battle":
		registerBattle(router)
	default:
		fmt.Printf("  [%s] 模式: 全量注册（开发模式）\n", serviceType)
		fmt.Println("  ⚠️  dev 模式认证: 任意 token 直接作为 UID（仅限开发环境）")
		router.Use(gsf.AuthMiddleware())
		gsf.RegisterAuthHandler(router, gsf.TokenValidatorFunc(func(token string) (string, error) {
			if token == "" {
				return "dev-player", nil
			}
			return token, nil
		}),
			gsf.WithOnAuthSuccess(func(uid string, s *gsf.Session) {
				if SharedReconnMgr != nil {
					SharedReconnMgr.GenerateToken(s)
				}
				// pdata: 上线时拉全量玩家数据进缓存
				if SharedPData != nil {
					SharedPData.LoadPlayer(context.Background(), uid)
				}
			}),
		)
		// Dev 模式: 注册客户端协议 (Game+Social) 通过 allHandlers
		gen.RegisterGameHandlers(router, &allHandlers{})
		gen.RegisterSocialHandlers(router, &allHandlers{})
		// 内部服务协议通过各自 register 函数
		registerInventory(router)
		registerPlayerData(router)
	}
}

// ============================================================
// 全局共享资源（main.go 中初始化，各服务使用）
// ============================================================

// 消息路由范围（Gateway 按 type 分发到后端服务）
// 新增消息类型时在对应范围内分配，避免冲突
const (
	RouteMinLobby      uint16 = 10
	RouteMaxLobby      uint16 = 15
	RouteMinSocial     uint16 = 16
	RouteMaxSocial     uint16 = 29
	RouteMinInventory  uint16 = 30
	RouteMaxInventory  uint16 = 49
	RouteMinPlayerData uint16 = 50
	RouteMaxPlayerData uint16 = 59
	RouteMinMatch      uint16 = 100
	RouteMaxMatch      uint16 = 199
	RouteMinBattle     uint16 = 200
	RouteMaxBattle     uint16 = 299
)

var (
	// SharedReconnMgr 断线重连管理器（main.go 设置）
	SharedReconnMgr *gsf.ReconnectManager

	// SharedStore Redis 存储（main.go 设置）
	SharedStore *gsf.RedisStore

	// SharedPData 玩家数据缓存（基于 rorm runtime）
	SharedPData *pdata.Store

	// SharedInstanceID 当前实例 ID（main.go 设置）
	SharedInstanceID string

	// SharedRPC 共享 NATS RPC 客户端（用于跨服务推送）
	SharedRPC *gsf.ServiceRPC
)
