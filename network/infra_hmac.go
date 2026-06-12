package network

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"log/slog"
)

// ============================================================
// 消息签名/完整性校验
// 可选功能：对消息 Data 做 HMAC-SHA256 签名
// 启用后，消息格式变为：[原 Data] + [32字节 HMAC]
// ============================================================

// MsgSigner 消息签名器
type MsgSigner struct {
	key []byte
}

// NewMsgSigner 创建消息签名器
func NewMsgSigner(secretKey []byte) *MsgSigner {
	return &MsgSigner{key: secretKey}
}

// Sign 对消息进行签名，返回 Data + HMAC 拼接的新 Data
func (ms *MsgSigner) Sign(msg *Msg) []byte {
	mac := ms.compute(msg.Type, msg.Seq, msg.Data)
	signed := make([]byte, len(msg.Data)+32)
	copy(signed, msg.Data)
	copy(signed[len(msg.Data):], mac)
	return signed
}

// Verify 验证消息签名
// data 为 [原 Data] + [32字节 HMAC]
// 返回原 Data 和是否验证通过
func (ms *MsgSigner) Verify(msgType uint16, seq uint32, data []byte) ([]byte, bool) {
	if len(data) < 32 {
		return nil, false
	}

	payload := data[:len(data)-32]
	expectedMAC := data[len(data)-32:]

	actualMAC := ms.compute(msgType, seq, payload)
	if !hmac.Equal(expectedMAC, actualMAC) {
		return nil, false
	}

	return payload, true
}

func (ms *MsgSigner) compute(msgType uint16, seq uint32, data []byte) []byte {
	h := hmac.New(sha256.New, ms.key)

	// 签名内容包含：msgType + seq + data
	typeBuf := make([]byte, 2)
	binary.BigEndian.PutUint16(typeBuf, msgType)
	h.Write(typeBuf)

	seqBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(seqBuf, seq)
	h.Write(seqBuf)

	h.Write(data)
	return h.Sum(nil)
}

// HMACMiddleware 签名验证中间件
// 如果配置了 signer，所有入站消息必须携带合法签名
func HMACMiddleware(signer *MsgSigner) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			payload, ok := signer.Verify(msg.Type, msg.Seq, msg.Data)
			if !ok {
				Logger.Warn("HMAC verification failed",
					slog.Uint64("session_id", s.ID()),
					slog.Any("msg_type", msg.Type),
				)
				// 签名失败，丢弃消息
				return
			}
			// 替换 Data 为去掉签名的原始 payload
			msg.Data = payload
			next(s, msg)
		}
	}
}
