package gsf

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// TestServer_HeartbeatTimeout 验证心跳超时后服务端主动断开连接
func TestServer_HeartbeatTimeout(t *testing.T) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {})

	var destroyed atomic.Bool
	srv, addr := startTestServer(t, router,
		WithHeartbeat(100*time.Millisecond, 300*time.Millisecond), // 100ms 检测间隔, 300ms 超时
	)
	srv.SetHooks(Hooks{
		OnSessionDestroy: func(s *Session) {
			destroyed.Store(true)
		},
	})
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatalf("handshake failed: %v", err)
	}

	// 发一条消息证明连接正常
	if err := clientSendMsg(conn, 10, 1, []byte("alive")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	if srv.SessionCount() != 1 {
		t.Fatalf("expected 1 session, got %d", srv.SessionCount())
	}

	// 不发心跳，等超时（300ms + 检测间隔 100ms 的余量）
	time.Sleep(500 * time.Millisecond)

	// 连接应该被服务端关闭
	if srv.SessionCount() != 0 {
		t.Fatalf("expected 0 sessions after timeout, got %d", srv.SessionCount())
	}

	if !destroyed.Load() {
		t.Fatal("OnSessionDestroy should have been called")
	}

	// 验证客户端读到 EOF
	conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	if err == nil {
		t.Fatal("client should get read error after server disconnect")
	}
}

// TestServer_HeartbeatKeepAlive 验证持续发心跳的连接不会被踢
func TestServer_HeartbeatKeepAlive(t *testing.T) {
	router := NewRouter()

	srv, addr := startTestServer(t, router,
		WithHeartbeat(100*time.Millisecond, 300*time.Millisecond),
	)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatal(err)
	}

	// 持续发送心跳，持续 600ms（超过超时阈值的 2 倍）
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 6 {
			time.Sleep(100 * time.Millisecond)
			if err := clientSendMsg(conn, MsgTypeHeartbeat, uint32(i), nil); err != nil {
				return
			}
		}
	}()
	<-done

	// 连接应该还活着
	if srv.SessionCount() != 1 {
		t.Fatalf("expected 1 session still alive, got %d", srv.SessionCount())
	}
}

// TestServer_GracefulShutdown_DrainConnections 验证优雅关闭时连接收到关闭通知
func TestServer_GracefulShutdown_DrainConnections(t *testing.T) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {
		s.Send(&Msg{Type: 11, Data: []byte("ok")})
	})

	srv, addr := startTestServer(t, router,
		WithShutdownDrainTime(200*time.Millisecond),
	)

	// 建立连接
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatal(err)
	}

	// 发送消息验证连接正常
	if err := clientSendMsg(conn, 10, 1, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := clientRecvMsg(conn)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != 11 {
		t.Fatalf("expected type 11, got %d", msg.Type)
	}

	// 触发优雅关闭
	go srv.Stop()

	// 客户端应该收到 shutdown 通知
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	shutdownMsg, err := clientRecvMsg(conn)
	if err != nil {
		t.Fatalf("should receive shutdown notification: %v", err)
	}
	if shutdownMsg.Type != MsgTypeServerShutdown {
		t.Fatalf("expected MsgTypeServerShutdown (%d), got %d", MsgTypeServerShutdown, shutdownMsg.Type)
	}

	// drain 结束后连接被关闭
	time.Sleep(300 * time.Millisecond)
	conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err = conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("connection should be closed after drain")
	}
}

// TestServer_GracefulShutdown_StartReturns 验证 Stop 后 Start 会返回
func TestServer_GracefulShutdown_StartReturns(t *testing.T) {
	router := NewRouter()
	srv, err := NewServer("127.0.0.1:0", router,
		WithShutdownDrainTime(50*time.Millisecond),
	)
	if err != nil {
		t.Fatal(err)
	}

	startReturned := make(chan struct{})
	go func() {
		srv.Start()
		close(startReturned)
	}()
	time.Sleep(50 * time.Millisecond)

	srv.Stop()

	select {
	case <-startReturned:
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("Start() did not return after Stop()")
	}
}

// TestServer_RateLimit_DropsExcess 验证限流超过 burst 后丢弃消息并回复通知
func TestServer_RateLimit_DropsExcess(t *testing.T) {
	router := NewRouter()
	var received atomic.Int64
	router.Handle(10, func(s *Session, msg *Msg) {
		received.Add(1)
	})

	srv, addr := startTestServer(t, router,
		WithRateLimit(5, 5), // 5/s, burst=5
	)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatal(err)
	}

	// 一次性发 20 条（远超 burst=5）
	for i := range 20 {
		clientSendMsg(conn, 10, uint32(i+1), []byte("x"))
	}

	// 等处理完
	time.Sleep(300 * time.Millisecond)

	// handler 收到的消息应该 <= burst（前几条通过，后面被丢弃）
	got := received.Load()
	if got > 6 { // burst=5 + 微量时间窗口容差
		t.Fatalf("expected at most ~5 messages to pass rate limit, got %d", got)
	}
	if got == 0 {
		t.Fatal("at least some messages should have been handled")
	}

	// metrics 确认有丢弃
	snap := srv.Metrics().Snapshot()
	if snap.RateLimitDrops == 0 {
		t.Fatal("expected rate limit drops in metrics")
	}

	// 客户端应该收到限流通知
	conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	for {
		msg, err := clientRecvMsg(conn)
		if err != nil {
			break
		}
		if msg.Type == MsgTypeRateLimitExceed {
			return // success
		}
	}
	t.Fatal("expected to receive MsgTypeRateLimitExceed notification")
}

// TestServer_SlowClient_Kicked 验证出站缓冲区溢出时踢掉慢客户端
func TestServer_SlowClient_Kicked(t *testing.T) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {
		// 回复大量数据给客户端（模拟客户端读不过来）
		bigData := make([]byte, 4096)
		for range 100 {
			s.Send(&Msg{Type: 11, Data: bigData})
		}
	})

	srv, addr := startTestServer(t, router,
		WithMaxOutboundBufferSize(8192), // 很小的出站缓冲
	)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatal(err)
	}

	// 发请求触发大量回复，但客户端不读
	clientSendMsg(conn, 10, 1, []byte("trigger"))

	// 等服务端发现缓冲溢出并断开
	time.Sleep(500 * time.Millisecond)

	// 连接应该被服务端关闭
	conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	// 可能读到一些数据（缓冲里的），最终会 EOF
	// 关键是 session 被清理了
	if srv.SessionCount() != 0 {
		t.Fatalf("slow client should have been kicked, sessions=%d", srv.SessionCount())
	}

	snap := srv.Metrics().Snapshot()
	if snap.SlowClientKicks == 0 {
		t.Fatal("expected slow client kick in metrics")
	}
}

// TestServer_SequenceMismatch is removed — seq checking was removed from the framework.
// TCP guarantees ordering; seq numbers in the header are informational only (for client-side debugging).
