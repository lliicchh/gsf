# GSF — Game Server Framework

生产级 Go 游戏服务器框架。业务层只需关注消息定义和逻辑实现。

## 快速开始

示例及其工具链都在 `examples/` 下,统一用 `make -C examples <target>`(或 `cd examples` 后 `make`)操作。

```bash
# 1. 定义消息
vim examples/proto/game.proto

# 2. 生成代码（proto → gen，rorm model → 存取代码）
make -C examples gen

# 3. 实现业务逻辑（实现生成的接口）

# 4. 启动（开发模式）
make -C examples run
```

## 项目结构

框架(`gsf`、`rorm`)各自是独立 module;其余全部是基于框架的示例,连同其构建/运行工具链(Makefile、Dockerfile、scripts 等)都收在 `examples/` 下。顶层只保留框架与仓库级文件。

```
server-base/
├── gsf/                  # 框架 module — 网络/路由/会话/集群/可观测;cmd/protogen 协议 codegen
├── rorm/                 # 框架 module — 玩家数据存取 (store/rank/codec);cmd/datagen 存取 codegen
├── examples/             # 基于框架的示例 + 工具链
│   ├── gameserver/       # 完整游戏服（gateway/lobby/social/match/battle）
│   ├── client/           # 客户端示例
│   ├── chatroom/         # 聊天室示例
│   ├── proto/            # 消息定义（.proto 文件）
│   ├── gen/              # protogen 生成的代码（gsf/cmd/protogen 产出）
│   ├── bench/            # 压测工具
│   ├── config/           # yaml 配置
│   ├── scripts/          # 启动/停止脚本
│   ├── Makefile          # 构建/生成/运行/压测/docker
│   ├── Dockerfile
│   └── docker-compose.yaml
├── go.mod / go.sum       # examples 所在 module(经 replace 引用 gsf、rorm)
└── README.md
```

## 前端 (TypeScript) 接入

`make -C examples proto` 在生成 Go 代码的同时,从**同一份 `.proto`** 生成 TS 接口到 `examples/ts/`(`export interface` + `MsgType` 常量 + `index.ts` barrel)。前后端共用一份协议真相,wire 为 JSON。

```ts
import { BattleStateSyncNotify, MsgTypeBattleStateSyncNotify } from "./ts";

ws.onmessage = (ev) => {
  const { type, data } = JSON.parse(ev.data);
  if (type === MsgTypeBattleStateSyncNotify) {
    const sync = data as BattleStateSyncNotify;
    // sync.players[i].max_hp ...
  }
};
```

### 输出到真实前端工程

默认生成到 `examples/ts/`。接入实际 TS 前端时,把 `examples/Makefile` 的 `TS_DIR` 指向前端的协议目录即可(或直接 `cd gsf && go run ./cmd/protogen ... -ts-out=<path>`):

```makefile
# examples/Makefile
TS_DIR := ../../<your-frontend>/src/protocol   # 改成你的前端协议目录
```

之后 `make -C examples proto` 会把 `.ts` 直接生成进前端工程,纳入前端的版本管理与构建。

### 类型约定(跨语言对齐)

- 字段名用 proto 原名(snake_case),与 Go 端 `json` tag 一致。
- `bytes` → base64 `string`;`bool` → `boolean`;float/32 位整型 → `number`。
- **64 位整型(int64/uint64/...)→ `string`**:遵循 proto3 JSON 规范,Go 端用 `json:",string"`,避免 JS `number` 超过 2^53 丢精度。前端按字符串处理(必要时 `BigInt(x)`)。

> 默认/推荐前端 wire 是 JSON(易调试、TS 接口直接用)。`config.codec` 也可切 `msgpack`(二进制更紧凑,同样作用于生成的 struct);此时前端用 `@msgpack/msgpack` 解码,生成的 TS 接口字段名不变,但 64 位整型会是 `number`/`bigint` 而非 `string`(msgpack 二进制无精度问题)。

## 框架能力

| 分类 | 能力 |
|------|------|
| 协议 | TCP + WebSocket 双协议、10字节 header、序列号、版本协商 |
| 路由 | 消息类型注册、中间件链、分组路由、panic recover |
| 编解码 | JSON / msgpack 可切换(`config.codec`,均作用于 protogen 生成的普通 struct) |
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

在 `examples/` 目录下操作(或 `cd examples`):

```bash
# 开发模式（单进程，不依赖基础设施）
go run ./gameserver -service=dev

# 生产模式（每个服务独立进程）
go run ./gameserver -service=gateway
go run ./gameserver -service=lobby -instance=1
go run ./gameserver -service=lobby -instance=2
go run ./gameserver -service=battle -instance=1

# 脚本启动
./scripts/start.sh            # 按配置启动全部
./scripts/start.sh -n 2       # 每种服务 2 个实例
./scripts/stop.sh

# Docker（在 examples/ 下）
docker compose up
```

## 配置

一个文件定义所有服务（`examples/config/config.yaml`）：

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
cd examples && go run ./bench -addr=:9000 -clients=1000 -duration=30s -rate=100
```

## 依赖

- Go 1.26+
- NATS（集群模式）
- etcd（节点发现）
- Redis（session 路由）

开发模式（`-service=dev`）不需要任何外部依赖。
