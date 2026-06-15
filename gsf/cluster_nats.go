package gsf

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"

	"github.com/nats-io/nats.go"
)

const clusterSubject = "game.cluster"

// ============================================================
// NATS PubSub Transport（广播/房间消息）
// ============================================================

type NatsPubSub struct {
	nc    *nats.Conn
	inbox chan *ClusterMsg
	sub   *nats.Subscription
}

func NewNatsPubSub(natsURL string) (*NatsPubSub, error) {
	nc, err := nats.Connect(natsURL)
	if err != nil {
		return nil, err
	}

	t := &NatsPubSub{
		nc:    nc,
		inbox: make(chan *ClusterMsg, 1024),
	}

	sub, err := nc.Subscribe(clusterSubject, func(m *nats.Msg) {
		var cmsg ClusterMsg
		if json.Unmarshal(m.Data, &cmsg) == nil {
			select {
			case t.inbox <- &cmsg:
			default:
			}
		}
	})
	if err != nil {
		nc.Close()
		return nil, err
	}
	t.sub = sub
	return t, nil
}

func (t *NatsPubSub) Publish(msg *ClusterMsg) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return t.nc.Publish(clusterSubject, data)
}

func (t *NatsPubSub) Subscribe() <-chan *ClusterMsg {
	return t.inbox
}

func (t *NatsPubSub) Close() error {
	t.sub.Unsubscribe()
	t.nc.Close()
	return nil
}

// ============================================================
// TCP Peer Transport（节点间直连，点对点低延迟）
// ============================================================

type TCPPeerTransport struct {
	listenAddr string
	listener   net.Listener
	inbox      chan *ClusterMsg

	// 连接池：nodeID → conn
	mu    sync.RWMutex
	peers map[string]net.Conn

	// 节点地址映射：nodeID → "host:port"
	addrMap sync.Map
}

func NewTCPPeerTransport(listenAddr string) (*TCPPeerTransport, error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}

	t := &TCPPeerTransport{
		listenAddr: listenAddr,
		listener:   ln,
		inbox:      make(chan *ClusterMsg, 1024),
		peers:      make(map[string]net.Conn),
	}

	go safeGo("peer.acceptLoop", t.acceptLoop)
	return t, nil
}

// RegisterPeer 注册对端节点地址（节点发现后调用）
func (t *TCPPeerTransport) RegisterPeer(nodeID, addr string) {
	t.addrMap.Store(nodeID, addr)
}

func (t *TCPPeerTransport) Send(targetNode string, msg *ClusterMsg) error {
	conn, err := t.getOrConnect(targetNode)
	if err != nil {
		return err
	}

	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	// 简单协议：4字节长度 + JSON body
	lenBuf := make([]byte, 4)
	lenBuf[0] = byte(len(data) >> 24)
	lenBuf[1] = byte(len(data) >> 16)
	lenBuf[2] = byte(len(data) >> 8)
	lenBuf[3] = byte(len(data))

	if _, err := conn.Write(lenBuf); err != nil {
		t.RemovePeer(targetNode)
		return err
	}
	if _, err := conn.Write(data); err != nil {
		t.RemovePeer(targetNode)
		return err
	}
	return nil
}

func (t *TCPPeerTransport) Receive() <-chan *ClusterMsg {
	return t.inbox
}

func (t *TCPPeerTransport) Close() error {
	t.listener.Close()
	t.mu.Lock()
	for _, conn := range t.peers {
		conn.Close()
	}
	t.mu.Unlock()
	return nil
}

func (t *TCPPeerTransport) ListenAddr() string {
	return t.listener.Addr().String()
}

func (t *TCPPeerTransport) getOrConnect(nodeID string) (net.Conn, error) {
	t.mu.RLock()
	conn, ok := t.peers[nodeID]
	t.mu.RUnlock()
	if ok {
		return conn, nil
	}

	// 查找地址
	addrVal, ok := t.addrMap.Load(nodeID)
	if !ok {
		return nil, fmt.Errorf("peer %s address unknown", nodeID)
	}
	addr := addrVal.(string)

	// 建连
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}

	t.mu.Lock()
	t.peers[nodeID] = conn
	t.mu.Unlock()

	return conn, nil
}

// RemovePeer 移除对端节点连接
func (t *TCPPeerTransport) RemovePeer(nodeID string) {
	t.mu.Lock()
	if conn, ok := t.peers[nodeID]; ok {
		conn.Close()
		delete(t.peers, nodeID)
	}
	t.mu.Unlock()
}

func (t *TCPPeerTransport) acceptLoop() {
	for {
		conn, err := t.listener.Accept()
		if err != nil {
			return
		}
		go t.handlePeerConn(conn)
	}
}

func (t *TCPPeerTransport) handlePeerConn(conn net.Conn) {
	defer conn.Close()
	lenBuf := make([]byte, 4)

	for {
		if _, err := io.ReadFull(conn, lenBuf); err != nil {
			return
		}
		msgLen := int(lenBuf[0])<<24 | int(lenBuf[1])<<16 | int(lenBuf[2])<<8 | int(lenBuf[3])
		if msgLen <= 0 || msgLen > 1024*1024 {
			return
		}

		data := make([]byte, msgLen)
		if _, err := io.ReadFull(conn, data); err != nil {
			return
		}

		var cmsg ClusterMsg
		if json.Unmarshal(data, &cmsg) == nil {
			select {
			case t.inbox <- &cmsg:
			default:
			}
		}
	}
}

// ============================================================
// 内存版 NodeRegistry（演示用，真实项目用 Redis/etcd）
// ============================================================

type MemRegistry struct {
	mu       sync.RWMutex
	sessions map[uint64]string // sessionID → nodeID
	nodes    map[string]string // nodeID → addr
}

func NewMemRegistry() *MemRegistry {
	return &MemRegistry{
		sessions: make(map[uint64]string),
		nodes:    make(map[string]string),
	}
}

func (r *MemRegistry) Register(nodeID, addr string) error {
	r.mu.Lock()
	r.nodes[nodeID] = addr
	r.mu.Unlock()
	Logger.Info("node registered", slog.String("node_id", nodeID), slog.String("addr", addr))
	return nil
}

func (r *MemRegistry) Deregister(nodeID string) error {
	r.mu.Lock()
	delete(r.nodes, nodeID)
	r.mu.Unlock()
	return nil
}

func (r *MemRegistry) Lookup(sessionID uint64) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sessions[sessionID]
}

func (r *MemRegistry) Bind(sessionID uint64, nodeID string) {
	r.mu.Lock()
	r.sessions[sessionID] = nodeID
	r.mu.Unlock()
}

func (r *MemRegistry) Unbind(sessionID uint64) {
	r.mu.Lock()
	delete(r.sessions, sessionID)
	r.mu.Unlock()
}

func (r *MemRegistry) Nodes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	nodes := make([]string, 0, len(r.nodes))
	for id := range r.nodes {
		nodes = append(nodes, id)
	}
	return nodes
}
