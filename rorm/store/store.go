// Package store 是基于 Redis Hash 的进程内玩家数据缓存。
//
// 一个玩家的所有数据存在 player:{playerID} 这一个 Hash 下:blob 字段走内存缓存
// + 后台定时刷盘,atomic 字段(整数)走 HINCRBY 立即落 Redis。
//
// 文件划分:
//   - store.go    Store 类型、生命周期(New/Load/Unload/Close)、ErrNotFound
//   - blob.go     blob 字段的缓存读写(GetField/SetField)
//   - atomic.go   atomic 字段的原子读写(IncrField/SetIntField)
//   - flusher.go  后台刷盘 loop 与刷盘实现
package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrNotFound is returned when a player or field is not loaded in cache.
var ErrNotFound = errors.New("store: not found")

// Options configures the Store behavior.
type Options struct {
	FlushInterval time.Duration // background flush interval, default 1s
	FlushBatch    int           // max players per flush cycle, default 100
}

func (o Options) withDefaults() Options {
	if o.FlushInterval <= 0 {
		o.FlushInterval = time.Second
	}
	if o.FlushBatch <= 0 {
		o.FlushBatch = 100
	}
	return o
}

// playerEntry holds the in-memory cache for a single player.
type playerEntry struct {
	fields map[string]string // full Hash field -> value
	dirty  map[string]bool   // blob fields that need flushing
	mu     sync.Mutex
}

// Store is the runtime player data cache backed by Redis.
type Store struct {
	rdb     redis.UniversalClient
	opt     Options
	players sync.Map // playerID -> *playerEntry

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewStore creates a Store and starts the background flusher.
func NewStore(rdb redis.UniversalClient, opt Options) *Store {
	opt = opt.withDefaults()
	s := &Store{
		rdb:    rdb,
		opt:    opt,
		stopCh: make(chan struct{}),
	}
	s.wg.Add(1)
	go s.flusherLoop()
	return s
}

// LoadPlayer pulls all fields from Redis Hash player:{playerID} into cache.
func (s *Store) LoadPlayer(ctx context.Context, playerID string) error {
	result, err := s.rdb.HGetAll(ctx, playerKey(playerID)).Result()
	if err != nil {
		return err
	}
	entry := &playerEntry{
		fields: result,
		dirty:  make(map[string]bool),
	}
	s.players.Store(playerID, entry)
	return nil
}

// UnloadPlayer flushes all dirty fields for the player and removes from cache.
func (s *Store) UnloadPlayer(ctx context.Context, playerID string) error {
	raw, ok := s.players.LoadAndDelete(playerID)
	if !ok {
		return nil
	}
	entry := raw.(*playerEntry)
	return s.flushEntry(ctx, playerID, entry)
}

// Close stops the background flusher and flushes all remaining dirty data.
func (s *Store) Close(ctx context.Context) error {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
	return s.flushAll(ctx)
}

func playerKey(playerID string) string {
	return "player:" + playerID
}
