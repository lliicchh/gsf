package pdata

import (
	"testing"
	"time"
)

func TestLeaderboard_TopN(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:topn")

	if err := lb.Set(ctx, "alice", 100); err != nil {
		t.Fatal(err)
	}
	if err := lb.Set(ctx, "bob", 200); err != nil {
		t.Fatal(err)
	}
	if err := lb.Set(ctx, "carol", 150); err != nil {
		t.Fatal(err)
	}

	top, err := lb.TopN(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(top) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(top))
	}
	if top[0].Member != "bob" || top[0].Rank != 1 || top[0].Score != 200 {
		t.Fatalf("expected bob rank 1 score 200, got %+v", top[0])
	}
	if top[1].Member != "carol" || top[1].Rank != 2 || top[1].Score != 150 {
		t.Fatalf("expected carol rank 2 score 150, got %+v", top[1])
	}
}

func TestLeaderboard_Rank(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:rank")

	lb.Set(ctx, "a", 10)
	lb.Set(ctx, "b", 30)
	lb.Set(ctx, "c", 20)

	rank, err := lb.Rank(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if rank != 2 {
		t.Fatalf("expected rank 2, got %d", rank)
	}

	_, err = lb.Rank(ctx, "nobody")
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestLeaderboard_Incr(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:incr")

	lb.Set(ctx, "player", 50)
	score, err := lb.Incr(ctx, "player", 25)
	if err != nil {
		t.Fatal(err)
	}
	if score != 75 {
		t.Fatalf("expected 75, got %f", score)
	}

	// Verify via Score()
	s, err := lb.Score(ctx, "player")
	if err != nil {
		t.Fatal(err)
	}
	if s != 75 {
		t.Fatalf("expected Score()=75, got %f", s)
	}
}

func TestLeaderboard_Around(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:around")

	for i := range 10 {
		lb.Set(ctx, "p"+string(rune('A'+i)), float64((i+1)*10))
	}

	// pE has score 50, rank 6 (out of 10, descending: pJ=100..pA=10)
	entries, err := lb.Around(ctx, "pE", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("expected 5 entries, got %d", len(entries))
	}
	if entries[0].Rank != 4 {
		t.Fatalf("expected first rank 4, got %d", entries[0].Rank)
	}
	if entries[4].Rank != 8 {
		t.Fatalf("expected last rank 8, got %d", entries[4].Rank)
	}
}

func TestLeaderboard_Remove(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:remove")

	lb.Set(ctx, "x", 99)
	if err := lb.Remove(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	_, err := lb.Rank(ctx, "x")
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after remove, got %v", err)
	}
}

func TestLeaderboard_TiebreakerFirstInRanksHigher(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:tiebreaker")

	// Inject a controllable clock
	fakeTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	lb.now = func() time.Time { return fakeTime }

	// "early" sets score=100 at T=0
	if err := lb.Set(ctx, "early", 100); err != nil {
		t.Fatal(err)
	}

	// Advance time by 1 second
	fakeTime = fakeTime.Add(time.Second)

	// "late" sets same score=100 at T=1s
	if err := lb.Set(ctx, "late", 100); err != nil {
		t.Fatal(err)
	}

	// "early" should rank higher (rank 1) because it achieved the score first
	top, err := lb.TopN(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(top) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(top))
	}
	if top[0].Member != "early" {
		t.Fatalf("expected 'early' to rank #1, got %q", top[0].Member)
	}
	if top[1].Member != "late" {
		t.Fatalf("expected 'late' to rank #2, got %q", top[1].Member)
	}
	// Both should show user-visible score = 100
	if top[0].Score != 100 || top[1].Score != 100 {
		t.Fatalf("expected both scores=100, got %f and %f", top[0].Score, top[1].Score)
	}

	// Rank API should agree
	r1, _ := lb.Rank(ctx, "early")
	r2, _ := lb.Rank(ctx, "late")
	if r1 != 1 || r2 != 2 {
		t.Fatalf("expected ranks 1,2 got %d,%d", r1, r2)
	}
}

func TestLeaderboard_TiebreakerWithIncr(t *testing.T) {
	ctx := t.Context()
	_, rdb := setup(t)

	lb := NewLeaderboard(rdb, "lb:test:tiebreaker-incr")

	fakeTime := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	lb.now = func() time.Time { return fakeTime }

	// Player A reaches 200 at T=0
	lb.Set(ctx, "A", 200)

	// Advance 5 seconds
	fakeTime = fakeTime.Add(5 * time.Second)

	// Player B starts at 100, then increments to 200 at T=5s
	lb.Set(ctx, "B", 100)
	lb.Incr(ctx, "B", 100) // now B=200

	// A should still rank higher (reached 200 first)
	top, _ := lb.TopN(ctx, 2)
	if top[0].Member != "A" {
		t.Fatalf("expected A to rank #1, got %q", top[0].Member)
	}
}
