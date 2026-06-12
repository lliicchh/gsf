// Package gsf (Game Server Framework) 是一个生产级 Go 游戏服务器框架。
//
// 框架提供完整的网络层能力，业务层只需关注消息定义和逻辑实现：
//
//   - 连接管理：TCP + WebSocket 双协议支持
//   - 消息路由：按类型分发，支持中间件链
//   - 编解码：JSON / Protobuf 可切换
//   - 集群通信：节点直连 + NATS pub/sub 混合模式
//   - 安全防护：TLS、IP 限流、消息签名、速率限制
//   - 可观测性：结构化日志、Metrics、健康检查
//   - 断线重连：Session 暂存 + Token 恢复
//
// 快速开始:
//
//	router := gsf.NewRouter()
//	router.Handle(10, func(s *gsf.Session, msg *gsf.Msg) {
//	    s.Send(&gsf.Msg{Type: 11, Data: []byte("pong")})
//	})
//
//	server, _ := gsf.NewServer(":9000", router)
//	server.Start()
//
// 客户端:
//
//	client, _ := gsf.Dial(":9000")
//	client.Start(func(msg *gsf.Msg) { fmt.Println(msg) })
//	client.Send(&gsf.Msg{Type: 10, Data: []byte("ping")})
package gsf
