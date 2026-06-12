package network

import (
	"net"
	"sync"
	"sync/atomic"
)

// 每个连接两个 goroutine

type ClientState int32

const (
	StateConnect ClientState = iota
	StateDisconnect
)

type Client struct {
	id   uint64
	conn *net.Conn
	srv  *Server

	out struct {
		nb  [][]byte
		mu  sync.Mutex
		fsp int
	}

	flushCh chan struct{}

	lastPing atomic.Int64

	state atomic.Int32

	roomID atomic.Uint64

	onMessage func(c *Client, msg *Msg)

	onClose func(c *Client)
}
