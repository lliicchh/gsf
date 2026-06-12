package network

import "encoding/binary"

// ============================================================
// 协议定义
// 消息格式: [4字节长度][2字节消息类型][N字节消息体]
// ============================================================
const (
	LengthFieldOffset = 0         // 长度字段偏移量
	LengthFieldLength = 4         // 长度字段长度
	MsgHeaderSize     = 6         // 4字节长度 + 2字节类型
	MaxMsgSize        = 64 * 1024 // 64K 上限
)

type Msg struct {
	Type uint16
	Data []byte
}

func encodeMsg(msg *Msg) []byte {
	buf := make([]byte, MsgHeaderSize+len(msg.Data))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(msg.Data)))
	binary.BigEndian.PutUint16(buf[4:6], msg.Type)
	copy(buf[MsgHeaderSize:], msg.Data)
	return buf
}
