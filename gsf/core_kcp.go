package gsf

import (
	"log/slog"
	"net"

	kcp "github.com/xtaci/kcp-go/v5"
)

// ============================================================
// KCP 传输层
// 适用于射击类、格斗类等对延迟敏感的游戏
// 底层 UDP，可靠传输，低延迟
//
// 使用: server.StartKCP(":9500")
// ============================================================

// StartKCP 在指定地址启动 KCP/UDP 服务（非阻塞）
// 与 TCP 共享 router、session 管理和 metrics
func (s *Server) StartKCP(addr string) error {
	listener, err := kcp.ListenWithOptions(addr, nil, 0, 0)
	if err != nil {
		return err
	}

	go safeGo("kcp.acceptLoop", func() {
		Logger.Info("kcp server started", slog.String("addr", addr))
		for {
			conn, err := listener.AcceptKCP()
			if err != nil {
				select {
				case <-s.stopCh:
					return
				default:
					continue
				}
			}

			if s.closing.Load() {
				conn.Close()
				continue
			}
			if s.SessionCount() >= s.opts.MaxConnections {
				conn.Close()
				continue
			}

			// KCP 优化参数
			conn.SetStreamMode(true)
			conn.SetWriteDelay(false)
			conn.SetNoDelay(1, 10, 2, 1) // 极速模式

			go safeGo("kcp.accept", func() { s.acceptKCP(conn) })
		}
	})

	return nil
}

func (s *Server) acceptKCP(conn net.Conn) {
	// KCP 连接走和 TCP 相同的流程
	id := s.nextID.Add(1)
	c := newConn(id, conn, s)

	s.metrics.ConnectionsTotal.Add(1)
	s.metrics.ConnectionsCurrent.Add(1)

	if err := c.handshake(s.opts); err != nil {
		Logger.Warn("kcp handshake failed",
			slog.Uint64("conn_id", id),
			slog.String("error", err.Error()),
		)
		c.Close()
		return
	}

	session := newSession(id, c, s, s.opts)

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

	session.startDispatcher()
	go safeGo("kcp.writeLoop", func() { c.writeLoop(s.opts) })
	c.readLoop(session, s.opts)
}
