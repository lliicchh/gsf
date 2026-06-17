package main

import (
	"fmt"

	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// Lobby 服务 — 大厅、房间管理
// ============================================================

type lobbyHandler struct{}

func (h *lobbyHandler) HandleJoinRoom(s *gsf.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	fmt.Printf("[Lobby] 加入房间 session=%d room=%s\n", s.ID(), req.RoomId)
	s.Set("room", req.RoomId)
	return &gen.JoinRoomResp{Ok: true, PlayerCount: 1}, nil
}

func registerLobby(router *gsf.Router) {
	fmt.Println("  注册: Lobby（房间管理）")
	h := &lobbyHandler{}
	gen.RegisterGameHandlers(router, &lobbyGameAdapter{lobby: h})
}

// lobbyGameAdapter 只处理 JoinRoom，其他返回 error
type lobbyGameAdapter struct{ lobby *lobbyHandler }

func (a *lobbyGameAdapter) HandleMove(_ *gsf.Session, _ *gen.MoveReq) (*gen.MoveResp, error) {
	return nil, fmt.Errorf("not handled by lobby")
}
func (a *lobbyGameAdapter) HandleChat(_ *gsf.Session, _ *gen.ChatReq) (*gen.ChatResp, error) {
	return nil, fmt.Errorf("not handled by lobby")
}
func (a *lobbyGameAdapter) HandleJoinRoom(s *gsf.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	return a.lobby.HandleJoinRoom(s, req)
}
