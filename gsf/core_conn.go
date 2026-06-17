package gsf

import (
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion 当前框架协议版本
const ProtocolVersion uint16 = 1

// Conn 底层 TCP 连接封装
// 业务层不直接操作 Conn，通过 Session 使用
type Conn struct {
	id   uint64
	conn net.Conn
	srv  *Server

	// 连接状态机
	state stateMachine

	// XOR 加密器（nil = 不加密）
	xor *XORCipher

	// 出栈缓冲区
	out struct {
		mu           sync.Mutex
		nb           net.Buffers
		size         int
		flushPending int // 1 = 已通知 writeLoop 待刷,避免重复投递 flushCh
	}

	// 通知 writeLoop
	flushCh chan struct{}

	// 最后活跃时间，用于心跳检测
	lastActive atomic.Int64

	// 序列号（出站递增）
	outSeq atomic.Uint32
	// 入站序列号（用于乱序/重放检测）
	inSeq atomic.Uint32

	// 保证关闭只执行一次
	closeOnce sync.Once

	// 关闭信号
	closeCh chan struct{}
}

func newConn(id uint64, conn net.Conn, srv *Server) *Conn {
	c := &Conn{
		id:      id,
		conn:    conn,
		srv:     srv,
		xor:     NewXORCipher(srv.opts.XORKey),
		flushCh: make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
	c.state.set(StateConnecting)
	c.lastActive.Store(time.Now().UnixNano())
	return c
}

func (c *Conn) ID() uint64 {
	return c.id
}

func (c *Conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

func (c *Conn) LocalAddr() net.Addr {
	return c.conn.LocalAddr()
}

// State 获取当前连接状态
func (c *Conn) State() ConnState {
	return c.state.get()
}

// Send 投递消息到出站缓冲区，非阻塞
func (c *Conn) Send(msg *Msg) {
	if !c.state.isActive() {
		return
	}

	select {
	case <-c.closeCh:
		return
	default:
	}

	// 自动分配出站序列号
	msg.Seq = c.outSeq.Add(1)

	buf := encodeMsg(msg)

	// XOR 加密 body 部分（header 保持明文）
	if c.xor != nil && len(msg.Data) > 0 {
		c.xor.Apply(buf[MsgHeaderSize:])
	}

	c.out.mu.Lock()
	if c.out.size+len(buf) > int(c.srv.opts.MaxOutboundBufferSize) {
		c.out.mu.Unlock()
		c.srv.metrics.SlowClientKicks.Add(1)
		Logger.Warn("slow client kicked",
			slog.Uint64("conn_id", c.id),
			slog.String("remote", c.conn.RemoteAddr().String()),
			slog.Int("buffer_size", c.out.size),
		)
		c.Close()
		return
	}
	c.out.nb = append(c.out.nb, buf)
	c.out.size += len(buf)

	c.srv.metrics.MessagesOut.Add(1)
	c.srv.metrics.MessagesBytesOut.Add(uint64(len(buf)))

	if c.out.flushPending == 0 {
		c.out.flushPending = 1
		c.out.mu.Unlock()
		select {
		case c.flushCh <- struct{}{}:
		default:
		}
		return
	}
	c.out.mu.Unlock()
}

// Close 关闭连接
func (c *Conn) Close() {
	c.closeOnce.Do(func() {
		c.state.set(StateClosed)
		close(c.closeCh)
		c.conn.Close()
		c.srv.metrics.ConnectionsCurrent.Add(-1)
	})
}

// handshake 执行连接握手
func (c *Conn) handshake(opts *Options) error {
	c.state.transition(StateConnecting, StateHandshaking)

	timeout := min(opts.ReadTimeout/2, 5*time.Second)
	if err := c.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		c.srv.metrics.HandshakeErrors.Add(1)
		return err
	}

	header := make([]byte, MsgHeaderSize)
	if _, err := io.ReadFull(c.conn, header); err != nil {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: read header: %w", err)
	}

	bodyLen := binary.BigEndian.Uint32(header[2:6])
	msgType := binary.BigEndian.Uint16(header[6:8])

	// 验证魔数
	magic := binary.BigEndian.Uint16(header[0:2])
	if magic != MagicNumber {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: invalid magic number: 0x%04X", magic)
	}

	if msgType != MsgTypeHandshake {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: expected msg type %d, got %d", MsgTypeHandshake, msgType)
	}

	if bodyLen < 2 {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: body too short: %d", bodyLen)
	}

	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(c.conn, body); err != nil {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: read body: %w", err)
	}

	clientVersion := binary.BigEndian.Uint16(body[:2])
	if clientVersion != ProtocolVersion {
		c.srv.metrics.HandshakeErrors.Add(1)
		errData := []byte(fmt.Sprintf("version mismatch: server=%d client=%d", ProtocolVersion, clientVersion))
		_ = c.sendDirect(&Msg{Type: MsgTypeHandshake, Data: errData}) // 即将返回错误,写失败也无所谓
		return fmt.Errorf("handshake: version mismatch server=%d client=%d", ProtocolVersion, clientVersion)
	}

	// 鉴权（如果配置了 Authenticator）
	if opts.Authenticator != nil {
		authPayload := body[2:] // 版本号之后的数据作为 auth payload
		if err := opts.Authenticator(c.conn.RemoteAddr().String(), authPayload); err != nil {
			c.srv.metrics.HandshakeErrors.Add(1)
			_ = c.sendDirect(&Msg{Type: MsgTypeHandshake, Data: []byte("auth failed: " + err.Error())}) // 即将返回错误
			return fmt.Errorf("handshake: auth failed: %w", err)
		}
	}

	// 回复确认（写失败则握手失败,不进入 Active）
	respBody := make([]byte, 2)
	binary.BigEndian.PutUint16(respBody, ProtocolVersion)
	if err := c.sendDirect(&Msg{Type: MsgTypeHandshake, Data: respBody}); err != nil {
		c.srv.metrics.HandshakeErrors.Add(1)
		return fmt.Errorf("handshake: write ack: %w", err)
	}

	// 转入 Active 状态
	c.state.transition(StateHandshaking, StateActive)

	Logger.Info("handshake success",
		slog.Uint64("conn_id", c.id),
		slog.String("remote", c.conn.RemoteAddr().String()),
		slog.Uint64("protocol_version", uint64(clientVersion)),
	)

	return nil
}

// sendDirect 直接写（绕过缓冲区，用于握手阶段），返回写入错误。
func (c *Conn) sendDirect(msg *Msg) error {
	buf := encodeMsg(msg)
	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, err := c.conn.Write(buf)
	return err
}

func (c *Conn) readLoop(session *Session, opts *Options) {
	defer func() {
		c.state.set(StateClosing)
		c.Close()
		c.srv.removeSession(session)
	}()

	// 使用 ring buffer 批量读取，减少 syscall 和分配
	rb := newRingBuffer(int(opts.MaxMsgSize) + MsgHeaderSize*2)

	for {
		if err := c.conn.SetReadDeadline(time.Now().Add(opts.ReadTimeout)); err != nil {
			return
		}

		// 尝试从缓冲区解析消息（可能一次 read 读到多条消息）
		for {
			header := rb.Peek(MsgHeaderSize)
			if header == nil {
				break // 不够一个 header，需要继续读
			}

			// 验证魔数
			magic := binary.BigEndian.Uint16(header[0:2])
			if magic != MagicNumber {
				Logger.Warn("invalid magic number, disconnecting",
					slog.Uint64("conn_id", c.id),
					slog.Uint64("magic", uint64(magic)),
				)
				return
			}

			bodyLen := binary.BigEndian.Uint32(header[2:6])
			msgType := binary.BigEndian.Uint16(header[6:8])
			seq := binary.BigEndian.Uint32(header[8:12])

			if bodyLen > opts.MaxMsgSize {
				Logger.Warn("message too large, disconnecting",
					slog.Uint64("conn_id", c.id),
					slog.Uint64("body_len", uint64(bodyLen)),
					slog.Uint64("max", uint64(opts.MaxMsgSize)),
				)
				return
			}

			totalMsgLen := MsgHeaderSize + int(bodyLen)
			if rb.Len() < totalMsgLen {
				break // body 不完整，需要继续读
			}

			// 消费 header
			rb.Discard(MsgHeaderSize)

			// 读取 body（拷贝出来，因为 ring buffer 会被覆盖）
			var payload []byte
			if bodyLen > 0 {
				raw := rb.Read(int(bodyLen))
				payload = make([]byte, bodyLen)
				copy(payload, raw)
				// XOR 解密
				if c.xor != nil {
					c.xor.Apply(payload)
				}
			}

			c.lastActive.Store(time.Now().UnixNano())
			c.srv.metrics.MessagesIn.Add(1)
			c.srv.metrics.MessagesBytesIn.Add(uint64(totalMsgLen))

			// 心跳是控制帧:只刷新活跃时间,不参与业务序列号计数,
			// 否则服务端 inSeq 会把心跳也算上,与客户端 seq 永久错位、误报 mismatch。
			if msgType == MsgTypeHeartbeat {
				continue
			}

			// 序列号检测(仅业务消息)
			expectedSeq := c.inSeq.Add(1)
			if seq != 0 && seq != expectedSeq {
				c.srv.metrics.SeqMismatch.Add(1)
				Logger.Warn("sequence mismatch",
					slog.Uint64("conn_id", c.id),
					slog.Uint64("expected", uint64(expectedSeq)),
					slog.Uint64("got", uint64(seq)),
				)
				continue
			}

			// 速率限制
			if !session.checkRateLimit() {
				c.srv.metrics.RateLimitDrops.Add(1)
				session.Send(&Msg{Type: MsgTypeRateLimitExceed, Data: []byte("rate limit exceeded")})
				continue
			}

			msg := &Msg{Type: msgType, Seq: seq, Data: payload}
			session.enqueue(msg)
		}

		// 从 TCP 读更多数据到 ring buffer
		if _, err := rb.fill(c.conn); err != nil {
			return
		}
	}
}

func (c *Conn) writeLoop(opts *Options) {
	defer c.Close()

	for {
		select {
		case <-c.closeCh:
			return
		case <-c.flushCh:
		}

		c.out.mu.Lock()
		nb := c.out.nb
		c.out.nb = nil // 不复用底层数组（net.Buffers.WriteTo 会修改 slice）
		c.out.size = 0
		c.out.flushPending = 0
		c.out.mu.Unlock()

		if len(nb) == 0 {
			continue
		}

		if err := c.conn.SetWriteDeadline(time.Now().Add(opts.WriteTimeout)); err != nil {
			return
		}

		if _, err := nb.WriteTo(c.conn); err != nil {
			return
		}
	}
}
