package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"server-base/gen"
	"server-base/gsf"
)

// ============================================================
// Battle 服务 — 战斗逻辑 (Phase 2: Game Loop + 服务端权威)
//
// 架构:
//   - 每个房间有独立的 GameLoop (20Hz)
//   - 客户端输入先入队，tick 中批量处理
//   - 服务端计算权威状态，每 tick 广播 delta
//   - 房间状态持久化到 Redis（断线重连恢复）
//
// 消息类型:
//   200: MoveInput (客户端 → 服务端)
//   201: StateSync (服务端 → 客户端, 每 tick 广播)
//   202: JoinBattle (客户端加入战斗房间)
//   203: JoinBattleResp
//   204: LeaveBattle
//   205: BattleEvent (服务端推送事件: 击杀、道具等)
// ============================================================

const (
	MsgBattleMoveInput    uint16 = 200
	MsgBattleStateSync    uint16 = 201
	MsgBattleJoin         uint16 = 202
	MsgBattleJoinResp     uint16 = 203
	MsgBattleLeave        uint16 = 204
	MsgBattleEvent        uint16 = 205
	BattleTickRate               = 20 // 20Hz
	BattleSyncEveryNTicks        = 3  // 每 3 tick 广播一次状态 (约 150ms)
)

// BattleMoveInput 客户端移动输入
type BattleMoveInput struct {
	X    float32 `json:"x"`
	Y    float32 `json:"y"`
	Z    float32 `json:"z"`
	Tick uint64  `json:"tick"` // 客户端 tick（用于延迟补偿参考）
}

// BattleStateSync 状态同步消息
type BattleStateSync struct {
	Tick    uint64             `json:"tick"`
	Players []*gsf.PlayerState `json:"players"`
}

// BattleJoinReq 加入战斗请求
type BattleJoinReq struct {
	RoomID string `json:"room_id"`
}

// BattleJoinResp 加入战斗响应
type BattleJoinResp struct {
	Ok       bool               `json:"ok"`
	RoomID   string             `json:"room_id,omitempty"`
	Tick     uint64             `json:"tick"`
	Players  []*gsf.PlayerState `json:"players,omitempty"`
	Reason   string             `json:"reason,omitempty"`
	TickRate int                `json:"tick_rate"`
}

// ============================================================
// BattleService 战斗服务管理器
// ============================================================

type BattleService struct {
	mu    sync.RWMutex
	rooms map[string]*BattleRoom // roomID → room
	store *gsf.RedisStore
	node  string // 当前节点 ID
}

// BattleRoom 一个战斗房间（含 game loop）
type BattleRoom struct {
	room *gsf.GameRoom
	loop *gsf.GameLoop
	svc  *BattleService
}

var battleSvc *BattleService

// 房间 ID 计数器
var roomCounter atomic.Uint64

func registerBattle(router *gsf.Router) {
	fmt.Println("  注册: Battle（战斗逻辑 - Game Loop 模式）")

	// 初始化 Redis Store
	cfg, _ := LoadRawConfig("config/config.yaml")
	var store *gsf.RedisStore
	if cfg != nil && cfg.Infra.Redis.Addr != "" {
		var err error
		store, err = gsf.NewRedisStore(cfg.Infra.Redis.Addr)
		if err != nil {
			gsf.Logger.Warn("battle: redis unavailable, running without persistence", "error", err)
		} else {
			fmt.Println("  Redis 已连接")
		}
	}

	battleSvc = &BattleService{
		rooms: make(map[string]*BattleRoom),
		store: store,
		node:  "battle-1", // 从配置取
	}

	// 注册消息 handler
	router.Handle(MsgBattleMoveInput, handleBattleMove)
	router.Handle(MsgBattleJoin, handleBattleJoin)
	router.Handle(MsgBattleLeave, handleBattleLeave)

	// 注册 gen 的 Move handler（兼容旧协议）
	gen.RegisterGameHandlers(router, &battleGameAdapter{})

	// 注册 RPC handler：Match 调用 → Battle 创建房间
	if cfg != nil && cfg.Infra.Nats.URL != "" {
		rpc, err := gsf.NewServiceRPC(cfg.Infra.Nats.URL, "battle")
		if err == nil {
			gsf.HandleJSON(rpc, "battle.create_room", handleCreateRoom)
			fmt.Println("  RPC 注册: battle.create_room")
		}
	}
}

// ============================================================
// 消息 Handler
// ============================================================

func handleBattleJoin(s *gsf.Session, msg *gsf.Msg) {
	var req BattleJoinReq
	if err := json.Unmarshal(msg.Data, &req); err != nil {
		gsf.SendError(s, gsf.ErrCodeInvalidMsg, "invalid join request")
		return
	}

	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	if req.RoomID == "" {
		gsf.SendError(s, gsf.ErrCodeBadRequest, "room_id required")
		return
	}

	// 查找或恢复房间
	br := battleSvc.GetOrRestoreRoom(req.RoomID)
	if br == nil {
		resp, _ := json.Marshal(&BattleJoinResp{Ok: false, Reason: "room not found"})
		s.Send(&gsf.Msg{Type: MsgBattleJoinResp, Data: resp})
		return
	}

	// 添加玩家到房间
	br.room.AddPlayer(uid, s)

	// 标记 session 所在房间
	s.Set("battle_room", req.RoomID)

	// 持久化房间状态
	battleSvc.persistRoom(br)

	// 响应：包含当前状态快照
	resp, _ := json.Marshal(&BattleJoinResp{
		Ok:       true,
		RoomID:   req.RoomID,
		Tick:     br.loop.TickCount(),
		Players:  br.room.Snapshot(),
		TickRate: BattleTickRate,
	})
	s.Send(&gsf.Msg{Type: MsgBattleJoinResp, Data: resp})

	gsf.Logger.Info("battle: player joined room",
		"uid", uid,
		"room", req.RoomID,
		"players", br.room.PlayerCount(),
	)
}

func handleBattleMove(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		return
	}

	roomID, _ := gsf.SessionGet[string](s, "battle_room")
	if roomID == "" {
		return
	}

	br := battleSvc.GetRoom(roomID)
	if br == nil {
		return
	}

	// 在网络 goroutine 中预解析（避免在 tick 热路径中 unmarshal）
	var input BattleMoveInput
	if err := json.Unmarshal(msg.Data, &input); err != nil {
		return
	}

	// 输入校验
	if input.X < -10000 || input.X > 10000 ||
		input.Y < -10000 || input.Y > 10000 ||
		input.Z < -10000 || input.Z > 10000 {
		return
	}

	// 将已解析的输入入队（tick 中直接使用，零 allocation）
	br.loop.PushInput(gsf.InputEvent{
		SessionID: s.ID(),
		UID:       uid,
		Msg:       msg,
		Timestamp: time.Now(),
		Parsed:    &input,
	})
}

func handleBattleLeave(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		return
	}

	roomID, _ := gsf.SessionGet[string](s, "battle_room")
	if roomID == "" {
		return
	}

	br := battleSvc.GetRoom(roomID)
	if br == nil {
		return
	}

	br.room.RemovePlayer(uid)
	s.Set("battle_room", "")

	// 如果房间空了，停止 loop 并清理
	if br.room.PlayerCount() == 0 {
		battleSvc.DestroyRoom(roomID)
	} else {
		battleSvc.persistRoom(br)
	}

	gsf.Logger.Info("battle: player left room", "uid", uid, "room", roomID)
}

// ============================================================
// BattleService 方法
// ============================================================

func (svc *BattleService) GetRoom(roomID string) *BattleRoom {
	svc.mu.RLock()
	defer svc.mu.RUnlock()
	return svc.rooms[roomID]
}

// GetOrRestoreRoom 获取房间，如果内存中没有则尝试从 Redis 恢复
func (svc *BattleService) GetOrRestoreRoom(roomID string) *BattleRoom {
	svc.mu.RLock()
	br, ok := svc.rooms[roomID]
	svc.mu.RUnlock()
	if ok {
		return br
	}

	// 尝试从 Redis 恢复
	if svc.store != nil {
		ctx := context.Background()
		roomData, err := svc.store.LoadRoom(ctx, roomID)
		if err != nil || roomData == nil {
			return nil
		}

		// 重建房间
		br = svc.createRoom(roomID, roomData.Mode)
		return br
	}
	return nil
}

// CreateRoom 创建新房间并启动 game loop
func (svc *BattleService) CreateRoom(roomID, mode string) *BattleRoom {
	return svc.createRoom(roomID, mode)
}

func (svc *BattleService) createRoom(roomID, mode string) *BattleRoom {
	room := gsf.NewGameRoom(roomID, mode)
	loop := gsf.NewGameLoop(BattleTickRate)

	br := &BattleRoom{
		room: room,
		loop: loop,
		svc:  svc,
	}

	// tick 回调：处理输入 + 广播状态
	loop.OnTick(func(tick uint64, dt time.Duration) {
		br.onTick(tick, dt)
	})

	loop.Start()

	svc.mu.Lock()
	svc.rooms[roomID] = br
	svc.mu.Unlock()

	gsf.Logger.Info("battle: room created", "room_id", roomID, "mode", mode)
	return br
}

// DestroyRoom 销毁房间
func (svc *BattleService) DestroyRoom(roomID string) {
	svc.mu.Lock()
	br, ok := svc.rooms[roomID]
	if ok {
		delete(svc.rooms, roomID)
	}
	svc.mu.Unlock()

	if ok && br != nil {
		br.loop.Stop()
		// 清理 Redis
		if svc.store != nil {
			ctx := context.Background()
			svc.store.DeleteRoom(ctx, roomID)
		}
		gsf.Logger.Info("battle: room destroyed", "room_id", roomID)
	}
}

func (svc *BattleService) persistRoom(br *BattleRoom) {
	if svc.store == nil {
		return
	}
	ctx := context.Background()

	players := br.room.PlayerUIDs()

	var state string
	switch br.room.RoomState() {
	case gsf.RoomStateWaiting:
		state = "waiting"
	case gsf.RoomStateFinished:
		state = "finished"
	default:
		state = "playing"
	}

	roomData := &gsf.RoomData{
		RoomID:     br.room.ID,
		Mode:       br.room.Mode,
		Players:    players,
		State:      state,
		BattleNode: svc.node,
		CreatedAt:  br.room.CreatedAt.UnixMilli(),
	}
	svc.store.SaveRoom(ctx, roomData)
}

// ============================================================
// BattleRoom tick 逻辑
// ============================================================

func (br *BattleRoom) onTick(tick uint64, dt time.Duration) {
	// 1. 排空输入队列，批量处理（零 unmarshal — 已在网络层预解析）
	inputs := br.loop.DrainInputs()
	for _, ev := range inputs {
		if ev.Parsed != nil {
			if input, ok := ev.Parsed.(*BattleMoveInput); ok {
				br.room.ApplyMove(ev.UID, input.X, input.Y, input.Z, tick)
				continue
			}
		}
		// 降级：未预解析的输入走 JSON（兼容旧路径）
		var input BattleMoveInput
		if err := json.Unmarshal(ev.Msg.Data, &input); err != nil {
			continue
		}
		br.room.ApplyMove(ev.UID, input.X, input.Y, input.Z, tick)
	}

	// 2. 每 N tick 广播状态同步
	if tick%BattleSyncEveryNTicks == 0 {
		snapshot := br.room.Snapshot()
		if len(snapshot) > 0 {
			syncMsg := &BattleStateSync{
				Tick:    tick,
				Players: snapshot,
			}
			data, _ := json.Marshal(syncMsg)
			br.room.BroadcastToAll(&gsf.Msg{Type: MsgBattleStateSync, Data: data})
		}
	}

	// 3. 定期持久化（每秒一次）
	if tick%uint64(BattleTickRate) == 0 {
		br.svc.persistRoom(br)
	}
}

// ============================================================
// RPC: Match → Battle 创建房间
// ============================================================

func handleCreateRoom(req *CreateRoomReq) (*CreateRoomResp, error) {
	roomID := fmt.Sprintf("room-%d", roomCounter.Add(1))
	fmt.Printf("[Battle] 创建房间 room=%s players=%v mode=%s\n", roomID, req.Players, req.Mode)

	// 通过 BattleService 创建（启动 game loop）
	battleSvc.CreateRoom(roomID, req.Mode)

	return &CreateRoomResp{
		RoomID:     roomID,
		BattleAddr: "localhost:9400",
	}, nil
}

// ============================================================
// battleGameAdapter — 兼容旧 gen 接口
// ============================================================

type battleGameAdapter struct{}

func (a *battleGameAdapter) HandleMove(s *gsf.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
	uid := gsf.GetUID(s)
	roomID, _ := gsf.SessionGet[string](s, "battle_room")

	if uid != "" && roomID != "" {
		if br := battleSvc.GetRoom(roomID); br != nil {
			// 转换为 game loop 输入
			data, _ := json.Marshal(&BattleMoveInput{X: req.X, Y: req.Y, Z: req.Z})
			br.loop.PushInput(gsf.InputEvent{
				SessionID: s.ID(),
				UID:       uid,
				Msg:       &gsf.Msg{Type: MsgBattleMoveInput, Data: data},
				Timestamp: time.Now(),
			})

			// 返回当前服务端位置
			p := br.room.GetPlayer(uid)
			if p != nil {
				return &gen.MoveResp{Ok: true, ServerX: p.X, ServerY: p.Y}, nil
			}
		}
	}

	return &gen.MoveResp{Ok: true}, nil
}

func (a *battleGameAdapter) HandleChat(_ *gsf.Session, _ *gen.ChatReq) (*gen.ChatResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}

func (a *battleGameAdapter) HandleJoinRoom(_ *gsf.Session, _ *gen.JoinRoomReq) (*gen.JoinRoomResp, error) {
	return nil, fmt.Errorf("not handled by battle")
}
