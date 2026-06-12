package main

import (
	"fmt"
	"time"

	"server-base/gen"
	"server-base/network"
)

// ============================================================
// Step 3：实现 gen.AllHandlers 接口（所有 proto 文件的 handler）
// 这是你唯一需要写的业务代码
// ============================================================

type MyGame struct{}

// --- GameHandler ---

func (g *MyGame) HandleMove(s *network.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	fmt.Printf("[Game] 玩家移动 session=%d x=%.1f y=%.1f\n", s.ID(), req.X, req.Y)
	return &gen.MoveResp{Ok: true}, nil
}

func (g *MyGame) HandleChat(s *network.Session, req *gen.ChatReq) (*gen.ChatResp, error) {
	fmt.Printf("[Game] 聊天 session=%d channel=%s: %s\n", s.ID(), req.Channel, req.Content)
	return &gen.ChatResp{Ok: true, Timestamp: time.Now().UnixMilli()}, nil
}

func (g *MyGame) HandleJoinRoom(s *network.Session, req *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	fmt.Printf("[Game] 加入房间 session=%d room=%s\n", s.ID(), req.RoomId)
	s.Set("room", req.RoomId)
	return &gen.JoinRoomResp{Ok: true, PlayerCount: 1}, nil
}

// --- SocialHandler ---

func (g *MyGame) HandleAddFriend(s *network.Session, req *gen.AddFriendReq) (*gen.AddFriendResp, error) {
	fmt.Printf("[Social] 添加好友 session=%d target=%s msg=%s\n", s.ID(), req.TargetId, req.Message)
	return &gen.AddFriendResp{Ok: true}, nil
}

func (g *MyGame) HandleFriendList(s *network.Session, req *gen.FriendListReq) (*gen.FriendListResp, error) {
	fmt.Printf("[Social] 好友列表 session=%d page=%d size=%d\n", s.ID(), req.Page, req.Size)
	return &gen.FriendListResp{Total: 3}, nil
}

// ============================================================
// main：启动服务器
// ============================================================

func main() {
	// 1. 创建路由
	router := network.NewRouter()

	// 2. 一键注册所有 handler（生成的代码）
	gen.RegisterAll(router, &MyGame{})

	// 3. 启动服务器
	server, err := network.NewServer(":8901", router,
		network.WithHeartbeat(10*time.Second, 30*time.Second),
		network.WithMaxConnections(5000),
		network.WithRateLimit(100, 200),
	)
	if err != nil {
		panic(err)
	}

	// 生命周期钩子（可选）
	server.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			fmt.Printf("[Server] 玩家上线 session=%d addr=%s\n", s.ID(), s.RemoteAddr())
		},
		OnSessionDestroy: func(s *network.Session) {
			fmt.Printf("[Server] 玩家下线 session=%d\n", s.ID())
		},
	})

	// 健康检查（可选）
	health := network.NewHealthServer(server, ":8080")
	health.Start()

	fmt.Println("=== 游戏服务器启动 ===")
	fmt.Println("  游戏端口: :8901")
	fmt.Println("  健康检查: :8080/healthz")
	fmt.Println("  运行指标: :8080/metrics")

	if err := server.Start(); err != nil {
		panic(err)
	}
}
