package gsf

import (
	"testing"
	"time"
)

func TestReconnectManager_ParkAndRestore(t *testing.T) {
	rm := NewReconnectManager(1 * time.Second)

	s := &Session{id: 42, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	s.reconnectToken = "test-token-123"

	// Park
	rm.Park(s)
	if rm.Count() != 1 {
		t.Fatalf("expected 1 parked, got %d", rm.Count())
	}

	// Restore
	restored := rm.Restore("test-token-123")
	if restored == nil {
		t.Fatal("should restore session")
	}
	if restored.ID() != 42 {
		t.Fatalf("expected session 42, got %d", restored.ID())
	}
	if rm.Count() != 0 {
		t.Fatalf("should be empty after restore, got %d", rm.Count())
	}
}

func TestReconnectManager_InvalidToken(t *testing.T) {
	rm := NewReconnectManager(1 * time.Second)

	restored := rm.Restore("nonexistent")
	if restored != nil {
		t.Fatal("should return nil for invalid token")
	}
}

func TestReconnectManager_Expired(t *testing.T) {
	rm := NewReconnectManager(100 * time.Millisecond)

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	s.reconnectToken = "expire-me"

	rm.Park(s)
	time.Sleep(150 * time.Millisecond)

	restored := rm.Restore("expire-me")
	if restored != nil {
		t.Fatal("should return nil for expired token")
	}
}

func TestReconnectManager_DoubleRestore(t *testing.T) {
	rm := NewReconnectManager(5 * time.Second)

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	s.reconnectToken = "once-only"

	rm.Park(s)

	// 第一次恢复成功
	if rm.Restore("once-only") == nil {
		t.Fatal("first restore should succeed")
	}

	// 第二次应该失败（token 已消费）
	if rm.Restore("once-only") != nil {
		t.Fatal("second restore should fail")
	}
}
