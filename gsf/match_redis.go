package gsf

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// ============================================================
// 分布式匹配队列 — Redis Sorted Set 驱动
//
// 设计:
//   - 使用 Redis Sorted Set，score = 入队时间戳
//   - 多个 Match 实例共享同一个队列，无状态
//   - 匹配逻辑通过 Redis 原子操作 (ZPOPMIN) 保证不重复消费
//   - 支持按模式/段位/等级分队列 (key 中包含 mode)
//
// Key 格式:
//   match:queue:{mode}  → Sorted Set (member=UID, score=enqueueTime)
//   match:ticket:{uid}  → Hash (mode, enqueue_time, node_id, session_id)
// ============================================================

const (
	matchQueuePrefix  = "match:queue:"
	matchTicketPrefix = "match:ticket:"
)

// MatchTicket 匹配票据
type MatchTicket struct {
	UID         string `json:"uid"`
	Mode        string `json:"mode"`
	EnqueueTime int64  `json:"enqueue_time"`
	NodeID      string `json:"node_id"`    // 玩家所在网关节点
	SessionID   uint64 `json:"session_id"` // 玩家 session ID
	Rating      int    `json:"rating"`     // 段位/MMR（用于分段匹配）
}

// MatchResult 匹配结果
type MatchResult struct {
	Players []MatchTicket `json:"players"`
	Mode    string        `json:"mode"`
}

// RedisMatchQueue 基于 Redis 的分布式匹配队列
type RedisMatchQueue struct {
	rdb      *redis.Client
	minGroup int // 最小匹配人数（默认 2）
}

// NewRedisMatchQueue 创建分布式匹配队列
func NewRedisMatchQueue(rdb *redis.Client, minGroup int) *RedisMatchQueue {
	if minGroup <= 1 {
		minGroup = 2
	}
	return &RedisMatchQueue{rdb: rdb, minGroup: minGroup}
}

// Enqueue 玩家入队
func (q *RedisMatchQueue) Enqueue(ctx context.Context, ticket *MatchTicket) error {
	queueKey := matchQueuePrefix + ticket.Mode
	ticketKey := matchTicketPrefix + ticket.UID

	// 保存 ticket 详细信息
	ticketData, err := json.Marshal(ticket)
	if err != nil {
		return fmt.Errorf("marshal ticket: %w", err)
	}

	pipe := q.rdb.Pipeline()
	// 加入 sorted set（score = 入队时间）
	pipe.ZAdd(ctx, queueKey, redis.Z{
		Score:  float64(ticket.EnqueueTime),
		Member: ticket.UID,
	})
	// 保存 ticket 详情（带 TTL）
	pipe.Set(ctx, ticketKey, ticketData, 5*time.Minute)
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("enqueue: %w", err)
	}

	Logger.Info("match: player enqueued",
		slog.String("uid", ticket.UID),
		slog.String("mode", ticket.Mode),
		slog.Int("rating", ticket.Rating),
	)
	return nil
}

// Dequeue 玩家主动退出匹配
func (q *RedisMatchQueue) Dequeue(ctx context.Context, uid, mode string) error {
	queueKey := matchQueuePrefix + mode
	ticketKey := matchTicketPrefix + uid

	pipe := q.rdb.Pipeline()
	pipe.ZRem(ctx, queueKey, uid)
	pipe.Del(ctx, ticketKey)
	_, err := pipe.Exec(ctx)

	Logger.Info("match: player dequeued", slog.String("uid", uid), slog.String("mode", mode))
	return err
}

// TryMatch 尝试从队列中匹配一组玩家
// 返回 nil 表示当前不够人数
// 使用 ZPOPMIN 原子操作，多个 Match 实例并发调用不会重复消费
func (q *RedisMatchQueue) TryMatch(ctx context.Context, mode string) (*MatchResult, error) {
	queueKey := matchQueuePrefix + mode

	// 先查看队列长度
	count, err := q.rdb.ZCard(ctx, queueKey).Result()
	if err != nil || count < int64(q.minGroup) {
		return nil, nil // 人数不够
	}

	// 原子弹出 N 个玩家
	members, err := q.rdb.ZPopMin(ctx, queueKey, int64(q.minGroup)).Result()
	if err != nil {
		return nil, fmt.Errorf("zpopmin: %w", err)
	}

	if len(members) < q.minGroup {
		// 不够人数，放回去
		zs := make([]redis.Z, len(members))
		for i, m := range members {
			zs[i] = redis.Z{Score: m.Score, Member: m.Member}
		}
		q.rdb.ZAdd(ctx, queueKey, zs...)
		return nil, nil
	}

	// 获取每个玩家的 ticket 详情
	tickets := make([]MatchTicket, 0, len(members))
	for _, m := range members {
		uid := m.Member.(string)
		ticketKey := matchTicketPrefix + uid
		raw, err := q.rdb.Get(ctx, ticketKey).Bytes()
		if err != nil {
			// ticket 过期了，跳过
			Logger.Warn("match: ticket expired", slog.String("uid", uid))
			continue
		}
		var ticket MatchTicket
		if err := json.Unmarshal(raw, &ticket); err != nil {
			continue
		}
		tickets = append(tickets, ticket)
		// 清理 ticket
		q.rdb.Del(ctx, ticketKey)
	}

	if len(tickets) < q.minGroup {
		// 有人 ticket 过期，把剩余的放回队列
		for _, t := range tickets {
			q.rdb.ZAdd(ctx, queueKey, redis.Z{
				Score:  float64(t.EnqueueTime),
				Member: t.UID,
			})
		}
		return nil, nil
	}

	return &MatchResult{
		Players: tickets,
		Mode:    mode,
	}, nil
}

// QueueSize 获取队列当前长度
func (q *RedisMatchQueue) QueueSize(ctx context.Context, mode string) int64 {
	queueKey := matchQueuePrefix + mode
	count, _ := q.rdb.ZCard(ctx, queueKey).Result()
	return count
}

// ============================================================
// MatchWorker — 匹配轮询器
// 定期检查队列，尝试凑满一组
// ============================================================

// MatchWorker 匹配工作器
type MatchWorker struct {
	queue    *RedisMatchQueue
	modes    []string // 监听的匹配模式列表
	interval time.Duration
	onMatch  func(result *MatchResult) // 匹配成功回调
	stopCh   chan struct{}
}

// NewMatchWorker 创建匹配工作器
func NewMatchWorker(queue *RedisMatchQueue, modes []string, interval time.Duration) *MatchWorker {
	return &MatchWorker{
		queue:    queue,
		modes:    modes,
		interval: interval,
		stopCh:   make(chan struct{}),
	}
}

// OnMatch 设置匹配成功回调
func (w *MatchWorker) OnMatch(fn func(result *MatchResult)) {
	w.onMatch = fn
}

// Start 启动匹配轮询（非阻塞）
func (w *MatchWorker) Start() {
	go safeGo("matchWorker", w.run)
}

// Stop 停止匹配工作器
func (w *MatchWorker) Stop() {
	select {
	case <-w.stopCh:
	default:
		close(w.stopCh)
	}
}

func (w *MatchWorker) run() {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.poll()
		}
	}
}

func (w *MatchWorker) poll() {
	ctx := context.Background()
	for _, mode := range w.modes {
		// 持续尝试直到队列不够人
		for {
			result, err := w.queue.TryMatch(ctx, mode)
			if err != nil {
				Logger.Warn("match worker: error", slog.String("mode", mode), slog.String("error", err.Error()))
				break
			}
			if result == nil {
				break // 人数不够
			}

			Logger.Info("match worker: match found",
				slog.String("mode", mode),
				slog.Int("players", len(result.Players)),
			)

			if w.onMatch != nil {
				w.onMatch(result)
			}
		}
	}
}
