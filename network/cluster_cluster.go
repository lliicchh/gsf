package network

import (
	"encoding/binary"
	"log/slog"
)

// ============================================================
// 混合模式集群
// - 点对点消息 → 节点直连（低延迟）
// - 广播/房间消息 → PubSub（NATS 等）
// - 节点发现 → 通过 PubSub announce
// ============================================================

// ClusterMsg 跨节点转发的消息
type ClusterMsg struct {
	TargetType ClusterTargetType `json:"target_type"`
	TargetID   string            `json:"target_id,omitempty"`
	SourceNode string            `json:"source_node"`
	Msg        *Msg              `json:"msg"`
}

// ClusterTargetType 消息目标类型
type ClusterTargetType uint8

const (
	ClusterTargetSession   ClusterTargetType = 1 // 点对点（走直连）
	ClusterTargetBroadcast ClusterTargetType = 2 // 广播（走 PubSub）
	ClusterTargetRoom      ClusterTargetType = 3 // 房间（走 PubSub）
)

// ============================================================
// 传输层接口（拆为两个：直连 + PubSub）
// ============================================================

// PeerTransport 节点间直连传输（用于点对点低延迟通信）
type PeerTransport interface {
	// Send 直接发送消息给目标节点
	Send(targetNode string, msg *ClusterMsg) error

	// Receive 接收其他节点直连发来的消息
	Receive() <-chan *ClusterMsg

	// Close 关闭
	Close() error
}

// PubSubTransport 发布订阅传输（用于广播和房间消息）
type PubSubTransport interface {
	// Publish 发布消息到主题
	Publish(msg *ClusterMsg) error

	// Subscribe 订阅消息
	Subscribe() <-chan *ClusterMsg

	// Close 关闭
	Close() error
}

// NodeRegistry 节点注册/发现
type NodeRegistry interface {
	// Register 注册当前节点
	Register(nodeID string, addr string) error

	// Deregister 注销
	Deregister(nodeID string) error

	// Lookup 查找 session 所在节点
	// 返回节点 ID（空字符串表示未找到）
	Lookup(sessionID uint64) string

	// Bind 绑定 session 到当前节点
	Bind(sessionID uint64, nodeID string)

	// Unbind 解绑
	Unbind(sessionID uint64)

	// Nodes 获取所有在线节点
	Nodes() []string
}

// ============================================================
// Cluster 混合模式集群管理器
// ============================================================

// Cluster 集群管理器
type Cluster struct {
	nodeID   string
	server   *Server
	peer     PeerTransport   // 节点直连（点对点）
	pubsub   PubSubTransport // 发布订阅（广播/房间）
	registry NodeRegistry    // 节点/session 注册表
	stopCh   chan struct{}
}

// ClusterConfig 集群配置
type ClusterConfig struct {
	NodeID   string
	Peer     PeerTransport
	PubSub   PubSubTransport
	Registry NodeRegistry
}

// NewCluster 创建混合模式集群
func NewCluster(cfg ClusterConfig, server *Server) *Cluster {
	return &Cluster{
		nodeID:   cfg.NodeID,
		server:   server,
		peer:     cfg.Peer,
		pubsub:   cfg.PubSub,
		registry: cfg.Registry,
		stopCh:   make(chan struct{}),
	}
}

// Start 启动集群
func (c *Cluster) Start() {
	// 接收直连消息
	if c.peer != nil {
		go c.peerReceiveLoop()
	}
	// 接收 PubSub 消息
	if c.pubsub != nil {
		go c.pubsubReceiveLoop()
	}

	Logger.Info("cluster started",
		slog.String("node_id", c.nodeID),
		slog.Bool("peer_transport", c.peer != nil),
		slog.Bool("pubsub_transport", c.pubsub != nil),
	)
}

// Stop 停止集群
func (c *Cluster) Stop() {
	close(c.stopCh)
	if c.peer != nil {
		c.peer.Close()
	}
	if c.pubsub != nil {
		c.pubsub.Close()
	}
	if c.registry != nil {
		c.registry.Deregister(c.nodeID)
	}
}

// NodeID 获取当前节点 ID
func (c *Cluster) NodeID() string {
	return c.nodeID
}

// BindSession 绑定 session 到当前节点（登录时调用）
func (c *Cluster) BindSession(sessionID uint64) {
	if c.registry != nil {
		c.registry.Bind(sessionID, c.nodeID)
	}
}

// UnbindSession 解绑 session（下线时调用）
func (c *Cluster) UnbindSession(sessionID uint64) {
	if c.registry != nil {
		c.registry.Unbind(sessionID)
	}
}

// SendToSession 发送消息给指定 session
// 路由策略：本地 → 直连目标节点 → 降级 PubSub 广播
func (c *Cluster) SendToSession(sessionID uint64, msg *Msg) error {
	// 1. 先查本地
	if s := c.server.GetSession(sessionID); s != nil {
		s.Send(msg)
		return nil
	}

	cmsg := &ClusterMsg{
		TargetType: ClusterTargetSession,
		TargetID:   encodeUint64(sessionID),
		SourceNode: c.nodeID,
		Msg:        msg,
	}

	// 2. 通过注册表查找目标节点，直连发送
	if c.registry != nil && c.peer != nil {
		targetNode := c.registry.Lookup(sessionID)
		if targetNode != "" && targetNode != c.nodeID {
			Logger.Debug("cluster: direct send to peer",
				slog.String("target_node", targetNode),
				slog.Uint64("session_id", sessionID),
			)
			return c.peer.Send(targetNode, cmsg)
		}
	}

	// 3. 降级：找不到目标节点，走 PubSub 广播让所有节点检查
	if c.pubsub != nil {
		return c.pubsub.Publish(cmsg)
	}

	return nil
}

// Broadcast 广播消息到所有节点的所有 session（走 PubSub）
func (c *Cluster) Broadcast(msg *Msg) error {
	// 本地先广播
	c.server.Broadcast(msg)

	if c.pubsub == nil {
		return nil
	}

	return c.pubsub.Publish(&ClusterMsg{
		TargetType: ClusterTargetBroadcast,
		SourceNode: c.nodeID,
		Msg:        msg,
	})
}

// SendToRoom 发送消息到房间（走 PubSub）
func (c *Cluster) SendToRoom(roomID string, msg *Msg) error {
	if c.pubsub == nil {
		return nil
	}

	return c.pubsub.Publish(&ClusterMsg{
		TargetType: ClusterTargetRoom,
		TargetID:   roomID,
		SourceNode: c.nodeID,
		Msg:        msg,
	})
}

// ============================================================
// 内部：接收循环
// ============================================================

func (c *Cluster) peerReceiveLoop() {
	ch := c.peer.Receive()
	for {
		select {
		case <-c.stopCh:
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			c.handleClusterMsg(msg)
		}
	}
}

func (c *Cluster) pubsubReceiveLoop() {
	ch := c.pubsub.Subscribe()
	for {
		select {
		case <-c.stopCh:
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			c.handleClusterMsg(msg)
		}
	}
}

func (c *Cluster) handleClusterMsg(cmsg *ClusterMsg) {
	// 忽略自己发的
	if cmsg.SourceNode == c.nodeID {
		return
	}

	switch cmsg.TargetType {
	case ClusterTargetSession:
		sessionID := decodeUint64(cmsg.TargetID)
		if s := c.server.GetSession(sessionID); s != nil {
			s.Send(cmsg.Msg)
		}

	case ClusterTargetBroadcast:
		c.server.Broadcast(cmsg.Msg)

	case ClusterTargetRoom:
		if c.server.hooks.OnClusterRoomMsg != nil {
			c.server.hooks.OnClusterRoomMsg(cmsg.TargetID, cmsg.Msg)
		}
	}
}

// ============================================================
// 工具
// ============================================================

func encodeUint64(v uint64) string {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, v)
	return string(buf)
}

func decodeUint64(s string) uint64 {
	if len(s) < 8 {
		return 0
	}
	return binary.BigEndian.Uint64([]byte(s))
}
