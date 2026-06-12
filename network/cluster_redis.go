package network

import (
	"context"
	"fmt"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// ============================================================
// RedisSessionRegistry — 用 Redis 做 session→node 映射
// 高频读写（玩家上下线），Redis 轻松应对
// ============================================================

const redisSessionKey = "game:session:node" // HASH: sessionID → nodeID

type RedisSessionRegistry struct {
	rdb *redis.Client
}

func NewRedisSessionRegistry(addr string) *RedisSessionRegistry {
	rdb := redis.NewClient(&redis.Options{
		Addr: addr,
	})
	return &RedisSessionRegistry{rdb: rdb}
}

// Bind 玩家上线，绑定 session 到节点
func (r *RedisSessionRegistry) Bind(sessionID uint64, nodeID string) {
	ctx := context.Background()
	r.rdb.HSet(ctx, redisSessionKey, strconv.FormatUint(sessionID, 10), nodeID)
}

// Unbind 玩家下线，解绑
func (r *RedisSessionRegistry) Unbind(sessionID uint64) {
	ctx := context.Background()
	r.rdb.HDel(ctx, redisSessionKey, strconv.FormatUint(sessionID, 10))
}

// Lookup 查找 session 在哪个节点
func (r *RedisSessionRegistry) Lookup(sessionID uint64) string {
	ctx := context.Background()
	val, err := r.rdb.HGet(ctx, redisSessionKey, strconv.FormatUint(sessionID, 10)).Result()
	if err != nil {
		return ""
	}
	return val
}

// --- 以下方法由 EtcdNodeRegistry 负责，这里不实现 ---

func (r *RedisSessionRegistry) Register(nodeID string, addr string) error {
	return fmt.Errorf("use EtcdNodeRegistry for node registration")
}

func (r *RedisSessionRegistry) Deregister(nodeID string) error { return nil }

func (r *RedisSessionRegistry) Nodes() []string { return nil }

func (r *RedisSessionRegistry) Close() {
	r.rdb.Close()
}
