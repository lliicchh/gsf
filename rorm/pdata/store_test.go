package pdata

import (
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func setup(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	return mr, rdb
}

func mrHGet(t *testing.T, mr *miniredis.Miniredis, key, field string) string {
	t.Helper()
	return mr.HGet(key, field)
}

func TestLoadPlayer_CacheHit(t *testing.T) {
	ctx := t.Context()
	mr, rdb := setup(t)

	// Seed Redis with player data
	mr.HSet("player:p1", "activity", "blob-data")
	mr.HSet("player:p1", "wallet:coins", "100")

	store := NewStore(rdb, Options{FlushInterval: time.Hour}) // long interval, won't auto-flush
	defer store.Close(ctx)

	if err := store.LoadPlayer(ctx, "p1"); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	// GetField should hit cache, not Redis
	val, ok := store.GetField("p1", "activity")
	if !ok || val != "blob-data" {
		t.Fatalf("expected 'blob-data', got %q (ok=%v)", val, ok)
	}

	// Delete from Redis to prove we're reading from cache
	mr.Del("player:p1")

	val, ok = store.GetField("p1", "wallet:coins")
	if !ok || val != "100" {
		t.Fatalf("expected '100' from cache after Redis delete, got %q (ok=%v)", val, ok)
	}
}

func TestBlobDirtyMerge(t *testing.T) {
	ctx := t.Context()
	mr, rdb := setup(t)

	mr.HSet("player:p2", "inventory", "v0")

	store := NewStore(rdb, Options{FlushInterval: time.Hour})
	defer store.Close(ctx)

	if err := store.LoadPlayer(ctx, "p2"); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	// Change the blob field 5 times
	for i := range 5 {
		store.SetField("p2", "inventory", "v"+strconv.Itoa(i+1))
	}

	// Redis still has old value (no flush yet)
	got := mrHGet(t, mr, "player:p2", "inventory")
	if got != "v0" {
		t.Fatalf("expected Redis to still have 'v0', got %q", got)
	}

	// Flush via UnloadPlayer
	if err := store.UnloadPlayer(ctx, "p2"); err != nil {
		t.Fatalf("UnloadPlayer: %v", err)
	}

	// Redis should now have only the final value "v5"
	got = mrHGet(t, mr, "player:p2", "inventory")
	if got != "v5" {
		t.Fatalf("expected 'v5' in Redis after flush, got %q", got)
	}
}

func TestAtomicIncrField(t *testing.T) {
	ctx := t.Context()
	mr, rdb := setup(t)

	mr.HSet("player:p3", "wallet:coins", "50")

	store := NewStore(rdb, Options{FlushInterval: time.Hour})
	defer store.Close(ctx)

	if err := store.LoadPlayer(ctx, "p3"); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	// IncrField should immediately write to Redis
	result, err := store.IncrField(ctx, "p3", "wallet:coins", 10)
	if err != nil {
		t.Fatalf("IncrField: %v", err)
	}
	if result != 60 {
		t.Fatalf("expected IncrField result 60, got %d", result)
	}

	// Redis should immediately reflect the change
	got := mrHGet(t, mr, "player:p3", "wallet:coins")
	if got != "60" {
		t.Fatalf("expected Redis '60', got %q", got)
	}

	// Cache should also be updated
	val, ok := store.GetField("p3", "wallet:coins")
	if !ok || val != "60" {
		t.Fatalf("expected cache '60', got %q (ok=%v)", val, ok)
	}

	// Another increment
	result, err = store.IncrField(ctx, "p3", "wallet:coins", -5)
	if err != nil {
		t.Fatalf("IncrField: %v", err)
	}
	if result != 55 {
		t.Fatalf("expected 55, got %d", result)
	}

	got = mrHGet(t, mr, "player:p3", "wallet:coins")
	if got != "55" {
		t.Fatalf("expected Redis '55', got %q", got)
	}
}

func TestClose_FlushesRemainingDirty(t *testing.T) {
	ctx := t.Context()
	mr, rdb := setup(t)

	mr.HSet("player:p4", "settings", "old")

	store := NewStore(rdb, Options{FlushInterval: time.Hour})

	if err := store.LoadPlayer(ctx, "p4"); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	store.SetField("p4", "settings", "new-value")

	// Close should flush dirty
	if err := store.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := mrHGet(t, mr, "player:p4", "settings")
	if got != "new-value" {
		t.Fatalf("expected 'new-value' after Close, got %q", got)
	}
}

func TestGetField_NotLoaded(t *testing.T) {
	_, rdb := setup(t)
	ctx := t.Context()

	store := NewStore(rdb, Options{FlushInterval: time.Hour})
	defer store.Close(ctx)

	_, ok := store.GetField("nonexistent", "field")
	if ok {
		t.Fatal("expected ok=false for unloaded player")
	}
}

func TestUnloadPlayer_AlreadyUnloaded(t *testing.T) {
	_, rdb := setup(t)
	ctx := t.Context()

	store := NewStore(rdb, Options{FlushInterval: time.Hour})
	defer store.Close(ctx)

	// Should not error
	if err := store.UnloadPlayer(ctx, "nobody"); err != nil {
		t.Fatalf("UnloadPlayer on missing player: %v", err)
	}
}

func TestFlusherLoop_AutoFlush(t *testing.T) {
	ctx := t.Context()
	mr, rdb := setup(t)

	mr.HSet("player:p5", "quest", "init")

	store := NewStore(rdb, Options{FlushInterval: 50 * time.Millisecond})
	defer store.Close(ctx)

	if err := store.LoadPlayer(ctx, "p5"); err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}

	store.SetField("p5", "quest", "updated")

	// Wait for flusher to run
	time.Sleep(200 * time.Millisecond)

	got := mrHGet(t, mr, "player:p5", "quest")
	if got != "updated" {
		t.Fatalf("expected flusher to write 'updated', got %q", got)
	}
}
