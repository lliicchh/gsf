package gsf

import (
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// clientHandshake 模拟客户端握手
func clientHandshake(conn net.Conn) error {
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, ProtocolVersion)

	buf := make([]byte, MsgHeaderSize+len(body))
	binary.BigEndian.PutUint16(buf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(buf[2:6], uint32(len(body)))
	binary.BigEndian.PutUint16(buf[6:8], MsgTypeHandshake)
	binary.BigEndian.PutUint32(buf[8:12], 0)
	copy(buf[MsgHeaderSize:], body)

	if _, err := conn.Write(buf); err != nil {
		return err
	}

	// 读取回复
	resp := make([]byte, MsgHeaderSize+2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return err
	}
	return nil
}

// clientSendMsg 发送一条消息
func clientSendMsg(conn net.Conn, msgType uint16, seq uint32, data []byte) error {
	buf := make([]byte, MsgHeaderSize+len(data))
	binary.BigEndian.PutUint16(buf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(buf[2:6], uint32(len(data)))
	binary.BigEndian.PutUint16(buf[6:8], msgType)
	binary.BigEndian.PutUint32(buf[8:12], seq)
	copy(buf[MsgHeaderSize:], data)
	_, err := conn.Write(buf)
	return err
}

// clientRecvMsg 接收一条消息
func clientRecvMsg(conn net.Conn) (*Msg, error) {
	header := make([]byte, MsgHeaderSize)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}
	bodyLen := binary.BigEndian.Uint32(header[2:6])
	msgType := binary.BigEndian.Uint16(header[6:8])
	seq := binary.BigEndian.Uint32(header[8:12])

	var payload []byte
	if bodyLen > 0 {
		payload = make([]byte, bodyLen)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return nil, err
		}
	}
	return &Msg{Type: msgType, Seq: seq, Data: payload}, nil
}

func startTestServer(t *testing.T, router *Router, opts ...Option) (*Server, string) {
	t.Helper()
	// 测试时用很短的排水时间
	allOpts := append([]Option{WithShutdownDrainTime(50 * time.Millisecond)}, opts...)
	srv, err := NewServer("127.0.0.1:0", router, allOpts...)
	if err != nil {
		t.Fatal(err)
	}
	addr := srv.listener.Addr().String()
	go srv.Start()
	time.Sleep(50 * time.Millisecond)
	return srv, addr
}

func TestServer_HandshakeAndMessage(t *testing.T) {
	router := NewRouter()

	var received atomic.Bool
	router.Handle(10, func(s *Session, msg *Msg) {
		received.Store(true)
		s.Send(&Msg{Type: 10, Data: []byte("pong")})
	})

	srv, addr := startTestServer(t, router)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// 握手
	if err := clientHandshake(conn); err != nil {
		t.Fatalf("handshake failed: %v", err)
	}

	// 发送消息
	if err := clientSendMsg(conn, 10, 1, []byte("ping")); err != nil {
		t.Fatal(err)
	}

	// 接收回复
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := clientRecvMsg(conn)
	if err != nil {
		t.Fatal(err)
	}

	if msg.Type != 10 || string(msg.Data) != "pong" {
		t.Fatalf("unexpected response: type=%d data=%s", msg.Type, msg.Data)
	}

	if !received.Load() {
		t.Fatal("handler was not called")
	}

	// 检查 metrics
	snap := srv.Metrics().Snapshot()
	if snap.ConnectionsTotal != 1 {
		t.Fatalf("expected 1 total connection, got %d", snap.ConnectionsTotal)
	}
	if snap.MessagesIn < 1 {
		t.Fatalf("expected at least 1 message in, got %d", snap.MessagesIn)
	}
}

func TestServer_HandshakeVersionMismatch(t *testing.T) {
	router := NewRouter()
	srv, addr := startTestServer(t, router)
	defer srv.Stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// 发送错误的协议版本
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, 99) // wrong version

	buf := make([]byte, MsgHeaderSize+len(body))
	binary.BigEndian.PutUint16(buf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(buf[2:6], uint32(len(body)))
	binary.BigEndian.PutUint16(buf[6:8], MsgTypeHandshake)
	binary.BigEndian.PutUint32(buf[8:12], 0)
	copy(buf[MsgHeaderSize:], body)

	conn.Write(buf)

	// 应该收到错误回复然后断开
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := clientRecvMsg(conn)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != MsgTypeHandshake {
		t.Fatalf("expected handshake response, got type=%d", msg.Type)
	}

	// metrics 应该记录握手错误
	time.Sleep(100 * time.Millisecond)
	snap := srv.Metrics().Snapshot()
	if snap.HandshakeErrors != 1 {
		t.Fatalf("expected 1 handshake error, got %d", snap.HandshakeErrors)
	}
}

func TestServer_RateLimit(t *testing.T) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {})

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

	// 连续发 10 条消息（超过 burst=5）
	for i := range 10 {
		clientSendMsg(conn, 10, uint32(i+1), []byte("flood"))
	}

	time.Sleep(200 * time.Millisecond)

	snap := srv.Metrics().Snapshot()
	if snap.RateLimitDrops == 0 {
		t.Fatal("expected some rate limit drops")
	}
}

func TestServer_MaxConnections(t *testing.T) {
	router := NewRouter()
	srv, addr := startTestServer(t, router,
		WithMaxConnections(2),
	)
	defer srv.Stop()

	// 建立 2 个连接
	conns := make([]net.Conn, 0, 3)
	for range 2 {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		clientHandshake(c)
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()

	time.Sleep(100 * time.Millisecond)

	// 第 3 个连接应该被拒绝（立即断开）
	c3, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c3.Close()

	// 尝试写入，应该很快失败或读到 EOF
	c3.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buf := make([]byte, 1)
	_, err = c3.Read(buf)
	if err == nil {
		t.Fatal("third connection should have been rejected")
	}
}
