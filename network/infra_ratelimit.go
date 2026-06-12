package network

import (
	"sync/atomic"
	"time"
)

// ============================================================
// 令牌桶实现（无外部依赖，lock-free）
// 用于 per-session 速率限制
// ============================================================

type tokenBucket struct {
	tokens     atomic.Int64
	maxTokens  int64
	refillRate int64 // 每秒补充的 token 数
	lastRefill atomic.Int64
}

func newTokenBucket(perSecond, burst int) *tokenBucket {
	if burst <= 0 {
		burst = perSecond
	}
	tb := &tokenBucket{
		maxTokens:  int64(burst),
		refillRate: int64(perSecond),
	}
	tb.tokens.Store(int64(burst))
	tb.lastRefill.Store(time.Now().UnixNano())
	return tb
}

func (tb *tokenBucket) allow() bool {
	// 先尝试直接消费
	for {
		current := tb.tokens.Load()
		if current > 0 {
			if tb.tokens.CompareAndSwap(current, current-1) {
				return true
			}
			continue
		}

		// token 用完，尝试 refill
		now := time.Now().UnixNano()
		last := tb.lastRefill.Load()
		elapsed := now - last
		if elapsed < int64(time.Second)/tb.refillRate {
			// 还没到补充时间
			return false
		}

		// 计算应补充的 token 数
		refill := elapsed * tb.refillRate / int64(time.Second)
		if refill <= 0 {
			return false
		}

		if tb.lastRefill.CompareAndSwap(last, now) {
			newTokens := min(current+refill, tb.maxTokens)
			tb.tokens.Store(newTokens - 1)
			return true
		}
	}
}
