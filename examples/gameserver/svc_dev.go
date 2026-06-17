package main

import (
	"fmt"
	"time"

	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// Dev 模式 — 单进程全量注册（开发/调试用）
// ============================================================

type allHandlers struct{}

func (h *allHandlers) HandleMove(s *gsf.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[Dev] 移动 session=%d\n", s.ID())
	return &gen.MoveResp{Ok: true}, nil
}

func (h *allHandlers) HandleChat(s *gsf.Session, req *gen.ChatReq) (*gen.ChatResp, error) {
	fmt.Printf("[Dev] 聊天 session=%d: %s\n", s.ID(), req.Content)
	return &gen.ChatResp{Ok: true, Timestamp: time.Now().UnixMilli()}, nil
}

func (h *allHandlers) HandleJoinRoom(s *gsf.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	fmt.Printf("[Dev] 加入房间 session=%d room=%s\n", s.ID(), req.RoomId)
	return &gen.JoinRoomResp{Ok: true, PlayerCount: 1}, nil
}

func (h *allHandlers) HandleAddFriend(s *gsf.Session, req *gen.AddFriendReq) (*gen.AddFriendResp, error) {
	fmt.Printf("[Dev] 加好友 session=%d\n", s.ID())
	return &gen.AddFriendResp{Ok: true}, nil
}

func (h *allHandlers) HandleFriendList(s *gsf.Session, _ *gen.FriendListReq) (*gen.FriendListResp, error) {
	return &gen.FriendListResp{Total: 0}, nil
}
