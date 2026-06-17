package codec_test

import (
	"encoding/json"
	"testing"

	"server-base/rorm/codec"
)

type sample struct {
	Progress int      `msgpack:"progress" json:"progress"`
	Tags     []string `msgpack:"tags" json:"tags"`
}

// jsonCodec 是一个自定义 codec,用来验证 codec.Marshal/Unmarshal 确实被换掉。
type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error)   { return json.Marshal(v) }
func (jsonCodec) Unmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// 默认 codec 是 msgpack:输出应为二进制,且不等于 JSON 文本。
func TestDefaultCodecIsMsgpack(t *testing.T) {
	in := &sample{Progress: 7, Tags: []string{"a", "b"}}
	b, err := codec.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal 失败: %v", err)
	}
	if len(b) > 0 && b[0] == '{' {
		t.Fatalf("默认 codec 不应产出 JSON 文本, got %q", b)
	}
	var out sample
	if err := codec.Unmarshal(b, &out); err != nil {
		t.Fatalf("Unmarshal 失败: %v", err)
	}
	if out.Progress != 7 || len(out.Tags) != 2 {
		t.Fatalf("round-trip 不一致: %+v", out)
	}
}

// 切到自定义 JSON codec 后,codec.Marshal 应产出 JSON,且能 round-trip。
func TestCodecSwappable(t *testing.T) {
	codec.SetCodec(jsonCodec{})
	defer codec.SetCodec(codec.MsgpackCodec) // 复原,避免污染其它测试

	in := &sample{Progress: 42, Tags: []string{"x"}}
	b, err := codec.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal 失败: %v", err)
	}
	if len(b) == 0 || b[0] != '{' {
		t.Fatalf("切到 JSON codec 后应产出 JSON 文本, got %q", b)
	}
	var out sample
	if err := codec.Unmarshal(b, &out); err != nil {
		t.Fatalf("Unmarshal 失败: %v", err)
	}
	if out.Progress != 42 || out.Tags[0] != "x" {
		t.Fatalf("round-trip 不一致: %+v", out)
	}
}
