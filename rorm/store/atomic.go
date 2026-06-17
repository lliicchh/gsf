package store

import (
	"context"
	"strconv"
)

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
