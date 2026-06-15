# 示例

## gameserver — 完整游戏服务器

模拟真实游戏后端架构：Gateway / Lobby / Social / Match / Battle 多服务拆分。

```bash
# 开发模式（单进程，所有服务全量注册，不需要 etcd/redis/nats）
go run ./examples/gameserver -service=dev

# 生产模式（每种服务独立进程，需要 etcd + redis + nats）
go run ./examples/gameserver -service=gateway
go run ./examples/gameserver -service=lobby -instance=1
go run ./examples/gameserver -service=lobby -instance=2
go run ./examples/gameserver -service=social
go run ./examples/gameserver -service=match
go run ./examples/gameserver -service=battle -instance=1

# 脚本批量启动
./scripts/start.sh         # 全部服务
./scripts/start.sh -n 2    # 每种服务 2 个实例
./scripts/stop.sh
```

配置文件：`config/config.yaml`

---

## chatroom — 聊天室

演示 gsf 核心功能：路由注册、中间件、Session 数据、房间广播、错误响应。

```bash
# 启动服务端
go run ./examples/chatroom

# 启动客户端（另开终端，可开多个）
go run ./examples/chatroom/client -nick=Alice
go run ./examples/chatroom/client -nick=Bob
```

功能：
- 登录（设置昵称）
- 聊天（房间广播）
- 上下线通知
- 错误处理（未登录时发聊天会收到错误）
- 支持 TCP(:9000) 和 WebSocket(:19000/ws)

---

## client — 通用测试客户端

连接 gameserver 并发送各种消息类型。

```bash
# 连接 dev 模式（默认 :9000）
go run ./examples/client

# 连接指定端口
go run ./examples/client :9100
```

---

## 压测

```bash
# 200 连接，每连接 100 msg/s，持续 10 秒
go run ./cmd/bench -addr=:9000 -clients=200 -duration=10s -rate=100
```
