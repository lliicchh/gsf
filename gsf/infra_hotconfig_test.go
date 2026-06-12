package gsf

import (
	"testing"
	"time"
)

func TestHotConfig_Update(t *testing.T) {
	opts := defaultOptions()
	hc := NewHotConfig(opts)

	// 初始值
	if hc.GetRateLimitPerSecond() != 0 {
		t.Fatalf("expected 0, got %d", hc.GetRateLimitPerSecond())
	}

	// 更新
	hc.UpdateRateLimit(500, 1000)
	if hc.GetRateLimitPerSecond() != 500 {
		t.Fatalf("expected 500, got %d", hc.GetRateLimitPerSecond())
	}
	if hc.GetRateLimitBurst() != 1000 {
		t.Fatalf("expected 1000, got %d", hc.GetRateLimitBurst())
	}
}

func TestHotConfig_Heartbeat(t *testing.T) {
	opts := defaultOptions()
	hc := NewHotConfig(opts)

	if hc.GetHeartbeatInterval() != 10*time.Second {
		t.Fatalf("expected 10s, got %v", hc.GetHeartbeatInterval())
	}

	hc.UpdateHeartbeat(5*time.Second, 15*time.Second)
	if hc.GetHeartbeatInterval() != 5*time.Second {
		t.Fatalf("expected 5s, got %v", hc.GetHeartbeatInterval())
	}
	if hc.GetHeartbeatTimeout() != 15*time.Second {
		t.Fatalf("expected 15s, got %v", hc.GetHeartbeatTimeout())
	}
}

func TestHotConfig_MaxMsgSize(t *testing.T) {
	opts := defaultOptions()
	hc := NewHotConfig(opts)

	hc.UpdateMaxMsgSize(128 * 1024)
	if hc.GetMaxMsgSize() != 128*1024 {
		t.Fatalf("expected 131072, got %d", hc.GetMaxMsgSize())
	}
}
