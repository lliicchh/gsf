package store

import (
	"context"
	"time"
)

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
