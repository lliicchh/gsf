// Package codecpb 提供基于 protobuf 的 codec.Codec 实现。
//
// 单独成包是有意的:msgpack/JSON 项目不会被迫依赖 google.golang.org/protobuf。
// 想把 blob 编码全局切到 protobuf,进程启动早期调一次 codecpb.Install() 即可,
// 生成代码和业务代码一行都不用改。
//
// 前提:所有 blob module 的类型都是 proto.Message(由 protoc 生成)。
// 因为 codec 是全局唯一的,一个进程内所有 blob 必须用同一种编码。
package codecpb

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	"server-base/rorm/codec"
)

type protoCodec struct{}

func (protoCodec) Marshal(v any) ([]byte, error) {
	m, ok := v.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("codecpb: %T 不是 proto.Message,无法用 protobuf 序列化", v)
	}
	return proto.Marshal(m)
}

func (protoCodec) Unmarshal(b []byte, v any) error {
	m, ok := v.(proto.Message)
	if !ok {
		return fmt.Errorf("codecpb: %T 不是 proto.Message,无法用 protobuf 反序列化", v)
	}
	return proto.Unmarshal(b, m)
}

// Codec 是 protobuf 编码实现,满足 codec.Codec 接口。
var Codec codec.Codec = protoCodec{}

// Install 把全局 codec 设为 protobuf。
func Install() { codec.SetCodec(Codec) }
