package main

import (
	"fmt"
	"sync/atomic"

	"server-base/gen"
	"server-base/gsf"
)

// ============================================================
// Battle 服务 — 战斗逻辑
//
// 职责:
//   1. 处理玩家移动等战斗消息
//   2. 监听 NATS RPC "battle.create_room"，为 Match 服务创建房间
// ============================================================

type battleHandler struct{}

func (h *battleHandler) HandleMove(s *gsf.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[Battle] 移动 session=%d pos=(%.1f, %.1f)\n", s.ID(), req.X, req.Y)
	return &gen.MoveResp{Ok: true}, nil
}

// 房间 ID 计数器
var roomCounter atomic.Uint64

func registerBattle(router *gsf.Router) {
	fmt.Println("  注册: Battle（战斗逻辑）")
	h := &battleHandler{}
	gen.RegisterGameHandlers(router, &battleGameAdapter{battle: h})

	// 注册 RPC handler：Match 调用 → Battle 创建房间
	cfg, _ := LoadRawConfig("config/config.yaml")
	if cfg != nil && cfg.Infra.Nats.URL != "" {
		rpc, err := gsf.NewServiceRPC(cfg.Infra.Nats.URL, "battle")
		if err == nil {
			gsf.HandleJSON(rpc, "battle.create_room", handleCreateRoom)
			fmt.Println("  RPC 注册: battle.create_room")
		}
	}
}

// handleCreateRoom Match 服务调用：创建战斗房间
func handleCreateRoom(req *CreateRoomReq) (*CreateRoomResp, error) {
	roomID := fmt.Sprintf("room-%d", roomCounter.Add(1))
	fmt.Printf("[Battle] 创建房间 room=%s players=%v mode=%s\n", roomID, req.Players, req.Mode)

	return &CreateRoomResp{
		RoomID:     roomID,
		BattleAddr: "localhost:9400", // 当前实例的地址
	}, nil
}

// battleGameAdapter 只处理 Move
type battleGameAdapter struct{ battle *battleHandler }

func (a *battleGameAdapter) HandleMove(s *gsf.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	return a.battle.HandleMove(s, req)
}
func (a *battleGameAdapter) HandleChat(_ *gsf.Session, _ *gen.ChatReq) (*gen.ChatResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}
func (a *battleGameAdapter) HandleJoinRoom(_ *gsf.Session, _ *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}
