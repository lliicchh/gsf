package main

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"server-base/gsf"
)

// ============================================================
// Match 服务 — 匹配系统
//
// 流程:
//   1. 玩家发送匹配请求 (type=100)
//   2. Match 服务攒够玩家后
//   3. 通过 NATS RPC 调用 Battle: "创建房间"
//   4. Battle 返回房间信息
//   5. Match 通知所有匹配到的玩家进入 Battle
// ============================================================

const (
	MsgMatchStart  uint16 = 100 // 客户端 → 开始匹配
	MsgMatchStatus uint16 = 101 // → 客户端：匹配状态
	MsgMatchCancel uint16 = 102 // 客户端 → 取消匹配
	MsgMatchFound  uint16 = 103 // → 客户端：匹配成功，进入战斗
)

// 匹配队列
type matchQueue struct {
	mu      sync.Mutex
	waiting []*gsf.Session
}

var queue = &matchQueue{}

// RPC 请求/响应
type CreateRoomReq struct {
	Players []uint64 `json:"players"`
	Mode    string   `json:"mode"`
}

type CreateRoomResp struct {
	RoomID     string `json:"room_id"`
	BattleAddr string `json:"battle_addr"`
}

// 全局 RPC 客户端
var matchRPC *gsf.ServiceRPC

func registerMatch(router *gsf.Router) {
	fmt.Println("  注册: Match（匹配系统）")

	router.Handle(MsgMatchStart, handleMatchStart)
	router.Handle(MsgMatchCancel, handleMatchCancel)

	// 初始化 RPC（连接 NATS）
	cfg, _ := LoadRawConfig("config/config.yaml")
	if cfg != nil && cfg.Infra.Nats.URL != "" {
		var err error
		matchRPC, err = gsf.NewServiceRPC(cfg.Infra.Nats.URL, "match-1")
		if err == nil {
			fmt.Println("  NATS RPC 已连接")
		}
	}
}

func handleMatchStart(s *gsf.Session, msg *gsf.Msg) {
	var req struct {
		Mode string `json:"mode"`
	}
	json.Unmarshal(msg.Data, &req)
	mode := req.Mode
	if mode == "" {
		mode = "normal"
	}

	fmt.Printf("[Match] 玩家 %d 开始匹配 mode=%s\n", s.ID(), mode)

	// 回复匹配中
	resp, _ := json.Marshal(map[string]string{"status": "matching", "mode": mode})
	s.Send(&gsf.Msg{Type: MsgMatchStatus, Data: resp})

	// 加入队列
	queue.mu.Lock()
	queue.waiting = append(queue.waiting, s)

	// 够 2 人就匹配成功
	if len(queue.waiting) >= 2 {
		p1 := queue.waiting[0]
		p2 := queue.waiting[1]
		queue.waiting = queue.waiting[2:]
		queue.mu.Unlock()

		go doMatch(p1, p2, mode)
		return
	}
	queue.mu.Unlock()
}

func handleMatchCancel(s *gsf.Session, msg *gsf.Msg) {
	queue.mu.Lock()
	for i, w := range queue.waiting {
		if w.ID() == s.ID() {
			queue.waiting = append(queue.waiting[:i], queue.waiting[i+1:]...)
			break
		}
	}
	queue.mu.Unlock()

	fmt.Printf("[Match] 玩家 %d 取消匹配\n", s.ID())
	resp, _ := json.Marshal(map[string]string{"status": "cancelled"})
	s.Send(&gsf.Msg{Type: MsgMatchStatus, Data: resp})
}

// doMatch 匹配成功后调用 Battle 创建房间
func doMatch(p1, p2 *gsf.Session, mode string) {
	fmt.Printf("[Match] 匹配成功! 玩家 %d vs %d, 调用 Battle 创建房间...\n", p1.ID(), p2.ID())

	// 通过 NATS RPC 调用 Battle 服务
	var roomResp CreateRoomResp
	if matchRPC != nil {
		err := matchRPC.CallJSON("battle.create_room", &CreateRoomReq{
			Players: []uint64{p1.ID(), p2.ID()},
			Mode:    mode,
		}, &roomResp, 3*time.Second)

		if err != nil {
			fmt.Printf("[Match] Battle RPC 失败: %v\n", err)
			// 降级：告诉玩家匹配失败
			errData, _ := json.Marshal(map[string]string{"status": "error", "msg": "battle unavailable"})
			p1.Send(&gsf.Msg{Type: MsgMatchStatus, Data: errData})
			p2.Send(&gsf.Msg{Type: MsgMatchStatus, Data: errData})
			return
		}
	} else {
		// 没有 RPC（开发模式），模拟返回
		roomResp = CreateRoomResp{RoomID: "room-dev-001", BattleAddr: "localhost:9400"}
	}

	fmt.Printf("[Match] Battle 房间创建成功: room=%s addr=%s\n", roomResp.RoomID, roomResp.BattleAddr)

	// 通知两个玩家匹配成功
	foundData, _ := json.Marshal(map[string]any{
		"status":      "found",
		"room_id":     roomResp.RoomID,
		"battle_addr": roomResp.BattleAddr,
		"opponent":    p2.ID(),
	})
	p1.Send(&gsf.Msg{Type: MsgMatchFound, Data: foundData})

	foundData2, _ := json.Marshal(map[string]any{
		"status":      "found",
		"room_id":     roomResp.RoomID,
		"battle_addr": roomResp.BattleAddr,
		"opponent":    p1.ID(),
	})
	p2.Send(&gsf.Msg{Type: MsgMatchFound, Data: foundData2})
}
