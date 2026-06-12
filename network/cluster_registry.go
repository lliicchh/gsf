package network

// ============================================================
// CombinedRegistry — 组合 etcd（节点发现）+ Redis（session 路由）
// 实现 NodeRegistry 接口
// ============================================================

type CombinedRegistry struct {
	etcd  *EtcdNodeRegistry
	redis *RedisSessionRegistry
}

func NewCombinedRegistry(etcdEndpoints []string, redisAddr string) (*CombinedRegistry, error) {
	etcdReg, err := NewEtcdNodeRegistry(etcdEndpoints)
	if err != nil {
		return nil, err
	}

	redisReg := NewRedisSessionRegistry(redisAddr)

	return &CombinedRegistry{
		etcd:  etcdReg,
		redis: redisReg,
	}, nil
}

// --- 节点管理（etcd）---

func (c *CombinedRegistry) Register(nodeID string, addr string) error {
	return c.etcd.Register(nodeID, addr)
}

func (c *CombinedRegistry) Deregister(nodeID string) error {
	return c.etcd.Deregister(nodeID)
}

func (c *CombinedRegistry) Nodes() []string {
	return c.etcd.Nodes()
}

// --- Session 路由（Redis）---

func (c *CombinedRegistry) Lookup(sessionID uint64) string {
	return c.redis.Lookup(sessionID)
}

func (c *CombinedRegistry) Bind(sessionID uint64, nodeID string) {
	c.redis.Bind(sessionID, nodeID)
}

func (c *CombinedRegistry) Unbind(sessionID uint64) {
	c.redis.Unbind(sessionID)
}

// --- 额外能力 ---

// Etcd 获取 etcd 注册中心（用于设置回调、获取节点信息等）
func (c *CombinedRegistry) Etcd() *EtcdNodeRegistry {
	return c.etcd
}

// Close 关闭
func (c *CombinedRegistry) Close() {
	c.etcd.Close()
	c.redis.Close()
}

// 确保实现接口
var _ NodeRegistry = (*CombinedRegistry)(nil)
