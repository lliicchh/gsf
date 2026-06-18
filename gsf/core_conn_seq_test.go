package gsf

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// 心跳不应干扰业务消息处理：夹在两条业务消息之间的心跳不会影响消息投递。
func TestServer_HeartbeatDoesNotAdvanceSeq(t *testing.T) {
	router := NewRouter()
	var handled atomic.Int32
	router.Handle(10, func(s *Session, msg *Msg) {
		handled.Add(1)
		s.Send(&Msg{Type: 10, Data: []byte("pong")})
	})

	srv, addr := startTestServer(t, router)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := clientHandshake(conn); err != nil {
		t.Fatalf("handshake: %v", err)
	}

	// 业务消息 → 期望 pong
	if err := clientSendMsg(conn, 10, 1, []byte("a")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clientRecvMsg(conn); err != nil {
		t.Fatalf("第一条业务消息无回复: %v", err)
	}

	// 心跳——不应干扰后续消息
	if err := clientSendMsg(conn, MsgTypeHeartbeat, 0, nil); err != nil {
		t.Fatal(err)
	}

	// 再发一条业务消息 → 仍应被正常处理
	if err := clientSendMsg(conn, 10, 2, []byte("b")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clientRecvMsg(conn); err != nil {
		t.Fatalf("心跳后业务消息未被处理: %v", err)
	}

	if got := handled.Load(); got != 2 {
		t.Fatalf("期望处理 2 条业务消息, 实际 %d", got)
	}
}
