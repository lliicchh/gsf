package network

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================
// Handler 接口
// 业务层实现这个接口，网络层只管调用
// ============================================================

type Handler interface {
	OnClientConnect(c *Conn)
	OnClientDisconnect(c *Conn)
	OnClientMessage(c *Conn, msg *Msg)
}

type Server struct {
	listener net.Listener
	handler  Handler
	mu       sync.RWMutex
	conns    map[uint64]*Conn

	heartbeatInterval time.Duration
	heartbeatTimeout  time.Duration

	stopCh chan struct{}
	nextID uint64
}

func NewServer(addr string, handler Handler) (*Server, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	return &Server{
		listener:          listener,
		handler:           handler,
		conns:             make(map[uint64]*Conn),
		heartbeatInterval: 10 * time.Second,
		heartbeatTimeout:  30 * time.Second,
		stopCh:            make(chan struct{}),
	}, nil
}

func (s *Server) Start() error {
	go s.heartbeatLoop()

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stopCh:
				return nil
			default:
				continue
			}
		}
		go s.accept(conn)
	}
}

func (s *Server) Stop() {
	close(s.stopCh)
	s.listener.Close()
}

func (s *Server) heartbeatLoop() {
	ticker := time.NewTicker(s.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			deadline := time.Now().Add(-s.heartbeatTimeout).UnixNano()
			for _, conn := range s.conns {
				if conn.lastActive.Load() < deadline {
					conn.Close()
				}
			}
		case <-s.stopCh:
			return
		}
	}
}

func (s *Server) Broadcast(msg *Msg) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, conn := range s.conns {
		conn.Send(msg)
	}
}

func (s *Server) removeConn(c *Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c.id)
}

func (s *Server) accept(conn net.Conn) {
	id := atomic.AddUint64(&s.nextID, 1)
	c := NewConn(id, conn, s)

	s.mu.Lock()
	s.conns[id] = c
	s.mu.Unlock()

	s.handler.OnClientConnect(c)

	go c.writeLoop()
	go c.readLoop(s.handler)
}
