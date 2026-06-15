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
	case "social":
		registerSocial(router)
	case "match":
		registerMatch(router)
	case "battle":
		registerBattle(router)
	default:
		fmt.Printf("  [%s] 模式: 全量注册（开发模式）\n", serviceType)
		gen.RegisterAll(router, &allHandlers{})
	}
}
