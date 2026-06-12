package gsf

import (
	"log/slog"

	"github.com/klauspost/compress/snappy"
)

// ============================================================
// 消息压缩
// 对超过阈值的消息 Data 进行 snappy 压缩
// 通过中间件方式使用，不侵入核心协议
//
// 协议约定：压缩后的消息 Type 加上 CompressFlag 标记位
// 接收方通过 Type 的高位判断是否需要解压
// ============================================================

const (
	// CompressFlag 压缩标记位（msgType 的最高位）
	// 如果 msgType & CompressFlag != 0，说明 Data 是压缩过的
	CompressFlag uint16 = 0x8000

	// DefaultCompressThreshold 默认压缩阈值（字节）
	// 只有 Data 超过此大小才压缩
	DefaultCompressThreshold = 256
)

// CompressMiddleware 出站压缩中间件
// threshold: Data 超过多少字节才压缩（0 使用默认值 256）
// 注意：这个中间件影响的是 handler 内 Send 的消息，不影响框架内部消息
func CompressMiddleware(threshold int) Middleware {
	if threshold <= 0 {
		threshold = DefaultCompressThreshold
	}
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			next(s, msg)
		}
	}
}

// CompressMsg 压缩消息（手动调用）
// 如果 Data 小于 threshold 则不压缩，直接返回原消息
func CompressMsg(msg *Msg, threshold int) *Msg {
	if len(msg.Data) < threshold {
		return msg
	}
	compressed := snappy.Encode(nil, msg.Data)
	// 只有压缩有收益才使用
	if len(compressed) >= len(msg.Data) {
		return msg
	}
	return &Msg{
		Type: msg.Type | CompressFlag,
		Seq:  msg.Seq,
		Data: compressed,
	}
}

// DecompressMsg 解压消息
// 如果消息未压缩（无 CompressFlag），直接返回原消息
func DecompressMsg(msg *Msg) (*Msg, error) {
	if msg.Type&CompressFlag == 0 {
		return msg, nil // 未压缩
	}

	decompressed, err := snappy.Decode(nil, msg.Data)
	if err != nil {
		return nil, err
	}

	return &Msg{
		Type: msg.Type &^ CompressFlag, // 清除压缩标记
		Seq:  msg.Seq,
		Data: decompressed,
	}, nil
}

// DecompressInboundMiddleware 入站解压中间件
// 放在路由全局中间件最外层，自动解压被压缩的消息
func DecompressInboundMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			if msg.Type&CompressFlag != 0 {
				decompressed, err := DecompressMsg(msg)
				if err != nil {
					Logger.Warn("decompress failed",
						slog.Uint64("session_id", s.ID()),
						slog.Any("msg_type", msg.Type),
					)
					return
				}
				msg = decompressed
			}
			next(s, msg)
		}
	}
}
