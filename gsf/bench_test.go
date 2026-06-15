package gsf

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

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

func BenchmarkRouterDispatchWithMiddleware(b *testing.B) {
	router := NewRouter()
	router.Use(func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) { next(s, msg) }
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

func BenchmarkEncodeMsg(b *testing.B) {
	msg := &Msg{Type: 10, Seq: 1, Data: make([]byte, 128)}
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		encodeMsg(msg)
	}
}

func BenchmarkRingBufferRead(b *testing.B) {
	msg := &Msg{Type: 10, Seq: 1, Data: make([]byte, 64)}
	encoded := encodeMsg(msg)
	rb := newRingBuffer(4096)

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		copy(rb.buf[rb.w:], encoded)
		rb.w += len(encoded)
		header := rb.Peek(MsgHeaderSize)
		if header == nil {
			b.Fatal("should peek header")
		}
		bodyLen := int(binary.BigEndian.Uint32(header[2:6]))
		rb.Discard(MsgHeaderSize)
		rb.Read(bodyLen)
		rb.Reset()
	}
}

func BenchmarkTokenBucket(b *testing.B) {
	tb := newTokenBucket(100000, 100000)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		tb.allow()
	}
}

func benchHandshake(conn net.Conn) {
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, ProtocolVersion)
	hsBuf := make([]byte, MsgHeaderSize+2)
	binary.BigEndian.PutUint16(hsBuf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(hsBuf[2:6], 2)
	binary.BigEndian.PutUint16(hsBuf[6:8], MsgTypeHandshake)
	binary.BigEndian.PutUint32(hsBuf[8:12], 0)
	copy(hsBuf[MsgHeaderSize:], body)
	conn.Write(hsBuf)
	resp := make([]byte, MsgHeaderSize+2)
	io.ReadFull(conn, resp)
}

func benchMakeSendBuf() []byte {
	sendBuf := make([]byte, MsgHeaderSize+64)
	binary.BigEndian.PutUint16(sendBuf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(sendBuf[2:6], 64)
	binary.BigEndian.PutUint16(sendBuf[6:8], 10)
	return sendBuf
}

func BenchmarkEndToEnd(b *testing.B) {
	router := NewRouter()
	router.Handle(10, func(s *Session, msg *Msg) {
		s.Send(&Msg{Type: 10, Data: msg.Data})
	})

	srv, err := NewServer("127.0.0.1:0", router, WithShutdownDrainTime(50*time.Millisecond))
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
	benchHandshake(conn)

	sendBuf := benchMakeSendBuf()
	recvBuf := make([]byte, MsgHeaderSize+64)

	b.ResetTimer()
	b.ReportAllocs()
	var seq uint32
	for b.Loop() {
		seq++
		binary.BigEndian.PutUint32(sendBuf[8:12], seq)
		conn.Write(sendBuf)
		io.ReadFull(conn, recvBuf)
	}
}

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
		benchHandshake(conn)
		return &benchConn{conn: conn}
	}

	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		bc := makeConn()
		defer bc.conn.Close()

		sendBuf := benchMakeSendBuf()
		recvBuf := make([]byte, MsgHeaderSize+64)

		for pb.Next() {
			bc.seq++
			binary.BigEndian.PutUint32(sendBuf[8:12], bc.seq)
			bc.conn.Write(sendBuf)
			io.ReadFull(bc.conn, recvBuf)
		}
	})
}
