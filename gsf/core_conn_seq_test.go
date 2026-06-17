package gsf

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// 心跳不应参与业务序列号计数:夹在 seq=1 与 seq=2 之间的心跳不能打乱 seq。
// 修复前:心跳会把 inSeq 顶到 2,第二条业务消息(seq=2)被误判为乱序丢弃。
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

	// 业务消息 seq=1 → 期望 pong
	if err := clientSendMsg(conn, 10, 1, []byte("a")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clientRecvMsg(conn); err != nil {
		t.Fatalf("第一条业务消息无回复: %v", err)
	}

	// 心跳(seq=0)——不应推进 inSeq
	if err := clientSendMsg(conn, MsgTypeHeartbeat, 0, nil); err != nil {
		t.Fatal(err)
	}

	// 业务消息 seq=2 → 修复后仍应被正常处理(不被判乱序)
	if err := clientSendMsg(conn, 10, 2, []byte("b")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clientRecvMsg(conn); err != nil {
		t.Fatalf("心跳后业务消息被误丢弃(seq 被心跳打乱): %v", err)
	}

	if got := handled.Load(); got != 2 {
		t.Fatalf("期望处理 2 条业务消息, 实际 %d", got)
	}
	if snap := srv.Metrics().Snapshot(); snap.SeqMismatch != 0 {
		t.Fatalf("不应出现 seq mismatch, 实际 %d", snap.SeqMismatch)
	}
}
