package network

import (
	"encoding/binary"
	"log/slog"
)

// ============================================================
// 跨节点消息转发接口
// 框架定义抽象接口，业务层选择具体实现（Redis Pub/Sub、NATS、gRPC 等）
// ============================================================

// ClusterMsg 跨节点转发的消息
type ClusterMsg struct {
	// 目标类型
	TargetType ClusterTargetType
	// 目标 ID（SessionID / RoomID / 广播则为空）
	TargetID string
	// 来源节点 ID
	SourceNode string
	// 原始消息
	Msg *Msg
}

// ClusterTargetType 消息目标类型
type ClusterTargetType uint8

const (
	ClusterTargetSession   ClusterTargetType = 1 // 发给某个 session
	ClusterTargetBroadcast ClusterTargetType = 2 // 广播给所有节点
	ClusterTargetRoom      ClusterTargetType = 3 // 发给某个房间（由业务层路由）
)

// ClusterTransport 跨节点通信传输层接口
// 业务层实现此接口，接入 Redis / NATS / gRPC 等
type ClusterTransport interface {
	// Publish 发布消息到集群
	Publish(msg *ClusterMsg) error

	// Subscribe 订阅集群消息，返回的 channel 将收到其他节点发来的消息
	Subscribe() <-chan *ClusterMsg

	// NodeID 当前节点标识
	NodeID() string

	// Close 关闭传输层
	Close() error
}

// Cluster 集群管理器
// 挂载到 Server 上，自动处理跨节点消息路由
type Cluster struct {
	transport ClusterTransport
	server    *Server
	stopCh    chan struct{}
}

// NewCluster 创建集群管理器
func NewCluster(transport ClusterTransport, server *Server) *Cluster {
	return &Cluster{
		transport: transport,
		server:    server,
		stopCh:    make(chan struct{}),
	}
}

// Start 启动集群消息接收循环
func (c *Cluster) Start() {
	go c.receiveLoop()
	Logger.Info("cluster started",
		slog.String("node_id", c.transport.NodeID()),
	)
}

// Stop 停止集群
func (c *Cluster) Stop() {
	close(c.stopCh)
	c.transport.Close()
}

// SendToSession 发送消息到某个 session（可能在其他节点）
func (c *Cluster) SendToSession(sessionID uint64, msg *Msg) error {
	// 先尝试本地
	if s := c.server.GetSession(sessionID); s != nil {
		s.Send(msg)
		return nil
	}

	// 不在本地，转发到集群
	return c.transport.Publish(&ClusterMsg{
		TargetType: ClusterTargetSession,
		TargetID:   encodeUint64(sessionID),
		SourceNode: c.transport.NodeID(),
		Msg:        msg,
	})
}

// Broadcast 广播消息到所有节点的所有 session
func (c *Cluster) Broadcast(msg *Msg) error {
	// 本地广播
	c.server.Broadcast(msg)

	// 转发到其他节点
	return c.transport.Publish(&ClusterMsg{
		TargetType: ClusterTargetBroadcast,
		SourceNode: c.transport.NodeID(),
		Msg:        msg,
	})
}

// SendToRoom 发送消息到某个房间（可能分布在多个节点）
func (c *Cluster) SendToRoom(roomID string, msg *Msg) error {
	return c.transport.Publish(&ClusterMsg{
		TargetType: ClusterTargetRoom,
		TargetID:   roomID,
		SourceNode: c.transport.NodeID(),
		Msg:        msg,
	})
}

// receiveLoop 接收其他节点发来的消息
func (c *Cluster) receiveLoop() {
	ch := c.transport.Subscribe()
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

// handleClusterMsg 处理收到的集群消息
func (c *Cluster) handleClusterMsg(cmsg *ClusterMsg) {
	// 忽略自己发的消息
	if cmsg.SourceNode == c.transport.NodeID() {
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
		// 房间消息由业务层通过 hook 处理
		// 这里通过 OnClusterRoomMsg hook 回调
		if c.server.hooks.OnClusterRoomMsg != nil {
			c.server.hooks.OnClusterRoomMsg(cmsg.TargetID, cmsg.Msg)
		}
	}
}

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
