package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"server-base/examples/gen"
	"server-base/gsf"
)

// ============================================================
// Match 服务 — 分布式匹配系统 (Phase 3)
//
// 架构:
//   - Redis Sorted Set 作为共享队列
//   - 多个 Match 实例并发消费，通过 ZPOPMIN 原子操作保证不重复
//   - MatchWorker 轮询队列，凑满人后通过 NATS RPC 通知 Battle 建房
//   - 通过 NATS pub 通知玩家所在的 Gateway 推送匹配结果
//
// 消息类型:
//   100: MsgMatchStart  (客户端 → 开始匹配)
//   101: gen.MsgTypeMatchStartResp (→ 客户端：匹配状态)
//   102: MsgMatchCancel (客户端 → 取消匹配)
//   103: MsgMatchFound  (→ 客户端：匹配成功)
// ============================================================

// 消息类型常量引用 gen 包 (proto/svc_match.proto 定义)
// gen.MsgTypeMatchStartReq    = 100  客户端 → 开始匹配
// gen.MsgTypeMatchStartResp   = 101  → 客户端：匹配状态
// gen.MsgTypeMatchCancelReq   = 102  客户端 → 取消匹配
// gen.MsgTypeMatchCancelResp  = 103  → 客户端：取消确认
// gen.MsgTypeMatchStatusNotify = 104 → 客户端：状态推送
// gen.MsgTypeMatchFoundNotify  = 105 → 客户端：匹配成功

// RPC 请求/响应（Battle 创建房间）
type CreateRoomReq struct {
	Players []uint64 `json:"players"`
	Mode    string   `json:"mode"`
}

type CreateRoomResp struct {
	RoomID     string `json:"room_id"`
	BattleAddr string `json:"battle_addr"`
}

// Match 服务实例
var matchSvc *MatchService

type MatchService struct {
	queue  *gsf.RedisMatchQueue
	worker *gsf.MatchWorker
	rpc    *gsf.ServiceRPC
	nodeID string
}

func registerMatch(router *gsf.Router) {
	fmt.Println("  注册: Match（分布式匹配系统）")

	cfg, _ := LoadRawConfig("examples/config/config.yaml")

	matchSvc = &MatchService{
		nodeID: SharedInstanceID,
	}

	// 初始化 Redis 匹配队列
	if SharedStore != nil {
		matchSvc.queue = gsf.NewRedisMatchQueue(SharedStore.Client(), 2)
		fmt.Println("  Redis 匹配队列已连接")

		// 启动匹配工作器（每 200ms 轮询一次）
		matchSvc.worker = gsf.NewMatchWorker(
			matchSvc.queue,
			[]string{"normal", "ranked", "casual"},
			200*time.Millisecond,
		)
		matchSvc.worker.OnMatch(onMatchFound)
		matchSvc.worker.Start()
		fmt.Println("  匹配工作器已启动 (200ms 轮询)")
	} else {
		fmt.Println("  警告: Redis 不可用，匹配功能降级为本地模式")
	}

	// 初始化 NATS RPC
	if cfg != nil && cfg.Infra.Nats.URL != "" {
		var err error
		matchSvc.rpc, err = gsf.NewServiceRPC(cfg.Infra.Nats.URL, SharedInstanceID)
		if err == nil {
			fmt.Println("  NATS RPC 已连接")
		}
	}

	// 注册消息 handler
	router.Handle(gen.MsgTypeMatchStartReq, handleMatchStart)
	router.Handle(gen.MsgTypeMatchCancelReq, handleMatchCancel)
}

func handleMatchStart(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	var req struct {
		Mode   string `json:"mode"`
		Rating int    `json:"rating"`
	}
	if err := json.Unmarshal(msg.Data, &req); err != nil {
		gsf.SendError(s, gsf.ErrCodeInvalidMsg, "invalid match request")
		return
	}
	if req.Mode == "" {
		req.Mode = "normal"
	}

	// 分布式模式：入队 Redis
	if matchSvc.queue != nil {
		ctx := context.Background()
		ticket := &gsf.MatchTicket{
			UID:         uid,
			Mode:        req.Mode,
			EnqueueTime: time.Now().UnixMilli(),
			NodeID:      matchSvc.nodeID,
			SessionID:   s.ID(),
			Rating:      req.Rating,
		}

		if err := matchSvc.queue.Enqueue(ctx, ticket); err != nil {
			gsf.Logger.Error("match: enqueue failed", "uid", uid, "error", err)
			gsf.SendError(s, gsf.ErrCodeInternal, "match enqueue failed")
			return
		}

		// 记录 session 中的匹配状态
		s.Set("match_mode", req.Mode)
		s.Set("match_time", time.Now())

		// 更新指标
		gsf.MetricMatchQueueSize.Set(matchSvc.queue.QueueSize(ctx, req.Mode), fmt.Sprintf(`mode="%s"`, req.Mode))
	}

	gsf.Logger.Info("match: player enqueued",
		"uid", uid,
		"mode", req.Mode,
		"rating", req.Rating,
	)

	// 回复匹配中
	resp, _ := json.Marshal(map[string]string{"status": "matching", "mode": req.Mode})
	s.Send(&gsf.Msg{Type: gen.MsgTypeMatchStartResp, Data: resp})
}

func handleMatchCancel(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		return
	}

	mode, _ := gsf.SessionGet[string](s, "match_mode")
	if mode == "" {
		mode = "normal"
	}

	// 从 Redis 队列移除
	if matchSvc.queue != nil {
		ctx := context.Background()
		matchSvc.queue.Dequeue(ctx, uid, mode)
		gsf.MetricMatchQueueSize.Set(matchSvc.queue.QueueSize(ctx, mode), fmt.Sprintf(`mode="%s"`, mode))
	}

	s.Set("match_mode", "")

	gsf.Logger.Info("match: player cancelled", "uid", uid, "mode", mode)
	resp, _ := json.Marshal(map[string]string{"status": "cancelled"})
	s.Send(&gsf.Msg{Type: gen.MsgTypeMatchStartResp, Data: resp})
}

// onMatchFound 匹配成功回调（由 MatchWorker 调用）
func onMatchFound(result *gsf.MatchResult) {
	gsf.MetricMatchSuccess.Inc()

	// 计算匹配耗时
	now := time.Now().UnixMilli()
	for _, t := range result.Players {
		duration := time.Duration(now-t.EnqueueTime) * time.Millisecond
		gsf.MetricMatchDuration.ObserveDuration(duration, fmt.Sprintf(`mode="%s"`, result.Mode))
	}

	// 通过 NATS RPC 调用 Battle 创建房间
	playerIDs := make([]uint64, len(result.Players))
	for i, t := range result.Players {
		playerIDs[i] = t.SessionID
	}

	var roomResp CreateRoomResp
	if matchSvc.rpc != nil {
		err := matchSvc.rpc.CallJSON("battle.create_room", &CreateRoomReq{
			Players: playerIDs,
			Mode:    result.Mode,
		}, &roomResp, 3*time.Second)

		if err != nil {
			gsf.Logger.Error("match: battle RPC failed", "error", err)
			// 降级：通知玩家匹配失败
			notifyMatchError(result, "battle service unavailable")
			return
		}
	} else {
		// 开发模式降级
		roomResp = CreateRoomResp{RoomID: "room-dev-001", BattleAddr: "localhost:9400"}
	}

	gsf.Logger.Info("match: room created",
		"room_id", roomResp.RoomID,
		"mode", result.Mode,
		"players", len(result.Players),
	)

	// 通知所有匹配到的玩家
	for i, ticket := range result.Players {
		opponents := make([]string, 0, len(result.Players)-1)
		for j, t := range result.Players {
			if j != i {
				opponents = append(opponents, t.UID)
			}
		}

		foundData, _ := json.Marshal(map[string]any{
			"status":      "found",
			"room_id":     roomResp.RoomID,
			"battle_addr": roomResp.BattleAddr,
			"opponents":   opponents,
			"mode":        result.Mode,
		})

		// 如果玩家在本节点，直接通过 session 推送
		// 否则需要通过 NATS pub 通知对应 gateway 节点
		notifyPlayer(ticket, foundData)
	}
}

// notifyPlayer 通知玩家匹配结果
func notifyPlayer(ticket gsf.MatchTicket, data []byte) {
	// 尝试本地推送（玩家可能在同一进程 — dev 模式）
	if SharedStore != nil {
		// 通过 Redis 查找玩家所在节点
		ctx := context.Background()
		online, nodeID := SharedStore.IsOnline(ctx, ticket.UID)
		if !online {
			gsf.Logger.Warn("match: player offline, cannot notify", "uid", ticket.UID)
			return
		}

		if nodeID == SharedInstanceID {
			// 本节点，找到 session 直接发送
			// 注意：Match 服务通常不直接持有客户端连接
			// 实际上匹配结果应该通过 NATS pub 发给 Gateway
			gsf.Logger.Info("match: notify player (local)", "uid", ticket.UID)
		}

		// 通过 NATS 发布匹配结果给对应 Gateway
		if matchSvc.rpc != nil {
			matchSvc.rpc.Publish("match.result."+ticket.UID, data)
		}
	}
}

// notifyMatchError 通知玩家匹配失败
func notifyMatchError(result *gsf.MatchResult, reason string) {
	errData, _ := json.Marshal(map[string]string{"status": "error", "msg": reason})
	for _, ticket := range result.Players {
		if matchSvc.rpc != nil {
			matchSvc.rpc.Publish("match.result."+ticket.UID, errData)
		}
	}
}
