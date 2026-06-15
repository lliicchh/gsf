package gsf

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================
// Client SDK — 框架内置的 Go 客户端
// 用于：测试、压测机器人、服务间 RPC、Go 写的游戏客户端
// ============================================================

// Client 游戏客户端
type Client struct {
	conn   net.Conn
	sendCh chan *Msg
	stopCh chan struct{}
	outSeq atomic.Uint32
	codec  Codec
	xor    *XORCipher

	// 消息回调
	onMessage func(*Msg)

	// 断线回调
	onDisconnect func()

	// 等待响应的 pending map: seq → channel
	pendingMu sync.Mutex
	pending   map[uint32]chan *Msg
}

// ClientOption 客户端配置
type ClientOption func(*Client)

// WithClientCodec 设置客户端编解码器
func WithClientCodec(codec Codec) ClientOption {
	return func(c *Client) {
		c.codec = codec
	}
}

// WithOnDisconnect 设置断线回调
func WithOnDisconnect(fn func()) ClientOption {
	return func(c *Client) {
		c.onDisconnect = fn
	}
}

// WithClientXORKey 设置客户端 XOR 加密 key（必须和服务端一致）
func WithClientXORKey(key []byte) ClientOption {
	return func(c *Client) {
		c.xor = NewXORCipher(key)
	}
}

// Dial 连接服务器并完成握手
func Dial(addr string, opts ...ClientOption) (*Client, error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}

	c := &Client{
		conn:    conn,
		sendCh:  make(chan *Msg, 64),
		stopCh:  make(chan struct{}),
		codec:   DefaultCodec,
		pending: make(map[uint32]chan *Msg),
	}

	for _, opt := range opts {
		opt(c)
	}

	if err := c.handshake(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("handshake: %w", err)
	}

	return c, nil
}

// Start 启动收发循环（非阻塞）
// onMessage 会在收到服务端消息时被调用
func (c *Client) Start(onMessage func(*Msg)) {
	c.onMessage = onMessage
	go safeGo("client.writeLoop", c.writeLoop)
	go safeGo("client.readLoop", c.readLoop)
}

// Send 发送原始消息
func (c *Client) Send(msg *Msg) {
	select {
	case c.sendCh <- msg:
	case <-c.stopCh:
	}
}

// SendProto 发送编码后的消息
func (c *Client) SendProto(msgType uint16, v any) error {
	data, err := c.codec.Marshal(v)
	if err != nil {
		return err
	}
	c.Send(&Msg{Type: msgType, Data: data})
	return nil
}

// Request 发送消息并同步等待回复（阻塞，并发安全）
// 使用 respType 匹配响应消息类型
func (c *Client) Request(msg *Msg, respType uint16, timeout time.Duration) (*Msg, error) {
	respCh := make(chan *Msg, 1)

	// 预分配 seq
	seq := c.outSeq.Add(1)
	msg.Seq = seq

	// 用 respType 注册 pending
	c.pendingMu.Lock()
	c.pending[uint32(respType)] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, uint32(respType))
		c.pendingMu.Unlock()
	}()

	// 直接写（不经过 sendCh，避免 writeLoop 再次赋 seq）
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	buf := clientEncode(msg)
	if c.xor != nil && len(msg.Data) > 0 {
		c.xor.Apply(buf[MsgHeaderSize:])
	}
	if _, err := c.conn.Write(buf); err != nil {
		return nil, err
	}

	select {
	case resp, ok := <-respCh:
		if !ok {
			return nil, fmt.Errorf("client closed")
		}
		return resp, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("request timeout after %v", timeout)
	case <-c.stopCh:
		return nil, fmt.Errorf("client closed")
	}
}

// RequestProto 发送编码消息并同步等待回复
func (c *Client) RequestProto(msgType uint16, req any, respType uint16, resp any, timeout time.Duration) error {
	data, err := c.codec.Marshal(req)
	if err != nil {
		return err
	}

	reply, err := c.Request(&Msg{Type: msgType, Data: data}, respType, timeout)
	if err != nil {
		return err
	}

	return c.codec.Unmarshal(reply.Data, resp)
}

// Close 关闭客户端
func (c *Client) Close() {
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
		c.conn.Close()
		// 清空所有 pending requests
		c.pendingMu.Lock()
		for _, ch := range c.pending {
			close(ch)
		}
		c.pending = make(map[uint32]chan *Msg)
		c.pendingMu.Unlock()
		// 触发断线回调
		if c.onDisconnect != nil {
			go c.onDisconnect()
		}
	}
}

// IsClosed 是否已关闭
func (c *Client) IsClosed() bool {
	select {
	case <-c.stopCh:
		return true
	default:
		return false
	}
}

// ============================================================
// 内部实现
// ============================================================

func (c *Client) handshake() error {
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, ProtocolVersion)
	buf := clientEncode(&Msg{Type: MsgTypeHandshake, Data: body})

	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(buf); err != nil {
		return err
	}

	c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := clientDecode(c.conn)
	if err != nil {
		return err
	}
	if resp.Type != MsgTypeHandshake || len(resp.Data) < 2 {
		return fmt.Errorf("invalid handshake response")
	}

	serverVersion := binary.BigEndian.Uint16(resp.Data[:2])
	if serverVersion != ProtocolVersion {
		return fmt.Errorf("version mismatch: server=%d client=%d", serverVersion, ProtocolVersion)
	}
	return nil
}

func (c *Client) readLoop() {
	defer c.Close()
	for {
		c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		msg, err := clientDecode(c.conn)
		if err != nil {
			return
		}

		// XOR 解密 body
		if c.xor != nil && len(msg.Data) > 0 {
			c.xor.Apply(msg.Data)
		}

		// 自动回复心跳
		if msg.Type == MsgTypeHeartbeat {
			c.Send(&Msg{Type: MsgTypeHeartbeat})
			continue
		}

		// 检查是否有 pending request 在等这个消息类型
		c.pendingMu.Lock()
		ch, ok := c.pending[uint32(msg.Type)]
		if ok {
			delete(c.pending, uint32(msg.Type))
		}
		c.pendingMu.Unlock()

		if ok {
			select {
			case ch <- msg:
			default:
			}
			continue
		}

		// 否则走通用回调
		if c.onMessage != nil {
			c.onMessage(msg)
		}
	}
}

func (c *Client) writeLoop() {
	for {
		select {
		case msg := <-c.sendCh:
			msg.Seq = c.outSeq.Add(1)
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			buf := clientEncode(msg)
			if c.xor != nil && len(msg.Data) > 0 {
				c.xor.Apply(buf[MsgHeaderSize:])
			}
			if _, err := c.conn.Write(buf); err != nil {
				c.Close()
				return
			}
		case <-c.stopCh:
			return
		}
	}
}

func clientEncode(msg *Msg) []byte {
	buf := make([]byte, MsgHeaderSize+len(msg.Data))
	binary.BigEndian.PutUint16(buf[0:2], MagicNumber)
	binary.BigEndian.PutUint32(buf[2:6], uint32(len(msg.Data)))
	binary.BigEndian.PutUint16(buf[6:8], msg.Type)
	binary.BigEndian.PutUint32(buf[8:12], msg.Seq)
	copy(buf[MsgHeaderSize:], msg.Data)
	return buf
}

func clientDecode(r io.Reader) (*Msg, error) {
	header := make([]byte, MsgHeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	magic := binary.BigEndian.Uint16(header[0:2])
	if magic != MagicNumber {
		return nil, fmt.Errorf("invalid magic: 0x%04X", magic)
	}
	bodyLen := binary.BigEndian.Uint32(header[2:6])
	msgType := binary.BigEndian.Uint16(header[6:8])
	seq := binary.BigEndian.Uint32(header[8:12])
	var payload []byte
	if bodyLen > 0 {
		payload = make([]byte, bodyLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, err
		}
	}
	return &Msg{Type: msgType, Seq: seq, Data: payload}, nil
}

// UnmarshalData 解码消息 Data 到目标结构体
func (c *Client) UnmarshalData(msg *Msg, v any) error {
	return json.Unmarshal(msg.Data, v)
}
