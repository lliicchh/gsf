package gsf

import (
	"encoding/binary"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// ============================================================
// WebSocket 传输层
// 与 TCP Conn 共用 Session/Router/Middleware，只是底层换成 WS
// ============================================================

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true }, // 允许跨域
}

// WSConn WebSocket 连接封装（实现和 Conn 相同的接口语义）
type WSConn struct {
	id  uint64
	ws  *websocket.Conn
	srv *Server

	state stateMachine

	out struct {
		mu   sync.Mutex
		msgs []*Msg
		size int
		fsp  int
	}

	flushCh    chan struct{}
	lastActive atomic.Int64
	outSeq     atomic.Uint32
	inSeq      atomic.Uint32
	closeOnce  sync.Once
	closeCh    chan struct{}
}

func newWSConn(id uint64, ws *websocket.Conn, srv *Server) *WSConn {
	c := &WSConn{
		id:      id,
		ws:      ws,
		srv:     srv,
		flushCh: make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
	c.state.set(StateActive) // WS 不需要单独握手阶段（HTTP upgrade 就是握手）
	c.lastActive.Store(time.Now().UnixNano())
	return c
}

func (c *WSConn) Send(msg *Msg) {
	if !c.state.isActive() {
		return
	}
	select {
	case <-c.closeCh:
		return
	default:
	}

	msg.Seq = c.outSeq.Add(1)

	c.out.mu.Lock()
	buf := encodeMsg(msg)
	if c.out.size+len(buf) > int(c.srv.opts.MaxOutboundBufferSize) {
		c.out.mu.Unlock()
		c.srv.metrics.SlowClientKicks.Add(1)
		c.Close()
		return
	}
	c.out.msgs = append(c.out.msgs, msg)
	c.out.size += len(buf)
	c.srv.metrics.MessagesOut.Add(1)
	c.srv.metrics.MessagesBytesOut.Add(uint64(len(buf)))

	if c.out.fsp == 0 {
		c.out.fsp = 1
		c.out.mu.Unlock()
		select {
		case c.flushCh <- struct{}{}:
		default:
		}
		return
	}
	c.out.mu.Unlock()
}

func (c *WSConn) Close() {
	c.closeOnce.Do(func() {
		c.state.set(StateClosed)
		close(c.closeCh)
		c.ws.Close()
		c.srv.metrics.ConnectionsCurrent.Add(-1)
	})
}

func (c *WSConn) readLoop(session *Session, router *Router, opts *Options) {
	defer func() {
		c.Close()
		c.srv.removeSession(session)
	}()

	for {
		c.ws.SetReadDeadline(time.Now().Add(opts.ReadTimeout))
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}

		if len(data) < MsgHeaderSize {
			continue
		}

		// 验证魔数
		magic := binary.BigEndian.Uint16(data[0:2])
		if magic != MagicNumber {
			continue
		}

		bodyLen := binary.BigEndian.Uint32(data[2:6])
		msgType := binary.BigEndian.Uint16(data[6:8])
		seq := binary.BigEndian.Uint32(data[8:12])

		if int(bodyLen)+MsgHeaderSize != len(data) {
			continue // 格式错误
		}
		if bodyLen > opts.MaxMsgSize {
			return
		}

		payload := data[MsgHeaderSize:]
		c.lastActive.Store(time.Now().UnixNano())
		c.srv.metrics.MessagesIn.Add(1)
		c.srv.metrics.MessagesBytesIn.Add(uint64(len(data)))

		// 序列号检测
		expectedSeq := c.inSeq.Add(1)
		if seq != 0 && seq != expectedSeq {
			c.srv.metrics.SeqMismatch.Add(1)
			continue
		}

		if msgType == MsgTypeHeartbeat {
			continue
		}

		if !session.checkRateLimit() {
			c.srv.metrics.RateLimitDrops.Add(1)
			c.Send(&Msg{Type: MsgTypeRateLimitExceed, Data: []byte("rate limit exceeded")})
			continue
		}

		msg := &Msg{Type: msgType, Seq: seq, Data: payload}
		router.Dispatch(session, msg)
	}
}

func (c *WSConn) writeLoop(opts *Options) {
	defer c.Close()

	for {
		select {
		case <-c.closeCh:
			return
		case <-c.flushCh:
		}

		c.out.mu.Lock()
		msgs := c.out.msgs
		c.out.msgs = nil
		c.out.size = 0
		c.out.fsp = 0
		c.out.mu.Unlock()

		if len(msgs) == 0 {
			continue
		}

		c.ws.SetWriteDeadline(time.Now().Add(opts.WriteTimeout))
		for _, msg := range msgs {
			buf := encodeMsg(msg)
			if err := c.ws.WriteMessage(websocket.BinaryMessage, buf); err != nil {
				return
			}
		}
	}
}

// ============================================================
// WebSocket Server
// ============================================================

// StartWebSocket 在指定地址启动 WebSocket 服务（非阻塞）
// 与 TCP Server 共享 router、session 管理和 metrics
func (s *Server) StartWebSocket(addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if s.closing.Load() {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		if s.SessionCount() >= s.opts.MaxConnections {
			http.Error(w, "too many connections", http.StatusServiceUnavailable)
			return
		}

		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}

		s.acceptWS(ws)
	})

	go func() {
		Logger.Info("websocket server started", slog.String("addr", addr))
		if err := http.ListenAndServe(addr, mux); err != nil && err != http.ErrServerClosed {
			Logger.Error("websocket server error", slog.String("error", err.Error()))
		}
	}()
}

func (s *Server) acceptWS(ws *websocket.Conn) {
	id := s.nextID.Add(1)
	c := newWSConn(id, ws, s)

	s.metrics.ConnectionsTotal.Add(1)
	s.metrics.ConnectionsCurrent.Add(1)

	// WS 不需要框架层握手（HTTP upgrade 就是握手），直接创建 session
	session := newSession(id, nil, s, s.opts)
	// 用一个 wrapper 让 session.Send 走 WSConn
	session.wsSend = c.Send

	s.mu.Lock()
	s.sessions[id] = session
	s.mu.Unlock()

	if s.hooks.OnSessionCreate != nil {
		if err := s.hooks.OnSessionCreate(session); err != nil {
			s.mu.Lock()
			delete(s.sessions, id)
			s.mu.Unlock()
			c.Close()
			return
		}
	}

	go safeGo("ws.writeLoop", func() { c.writeLoop(s.opts) })
	c.readLoop(session, s.router, s.opts)
}
