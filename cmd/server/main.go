// 统一服务入口
//
// 用法:
//   go run ./cmd/server -service=lobby                  # lobby 第 1 个实例
//   go run ./cmd/server -service=lobby -instance=2      # lobby 第 2 个实例
//   go run ./cmd/server -service=dev                    # 开发模式（单进程全量）
//   go run ./cmd/server -service=battle -instance=3     # battle 第 3 个实例

package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"server-base/network"
)

var (
	configPath  = flag.String("config", "config/config.yaml", "配置文件路径")
	serviceType = flag.String("service", "dev", "服务类型: gateway/lobby/social/match/battle/dev")
	instance    = flag.Int("instance", 1, "实例编号 (从 1 开始)")
)

func main() {
	flag.Parse()

	// 加载并解析配置
	cfg, err := LoadAndResolve(*configPath, *serviceType, *instance)
	if err != nil {
		log.Fatalf("配置加载失败: %v", err)
	}

	// 初始化日志
	logCloser := initLogger(cfg)
	if logCloser != nil {
		defer logCloser.Close()
	}

	fmt.Printf("=== [%s] %s 启动中 ===\n", cfg.ServiceType, cfg.InstanceID)

	// 1. 创建路由 + 注册 handler
	router := network.NewRouter()
	RegisterService(cfg.ServiceType, router)

	// 2. 创建服务器
	server, err := network.NewServer(cfg.GameAddr, router,
		network.WithMaxConnections(cfg.MaxConnections),
		network.WithMaxMsgSize(uint32(cfg.MaxMsgSize)),
		network.WithReadTimeout(cfg.ReadTimeout),
		network.WithWriteTimeout(cfg.WriteTimeout),
		network.WithHeartbeat(cfg.HeartbeatInterval, cfg.HeartbeatTimeout),
		network.WithShutdownDrainTime(cfg.ShutdownDrainTime),
		network.WithMaxOutboundBufferSize(uint32(cfg.MaxOutboundBuffer)),
		network.WithRateLimit(cfg.RateLimitPerSecond, cfg.RateLimitBurst),
	)
	if err != nil {
		log.Fatalf("服务器创建失败: %v", err)
	}

	// 设置 Codec
	switch cfg.Codec {
	case "protobuf":
		server.SetCodec(network.ProtobufCodec{})
	default:
		server.SetCodec(network.JSONCodec{})
	}

	// 启动 WebSocket（与 TCP 共享 session 管理）
	// WS 端口 = TCP 端口 + 10000（如 :9000 → :19000）
	if len(cfg.GameAddr) > 1 {
		server.StartWebSocket(":1" + cfg.GameAddr[1:])
	}

	// 3. 集群（有 infra 配置 + peer 地址才启用）
	var cluster *network.Cluster
	if cfg.Infra.Etcd.Endpoints != nil && cfg.PeerAddr != "" {
		cluster = setupCluster(cfg, server)
		if cluster == nil {
			network.Logger.Warn("cluster setup failed, running standalone")
		}
	}

	// 4. 生命周期
	server.SetHooks(network.Hooks{
		OnSessionCreate: func(s *network.Session) {
			if cluster != nil {
				cluster.BindSession(s.ID())
			}
			network.Logger.Info("player online",
				"service", cfg.InstanceID,
				"session_id", s.ID(),
			)
		},
		OnSessionDestroy: func(s *network.Session) {
			if cluster != nil {
				cluster.UnbindSession(s.ID())
			}
		},
		OnClusterRoomMsg: func(roomID string, msg *network.Msg) {
			server.Broadcast(msg)
		},
	})

	// 5. 健康检查
	if cfg.HealthAddr != "" {
		health := network.NewHealthServer(server, cfg.HealthAddr)
		health.Start()
	}

	// 6. 优雅关闭
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		fmt.Printf("\n[%s] 正在停止...\n", cfg.InstanceID)
		if cluster != nil {
			cluster.Stop()
		}
		server.Stop()
		os.Exit(0)
	}()

	// 打印启动信息
	fmt.Printf("  服务: %s (实例 %d)\n", cfg.ServiceType, cfg.Instance)
	fmt.Printf("  游戏: %s\n", cfg.GameAddr)
	if cfg.PeerAddr != "" {
		fmt.Printf("  直连: %s\n", cfg.PeerAddr)
	}
	if cfg.HealthAddr != "" {
		fmt.Printf("  健康: %s\n", cfg.HealthAddr)
	}
	fmt.Println()

	if err := server.Start(); err != nil {
		log.Fatalf("启动失败: %v", err)
	}
}

func setupCluster(cfg *ResolvedConfig, server *network.Server) *network.Cluster {
	registry, err := network.NewCombinedRegistry(cfg.Infra.Etcd.Endpoints, cfg.Infra.Redis.Addr)
	if err != nil {
		network.Logger.Warn("cluster: registry unavailable", "error", err)
		return nil
	}

	pubsub, err := network.NewNatsPubSub(cfg.Infra.Nats.URL)
	if err != nil {
		network.Logger.Warn("cluster: NATS unavailable", "error", err)
		return nil
	}

	var peer *network.TCPPeerTransport
	if cfg.PeerAddr != "" {
		peer, err = network.NewTCPPeerTransport(cfg.PeerAddr)
		if err != nil {
			network.Logger.Warn("cluster: peer listen failed", "error", err)
			return nil
		}
		registry.Etcd().SetCallbacks(
			func(info *network.NodeInfo) { peer.RegisterPeer(info.NodeID, info.PeerAddr) },
			func(nodeID string) { peer.RemovePeer(nodeID) },
		)
	}

	cluster := network.NewCluster(network.ClusterConfig{
		NodeID:   cfg.InstanceID,
		Peer:     peer,
		PubSub:   pubsub,
		Registry: registry,
	}, server)

	registry.Register(cfg.InstanceID, cfg.PeerAddr)
	cluster.Start()
	return cluster
}

func initLogger(cfg *ResolvedConfig) io.Closer {
	logCfg := network.LogConfig{
		Level:      cfg.Log.Level,
		Format:     cfg.Log.Format,
		Output:     cfg.Log.Output,
		MaxSize:    cfg.Log.MaxSize,
		MaxBackups: cfg.Log.MaxBackups,
		MaxAge:     cfg.Log.MaxAge,
		Compress:   true,
	}
	if logCfg.Level == "" {
		logCfg.Level = "info"
	}
	if logCfg.Format == "" {
		logCfg.Format = "json"
	}
	if logCfg.Output == "" {
		logCfg.Output = "stdout"
	}
	if logCfg.MaxSize == 0 {
		logCfg.MaxSize = 100
	}
	if logCfg.MaxBackups == 0 {
		logCfg.MaxBackups = 10
	}
	if logCfg.MaxAge == 0 {
		logCfg.MaxAge = 30
	}
	if cfg.Log.Compress != nil {
		logCfg.Compress = *cfg.Log.Compress
	}

	if logCfg.Output != "stdout" && logCfg.Output != "stderr" {
		return network.InitLoggerMultiOutput(logCfg)
	}
	return network.InitLogger(logCfg)
}
