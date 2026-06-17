package main

import (
	"fmt"
	"time"

	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// Social 服务 — 好友、聊天
// ============================================================

type socialHandler struct{}

func (h *socialHandler) HandleAddFriend(s *gsf.Session, req *gen.AddFriendReq) (*gen.AddFriendResp, error) {
	fmt.Printf("[Social] 添加好友 session=%d target=%s\n", s.ID(), req.TargetId)
	return &gen.AddFriendResp{Ok: true}, nil
}

func (h *socialHandler) HandleFriendList(s *gsf.Session, req *gen.FriendListReq) (*gen.FriendListResp, error) {
	fmt.Printf("[Social] 好友列表 session=%d\n", s.ID())
	return &gen.FriendListResp{Total: 3}, nil
}

func (h *socialHandler) HandleChat(s *gsf.Session, req *gen.ChatReq) (*gen.ChatResp, error) {
	fmt.Printf("[Social] 聊天 session=%d: %s\n", s.ID(), req.Content)
	return &gen.ChatResp{Ok: true, Timestamp: time.Now().UnixMilli()}, nil
}

func registerSocial(router *gsf.Router) {
	fmt.Println("  注册: Social（好友、聊天）")
	h := &socialHandler{}
	gen.RegisterSocialHandlers(router, h)
	// Chat 逻辑上归 Social 管
	router.Handle(gen.MsgTypeChatReq, func(s *gsf.Session, msg *gsf.Msg) {
		req := &gen.ChatReq{}
		if err := s.Codec().Unmarshal(msg.Data, req); err != nil {
			return
		}
		resp, _ := h.HandleChat(s, req)
		s.SendProto(gen.MsgTypeChatResp, resp)
	})
}
