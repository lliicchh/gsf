package network

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type Conn struct {
	id   uint64
	conn net.Conn
	srv  *Server

	// 出栈缓冲区
	out struct {
		mu  sync.RWMutex
		nb  [][]byte
		fsp int
	}

	// 通知 writeloop
	flushCh chan struct{}

	// 最后活跃时间 用于心跳检测
	lastActive atomic.Int64

	// 保证关闭只执行一次
	closeOnce sync.Once

	// 关闭信号
	closeCh chan struct{}
}

func NewConn(id uint64, conn net.Conn, srv *Server) *Conn {
	return &Conn{
		id:      atomic.AddUint64(&srv.nextID, 1),
		conn:    conn,
		srv:     srv,
		flushCh: make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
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

// Send 投递消息到出站缓冲区，非阻塞
func (c *Conn) Send(msg *Msg) {
	select {
	case <-c.closeCh:
		return
	default:
	}

	buf := encodeMsg(msg)

	c.out.mu.Lock()
	c.out.nb = append(c.out.nb, buf)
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

func (c *Conn) Close() {
	c.closeOnce.Do(func() {
		close(c.closeCh)
		c.conn.Close()
	})
}

func (c *Conn) readLoop(h Handler) {
	defer func() {
		c.Close()
		c.srv.removeConn(c)
		h.OnClientDisconnect(c)
	}()

	header := make([]byte, MsgHeaderSize)

	for {
		if err := c.conn.SetReadDeadline(time.Now().Add(60 * time.Second)); err != nil {
			return
		}

		if _, err := io.ReadFull(c.conn, header); err != nil {
			return
		}

		bodyLen := binary.BigEndian.Uint32(header[:LengthFieldLength])
		msgType := binary.BigEndian.Uint16(header[LengthFieldLength:MsgHeaderSize])

		if bodyLen > MaxMsgSize {
			return
		}

		var payLoad []byte
		if bodyLen > 0 {
			payLoad = make([]byte, bodyLen)
			if _, err := io.ReadFull(c.conn, payLoad); err != nil {
				return
			}
		}

		c.lastActive.Store(time.Now().UnixNano())
		h.OnClientMessage(c, &Msg{
			Type: msgType,
			Data: payLoad,
		})
	}
}

// 把缓冲区的数据写入tcp
func (c *Conn) writeLoop() {
	defer c.Close()

	for {
		select {
		case _, ok := <-c.closeCh:
			if !ok {
				return
			}
		case <-c.flushCh:
			return
		}

		c.out.mu.Lock()
		nb := c.out.nb
		c.out.nb = nil
		c.out.fsp = 0
		c.out.mu.Unlock()

		if err := c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}

		for _, buf := range nb {
			if _, err := c.conn.Write(buf); err != nil {
				return
			}
		}
	}
}
