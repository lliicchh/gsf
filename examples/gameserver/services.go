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
)
