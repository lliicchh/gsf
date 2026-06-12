package network

import "encoding/binary"

// ============================================================
// 协议定义
// 消息格式: [4字节长度][2字节消息类型][4字节序列号][N字节消息体]
// ============================================================
const (
	LengthFieldOffset = 0         // 长度字段偏移量
	LengthFieldLength = 4         // 长度字段长度（body 长度，不含 header）
	TypeFieldLength   = 2         // 消息类型字段长度
	SeqFieldLength    = 4         // 序列号字段长度
	MsgHeaderSize     = 10        // 4 + 2 + 4
	MaxMsgSizeDefault = 64 * 1024 // 64K 默认上限
)

// 框架保留消息类型（0~9），业务层从 10 开始
const (
	MsgTypeHeartbeat       uint16 = 0 // 心跳 ping/pong
	MsgTypeServerShutdown  uint16 = 1 // 服务端通知关闭
	MsgTypeRateLimitExceed uint16 = 2 // 速率超限通知
	MsgTypeHandshake       uint16 = 3 // 握手/版本协商
)

// Msg 网络消息
type Msg struct {
	Type uint16
	Seq  uint32 // 序列号
	Data []byte
}

func encodeMsg(msg *Msg) []byte {
	totalLen := MsgHeaderSize + len(msg.Data)

	// 从池中获取 buffer
	bp := encodeBufPool.Get().(*[]byte)
	buf := *bp

	if cap(buf) < totalLen {
		buf = make([]byte, totalLen)
	} else {
		buf = buf[:totalLen]
	}

	binary.BigEndian.PutUint32(buf[0:4], uint32(len(msg.Data)))
	binary.BigEndian.PutUint16(buf[4:6], msg.Type)
	binary.BigEndian.PutUint32(buf[6:10], msg.Seq)
	copy(buf[MsgHeaderSize:], msg.Data)

	// 拷贝结果（pool buf 会被复用）
	result := make([]byte, totalLen)
	copy(result, buf)

	*bp = buf
	encodeBufPool.Put(bp)

	return result
}
