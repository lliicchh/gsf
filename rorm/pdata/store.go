package pdata

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrNotFound is returned when a player or field is not loaded in cache.
var ErrNotFound = errors.New("pdata: not found")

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

// GetField reads a cached field value. Returns ErrNotFound if the player
// is not loaded or the field does not exist.
func (s *Store) GetField(playerID, field string) (string, bool) {
	raw, ok := s.players.Load(playerID)
	if !ok {
		return "", false
	}
	entry := raw.(*playerEntry)
	entry.mu.Lock()
	val, exists := entry.fields[field]
	entry.mu.Unlock()
	return val, exists
}

// SetField updates a blob field in cache and marks it dirty for later flush.
func (s *Store) SetField(playerID, field, value string) {
	raw, ok := s.players.Load(playerID)
	if !ok {
		return
	}
	entry := raw.(*playerEntry)
	entry.mu.Lock()
	entry.fields[field] = value
	entry.dirty[field] = true
	entry.mu.Unlock()
}

// IncrField atomically increments an integer field in Redis via HINCRBY,
// then updates the cached value to keep reads consistent.
func (s *Store) IncrField(ctx context.Context, playerID, field string, delta int64) (int64, error) {
	key := playerKey(playerID)
	result, err := s.rdb.HIncrBy(ctx, key, field, delta).Result()
	if err != nil {
		return 0, err
	}
	// Update cache (if player is loaded)
	raw, ok := s.players.Load(playerID)
	if ok {
		entry := raw.(*playerEntry)
		entry.mu.Lock()
		entry.fields[field] = strconv.FormatInt(result, 10)
		entry.mu.Unlock()
	}
	return result, nil
}

// SetIntField sets an integer field directly in Redis via HSET,
// then updates the cached value to keep reads consistent.
func (s *Store) SetIntField(ctx context.Context, playerID, field string, v int64) error {
	key := playerKey(playerID)
	strVal := strconv.FormatInt(v, 10)
	if err := s.rdb.HSet(ctx, key, field, strVal).Err(); err != nil {
		return err
	}
	raw, ok := s.players.Load(playerID)
	if ok {
		entry := raw.(*playerEntry)
		entry.mu.Lock()
		entry.fields[field] = strVal
		entry.mu.Unlock()
	}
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

// flusherLoop runs periodically to flush dirty blob fields to Redis.
func (s *Store) flusherLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.opt.FlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.flushBatch()
		}
	}
}

// flushBatch flushes up to FlushBatch players that have dirty fields.
func (s *Store) flushBatch() {
	ctx := context.Background()
	count := 0
	s.players.Range(func(key, value any) bool {
		if count >= s.opt.FlushBatch {
			return false
		}
		playerID := key.(string)
		entry := value.(*playerEntry)

		entry.mu.Lock()
		hasDirty := len(entry.dirty) > 0
		entry.mu.Unlock()

		if hasDirty {
			_ = s.flushEntry(ctx, playerID, entry)
			count++
		}
		return true
	})
}

// flushAll flushes every loaded player's dirty fields.
func (s *Store) flushAll(ctx context.Context) error {
	var firstErr error
	s.players.Range(func(key, value any) bool {
		playerID := key.(string)
		entry := value.(*playerEntry)
		if err := s.flushEntry(ctx, playerID, entry); err != nil && firstErr == nil {
			firstErr = err
		}
		return true
	})
	return firstErr
}

// flushEntry writes dirty fields for one player to Redis using a pipeline.
func (s *Store) flushEntry(ctx context.Context, playerID string, entry *playerEntry) error {
	entry.mu.Lock()
	if len(entry.dirty) == 0 {
		entry.mu.Unlock()
		return nil
	}
	// Snapshot dirty fields and values, then clear dirty set.
	toFlush := make(map[string]string, len(entry.dirty))
	for field := range entry.dirty {
		toFlush[field] = entry.fields[field]
	}
	entry.dirty = make(map[string]bool)
	entry.mu.Unlock()

	key := playerKey(playerID)
	pipe := s.rdb.Pipeline()
	for field, val := range toFlush {
		pipe.HSet(ctx, key, field, val)
	}
	_, err := pipe.Exec(ctx)
	if err != nil {
		// Re-mark as dirty on failure so next cycle retries.
		entry.mu.Lock()
		for field := range toFlush {
			entry.dirty[field] = true
		}
		entry.mu.Unlock()
	}
	return err
}

func playerKey(playerID string) string {
	return "player:" + playerID
}
