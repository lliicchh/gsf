package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"server-base/examples/gen"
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
	MsgBattleMoveInput    = gen.MsgTypeBattleMoveInputReq
	MsgBattleStateSync    = gen.MsgTypeBattleStateSyncNotify
	MsgBattleJoin         = gen.MsgTypeBattleJoinReq
	MsgBattleJoinResp     = gen.MsgTypeBattleJoinResp
	MsgBattleLeave        = gen.MsgTypeBattleLeaveReq
	MsgBattleEvent        = gen.MsgTypeBattleEventNotify
	BattleTickRate        = 20 // 20Hz
	BattleSyncEveryNTicks = 3  // 每 3 tick 广播一次状态 (约 150ms)
)

// BattleMoveInput 客户端移动输入（使用 gen.BattleMoveInputReq）
// 保留类型别名方便内部引用
type BattleMoveInput = gen.BattleMoveInputReq

// ============================================================
// BattleService 战斗服务管理器
// ============================================================

// BattleService 战斗服务管理器
type BattleService struct {
	mu          sync.RWMutex
	rooms       map[string]*BattleRoom // roomID → room
	store       *gsf.RedisStore
	node        string             // 当前节点 ID
	persistCh   chan *gsf.RoomData // 异步持久化队列
	persistDone chan struct{}      // persistWorker 退出信号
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
		rooms:       make(map[string]*BattleRoom),
		store:       store,
		node:        SharedInstanceID,
		persistCh:   make(chan *gsf.RoomData, 256),
		persistDone: make(chan struct{}),
	}

	// 启动异步持久化 writer（不阻塞 tick 热路径）
	if store != nil {
		go battleSvc.persistWorker()
	}

	// 注册消息 handler
	router.Handle(MsgBattleMoveInput, handleBattleMove)
	router.Handle(MsgBattleJoin, handleBattleJoin)
	router.Handle(MsgBattleLeave, handleBattleLeave)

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
	var req gen.BattleJoinReq
	if err := s.Codec().Unmarshal(msg.Data, &req); err != nil {
		gsf.SendError(s, gsf.ErrCodeInvalidMsg, "invalid join request")
		return
	}

	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	if req.RoomId == "" {
		gsf.SendError(s, gsf.ErrCodeBadRequest, "room_id required")
		return
	}

	// 查找或恢复房间
	br := battleSvc.GetOrRestoreRoom(req.RoomId)
	if br == nil {
		s.SendProto(MsgBattleJoinResp, &gen.BattleJoinResp{Ok: false, Reason: "room not found"})
		return
	}

	// 添加玩家到房间
	br.room.AddPlayer(uid, s)

	// 标记 session 所在房间
	s.Set("battle_room", req.RoomId)

	// 持久化房间状态
	battleSvc.persistRoom(br)

	// 响应：包含当前状态快照
	s.SendProto(MsgBattleJoinResp, &gen.BattleJoinResp{
		Ok:       true,
		RoomId:   req.RoomId,
		Tick:     br.loop.TickCount(),
		Players:  toWirePlayers(br.room.Snapshot()),
		TickRate: BattleTickRate,
	})

	gsf.Logger.Info("battle: player joined room",
		"uid", uid,
		"room", req.RoomId,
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
	if err := s.Codec().Unmarshal(msg.Data, &input); err != nil {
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

// Close 优雅关闭：停止所有房间的 game loop，drain 异步持久化队列
func (svc *BattleService) Close() {
	svc.mu.Lock()
	rooms := make([]*BattleRoom, 0, len(svc.rooms))
	for _, br := range svc.rooms {
		rooms = append(rooms, br)
	}
	svc.mu.Unlock()

	// 停止所有 game loop（会触发最后一次 persistRoom 入队）
	for _, br := range rooms {
		br.loop.Stop()
	}

	// 关闭 channel，让 persistWorker drain 剩余数据后退出
	close(svc.persistCh)

	// 等 worker 写完（最多等 5 秒）
	select {
	case <-svc.persistDone:
		gsf.Logger.Info("battle: persist queue drained")
	case <-time.After(5 * time.Second):
		gsf.Logger.Warn("battle: persist drain timeout, some data may be lost")
	}
}

func (svc *BattleService) persistRoom(br *BattleRoom) {
	if svc.store == nil {
		return
	}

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

	// 非阻塞投递到异步队列，不卡 tick
	select {
	case svc.persistCh <- roomData:
	default:
		// 队列满时丢弃本次持久化（下次 tick 会重试）
		gsf.Logger.Warn("battle: persist queue full, skipping", "room_id", br.room.ID)
	}
}

// persistWorker 后台异步写 Redis，从 channel 消费 RoomData
func (svc *BattleService) persistWorker() {
	defer close(svc.persistDone)
	for roomData := range svc.persistCh {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := svc.store.SaveRoom(ctx, roomData); err != nil {
			gsf.Logger.Error("battle: persist failed", "room_id", roomData.RoomID, "error", err)
		}
		cancel()
	}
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
			syncMsg := &gen.BattleStateSyncNotify{
				Tick:    tick,
				Players: toWirePlayers(snapshot),
			}
			// 走房间会话的 codec(JSON/msgpack 由配置决定),保持与客户端编码一致
			br.room.BroadcastProto(MsgBattleStateSync, syncMsg)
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

// toWirePlayers 把框架内部权威的 gsf.PlayerState 转成线上交互 DTO gen.PlayerState。
// 丢弃 last_input 等服务端私有字段;这是"领域模型 → 线上协议"的映射层,
// 让框架内部状态与跨语言(TS)协议各自独立演进。
func toWirePlayers(src []*gsf.PlayerState) []gen.PlayerState {
	out := make([]gen.PlayerState, len(src))
	for i, p := range src {
		out[i] = gen.PlayerState{
			Uid:   p.UID,
			X:     p.X,
			Y:     p.Y,
			Z:     p.Z,
			Hp:    p.HP,
			MaxHp: p.MaxHP,
			Speed: p.Speed,
		}
	}
	return out
}
