# server-base

轻量级 Go 游戏服务器框架。业务层只需要关注消息定义和逻辑实现，网络层全部由框架搞定。

## 使用流程（3 步）

### Step 1：定义消息（proto 文件）

```proto
// proto/game.proto
syntax = "proto3";
package game;

message MoveReq {
  float x = 1;
  float y = 2;
}

message MoveResp {
  bool ok = 1;
}
```

约定：`Req` 结尾的是请求，`Resp` 结尾的是响应，名字前缀相同的自动配对。

### Step 2：生成代码

```bash
go run ./cmd/protogen -input=proto/game.proto -outdir=gen -package=gen
```

会自动生成：
- `gen/messages.go` — 消息结构体
- `gen/handlers.go` — 类型常量 + Handler 接口 + 路由注册函数

### Step 3：实现业务逻辑

```go
// 实现生成的 GameHandler 接口
type MyGame struct{}

func (g *MyGame) HandleMove(s *network.Session, req *gen.MoveReq) (*gen.MoveResp, error) {
    fmt.Printf("玩家移动到 x=%.1f y=%.1f\n", req.X, req.Y)
    return &gen.MoveResp{Ok: true}, nil
}

// main.go
func main() {
    router := network.NewRouter()
    gen.RegisterHandlers(router, &MyGame{})

    server, _ := network.NewServer(":8901", router)
    server.Start()
}
```

完了。三步搞定。

---

## 框架提供什么

| 你不用管的 | 框架自动处理 |
|-----------|-------------|
| TCP 连接管理 | accept、读写循环、关闭 |
| 协议编解码 | 10 字节 header + body，自动序列号 |
| 心跳检测 | 服务端主动 ping，超时自动踢 |
| 握手鉴权 | 连接建立时版本协商 + token 验证 |
| 慢客户端保护 | 出站缓冲区超限自动断开 |
| 速率限制 | 每 session 令牌桶限流 |
| panic 保护 | handler panic 不影响其他连接 |
| 优雅关闭 | 通知客户端 → 排水 → 关闭 |
| 日志 | 结构化 JSON 日志 (slog) |
| 指标 | 连接数、消息量、错误数等 |
| 健康检查 | /healthz /readyz /metrics HTTP 端点 |

## 项目结构

```
server-base/
├── network/          # 框架核心（不需要改）
├── proto/            # 你的消息定义
├── gen/              # 自动生成的代码（不要手改）
├── cmd/protogen/     # 代码生成工具
└── demo/             # 示例
```

## 配置

```go
server, _ := network.NewServer(":8901", router,
    network.WithHeartbeat(10*time.Second, 30*time.Second),
    network.WithMaxConnections(5000),
    network.WithMaxMsgSize(64*1024),
    network.WithRateLimit(100, 200),           // 100条/秒，突发200
    network.WithAuthenticator(myAuthFunc),      // 握手时验证 token
    network.WithTLS(tlsConfig),                 // 可选 TLS
)
```

## 运行时热更新

```go
server.HotConfig().UpdateRateLimit(200, 400)
server.HotConfig().UpdateHeartbeat(5*time.Second, 15*time.Second)
```

## 中间件

```go
router := network.NewRouter()
router.Use(network.LogMiddleware())           // 全局日志
router.Use(network.TracingMiddleware())       // 分布式追踪

// 分组：某些消息共享鉴权中间件
authGroup := router.Group(authMiddleware)
authGroup.Handle(10, handleMove)
authGroup.Handle(12, handleChat)
```

## 健康检查

```go
health := network.NewHealthServer(server, ":8080")
health.Start()
// GET :8080/healthz  → 存活探针
// GET :8080/readyz   → 就绪探针
// GET :8080/metrics  → JSON 指标
```
