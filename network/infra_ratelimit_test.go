package network

import (
	"testing"
	"time"
)

func TestTokenBucket_Basic(t *testing.T) {
	tb := newTokenBucket(10, 10) // 10/s, burst=10

	// 应该能连续消费 10 个 token
	for i := range 10 {
		if !tb.allow() {
			t.Fatalf("token %d should be allowed", i)
		}
	}

	// 第 11 个应该被拒绝
	if tb.allow() {
		t.Fatal("11th token should be denied")
	}
}

func TestTokenBucket_Refill(t *testing.T) {
	tb := newTokenBucket(100, 10) // 100/s, burst=10

	// 消耗所有 token
	for range 10 {
		tb.allow()
	}

	// 等待 refill
	time.Sleep(120 * time.Millisecond) // 100/s 意味着 10ms 一个 token，120ms 应该补充 ~12 个

	// 应该又能消费了
	if !tb.allow() {
		t.Fatal("should allow after refill")
	}
}

func TestTokenBucket_ZeroBurst(t *testing.T) {
	// burst=0 时应使用 perSecond 作为 burst
	tb := newTokenBucket(5, 0)

	for i := range 5 {
		if !tb.allow() {
			t.Fatalf("token %d should be allowed", i)
		}
	}

	if tb.allow() {
		t.Fatal("should be denied after burst exhausted")
	}
}
