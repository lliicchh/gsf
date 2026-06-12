package network

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// BenchmarkRouterDispatch 测试路由分发热路径性能
func BenchmarkRouterDispatch(b *testing.B) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	msg := &Msg{Type: 10, Data: []byte("benchmark")}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		router.Dispatch(s, msg)
	}
}

// BenchmarkRouterDispatchWithMiddleware 带中间件的分发性能
func BenchmarkRouterDispatchWithMiddleware(b *testing.B) {
	router := NewRouter()
	router.Use(func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			next(s, msg)
		}
	})
	router.Handle(10, func(s *Session, msg *Msg) {})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	msg := &Msg{Type: 10, Data: []byte("benchmark")}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		router.Dispatch(s, msg)
	}
}

// BenchmarkEncodeMsg 消息编码性能
func BenchmarkEncodeMsg(b *testing.B) {
	msg := &Msg{Type: 10, Seq: 1, Data: make([]byte, 128)}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		encodeMsg(msg)
	}
}

// BenchmarkRingBufferRead ring buffer 读取性能
func BenchmarkRingBufferRead(b *testing.B) {
	// 模拟一条消息
	msg := &Msg{Type: 10, Seq: 1, Data: make([]byte, 64)}
	encoded := encodeMsg(msg)

	rb := newRingBuffer(4096)

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		// 模拟写入
		copy(rb.buf[rb.w:], encoded)
		rb.w += len(encoded)

		// 解析
		header := rb.Peek(MsgHeaderSize)
		if header == nil {
			b.Fatal("should peek header")
		}
		bodyLen := int(binary.BigEndian.Uint32(header[:4]))
		rb.Discard(MsgHeaderSize)
		rb.Read(bodyLen)

		rb.Reset()
	}
}

// BenchmarkTokenBucket 令牌桶性能
func BenchmarkTokenBucket(b *testing.B) {
	tb := newTokenBucket(100000, 100000) // 高限速，不会被限

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		tb.allow()
	}
}

// BenchmarkEndToEnd 端到端：客户端发消息 → 服务端处理 → 回复
func BenchmarkEndToEnd(b *testing.B) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {
		s.Send(&Msg{Type: 10, Data: msg.Data})
	})

	srv, err := NewServer("127.0.0.1:0", router,
		WithShutdownDrainTime(50*time.Millisecond),
	)
	if err != nil {
		b.Fatal(err)
	}
	addr := srv.listener.Addr().String()
	go srv.Start()
	defer srv.Stop()

	time.Sleep(50 * time.Millisecond)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()

	// 握手
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, ProtocolVersion)
	hsBuf := make([]byte, MsgHeaderSize+2)
	binary.BigEndian.PutUint32(hsBuf[0:4], 2)
	binary.BigEndian.PutUint16(hsBuf[4:6], MsgTypeHandshake)
	binary.BigEndian.PutUint32(hsBuf[6:10], 0)
	copy(hsBuf[MsgHeaderSize:], body)
	conn.Write(hsBuf)
	resp := make([]byte, MsgHeaderSize+2)
	io.ReadFull(conn, resp)

	// 准备消息
	payload := make([]byte, 64)
	sendBuf := make([]byte, MsgHeaderSize+64)
	binary.BigEndian.PutUint32(sendBuf[0:4], 64)
	binary.BigEndian.PutUint16(sendBuf[4:6], 10)
	copy(sendBuf[MsgHeaderSize:], payload)

	recvBuf := make([]byte, MsgHeaderSize+64)

	b.ResetTimer()
	b.ReportAllocs()

	var seq uint32
	for b.Loop() {
		seq++
		binary.BigEndian.PutUint32(sendBuf[6:10], seq)
		conn.Write(sendBuf)
		io.ReadFull(conn, recvBuf)
	}
}

// BenchmarkEndToEndParallel 并发端到端
func BenchmarkEndToEndParallel(b *testing.B) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {
		s.Send(&Msg{Type: 10, Data: msg.Data})
	})

	srv, err := NewServer("127.0.0.1:0", router,
		WithShutdownDrainTime(50*time.Millisecond),
		WithMaxConnections(1000),
	)
	if err != nil {
		b.Fatal(err)
	}
	addr := srv.listener.Addr().String()
	go srv.Start()
	defer srv.Stop()

	time.Sleep(50 * time.Millisecond)

	// 预建连接池
	type benchConn struct {
		conn net.Conn
		mu   sync.Mutex
		seq  uint32
	}

	makeConn := func() *benchConn {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			b.Fatal(err)
		}
		body := make([]byte, 2)
		binary.BigEndian.PutUint16(body, ProtocolVersion)
		hsBuf := make([]byte, MsgHeaderSize+2)
		binary.BigEndian.PutUint32(hsBuf[0:4], 2)
		binary.BigEndian.PutUint16(hsBuf[4:6], MsgTypeHandshake)
		binary.BigEndian.PutUint32(hsBuf[6:10], 0)
		copy(hsBuf[MsgHeaderSize:], body)
		conn.Write(hsBuf)
		resp := make([]byte, MsgHeaderSize+2)
		io.ReadFull(conn, resp)
		return &benchConn{conn: conn}
	}

	b.ResetTimer()
	b.ReportAllocs()

	b.RunParallel(func(pb *testing.PB) {
		bc := makeConn()
		defer bc.conn.Close()

		sendBuf := make([]byte, MsgHeaderSize+64)
		binary.BigEndian.PutUint32(sendBuf[0:4], 64)
		binary.BigEndian.PutUint16(sendBuf[4:6], 10)
		recvBuf := make([]byte, MsgHeaderSize+64)

		for pb.Next() {
			bc.seq++
			binary.BigEndian.PutUint32(sendBuf[6:10], bc.seq)
			bc.conn.Write(sendBuf)
			io.ReadFull(bc.conn, recvBuf)
		}
	})
}
