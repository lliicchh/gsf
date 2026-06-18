# rorm — 轻量 Redis Player Data Codegen & Runtime

基于 Redis Hash 的游戏玩家数据存取框架。一个玩家的所有数据存在 `player:{playerID}` 这一个 Hash 下，codegen 根据 struct tag 自动生成类型安全的存取函数。

按职责拆成三个聚焦包:

- **`store`** — 进程内玩家数据缓存(blob 缓存 + 定时刷盘 + atomic HINCRBY)
- **`rank`** — 排行榜(基于 Sorted Set,带同分时间戳 tiebreaker)
- **`codec`** — blob 序列化协议(默认 msgpack,可插拔)

## 快速上手

### 1. 定义 Model

```go
package model

//go:generate go run server-base/rorm/cmd/datagen .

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
go run ./cmd/datagen ./example/model
```

生成文件：
- `rorm_gen.go` — 共享: `ErrNotFound`, `LoadPlayer`, `UnloadPlayer`
- `activitydata_gen.go` — `GetActivityData` / `SaveActivityData`
- `wallet_gen.go` — `Get/Incr/Set WalletCoins`, `Get/Incr/Set WalletDiamonds`

### 3. 使用生成函数

生成的存取函数都以 `*store.Store`(进程内缓存）为第一参数：

```go
// blob: 整存整取(读写都走缓存,后台定时刷盘)
activity, err := model.GetActivityData(ps, "1001")
err = model.SaveActivityData(ps, "1001", activity)

// atomic: 原子增减(立即落 Redis)
newCoins, err := model.IncrWalletCoins(ctx, ps, "1001", 500)
coins, err := model.GetWalletCoins(ps, "1001")
```

## Blob vs Atomic 选择建议

| 类型 | 适用场景 | 存储方式 | 写策略 |
|------|---------|---------|--------|
| **blob** (默认) | 活动进度、背包、设置等整存整取数据 | 经 codec 序列化为单 field（默认 msgpack） | 内存缓存 + 定时批量刷盘 |
| **atomic** (`orm:"name,atomic"`) | 金币、钻石、体力等需要原子增减 | 明文整数独立 field | 每次 HINCRBY 立即落 Redis |

规则：
- 需要 `HINCRBY` 的字段标 `atomic`，必须是 `int` 或 `int64`
- 其余字段自动归入 blob，整体序列化

## Codec（blob 序列化可插拔）

blob 字段的序列化走全局 `codec.Codec`，**默认 msgpack**（紧凑二进制、免 schema）。生成代码统一调用 `codec.Marshal/Unmarshal`，所以切换编码不需要改任何业务代码或重新生成——进程启动早期设一次即可：

```go
import "server-base/rorm/codec"

// 默认就是 msgpack,无需任何设置。

// 想切到 JSON / protobuf 等:实现 codec.Codec 接口,启动时设一次。
codec.SetCodec(myJSONCodec{})   // 之后所有 blob 的 Get/Save 自动走新编码
```

`codec.Codec` 接口：

```go
type Codec interface {
    Marshal(v any) ([]byte, error)
    Unmarshal(data []byte, v any) error
}
```

注意：
- codec 是**全局唯一**的，一个进程内所有 blob module 必须用同一种编码。
- atomic 字段是明文整数（要支持 `HINCRBY`），**不经过 codec**。

### protobuf 示例(已验证可运行)

`codecpb` 包提供了 protobuf 的 `codec.Codec` 实现,`example/pb` 是一个 protobuf module 示例:

```bash
go run ./example/protodemo
# 输出: 同一份数据 msgpack=110 字节 vs protobuf=44 字节,切换只需 codecpb.Install()
```

切换点只有一行:

```go
import "server-base/rorm/codec/codecpb"

codecpb.Install()   // 把全局 codec 设为 protobuf,业务代码不变
```

## Runtime（进程内缓存,store 包）

```go
import "server-base/rorm/store"

ps := store.NewStore(rdb, store.Options{
    FlushInterval: time.Second,  // 后台刷脏间隔
    FlushBatch:    100,          // 每轮最多刷几个玩家
})
defer ps.Close(ctx)

// 玩家上线: HGETALL 拉全量
ps.LoadPlayer(ctx, "1001")

// blob 走缓存
ps.SetField("1001", "activitydata", blob)
val, ok := ps.GetField("1001", "activitydata")

// atomic 立即落盘
ps.IncrField(ctx, "1001", "wallet:coins", 500)

// 玩家下线: flush dirty + 清缓存
ps.UnloadPlayer(ctx, "1001")
```

## 排行榜（rank 包）

```go
import "server-base/rorm/rank"

lb := rank.NewLeaderboard(rdb, "leaderboard:season1")

lb.Set(ctx, "player_42", 9500)
lb.Incr(ctx, "player_42", 100)

top10, _ := lb.TopN(ctx, 10)
r, _ := lb.Rank(ctx, "player_42")
around, _ := lb.Around(ctx, "player_42", 2) // 上下各2名
lb.Remove(ctx, "player_42")
```

同分排序：分数相同时，先达成者排在前面（通过把时间戳编码进 score 小数位实现）。

## 运行示例

```bash
make run
# 或
go run ./example/
```

内嵌 miniredis，无需外部 Redis，直接展示完整流程：上线→blob写→atomic写→flusher刷盘→排行榜→下线。

## 项目结构

```
rorm/                        # 框架包
├── cmd/datagen/main.go      # 代码生成工具 (go/types + goimports)
├── codec/
│   ├── codec.go             # Codec 抽象 (默认 msgpack, 可切换)
│   └── codec_test.go
├── store/
│   ├── store.go             # Store 类型 + 生命周期 (New/Load/Unload/Close)
│   ├── blob.go              # blob 字段缓存读写 (GetField/SetField)
│   ├── atomic.go            # atomic 字段原子读写 (IncrField/SetIntField)
│   ├── flusher.go           # 后台刷盘 loop
│   └── store_test.go
├── rank/
│   ├── leaderboard.go       # 排行榜组件
│   ├── leaderboard_test.go
│   └── helper_test.go
├── codecpb/codecpb.go       # protobuf codec 适配器 (可选, 复用)
├── example/                 # 示例与 demo (非框架)
│   ├── main.go              # 完整可运行示例 (msgpack)
│   ├── model/               # 示例 model + 生成产物
│   ├── pb/                  # protobuf module 示例 (mail.proto + 生成产物)
│   └── protodemo/main.go    # protobuf 切换可运行示例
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
