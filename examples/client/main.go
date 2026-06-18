// 客户端 Demo — 演示完整的游戏流程
//
// 运行:
//   先启动服务: ./scripts/start.sh 或 go run ./examples/gameserver -service=dev
//   再运行客户端: go run ./examples/client
//   两个客户端一起跑可测试匹配: go run ./examples/client & go run ./examples/client

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"server-base/examples/gen"
	"server-base/gsf"
)

// Match 消息类型（引用 gen 包生成的常量）
const (
	MsgMatchStart  uint16 = gen.MsgTypeMatchStartReq
	MsgMatchStatus uint16 = gen.MsgTypeMatchStartResp
	MsgMatchCancel uint16 = gen.MsgTypeMatchCancelReq
	MsgMatchFound  uint16 = gen.MsgTypeMatchFoundNotify
)

func main() {
	addr := ":9000"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}

	client, err := gsf.Dial(addr, gsf.WithClientXORKey([]byte("gsf-demo-key-2026")))
	if err != nil {
		panic(err)
	}
	defer client.Close()

	fmt.Println("✅ 连接成功")
	fmt.Println()

	// 消息回调
	client.Start(func(msg *gsf.Msg) {
		switch msg.Type {
		case MsgMatchStatus:
			var resp map[string]any
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("  ← [匹配状态] %v\n", resp["status"])
		case MsgMatchFound:
			var resp map[string]any
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("  ← [匹配成功] room=%v battle=%v opponent=%v\n",
				resp["room_id"], resp["battle_addr"], resp["opponent"])
		case gsf.MsgTypeError:
			var resp map[string]any
			json.Unmarshal(msg.Data, &resp)
			fmt.Printf("  ← [错误] code=%v msg=%v\n", resp["code"], resp["msg"])
		default:
			fmt.Printf("  ← [type=%d] %s\n", msg.Type, string(msg.Data))
		}
	})

	// ============================================================
	// 0. 认证
	// ============================================================
	fmt.Println("🔑 [Auth] 认证中...")
	authReq, _ := json.Marshal(map[string]string{"token": "player-1", "device_id": "demo-client"})
	authMsg, err := client.Request(&gsf.Msg{Type: gsf.MsgTypeAuth, Data: authReq}, gsf.MsgTypeAuthResp, 3*time.Second)
	if err != nil {
		fmt.Printf("  ← 认证失败: %v\n", err)
		return
	}
	var authResp map[string]any
	json.Unmarshal(authMsg.Data, &authResp)
	fmt.Printf("  ← ok=%v uid=%v\n", authResp["ok"], authResp["uid"])
	fmt.Println()

	// ============================================================
	// 1. Lobby: 加入房间
	// ============================================================
	fmt.Println("📍 [Lobby] 加入房间")
	var joinResp gen.JoinRoomResp
	err = client.RequestProto(gen.MsgTypeJoinRoomReq, &gen.JoinRoomReq{RoomId: "lobby-main"},
		gen.MsgTypeJoinRoomResp, &joinResp, 3*time.Second)
	if err != nil {
		fmt.Printf("  ← 错误: %v\n", err)
	} else {
		fmt.Printf("  ← ok=%v 人数=%d\n", joinResp.Ok, joinResp.PlayerCount)
	}

	// ============================================================
	// 2. Social: 添加好友
	// ============================================================
	fmt.Println("👥 [Social] 添加好友")
	var friendResp gen.AddFriendResp
	err = client.RequestProto(gen.MsgTypeAddFriendReq, &gen.AddFriendReq{TargetId: "player-99", Message: "一起玩"},
		gen.MsgTypeAddFriendResp, &friendResp, 3*time.Second)
	if err != nil {
		fmt.Printf("  ← 错误: %v\n", err)
	} else {
		fmt.Printf("  ← ok=%v\n", friendResp.Ok)
	}

	// ============================================================
	// 3. Match: 开始匹配
	// ============================================================
	fmt.Println("🔍 [Match] 开始匹配...")
	matchReq, _ := json.Marshal(map[string]string{"mode": "ranked"})
	client.Send(&gsf.Msg{Type: MsgMatchStart, Data: matchReq})
	// 等待匹配结果（异步通过回调收到 MsgMatchStatus / MsgMatchFound）
	time.Sleep(2 * time.Second)

	// ============================================================
	// 4. Battle: 移动（模拟进入战斗后的操作）
	// ============================================================
	fmt.Println("🎮 [Battle] 玩家移动")
	var moveResp gen.MoveResp
	err = client.RequestProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 100.5, Y: 200.3},
		gen.MsgTypeMoveResp, &moveResp, 3*time.Second)
	if err != nil {
		fmt.Printf("  ← 错误: %v\n", err)
	} else {
		fmt.Printf("  ← ok=%v\n", moveResp.Ok)
	}

	fmt.Println("🎮 [Battle] 再次移动")
	client.SendProto(gen.MsgTypeMoveReq, &gen.MoveReq{X: 150, Y: 300})
	time.Sleep(500 * time.Millisecond)

	// ============================================================
	// 5. Social: 聊天
	// ============================================================
	fmt.Println("💬 [Social] 发送聊天")
	var chatResp gen.ChatResp
	err = client.RequestProto(gen.MsgTypeChatReq, &gen.ChatReq{Content: "GG!", Channel: "battle"},
		gen.MsgTypeChatResp, &chatResp, 3*time.Second)
	if err != nil {
		fmt.Printf("  ← 错误: %v\n", err)
	} else {
		fmt.Printf("  ← ok=%v ts=%d\n", chatResp.Ok, chatResp.Timestamp)
	}

	fmt.Println()
	fmt.Println("✅ 全部完成")
}
