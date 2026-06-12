// 客户端 Demo — 使用框架内置 Client SDK
//
// 运行:
//   先启动: go run ./cmd/server -config=config/dev.yaml
//   再运行: go run ./demo/client/

package main

import (
	"fmt"
	"os"
	"time"

	"server-base/gen"
	"server-base/network"
)

func main() {
	// 连接地址：默认 :9000（dev/gateway），可通过参数指定
	addr := ":9100"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}

	client, err := network.Dial(addr)
	if err != nil {
		panic(err)
	}
	defer client.Close()

	fmt.Println("✅ 连接成功")
	fmt.Println()

	// 启动收发（心跳自动回复）
	client.Start(func(msg *network.Msg) {
		fmt.Printf("  ← [type=%d] %s\n", msg.Type, string(msg.Data))
	})

	// --- Lobby: 加入房间 ---
	fmt.Println("📍 加入房间")
	var joinResp gen.JoinRoomResp
	err = client.RequestProto(gen.MsgTypeJoinRoomReq, &gen.JoinRoomReq{RoomId: "room-001"},
		gen.MsgTypeJoinRoomResp, &joinResp, 2*time.Second)
	if err != nil {
		fmt.Printf("  ← 错误: %v\n", err)
	} else {
		fmt.Printf("  ← ok=%v 人数=%d\n", joinResp.Ok, joinResp.PlayerCount)
	}

	// --- Battle: 移动 ---
	fmt.Println("🎮 玩家移动")
	var moveResp gen.MoveResp
	client.RequestProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 10.5, Y: 20.3},
		gen.MsgTypeMoveResp, &moveResp, 2*time.Second)
	fmt.Printf("  ← ok=%v\n", moveResp.Ok)

	// --- Social: 聊天 ---
	fmt.Println("💬 聊天")
	var chatResp gen.ChatResp
	client.RequestProto(gen.MsgTypeChatReq, &gen.ChatReq{Content: "大家好!", Channel: "world"},
		gen.MsgTypeChatResp, &chatResp, 2*time.Second)
	fmt.Printf("  ← ok=%v ts=%d\n", chatResp.Ok, chatResp.Timestamp)

	// --- Social: 添加好友 ---
	fmt.Println("👥 添加好友")
	var friendResp gen.AddFriendResp
	client.RequestProto(gen.MsgTypeAddFriendReq, &gen.AddFriendReq{TargetId: "player-42", Message: "组队吗"},
		gen.MsgTypeAddFriendResp, &friendResp, 2*time.Second)
	fmt.Printf("  ← ok=%v\n", friendResp.Ok)

	// --- 也可以用 Fire-and-forget 方式（不等回复）---
	fmt.Println("🔥 Fire-and-forget 移动")
	client.SendProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 99, Y: 99})
	time.Sleep(300 * time.Millisecond)

	fmt.Println()
	fmt.Println("✅ 完成")
}
