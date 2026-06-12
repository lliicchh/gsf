package network

import "sync"

// ============================================================
// 对象池 — 减少高频路径上的 GC 压力
//
// 框架内部使用：headerPool、encodeBufPool（readLoop/encodeMsg 自动调用）
// 业务层可用：AcquireMsg / ReleaseMsg（高频场景手动复用 Msg 对象）
// ============================================================

// --- Msg 对象池 ---
// 业务层在高频发送场景下可以用这对 API 减少 GC

var msgPool = sync.Pool{
	New: func() any {
		return &Msg{}
	},
}

// AcquireMsg 从池中获取一个空 Msg（字段已清零）
func AcquireMsg() *Msg {
	return msgPool.Get().(*Msg)
}

// ReleaseMsg 用完后归还 Msg 到池中
// 注意：归还后不要再访问这个 Msg
func ReleaseMsg(msg *Msg) {
	msg.Type = 0
	msg.Seq = 0
	msg.Data = nil
	msgPool.Put(msg)
}

// --- 以下是框架内部使用的池，业务层无需关心 ---

// header buffer 池（readLoop 使用，避免每次 alloc 10 字节）
var headerPool = sync.Pool{
	New: func() any {
		buf := make([]byte, MsgHeaderSize)
		return &buf
	},
}

func acquireHeader() []byte {
	return *headerPool.Get().(*[]byte)
}

func releaseHeader(buf []byte) {
	headerPool.Put(&buf)
}

// encode buffer 池（encodeMsg 使用）
var encodeBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 0, 256)
		return &buf
	},
}
