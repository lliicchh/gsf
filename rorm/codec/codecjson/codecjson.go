// Package codecjson 提供基于 encoding/json 的 codec.Codec 实现。
//
// JSON 可读性强，适合调试、日志审计、或需要与外部系统交换数据的场景。
// 进程启动早期调一次 codecjson.Install() 即可切换，生成代码和业务代码不用改。
package codecjson

import (
	"encoding/json"
	"server-base/rorm/codec"
)

type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error)   { return json.Marshal(v) }
func (jsonCodec) Unmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// Codec 是 JSON 编码实现，满足 codec.Codec 接口。
var Codec codec.Codec = jsonCodec{}

// Install 把全局 codec 设为 JSON。
func Install() { codec.SetCodec(Codec) }
