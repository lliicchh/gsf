# pdata — 轻量 Redis Player Data Codegen & Runtime

基于 Redis Hash 的游戏玩家数据存取框架。一个玩家的所有数据存在 `player:{playerID}` 这一个 Hash 下，codegen 根据 struct tag 自动生成类型安全的存取函数。

## 快速上手

### 1. 定义 Model

```go
package model

//go:generate go run github.com/yourorg/pdata/cmd/datagen .

type ActivityData struct {
    Progress   int            `orm:"progress" msgpack:"progress"`
    ClaimedIDs []string       `orm:"claimed_ids" msgpack:"claimed_ids"`
    Extra      map[string]int `orm:"extra" msgpack:"extra"`
}

type Wallet struct {
    Coins    int64 `orm:"coins,atomic"`
    Diamonds int64 `orm:"diamonds,atomic"`
}
```

### 2. 生成代码

```bash
make gen
# 或
go run ./cmd/datagen ./model
```

生成文件：
- `model/pdata_gen.go` — 共享: `ErrNotFound`, `playerKey`, `LoadPlayer`
- `model/activitydata_gen.go` — `GetActivityData` / `SaveActivityData`
- `model/wallet_gen.go` — `Get/Incr/Set WalletCoins`, `Get/Incr/Set WalletDiamonds`

### 3. 使用生成函数

```go
// blob: 整存整取
activity, err := model.GetActivityData(ctx, rdb, "1001")
model.SaveActivityData(ctx, rdb, "1001", activity)

// atomic: 原子增减
newCoins, err := model.IncrWalletCoins(ctx, rdb, "1001", 500)
```

## Blob vs Atomic 选择建议

| 类型 | 适用场景 | 存储方式 | 写策略 |
|------|---------|---------|--------|
| **blob** (默认) | 活动进度、背包、设置等整存整取数据 | msgpack 序列化为单 field | 内存缓存 + 定时批量刷盘 |
| **atomic** (`orm:"name,atomic"`) | 金币、钻石、体力等需要原子增减 | 明文整数独立 field | 每次 HINCRBY 立即落 Redis |

规则：
- 需要 `HINCRBY` 的字段标 `atomic`，必须是 `int` 或 `int64`
- 其余字段自动归入 blob，整体序列化

## Runtime（进程内缓存）

```go
store := runtime.NewStore(rdb, runtime.Options{
    FlushInterval: time.Second,  // 后台刷脏间隔
    FlushBatch:    100,          // 每轮最多刷几个玩家
})
defer store.Close(ctx)

// 玩家上线: HGETALL 拉全量
store.LoadPlayer(ctx, "1001")

// blob 走缓存
store.SetField("1001", "activitydata", blob)
val, ok := store.GetField("1001", "activitydata")

// atomic 立即落盘
store.IncrField(ctx, "1001", "wallet:coins", 500)

// 玩家下线: flush dirty + 清缓存
store.UnloadPlayer(ctx, "1001")
```

## 排行榜

```go
lb := runtime.NewLeaderboard(rdb, "leaderboard:season1")

lb.Set(ctx, "player_42", 9500)
lb.Incr(ctx, "player_42", 100)

top10, _ := lb.TopN(ctx, 10)
rank, _ := lb.Rank(ctx, "player_42")
around, _ := lb.Around(ctx, "player_42", 2) // 上下各2名
lb.Remove(ctx, "player_42")
```

## 运行示例

```bash
make run
# 或
go run ./example/
```

内嵌 miniredis，无需外部 Redis，直接展示完整流程：上线→blob写→atomic写→flusher刷盘→排行榜→下线。

## 项目结构

```
rorm/
├── cmd/pdatagen/main.go     # 代码生成工具
├── runtime/
│   ├── store.go             # 进程内缓存 (PlayerCache)
│   ├── store_test.go        # Store 测试
│   ├── leaderboard.go       # 排行榜组件
│   └── leaderboard_test.go  # 排行榜测试
├── model/                   # 示例 model + 生成产物
├── example/main.go          # 完整可运行示例
├── Makefile
└── go.mod
```

## Makefile

```bash
make gen      # 代码生成
make build    # 编译
make test     # 全量测试
make run      # 跑示例
make clean    # 清理生成文件
make help     # 帮助
```
