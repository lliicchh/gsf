package main

import (
	"fmt"

	"server-base/gen"
	"server-base/gsf"
)

// ============================================================
// Battle 服务 — 战斗逻辑
// ============================================================

type battleHandler struct{}

func (h *battleHandler) HandleMove(s *gsf.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[Battle] 移动 session=%d pos=(%.1f, %.1f)\n", s.ID(), req.X, req.Y)
	return &gen.MoveResp{Ok: true}, nil
}

func registerBattle(router *gsf.Router) {
	fmt.Println("  注册: Battle（战斗逻辑）")
	h := &battleHandler{}
	gen.RegisterGameHandlers(router, &battleGameAdapter{battle: h})
}

// battleGameAdapter 只处理 Move，其他返回 error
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
