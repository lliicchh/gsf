package main

import (
	"fmt"

	"server-base/gen"
	"server-base/gsf"
)

// RegisterService 根据服务类型注册对应的 handler
func RegisterService(serviceType string, router *gsf.Router) {
	switch serviceType {
	case "gateway":
		registerGateway(router)
	case "lobby":
		registerLobby(router)
		registerInventory(router)
	case "social":
		registerSocial(router)
	case "match":
		registerMatch(router)
	case "battle":
		registerBattle(router)
	default:
		fmt.Printf("  [%s] 模式: 全量注册（开发模式）\n", serviceType)
		// dev 模式也注册认证（使用 DevTokenValidator：任意 token 都通过）
		router.Use(gsf.AuthMiddleware())
		gsf.RegisterAuthHandler(router, gsf.TokenValidatorFunc(func(token string) (string, error) {
			// dev 模式：token 直接作为 UID 使用
			if token == "" {
				return "dev-player", nil
			}
			return token, nil
		}),
			gsf.WithOnAuthSuccess(func(uid string, s *gsf.Session) {
				if SharedReconnMgr != nil {
					SharedReconnMgr.GenerateToken(s)
				}
			}),
		)
		gen.RegisterAll(router, &allHandlers{})
		registerInventory(router)
	}
}

// ============================================================
// 全局共享资源（main.go 中初始化，各服务使用）
// ============================================================

var (
	// SharedReconnMgr 断线重连管理器（main.go 设置）
	SharedReconnMgr *gsf.ReconnectManager

	// SharedStore Redis 存储（main.go 设置）
	SharedStore *gsf.RedisStore

	// SharedInstanceID 当前实例 ID（main.go 设置）
	SharedInstanceID string

	// SharedRPC 共享 NATS RPC 客户端（用于跨服务推送）
	SharedRPC *gsf.ServiceRPC
)
