package network

import "sync/atomic"

// ConnState 连接状态
type ConnState int32

const (
	StateConnecting  ConnState = iota // TCP 已建立，等待握手
	StateHandshaking                  // 正在握手
	StateActive                       // 正常工作状态
	StateClosing                      // 正在关闭（排水中）
	StateClosed                       // 已关闭
)

func (s ConnState) String() string {
	switch s {
	case StateConnecting:
		return "connecting"
	case StateHandshaking:
		return "handshaking"
	case StateActive:
		return "active"
	case StateClosing:
		return "closing"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

// stateMachine 连接状态管理
type stateMachine struct {
	state atomic.Int32
}

func (sm *stateMachine) get() ConnState {
	return ConnState(sm.state.Load())
}

func (sm *stateMachine) set(s ConnState) {
	sm.state.Store(int32(s))
}

// transition 尝试状态转换，返回是否成功
// 只允许合法的状态转换路径
func (sm *stateMachine) transition(from, to ConnState) bool {
	return sm.state.CompareAndSwap(int32(from), int32(to))
}

// isActive 是否处于可收发消息的状态
func (sm *stateMachine) isActive() bool {
	return sm.get() == StateActive
}
