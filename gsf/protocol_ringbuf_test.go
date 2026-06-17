package gsf

import (
	"bytes"
	"testing"
)

func TestRingBuffer_FillPeekDiscardRead(t *testing.T) {
	rb := newRingBuffer(16)

	n, err := rb.fill(bytes.NewReader([]byte("hello")))
	if err != nil || n != 5 {
		t.Fatalf("fill: n=%d err=%v", n, err)
	}
	if rb.Len() != 5 {
		t.Fatalf("Len 应为 5, got %d", rb.Len())
	}
	if got := string(rb.Peek(5)); got != "hello" {
		t.Fatalf("Peek 应为 hello, got %q", got)
	}
	// Peek 不消费
	if rb.Len() != 5 {
		t.Fatalf("Peek 后 Len 应仍为 5, got %d", rb.Len())
	}
	rb.Discard(2)
	if got := string(rb.Read(3)); got != "llo" {
		t.Fatalf("Read 应为 llo, got %q", got)
	}
	if rb.Len() != 0 {
		t.Fatalf("消费完 Len 应为 0, got %d", rb.Len())
	}
	// 不足时 Peek/Read 返回 nil
	if rb.Peek(1) != nil || rb.Read(1) != nil {
		t.Fatal("数据不足时 Peek/Read 应返回 nil")
	}
}

func TestRingBuffer_ShiftReclaims(t *testing.T) {
	rb := newRingBuffer(8)
	rb.fill(bytes.NewReader([]byte("abcdef"))) // w=6
	rb.Discard(4)                              // r=4, 剩 "ef"
	// 尾部空间 8-6=2 < 8/2=4 → 下次 fill 触发 Shift
	if _, err := rb.fill(bytes.NewReader([]byte("gh"))); err != nil {
		t.Fatalf("fill: %v", err)
	}
	// Shift 后 "ef" 移到头部,再追加 "gh"
	if got := string(rb.Peek(4)); got != "efgh" {
		t.Fatalf("Shift 后应为 efgh, got %q", got)
	}
}

func TestRingBuffer_FullBufferGuard(t *testing.T) {
	rb := newRingBuffer(4)
	if _, err := rb.fill(bytes.NewReader([]byte("abcd"))); err != nil {
		t.Fatalf("首次填满 fill 出错: %v", err)
	}
	if rb.Len() != 4 {
		t.Fatalf("应填满, got %d", rb.Len())
	}
	// 缓冲已满且无已读区可压缩 → 护栏返回 errBufferFull,而非 0 字节读空转
	if _, err := rb.fill(bytes.NewReader([]byte("x"))); err != errBufferFull {
		t.Fatalf("满缓冲应返回 errBufferFull, got %v", err)
	}
}
