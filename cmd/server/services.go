package main

import (
	"fmt"
	"time"

	"server-base/gen"
	"server-base/network"
)

// RegisterService 根据服务类型注册对应的 handler
func RegisterService(serviceType string, router *network.Router) {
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
		// 注册全部（开发模式，单进程跑所有服务）
		fmt.Printf("  [%s] 模式: 全量注册（开发模式）\n", serviceType)
		gen.RegisterAll(router, &allHandlers{})
	}
}

// ============================================================
// Gateway — 定义在 gateway.go 中
// ============================================================

// ============================================================
// Lobby — 大厅、房间管理
// ============================================================

type lobbyHandler struct{}

func (h *lobbyHandler) HandleJoinRoom(s *network.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	fmt.Printf("[Lobby] 加入房间 session=%d room=%s\n", s.ID(), req.RoomId)
	s.Set("room", req.RoomId)
	return &gen.JoinRoomResp{Ok: true, PlayerCount: 1}, nil
}

func registerLobby(router *network.Router) {
	fmt.Println("  注册: Lobby handler（房间管理）")
	h := &lobbyHandler{}
	gen.RegisterGameHandlers(router, &lobbyGameAdapter{lobby: h})
}

// ============================================================
// Social — 好友、聊天
// ============================================================

type socialHandler struct{}

func (h *socialHandler) HandleAddFriend(s *network.Session, req *gen.AddFriendReq) (*gen.AddFriendResp, error) {
	fmt.Printf("[Social] 添加好友 session=%d target=%s\n", s.ID(), req.TargetId)
	return &gen.AddFriendResp{Ok: true}, nil
}

func (h *socialHandler) HandleFriendList(s *network.Session, req *gen.FriendListReq) (*gen.FriendListResp, error) {
	fmt.Printf("[Social] 好友列表 session=%d\n", s.ID())
	return &gen.FriendListResp{Total: 3}, nil
}

func (h *socialHandler) HandleChat(s *network.Session, req *gen.ChatReq) (*gen.ChatResp, error) {
	fmt.Printf("[Social] 聊天 session=%d: %s\n", s.ID(), req.Content)
	return &gen.ChatResp{Ok: true, Timestamp: time.Now().UnixMilli()}, nil
}

func registerSocial(router *network.Router) {
	fmt.Println("  注册: Social handler（好友、聊天）")
	h := &socialHandler{}
	gen.RegisterSocialHandlers(router, h)
	// Chat 属于 GameHandler 但逻辑上归 Social 管
	router.Handle(gen.MsgTypeChatReq, func(s *network.Session, msg *network.Msg) {
		req := &gen.ChatReq{}
		if err := s.Codec().Unmarshal(msg.Data, req); err != nil {
			return
		}
		resp, _ := h.HandleChat(s, req)
		s.SendProto(gen.MsgTypeChatResp, resp)
	})
}

// ============================================================
// Match — 匹配
// ============================================================

func registerMatch(router *network.Router) {
	fmt.Println("  注册: Match handler（匹配系统）")
	// 匹配系统通常用自定义消息类型
	// 这里用 MsgType 100+ 作为匹配相关消息
	router.Handle(100, func(s *network.Session, msg *network.Msg) {
		fmt.Printf("[Match] 开始匹配 session=%d\n", s.ID())
		s.Send(&network.Msg{Type: 101, Data: []byte(`{"status":"matching"}`)})
	})
	router.Handle(102, func(s *network.Session, msg *network.Msg) {
		fmt.Printf("[Match] 取消匹配 session=%d\n", s.ID())
		s.Send(&network.Msg{Type: 103, Data: []byte(`{"status":"cancelled"}`)})
	})
}

// ============================================================
// Battle — 战斗
// ============================================================

func registerBattle(router *network.Router) {
	fmt.Println("  注册: Battle handler（战斗逻辑）")
	h := &battleHandler{}
	gen.RegisterGameHandlers(router, &battleGameAdapter{battle: h})
}

type battleHandler struct{}

func (h *battleHandler) HandleMove(s *network.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[Battle] 移动 session=%d pos=(%.1f, %.1f)\n", s.ID(), req.X, req.Y)
	return &gen.MoveResp{Ok: true}, nil
}

// ============================================================
// 适配器（让单个服务只实现部分接口方法）
// ============================================================

type lobbyGameAdapter struct{ lobby *lobbyHandler }

func (a *lobbyGameAdapter) HandleMove(_ *network.Session, _ *gen.MoveReq) (*gen.MoveResp, error) {
	return nil, fmt.Errorf("not handled by lobby")
}
func (a *lobbyGameAdapter) HandleChat(_ *network.Session, _ *gen.ChatReq) (*gen.ChatResp, error) {
	return nil, fmt.Errorf("not handled by lobby")
}
func (a *lobbyGameAdapter) HandleJoinRoom(s *network.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	return a.lobby.HandleJoinRoom(s, req)
}

type battleGameAdapter struct{ battle *battleHandler }

func (a *battleGameAdapter) HandleMove(s *network.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	return a.battle.HandleMove(s, req)
}
func (a *battleGameAdapter) HandleChat(_ *network.Session, _ *gen.ChatReq) (*gen.ChatResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}
func (a *battleGameAdapter) HandleJoinRoom(_ *network.Session, _ *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}

// ============================================================
// 全量 handler（开发模式）
// ============================================================

type allHandlers struct{}

func (h *allHandlers) HandleMove(s *network.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[All] 移动 session=%d\n", s.ID())
	return &gen.MoveResp{Ok: true}, nil
}
func (h *allHandlers) HandleChat(s *network.Session, req *gen.ChatReq) (*gen.ChatResp, error) {
	fmt.Printf("[All] 聊天 session=%d: %s\n", s.ID(), req.Content)
	return &gen.ChatResp{Ok: true, Timestamp: time.Now().UnixMilli()}, nil
}
func (h *allHandlers) HandleJoinRoom(s *network.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	fmt.Printf("[All] 加入房间 session=%d room=%s\n", s.ID(), req.RoomId)
	return &gen.JoinRoomResp{Ok: true, PlayerCount: 1}, nil
}
func (h *allHandlers) HandleAddFriend(s *network.Session, req *gen.AddFriendReq) (*gen.AddFriendResp, error) {
	fmt.Printf("[All] 加好友 session=%d\n", s.ID())
	return &gen.AddFriendResp{Ok: true}, nil
}
func (h *allHandlers) HandleFriendList(s *network.Session, _ *gen.FriendListReq) (*gen.FriendListResp, error) {
	return &gen.FriendListResp{Total: 0}, nil
}
