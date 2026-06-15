package gsf

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ============================================================
// Redis 持久化存储
//
// 提供玩家数据、房间状态的 Redis 存取层
// 设计原则:
//   - 热数据放 Redis（在线玩家状态、房间信息、匹配队列）
//   - 接口抽象，业务层不直接依赖 redis client
//   - 支持 TTL 自动过期（离线玩家数据自动清理）
// ============================================================

// RedisStore 通用 Redis 存储
type RedisStore struct {
	rdb *redis.Client
}

// RedisStoreConfig Redis 连接配置
type RedisStoreConfig struct {
	Addr         string        `yaml:"addr"`
	Password     string        `yaml:"password"`
	DB           int           `yaml:"db"`
	PoolSize     int           `yaml:"pool_size"`
	MinIdleConns int           `yaml:"min_idle_conns"`
	DialTimeout  time.Duration `yaml:"dial_timeout"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

// DefaultRedisStoreConfig 默认配置
func DefaultRedisStoreConfig(addr string) RedisStoreConfig {
	return RedisStoreConfig{
		Addr:         addr,
		PoolSize:     50,
		MinIdleConns: 10,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	}
}

// NewRedisStore 创建 Redis 存储实例（使用默认配置）
func NewRedisStore(addr string) (*RedisStore, error) {
	return NewRedisStoreWithConfig(DefaultRedisStoreConfig(addr))
}

// NewRedisStoreWithConfig 使用自定义配置创建 Redis 存储实例
func NewRedisStoreWithConfig(cfg RedisStoreConfig) (*RedisStore, error) {
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = 50
	}
	if cfg.MinIdleConns <= 0 {
		cfg.MinIdleConns = 10
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 3 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 2 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 2 * time.Second
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		PoolSize:     cfg.PoolSize,
		MinIdleConns: cfg.MinIdleConns,
		DialTimeout:  cfg.DialTimeout,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	})

	ctx, cancel := context.WithTimeout(context.Background(), cfg.DialTimeout)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		rdb.Close()
		return nil, fmt.Errorf("redis ping failed: %w", err)
	}

	return &RedisStore{rdb: rdb}, nil
}

// Client 获取底层 redis client（用于高级操作）
func (s *RedisStore) Client() *redis.Client {
	return s.rdb
}

// Close 关闭连接
func (s *RedisStore) Close() error {
	return s.rdb.Close()
}

// ============================================================
// 玩家数据存储
// Key 格式: player:{uid}
// ============================================================

const playerKeyPrefix = "player:"

// PlayerData 玩家持久化数据
type PlayerData struct {
	UID        string `json:"uid"`
	Nickname   string `json:"nickname"`
	Level      int    `json:"level"`
	Exp        int64  `json:"exp"`
	Coin       int64  `json:"coin"`
	LastLogin  int64  `json:"last_login"`
	LastServer string `json:"last_server"` // 最后在线的服务节点
}

// SavePlayer 保存玩家数据（永久存储，不设 TTL）
func (s *RedisStore) SavePlayer(ctx context.Context, data *PlayerData) error {
	key := playerKeyPrefix + data.UID
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal player data: %w", err)
	}
	return s.rdb.Set(ctx, key, raw, 0).Err()
}

// LoadPlayer 加载玩家数据
func (s *RedisStore) LoadPlayer(ctx context.Context, uid string) (*PlayerData, error) {
	key := playerKeyPrefix + uid
	raw, err := s.rdb.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil // 新玩家，无数据
	}
	if err != nil {
		return nil, fmt.Errorf("get player data: %w", err)
	}

	var data PlayerData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("unmarshal player data: %w", err)
	}
	return &data, nil
}

// DeletePlayer 删除玩家数据
func (s *RedisStore) DeletePlayer(ctx context.Context, uid string) error {
	key := playerKeyPrefix + uid
	return s.rdb.Del(ctx, key).Err()
}

// ============================================================
// 在线状态
// Key 格式: online:{uid} → nodeID (带 TTL 自动过期)
// ============================================================

const onlineKeyPrefix = "online:"

// SetOnline 标记玩家在线
func (s *RedisStore) SetOnline(ctx context.Context, uid, nodeID string) error {
	key := onlineKeyPrefix + uid
	return s.rdb.Set(ctx, key, nodeID, 5*time.Minute).Err()
}

// RefreshOnline 刷新在线 TTL（心跳续期）
func (s *RedisStore) RefreshOnline(ctx context.Context, uid string) error {
	key := onlineKeyPrefix + uid
	return s.rdb.Expire(ctx, key, 5*time.Minute).Err()
}

// SetOffline 标记玩家离线
func (s *RedisStore) SetOffline(ctx context.Context, uid string) error {
	key := onlineKeyPrefix + uid
	return s.rdb.Del(ctx, key).Err()
}

// IsOnline 检查玩家是否在线
func (s *RedisStore) IsOnline(ctx context.Context, uid string) (bool, string) {
	key := onlineKeyPrefix + uid
	nodeID, err := s.rdb.Get(ctx, key).Result()
	if err != nil {
		return false, ""
	}
	return true, nodeID
}

// ============================================================
// 房间状态
// Key 格式: room:{room_id}
// ============================================================

const roomKeyPrefix = "room:"

// RoomData 房间持久化数据
type RoomData struct {
	RoomID     string   `json:"room_id"`
	Mode       string   `json:"mode"`
	Players    []string `json:"players"`     // UID 列表
	State      string   `json:"state"`       // waiting / playing / finished
	BattleNode string   `json:"battle_node"` // 所在 battle 节点
	CreatedAt  int64    `json:"created_at"`
	UpdatedAt  int64    `json:"updated_at"`
}

// SaveRoom 保存房间状态（永久存储，房间结束后由业务层主动删除）
func (s *RedisStore) SaveRoom(ctx context.Context, room *RoomData) error {
	key := roomKeyPrefix + room.RoomID
	room.UpdatedAt = time.Now().UnixMilli()
	raw, err := json.Marshal(room)
	if err != nil {
		return fmt.Errorf("marshal room: %w", err)
	}
	return s.rdb.Set(ctx, key, raw, 0).Err()
}

// LoadRoom 加载房间数据
func (s *RedisStore) LoadRoom(ctx context.Context, roomID string) (*RoomData, error) {
	key := roomKeyPrefix + roomID
	raw, err := s.rdb.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get room: %w", err)
	}
	var room RoomData
	if err := json.Unmarshal(raw, &room); err != nil {
		return nil, fmt.Errorf("unmarshal room: %w", err)
	}
	return &room, nil
}

// DeleteRoom 删除房间
func (s *RedisStore) DeleteRoom(ctx context.Context, roomID string) error {
	key := roomKeyPrefix + roomID
	return s.rdb.Del(ctx, key).Err()
}

// ListRoomPlayers 获取房间内玩家列表
func (s *RedisStore) ListRoomPlayers(ctx context.Context, roomID string) ([]string, error) {
	room, err := s.LoadRoom(ctx, roomID)
	if err != nil || room == nil {
		return nil, err
	}
	return room.Players, nil
}

// ============================================================
// 玩家 Session 映射 (用于跨服推送)
// Key 格式: sess:{uid} → session_id:node_id
// ============================================================

const sessKeyPrefix = "sess:"

// BindSession 绑定 UID 到 session（登录后调用）
func (s *RedisStore) BindSession(ctx context.Context, uid string, sessionID uint64, nodeID string) error {
	key := sessKeyPrefix + uid
	val := fmt.Sprintf("%d:%s", sessionID, nodeID)
	return s.rdb.Set(ctx, key, val, 5*time.Minute).Err()
}

// UnbindSession 解绑 session（下线时调用）
func (s *RedisStore) UnbindSession(ctx context.Context, uid string) error {
	key := sessKeyPrefix + uid
	return s.rdb.Del(ctx, key).Err()
}

// LookupSession 查找 UID 对应的 session 信息
func (s *RedisStore) LookupSession(ctx context.Context, uid string) (sessionID string, nodeID string, err error) {
	key := sessKeyPrefix + uid
	val, err := s.rdb.Get(ctx, key).Result()
	if err == redis.Nil {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	// 格式: "sessionID:nodeID"
	for i := len(val) - 1; i >= 0; i-- {
		if val[i] == ':' {
			return val[:i], val[i+1:], nil
		}
	}
	return val, "", nil
}
