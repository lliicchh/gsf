// Package codec 定义 blob 字段的序列化协议。
//
// 默认 msgpack(紧凑二进制、免 schema),需要时可整体切到 protobuf / JSON 等:
// 进程启动早期调一次 codec.SetCodec,生成代码统一走 codec.Marshal/Unmarshal,
// 业务代码无感知。
//
// 注意:codec 是全局唯一的,一个进程内所有 blob module 必须用同一种编码。
// atomic 字段(HINCRBY)是明文整数,不经过 codec。
package codec

import "github.com/vmihailenco/msgpack/v5"

// Codec 是 blob 字段的序列化协议。
type Codec interface {
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

type msgpackCodec struct{}

func (msgpackCodec) Marshal(v any) ([]byte, error)   { return msgpack.Marshal(v) }
func (msgpackCodec) Unmarshal(b []byte, v any) error { return msgpack.Unmarshal(b, v) }

// MsgpackCodec 是默认 codec,导出以便切换后还能再切回来(测试常用)。
var MsgpackCodec Codec = msgpackCodec{}

var current = MsgpackCodec

// SetCodec 替换全局 codec,需在产生读写前调用一次。
func SetCodec(c Codec) { current = c }

// Marshal/Unmarshal 是生成代码使用的序列化入口,转发到当前 codec。
func Marshal(v any) ([]byte, error)   { return current.Marshal(v) }
func Unmarshal(b []byte, v any) error { return current.Unmarshal(b, v) }
