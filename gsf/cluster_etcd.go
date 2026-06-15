package gsf

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// ============================================================
// EtcdNodeRegistry — 用 etcd 做节点注册/发现
// 节点上线时注册，挂了 lease 自动剔除
// Watch 机制实时感知节点变化
// ============================================================

const (
	etcdNodePrefix = "/game/nodes/"
	etcdLeaseTTL   = 10 // 秒
)

// NodeInfo 节点信息
type NodeInfo struct {
	NodeID   string `json:"node_id"`
	PeerAddr string `json:"peer_addr"` // TCP 直连地址
	GameAddr string `json:"game_addr"` // 客户端连接地址
}

type EtcdNodeRegistry struct {
	client  *clientv3.Client
	leaseID clientv3.LeaseID

	mu    sync.RWMutex
	nodes map[string]*NodeInfo // nodeID → info

	// 节点变化回调
	onNodeJoin  func(info *NodeInfo)
	onNodeLeave func(nodeID string)

	cancelFunc context.CancelFunc
}

func NewEtcdNodeRegistry(endpoints []string) (*EtcdNodeRegistry, error) {
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("etcd connect: %w", err)
	}

	r := &EtcdNodeRegistry{
		client: client,
		nodes:  make(map[string]*NodeInfo),
	}

	return r, nil
}

// SetCallbacks 设置节点变化回调（用于自动更新 PeerTransport 连接）
func (r *EtcdNodeRegistry) SetCallbacks(onJoin func(*NodeInfo), onLeave func(string)) {
	r.onNodeJoin = onJoin
	r.onNodeLeave = onLeave
}

// Register 注册当前节点（带 lease 自动续期）
func (r *EtcdNodeRegistry) Register(nodeID string, addr string) error {
	ctx := context.Background()

	// 创建 lease
	lease, err := r.client.Grant(ctx, etcdLeaseTTL)
	if err != nil {
		return fmt.Errorf("etcd grant lease: %w", err)
	}
	r.leaseID = lease.ID

	// KeepAlive 自动续期
	keepAliveCh, err := r.client.KeepAlive(ctx, lease.ID)
	if err != nil {
		return fmt.Errorf("etcd keepalive: %w", err)
	}
	go safeGo("etcd.keepAlive", func() {
		for range keepAliveCh {
		}
	})

	// 写入节点信息
	info := &NodeInfo{
		NodeID:   nodeID,
		PeerAddr: addr,
	}
	data, _ := json.Marshal(info)
	key := etcdNodePrefix + nodeID
	_, err = r.client.Put(ctx, key, string(data), clientv3.WithLease(lease.ID))
	if err != nil {
		return fmt.Errorf("etcd put: %w", err)
	}

	// 加载已有节点
	r.loadExistingNodes()

	// 启动 watch
	watchCtx, cancel := context.WithCancel(ctx)
	r.cancelFunc = cancel
	go safeGo("etcd.watchNodes", func() { r.watchNodes(watchCtx) })

	Logger.Info("etcd: node registered",
		slog.String("node_id", nodeID),
		slog.String("addr", addr),
	)
	return nil
}

// Deregister 注销节点
func (r *EtcdNodeRegistry) Deregister(nodeID string) error {
	if r.cancelFunc != nil {
		r.cancelFunc()
	}
	ctx := context.Background()
	r.client.Delete(ctx, etcdNodePrefix+nodeID)
	if r.leaseID != 0 {
		r.client.Revoke(ctx, r.leaseID)
	}
	return nil
}

// Lookup session 路由（这里不实现，交给 Redis）
func (r *EtcdNodeRegistry) Lookup(sessionID uint64) string {
	return "" // etcd 不负责 session 路由
}

// Bind / Unbind 不实现（交给 RedisSessionRegistry）
func (r *EtcdNodeRegistry) Bind(sessionID uint64, nodeID string) {}
func (r *EtcdNodeRegistry) Unbind(sessionID uint64)              {}

// Nodes 获取所有在线节点 ID
func (r *EtcdNodeRegistry) Nodes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.nodes))
	for id := range r.nodes {
		ids = append(ids, id)
	}
	return ids
}

// GetNode 获取节点信息
func (r *EtcdNodeRegistry) GetNode(nodeID string) *NodeInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.nodes[nodeID]
}

func (r *EtcdNodeRegistry) loadExistingNodes() {
	ctx := context.Background()
	resp, err := r.client.Get(ctx, etcdNodePrefix, clientv3.WithPrefix())
	if err != nil {
		return
	}
	r.mu.Lock()
	for _, kv := range resp.Kvs {
		var info NodeInfo
		if json.Unmarshal(kv.Value, &info) == nil {
			r.nodes[info.NodeID] = &info
		}
	}
	r.mu.Unlock()
}

func (r *EtcdNodeRegistry) watchNodes(ctx context.Context) {
	watchCh := r.client.Watch(ctx, etcdNodePrefix, clientv3.WithPrefix())
	for watchResp := range watchCh {
		for _, event := range watchResp.Events {
			switch event.Type {
			case clientv3.EventTypePut:
				var info NodeInfo
				if json.Unmarshal(event.Kv.Value, &info) == nil {
					r.mu.Lock()
					r.nodes[info.NodeID] = &info
					r.mu.Unlock()
					Logger.Info("etcd: node joined",
						slog.String("node_id", info.NodeID),
						slog.String("peer_addr", info.PeerAddr),
					)
					if r.onNodeJoin != nil {
						r.onNodeJoin(&info)
					}
				}
			case clientv3.EventTypeDelete:
				// key: /game/nodes/node-1 → 提取 nodeID
				key := string(event.Kv.Key)
				nodeID := key[len(etcdNodePrefix):]
				r.mu.Lock()
				delete(r.nodes, nodeID)
				r.mu.Unlock()
				Logger.Info("etcd: node left",
					slog.String("node_id", nodeID),
				)
				if r.onNodeLeave != nil {
					r.onNodeLeave(nodeID)
				}
			}
		}
	}
}

func (r *EtcdNodeRegistry) Close() {
	if r.cancelFunc != nil {
		r.cancelFunc()
	}
	r.client.Close()
}
