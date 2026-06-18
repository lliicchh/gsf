package gsf

import (
	"log/slog"
	"sync"
	"time"
)

// ============================================================
// Game Loop — 固定 tick rate 的游戏主循环
//
// 设计:
//   - 固定频率 tick（默认 20Hz = 50ms/tick）
//   - 服务端权威：所有状态变更在 tick 中处理
//   - 输入队列：客户端消息先入队，tick 中批量处理
//   - 状态广播：每 tick 结束后向所有玩家推送状态 delta
//
// 用法:
//   loop := gsf.NewGameLoop(20) // 20 ticks/sec
//   loop.OnTick(func(tick uint64, dt time.Duration) { ... })
//   loop.Start()
//   defer loop.Stop()
// ============================================================

// GameLoop 游戏主循环
type GameLoop struct {
	tickRate   int           // ticks per second
	tickDur    time.Duration // 每 tick 时长
	tickCount  uint64        // 已执行 tick 数
	onTick     func(tick uint64, dt time.Duration)
	stopCh     chan struct{}
	stopped    chan struct{}
	inputQueue chan InputEvent
}

// InputEvent 输入事件（客户端消息入队）
type InputEvent struct {
	SessionID uint64
	UID       string
	Msg       *Msg
	Timestamp time.Time
	Parsed    any // 预解析的数据（避免 tick 中重复 unmarshal）
}

// NewGameLoop 创建游戏循环
// tickRate: 每秒 tick 数（如 20 表示 50ms 一个 tick）
func NewGameLoop(tickRate int) *GameLoop {
	if tickRate <= 0 {
		tickRate = 20
	}
	return &GameLoop{
		tickRate:   tickRate,
		tickDur:    time.Second / time.Duration(tickRate),
		stopCh:     make(chan struct{}),
		stopped:    make(chan struct{}),
		inputQueue: make(chan InputEvent, 1024),
	}
}

// OnTick 设置 tick 回调
func (gl *GameLoop) OnTick(fn func(tick uint64, dt time.Duration)) {
	gl.onTick = fn
}

// TickRate 获取 tick rate
func (gl *GameLoop) TickRate() int {
	return gl.tickRate
}

// TickCount 获取当前 tick 数
func (gl *GameLoop) TickCount() uint64 {
	return gl.tickCount
}

// PushInput 将输入事件入队（从网络 handler 调用，非阻塞）
func (gl *GameLoop) PushInput(event InputEvent) {
	select {
	case gl.inputQueue <- event:
	default:
		// 队列满则丢弃（背压）
		Logger.Warn("gameloop: input queue full, dropping event",
			slog.Uint64("session_id", event.SessionID),
		)
	}
}

// DrainInputs 排空输入队列（在 tick 回调中调用）
func (gl *GameLoop) DrainInputs() []InputEvent {
	var events []InputEvent
	for {
		select {
		case ev := <-gl.inputQueue:
			events = append(events, ev)
		default:
			return events
		}
	}
}

// Start 启动游戏循环（非阻塞）
func (gl *GameLoop) Start() {
	go safeGo("gameloop", gl.run)
}

// Stop 停止游戏循环
func (gl *GameLoop) Stop() {
	select {
	case <-gl.stopCh:
	default:
		close(gl.stopCh)
	}
	<-gl.stopped
}

func (gl *GameLoop) run() {
	defer close(gl.stopped)

	ticker := time.NewTicker(gl.tickDur)
	defer ticker.Stop()

	lastTick := time.Now()

	for {
		select {
		case <-gl.stopCh:
			return
		case now := <-ticker.C:
			dt := now.Sub(lastTick)
			lastTick = now
			gl.tickCount++

			if gl.onTick != nil {
				gl.onTick(gl.tickCount, dt)
			}
		}
	}
}

// ============================================================
// Room — 游戏房间（管理一场战斗的状态）
// ============================================================

// RoomState 房间运行状态
type RoomState int

const (
	RoomStateWaiting  RoomState = iota // 等待玩家加入
	RoomStatePlaying                   // 游戏进行中
	RoomStateFinished                  // 游戏结束
)

// PlayerState 玩家在房间内的状态（服务端权威）
type PlayerState struct {
	UID       string  `json:"uid"`
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	Z         float32 `json:"z"`
	HP        int32   `json:"hp"`
	MaxHP     int32   `json:"max_hp"`
	Speed     float32 `json:"speed"`
	LastInput uint64  `json:"last_input"` // 最后处理的输入 tick
}

// GameRoom 一场游戏房间的完整状态
type GameRoom struct {
	mu        sync.RWMutex
	ID        string
	Mode      string
	State     RoomState
	Players   map[string]*PlayerState // uid → state
	TickCount uint64
	CreatedAt time.Time
	Sessions  map[string]*Session // uid → session（用于推送）
}

// NewGameRoom 创建游戏房间
func NewGameRoom(id, mode string) *GameRoom {
	return &GameRoom{
		ID:        id,
		Mode:      mode,
		State:     RoomStateWaiting,
		Players:   make(map[string]*PlayerState),
		Sessions:  make(map[string]*Session),
		CreatedAt: time.Now(),
	}
}

// AddPlayer 添加玩家到房间
func (r *GameRoom) AddPlayer(uid string, session *Session) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.Players[uid] = &PlayerState{
		UID:   uid,
		HP:    100,
		MaxHP: 100,
		Speed: 5.0,
	}
	r.Sessions[uid] = session
}

// RemovePlayer 移除玩家
func (r *GameRoom) RemovePlayer(uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Players, uid)
	delete(r.Sessions, uid)
}

// GetPlayer 获取玩家状态（只读快照）
func (r *GameRoom) GetPlayer(uid string) *PlayerState {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p := r.Players[uid]
	if p == nil {
		return nil
	}
	// 返回拷贝
	cp := *p
	return &cp
}

// PlayerCount 房间内玩家数
func (r *GameRoom) PlayerCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.Players)
}

// ApplyMove 服务端权威移动：校验并应用移动输入
func (r *GameRoom) ApplyMove(uid string, inputX, inputY, inputZ float32, tick uint64) *PlayerState {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.Players[uid]
	if !ok {
		return nil
	}

	// 防止重复处理旧输入
	if tick <= p.LastInput {
		return p
	}
	p.LastInput = tick

	// 服务端权威校验：限制单 tick 最大移动距离
	dx := clampFloat32(inputX-p.X, -p.Speed, p.Speed)
	dy := clampFloat32(inputY-p.Y, -p.Speed, p.Speed)
	dz := clampFloat32(inputZ-p.Z, -p.Speed, p.Speed)

	p.X += dx
	p.Y += dy
	p.Z += dz

	return p
}

// Snapshot 获取所有玩家状态快照（用于广播）
func (r *GameRoom) Snapshot() []*PlayerState {
	r.mu.RLock()
	defer r.mu.RUnlock()

	states := make([]*PlayerState, 0, len(r.Players))
	for _, p := range r.Players {
		cp := *p
		states = append(states, &cp)
	}
	return states
}

// BroadcastToAll 向房间内所有玩家发送消息
func (r *GameRoom) BroadcastToAll(msg *Msg) {
	r.mu.RLock()
	sessions := make([]*Session, 0, len(r.Sessions))
	for _, s := range r.Sessions {
		sessions = append(sessions, s)
	}
	r.mu.RUnlock()

	for _, s := range sessions {
		s.Send(msg)
	}
}

// BroadcastProto 用房间内会话的 codec 编码 v 后广播给所有玩家。
// 同一房间会话共享同一 server 的 codec,只需编码一次。空房间直接返回。
func (r *GameRoom) BroadcastProto(msgType uint16, v any) error {
	r.mu.RLock()
	sessions := make([]*Session, 0, len(r.Sessions))
	for _, s := range r.Sessions {
		sessions = append(sessions, s)
	}
	r.mu.RUnlock()

	if len(sessions) == 0 {
		return nil
	}
	data, err := sessions[0].Codec().Marshal(v)
	if err != nil {
		return err
	}
	msg := &Msg{Type: msgType, Data: data}
	for _, s := range sessions {
		s.Send(msg)
	}
	return nil
}

// RebindSession 断线重连后重新绑定 session
func (r *GameRoom) RebindSession(uid string, newSession *Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.Players[uid]; ok {
		r.Sessions[uid] = newSession
	}
}

// PlayerUIDs 返回房间内所有玩家 UID 列表
func (r *GameRoom) PlayerUIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	uids := make([]string, 0, len(r.Players))
	for uid := range r.Players {
		uids = append(uids, uid)
	}
	return uids
}

// RoomStateValue 获取房间状态值
func (r *GameRoom) RoomState() RoomState {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.State
}

// SetRoomState 设置房间状态
func (r *GameRoom) SetRoomState(state RoomState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.State = state
}

// ApplyHeal 服务端权威回血
func (r *GameRoom) ApplyHeal(uid string, amount int32) *PlayerState {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.Players[uid]
	if !ok {
		return nil
	}

	p.HP += amount
	if p.HP > p.MaxHP {
		p.HP = p.MaxHP
	}
	return p
}

func clampFloat32(v, min, max float32) float32 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
