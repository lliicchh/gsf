package gsf

import (
	"testing"
	"time"
)

func TestHMACTokenValidator_ValidToken(t *testing.T) {
	secret := []byte("test-secret-key")
	v := NewHMACTokenValidator(secret)

	token := v.GenerateToken("player-123", 5*time.Minute)

	uid, err := v.Validate(token)
	if err != nil {
		t.Fatalf("expected valid token, got error: %v", err)
	}
	if uid != "player-123" {
		t.Fatalf("expected uid 'player-123', got '%s'", uid)
	}
}

func TestHMACTokenValidator_ExpiredToken(t *testing.T) {
	secret := []byte("test-secret-key")
	v := NewHMACTokenValidator(secret)

	// 生成一个已过期的 token（TTL 为负数）
	token := v.GenerateToken("player-456", -1*time.Second)

	_, err := v.Validate(token)
	if err == nil {
		t.Fatal("expected error for expired token, got nil")
	}
	if err.Error() != "token expired" {
		t.Fatalf("expected 'token expired', got: %s", err.Error())
	}
}

func TestHMACTokenValidator_TamperedToken(t *testing.T) {
	secret := []byte("test-secret-key")
	v := NewHMACTokenValidator(secret)

	token := v.GenerateToken("player-789", 5*time.Minute)

	// 用不同密钥验证
	v2 := NewHMACTokenValidator([]byte("wrong-key"))
	_, err := v2.Validate(token)
	if err == nil {
		t.Fatal("expected error for tampered token, got nil")
	}
}

func TestHMACTokenValidator_InvalidFormat(t *testing.T) {
	secret := []byte("test-secret-key")
	v := NewHMACTokenValidator(secret)

	cases := []string{
		"",
		"invalid-base64-!!!",
		"aGVsbG8", // just "hello" base64
	}

	for _, tc := range cases {
		_, err := v.Validate(tc)
		if err == nil {
			t.Fatalf("expected error for token %q, got nil", tc)
		}
	}
}

func TestAuthMiddleware_BlocksUnauthenticated(t *testing.T) {
	mw := AuthMiddleware()

	var called bool
	handler := mw(func(s *Session, msg *Msg) {
		called = true
	})

	// 创建一个 mock session（不经过网络）
	s := &Session{id: 1}

	// 发送非 auth 消息到未认证 session
	handler(s, &Msg{Type: 10, Data: []byte("test")})

	if called {
		t.Fatal("expected handler not to be called for unauthenticated session")
	}
}

func TestAuthMiddleware_AllowsAuthenticated(t *testing.T) {
	mw := AuthMiddleware()

	var called bool
	handler := mw(func(s *Session, msg *Msg) {
		called = true
	})

	// 创建已认证 session
	s := &Session{id: 2}
	s.Set(AuthenticatedKey, true)
	s.Set(AuthUIDKey, "player-001")

	handler(s, &Msg{Type: 10, Data: []byte("test")})

	if !called {
		t.Fatal("expected handler to be called for authenticated session")
	}
}

func TestAuthMiddleware_AllowsAuthMessage(t *testing.T) {
	mw := AuthMiddleware()

	var called bool
	handler := mw(func(s *Session, msg *Msg) {
		called = true
	})

	// 未认证 session 发送 auth 消息应该被允许通过
	s := &Session{id: 3}
	handler(s, &Msg{Type: MsgTypeAuth, Data: []byte(`{"token":"abc"}`)})

	if !called {
		t.Fatal("expected auth message to pass through even for unauthenticated session")
	}
}

func TestAuthMiddleware_AllowsReconnectMessage(t *testing.T) {
	mw := AuthMiddleware()

	var called bool
	handler := mw(func(s *Session, msg *Msg) {
		called = true
	})

	// 未认证 session 发送 reconnect 消息应该被允许通过
	s := &Session{id: 4}
	handler(s, &Msg{Type: MsgTypeReconnect, Data: []byte("some-token")})

	if !called {
		t.Fatal("expected reconnect message to pass through even for unauthenticated session")
	}
}

func TestIsAuthenticated(t *testing.T) {
	s := &Session{id: 10}
	if IsAuthenticated(s) {
		t.Fatal("new session should not be authenticated")
	}

	s.Set(AuthenticatedKey, true)
	if !IsAuthenticated(s) {
		t.Fatal("session should be authenticated after setting key")
	}
}

func TestGetUID(t *testing.T) {
	s := &Session{id: 11}
	if uid := GetUID(s); uid != "" {
		t.Fatalf("expected empty uid, got %q", uid)
	}

	s.Set(AuthUIDKey, "player-x")
	if uid := GetUID(s); uid != "player-x" {
		t.Fatalf("expected 'player-x', got %q", uid)
	}
}
