package gsf

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// TestIntegration_ConnectAuthShutdown 端到端集成测试：
// 启动服务器 → 客户端连接 → 认证 → 收发消息 → 优雅关闭
func TestIntegration_ConnectAuthShutdown(t *testing.T) {
	// 1. 创建 Router + 注册认证
	router := NewRouter()
	router.Use(AuthMiddleware())

	// dev validator: token 即 UID
	RegisterAuthHandler(router, TokenValidatorFunc(func(token string) (string, error) {
		if token == "" {
			return "", fmt.Errorf("empty token")
		}
		return token, nil
	}))

	// 注册一个简单的 echo handler (type=10)
	router.Handle(10, func(s *Session, msg *Msg) {
		s.Send(&Msg{Type: 11, Data: msg.Data})
	})

	// 2. 启动服务器
	server, err := NewServer(":0", router, // :0 = 随机端口
		WithHeartbeat(5*time.Second, 15*time.Second),
		WithReadTimeout(10*time.Second),
		WithWriteTimeout(5*time.Second),
		WithShutdownDrainTime(100*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	go server.Start()
	time.Sleep(100 * time.Millisecond) // 等 listener ready

	addr := server.listener.Addr().String()

	// 3. 客户端连接
	client, err := Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	client.Start(nil)

	// 4. 发送未认证消息 → 应该被拒绝
	resp, err := client.Request(&Msg{Type: 10, Data: []byte("hello")}, MsgTypeError, 2*time.Second)
	if err != nil {
		t.Fatalf("expected error response, got: %v", err)
	}
	var errResp ErrorResp
	json.Unmarshal(resp.Data, &errResp)
	if errResp.Code != ErrCodeUnauthorized {
		t.Fatalf("expected unauthorized error, got code=%d", errResp.Code)
	}

	// 5. 认证
	authData, _ := json.Marshal(&AuthReq{Token: "test-player", DeviceID: "test"})
	authResp, err := client.Request(&Msg{Type: MsgTypeAuth, Data: authData}, MsgTypeAuthResp, 2*time.Second)
	if err != nil {
		t.Fatalf("auth request: %v", err)
	}
	var auth AuthResp
	json.Unmarshal(authResp.Data, &auth)
	if !auth.Ok || auth.UID != "test-player" {
		t.Fatalf("auth failed: ok=%v uid=%s", auth.Ok, auth.UID)
	}

	// 6. 认证后发消息 → 应该收到 echo
	echoResp, err := client.Request(&Msg{Type: 10, Data: []byte("world")}, 11, 2*time.Second)
	if err != nil {
		t.Fatalf("echo request: %v", err)
	}
	if string(echoResp.Data) != "world" {
		t.Fatalf("expected 'world', got '%s'", string(echoResp.Data))
	}

	// 7. UID 索引验证
	found := server.FindSessionByUID("test-player")
	if found == nil {
		t.Fatal("UID index should find authenticated session")
	}

	// 8. 优雅关闭
	server.Stop()
	time.Sleep(100 * time.Millisecond)

	// 客户端应该断开
	if !client.IsClosed() {
		// 给点时间让 close 传播
		time.Sleep(200 * time.Millisecond)
	}
}

// TestIntegration_ReconnectToken 验证断线重连 token 下发
func TestIntegration_ReconnectToken(t *testing.T) {
	router := NewRouter()
	router.Use(AuthMiddleware())

	rm := NewReconnectManager(5 * time.Second)
	defer rm.Stop()

	RegisterAuthHandler(router, TokenValidatorFunc(func(token string) (string, error) {
		return token, nil
	}),
		WithOnAuthSuccess(func(uid string, s *Session) {
			rm.GenerateToken(s)
		}),
	)

	server, err := NewServer(":0", router,
		WithHeartbeat(5*time.Second, 15*time.Second),
		WithReadTimeout(10*time.Second),
		WithWriteTimeout(5*time.Second),
		WithShutdownDrainTime(100*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go server.Start()
	time.Sleep(100 * time.Millisecond)

	addr := server.listener.Addr().String()

	// 连接并认证
	client, err := Dial(addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	var reconnectToken string
	client.Start(func(msg *Msg) {
		if msg.Type == MsgTypeReconnectToken {
			reconnectToken = string(msg.Data)
		}
	})

	authData, _ := json.Marshal(&AuthReq{Token: "player-42"})
	_, err = client.Request(&Msg{Type: MsgTypeAuth, Data: authData}, MsgTypeAuthResp, 2*time.Second)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}

	// 等待 reconnect token 推送
	time.Sleep(200 * time.Millisecond)
	if reconnectToken == "" {
		t.Fatal("should have received reconnect token")
	}
	if len(reconnectToken) != 32 { // hex encoded 16 bytes
		t.Fatalf("unexpected token length: %d (%s)", len(reconnectToken), reconnectToken)
	}

	client.Close()
	server.Stop()
}
