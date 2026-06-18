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
	router.Handle(gen.MsgTypeJoinRoomReq, func(s *gsf.Session, msg *gsf.Msg) {
		req := &gen.JoinRoomReq{}
		if err := s.Codec().Unmarshal(msg.Data, req); err != nil {
			gsf.SendError(s, gsf.ErrCodeInvalidMsg, "unmarshal failed")
			return
		}
		resp, err := h.HandleJoinRoom(s, req)
		if err != nil {
			gsf.SendError(s, gsf.ErrCodeInternal, err.Error())
			return
		}
		s.SendProto(gen.MsgTypeJoinRoomResp, resp)
	})
}
