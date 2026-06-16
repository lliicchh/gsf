package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/vmihailenco/msgpack/v5"
	"github.com/yourorg/pdata/pdata"
)

// ========== Model 定义（同 model/ 包）==========

type ActivityData struct {
	Progress   int            `msgpack:"progress"`
	ClaimedIDs []string       `msgpack:"claimed_ids"`
	Extra      map[string]int `msgpack:"extra"`
}

// ========== 模拟生成代码的辅助函数 ==========

func saveActivityData(store *pdata.Store, playerID string, obj *ActivityData) error {
	data, err := msgpack.Marshal(obj)
	if err != nil {
		return err
	}
	store.SetField(playerID, "activitydata", string(data))
	return nil
}

func getActivityData(store *pdata.Store, playerID string) (*ActivityData, error) {
	val, ok := store.GetField(playerID, "activitydata")
	if !ok {
		return nil, pdata.ErrNotFound
	}
	var obj ActivityData
	if err := msgpack.Unmarshal([]byte(val), &obj); err != nil {
		return nil, err
	}
	return &obj, nil
}

func incrWalletCoins(ctx context.Context, store *pdata.Store, playerID string, delta int64) (int64, error) {
	return store.IncrField(ctx, playerID, "wallet:coins", delta)
}

func getWalletCoins(store *pdata.Store, playerID string) (int64, bool) {
	val, ok := store.GetField(playerID, "wallet:coins")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// ========== Main ==========

func main() {
	// 1. 启动内嵌 miniredis（无需外部 Redis）
	mr, err := miniredis.Run()
	if err != nil {
		panic(err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()

	fmt.Println("=== pdata 完整示例 ===")
	fmt.Println()

	// 2. 创建 Store,后台 flusher 每 500ms 刷一次
	store := pdata.NewStore(rdb, pdata.Options{
		FlushInterval: 500 * time.Millisecond,
		FlushBatch:    50,
	})
	defer store.Close(ctx)

	// 3. 玩家上线: LoadPlayer
	playerID := "1001"
	fmt.Printf(">>> 玩家 %s 上线\n", playerID)
	if err := store.LoadPlayer(ctx, playerID); err != nil {
		panic(err)
	}

	// 4. Blob: 多次更新活动进度,展示 dirty 合并
	fmt.Println("\n--- Blob 写入 (活动进度) ---")
	for i := 1; i <= 5; i++ {
		activity := &ActivityData{
			Progress:   i * 20,
			ClaimedIDs: []string{"stage_" + strconv.Itoa(i)},
			Extra:      map[string]int{"combo": i},
		}
		if err := saveActivityData(store, playerID, activity); err != nil {
			panic(err)
		}
		fmt.Printf("  第 %d 次更新: progress=%d\n", i, activity.Progress)
	}

	// 此时 Redis 里还没有 activity 数据（dirty 未 flush）
	raw, _ := rdb.HGet(ctx, "player:"+playerID, "activitydata").Result()
	fmt.Printf("  flush 前 Redis activity 字段: %q (空=未刷)\n", raw)

	// 从缓存读取
	cached, _ := getActivityData(store, playerID)
	fmt.Printf("  缓存中 progress=%d (最终值)\n", cached.Progress)

	// 5. Atomic: 充值金币,每次立即落 Redis
	fmt.Println("\n--- Atomic 写入 (充值金币) ---")
	amounts := []int64{500, 200, -100}
	for _, delta := range amounts {
		result, err := incrWalletCoins(ctx, store, playerID, delta)
		if err != nil {
			panic(err)
		}
		// 验证 Redis 立即可见
		redisVal := mr.HGet("player:"+playerID, "wallet:coins")
		fmt.Printf("  HINCRBY %+d → 余额=%d (Redis 实时值=%s)\n", delta, result, redisVal)
	}

	// 缓存也一致
	coins, _ := getWalletCoins(store, playerID)
	fmt.Printf("  缓存余额: %d\n", coins)

	// 6. 等 flusher 跑一轮，blob 数据落盘
	fmt.Println("\n--- 等待 flusher 刷 blob ---")
	time.Sleep(600 * time.Millisecond)

	// 验证 HGETALL
	all, _ := rdb.HGetAll(ctx, "player:"+playerID).Result()
	fmt.Println("  HGETALL player:1001:")
	for k, v := range all {
		if k == "activitydata" {
			fmt.Printf("    %s = <msgpack %d bytes>\n", k, len(v))
		} else {
			fmt.Printf("    %s = %s\n", k, v)
		}
	}

	// 7. 排行榜: 50 玩家随机打分
	fmt.Println("\n--- 排行榜 ---")
	lb := pdata.NewLeaderboard(rdb, "leaderboard:season1")

	for i := range 50 {
		pid := "player_" + strconv.Itoa(i+1)
		score := float64(rand.IntN(10000))
		lb.Set(ctx, pid, score)
	}
	// 给 player_42 一个确定高分便于演示
	lb.Set(ctx, "player_42", 9999)

	// TopN(10)
	fmt.Println("  Top 10:")
	top, _ := lb.TopN(ctx, 10)
	for _, e := range top {
		fmt.Printf("    #%d %s (%.0f)\n", e.Rank, e.Member, e.Score)
	}

	// Rank
	rank, _ := lb.Rank(ctx, "player_42")
	fmt.Printf("\n  player_42 排名: #%d\n", rank)

	// Around
	around, _ := lb.Around(ctx, "player_42", 2)
	fmt.Println("  player_42 附近:")
	for _, e := range around {
		marker := "  "
		if e.Member == "player_42" {
			marker = "→ "
		}
		fmt.Printf("    %s#%d %s (%.0f)\n", marker, e.Rank, e.Member, e.Score)
	}

	// 8. 玩家下线
	fmt.Printf("\n>>> 玩家 %s 下线 (UnloadPlayer)\n", playerID)
	if err := store.UnloadPlayer(ctx, playerID); err != nil {
		panic(err)
	}

	// 验证下线后缓存已清除
	_, ok := store.GetField(playerID, "wallet:coins")
	fmt.Printf("  缓存已清除: GetField ok=%v\n", ok)

	// Redis 数据仍在
	finalCoins := mr.HGet("player:"+playerID, "wallet:coins")
	fmt.Printf("  Redis 持久数据: wallet:coins=%s\n", finalCoins)

	fmt.Println("\n=== 示例结束 ===")
}
