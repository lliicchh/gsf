package gsf

import (
	"encoding/json"

	"github.com/vmihailenco/msgpack/v5"
)

// Codec 消息体编解码接口
// 框架默认提供 JSON 和 msgpack 实现，业务层也可以自定义
type Codec interface {
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

// MsgpackCodec msgpack 编解码器(二进制、紧凑、跨语言)。
// 基于反射,可直接编解码 protogen 生成的普通 struct(无需 proto.Message)。
// 前端可用 @msgpack/msgpack 解码。
type MsgpackCodec struct{}

func (MsgpackCodec) Marshal(v any) ([]byte, error) {
	return msgpack.Marshal(v)
}

func (MsgpackCodec) Unmarshal(data []byte, v any) error {
	return msgpack.Unmarshal(data, v)
}

// JSONCodec JSON 编解码器
type JSONCodec struct{}

func (JSONCodec) Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func (JSONCodec) Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// DefaultCodec 全局默认编解码器
// 使用 JSON 以获得最大兼容性,如需二进制可通过 server.SetCodec(MsgpackCodec{}) 切换
var DefaultCodec Codec = JSONCodec{}
