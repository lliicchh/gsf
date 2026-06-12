package network

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/proto"
)

// Codec 消息体编解码接口
// 框架默认提供 protobuf 和 JSON 实现，业务层也可以自定义
type Codec interface {
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

// ProtobufCodec protobuf 编解码器
type ProtobufCodec struct{}

func (ProtobufCodec) Marshal(v any) ([]byte, error) {
	msg, ok := v.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("codec: value does not implement proto.Message")
	}
	return proto.Marshal(msg)
}

func (ProtobufCodec) Unmarshal(data []byte, v any) error {
	msg, ok := v.(proto.Message)
	if !ok {
		return fmt.Errorf("codec: value does not implement proto.Message")
	}
	return proto.Unmarshal(data, msg)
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
// 使用 JSON 以获得最大兼容性，如需 protobuf 可通过 server.SetCodec(ProtobufCodec{}) 切换
var DefaultCodec Codec = JSONCodec{}
