# GSF — Game Server Framework

生产级 Go 游戏服务器框架。业务层只需关注消息定义和逻辑实现。

## 快速开始

```bash
# 1. 定义消息
vim proto/game.proto

# 2. 生成代码
go run ./cmd/protogen -input=proto/ -outdir=gen -package=gen

# 3. 实现业务逻辑（实现生成的接口）

# 4. 启动
go run ./cmd/server -service=dev
```

## 项目结构

```
server-base/
├── gsf/              # 框架核心包
├── proto/            # 消息定义（.proto 文件）
├── gen/              # 自动生成的代码
├── cmd/
│   ├── server/       # 服务端入口（统一配置启动）
│   ├── protogen/     # 代码生成工具
│   └── bench/        # 压测工具
├── config/           # yaml 配置
├── scripts/          # 启动/停止脚本
├── demo/             # 示例
└── docker-compose.yaml
```

## 框架能力

| 分类 | 能力 |
|------|------|
| 协议 | TCP + WebSocket 双协议、10字节 header、序列号、版本协商 |
| 路由 | 消息类型注册、中间件链、分组路由、panic recover |
| 编解码 | JSON / Protobuf 可切换 |
| 安全 | TLS、IP 限流/封禁、握手鉴权、HMAC 签名、速率限制 |
| 集群 | NATS pub/sub + TCP 直连混合模式、etcd 节点发现、Redis session 路由 |
| 可观测 | 结构化日志(slog)、Metrics(JSON+Prometheus)、健康检查 |
| 运维 | 热配置、优雅关闭、日志切割、断线重连 |
| 工具 | 代码生成、压测工具、Client SDK |

## 服务架构

```
客户端 → Gateway → Lobby / Social / Match / Battle
```

每种服务独立进程，通过 NATS/TCP 通信。所有服务共享一份配置文件。

## 启动方式

```bash
# 开发模式（单进程，不依赖基础设施）
go run ./cmd/server -service=dev

# 生产模式（每个服务独立进程）
go run ./cmd/server -service=gateway
go run ./cmd/server -service=lobby -instance=1
go run ./cmd/server -service=lobby -instance=2
go run ./cmd/server -service=battle -instance=1

# 脚本启动
./scripts/start.sh            # 按配置启动全部
./scripts/start.sh -n 2       # 每种服务 2 个实例
./scripts/stop.sh

# Docker
docker compose up
```

## 配置

一个文件定义所有服务（`config/config.yaml`）：

```yaml
services:
  lobby:
    base_port: 9100       # 实例1=:9100, 实例2=:9101 ...
    instances: 2
    max_connections: 10000

  battle:
    base_port: 9400
    instances: 3
    heartbeat_interval: "5s"
    rate_limit_per_second: 300
```

## 客户端 SDK

```go
client, _ := gsf.Dial(":9000")
defer client.Close()

client.Start(func(msg *gsf.Msg) {
    fmt.Println("收到推送:", msg.Type)
})

// 请求-响应（同步）
var resp MyResp
client.RequestProto(reqType, &req, respType, &resp, 2*time.Second)

// 发了就走（异步）
client.SendProto(msgType, &req)
```

## 压测

```bash
go run ./cmd/bench -addr=:9000 -clients=1000 -duration=30s -rate=100
```

## 依赖

- Go 1.26+
- NATS（集群模式）
- etcd（节点发现）
- Redis（session 路由）

开发模式（`-service=dev`）不需要任何外部依赖。
