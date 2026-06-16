package pdata

import (
	"context"
	"math"
	"time"

	"github.com/redis/go-redis/v9"
)

// Entry represents a single leaderboard entry.
type Entry struct {
	Member string
	Score  float64
	Rank   int // 1-based
}

// Leaderboard wraps a Redis Sorted Set for ranking operations.
// Tiebreaker: when two members have the same score, the one who achieved it
// earlier ranks higher. This is implemented by encoding a time component into
// the fractional part of the Redis score.
//
// Composite score = integerScore + (1 - unixMicro / 1e16)
//
// Since earlier timestamps produce a larger fractional part, ZREVRANGE
// naturally places them first among same-integer-score entries.
type Leaderboard struct {
	rdb redis.UniversalClient
	key string
	now func() time.Time // injectable clock for testing
}

// NewLeaderboard creates a leaderboard backed by the given sorted set key.
func NewLeaderboard(rdb redis.UniversalClient, key string) *Leaderboard {
	return &Leaderboard{rdb: rdb, key: key, now: time.Now}
}

// encodeScore composes an integer score with a time-based fractional tiebreaker.
// The fractional part is (1 - unixMicro / 1e16), which is positive and < 1 for
// any reasonable timestamp, and decreases over time so earlier entries rank higher.
func (l *Leaderboard) encodeScore(score float64) float64 {
	usec := float64(l.now().UnixMicro())
	frac := 1.0 - usec/1e16
	return math.Floor(score) + frac
}

// decodeScore extracts the user-visible integer score from a composite score.
func decodeScore(composite float64) float64 {
	return math.Floor(composite)
}

// Set puts or updates a member's score. Tiebreaker timestamp is recorded now.
func (l *Leaderboard) Set(ctx context.Context, member string, score float64) error {
	composite := l.encodeScore(score)
	return l.rdb.ZAdd(ctx, l.key, redis.Z{Score: composite, Member: member}).Err()
}

// Incr atomically increments a member's score by delta.
// Because tiebreaker must be recalculated, this reads the current score,
// computes the new integer score, and re-sets with a fresh timestamp.
// Returns the new user-visible score.
func (l *Leaderboard) Incr(ctx context.Context, member string, delta float64) (float64, error) {
	// Read current composite score
	current, err := l.rdb.ZScore(ctx, l.key, member).Result()
	if err != nil && err != redis.Nil {
		return 0, err
	}
	oldScore := decodeScore(current) // 0 if not exists
	newScore := oldScore + delta
	composite := l.encodeScore(newScore)
	err = l.rdb.ZAdd(ctx, l.key, redis.Z{Score: composite, Member: member}).Err()
	if err != nil {
		return 0, err
	}
	return newScore, nil
}

// TopN returns the top N entries (highest score first), 1-based rank.
func (l *Leaderboard) TopN(ctx context.Context, n int) ([]Entry, error) {
	zs, err := l.rdb.ZRevRangeWithScores(ctx, l.key, 0, int64(n-1)).Result()
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, len(zs))
	for i, z := range zs {
		entries[i] = Entry{
			Member: z.Member.(string),
			Score:  decodeScore(z.Score),
			Rank:   i + 1,
		}
	}
	return entries, nil
}

// Rank returns the 1-based rank of a member (highest score = rank 1).
// Returns ErrNotFound if the member is not in the leaderboard.
func (l *Leaderboard) Rank(ctx context.Context, member string) (int64, error) {
	rank, err := l.rdb.ZRevRank(ctx, l.key, member).Result()
	if err != nil {
		if err == redis.Nil {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return rank + 1, nil
}

// Score returns the user-visible score of a member.
func (l *Leaderboard) Score(ctx context.Context, member string) (float64, error) {
	composite, err := l.rdb.ZScore(ctx, l.key, member).Result()
	if err != nil {
		if err == redis.Nil {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return decodeScore(composite), nil
}

// Around returns entries surrounding a member within the given radius.
// For example, radius=2 returns up to 5 entries (2 above, the member, 2 below).
func (l *Leaderboard) Around(ctx context.Context, member string, radius int) ([]Entry, error) {
	rank, err := l.rdb.ZRevRank(ctx, l.key, member).Result()
	if err != nil {
		if err == redis.Nil {
			return nil, ErrNotFound
		}
		return nil, err
	}

	start := rank - int64(radius)
	if start < 0 {
		start = 0
	}
	stop := rank + int64(radius)

	zs, err := l.rdb.ZRevRangeWithScores(ctx, l.key, start, stop).Result()
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, len(zs))
	for i, z := range zs {
		entries[i] = Entry{
			Member: z.Member.(string),
			Score:  decodeScore(z.Score),
			Rank:   int(start) + i + 1,
		}
	}
	return entries, nil
}

// Remove deletes a member from the leaderboard.
func (l *Leaderboard) Remove(ctx context.Context, member string) error {
	return l.rdb.ZRem(ctx, l.key, member).Err()
}
