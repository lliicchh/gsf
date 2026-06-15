// 统一服务入口
//
// 用法:
//   go run ./cmd/server -service=lobby                  # lobby 第 1 个实例
//   go run ./cmd/server -service=lobby -instance=2      # lobby 第 2 个实例
//   go run ./cmd/server -service=dev                    # 开发模式（单进程全量）
//   go run ./cmd/server -service=battle -instance=3     # battle 第 3 个实例

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"server-base/gsf"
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

	// 初始化 Redis Store（共享给各服务使用）
	if cfg.Infra.Redis.Addr != "" {
		redisCfg := gsf.RedisStoreConfig{
			Addr:         cfg.Infra.Redis.Addr,
			Password:     cfg.Infra.Redis.Password,
			DB:           cfg.Infra.Redis.DB,
			PoolSize:     cfg.Infra.Redis.PoolSize,
			MinIdleConns: cfg.Infra.Redis.MinIdleConns,
			DialTimeout:  time.Duration(cfg.Infra.Redis.DialTimeout) * time.Second,
			ReadTimeout:  time.Duration(cfg.Infra.Redis.ReadTimeout) * time.Second,
			WriteTimeout: time.Duration(cfg.Infra.Redis.WriteTimeout) * time.Second,
		}

		var err error
		SharedStore, err = gsf.NewRedisStoreWithConfig(redisCfg)
		if err != nil {
			gsf.Logger.Warn("redis unavailable, running without persistence", "error", err)
		} else {
			defer SharedStore.Close()
		}
	}

	// 断线重连管理器
	reconnMgr := gsf.NewReconnectManager(30 * time.Second)
	defer reconnMgr.Stop()
	SharedReconnMgr = reconnMgr
	SharedInstanceID = cfg.InstanceID

	// 1. 创建路由 + 注册 handler
	router := gsf.NewRouter()
	RegisterService(cfg.ServiceType, router)

	// 2. 创建服务器
	opts := []gsf.Option{
		gsf.WithMaxConnections(cfg.MaxConnections),
		gsf.WithMaxMsgSize(uint32(cfg.MaxMsgSize)),
		gsf.WithReadTimeout(cfg.ReadTimeout),
		gsf.WithWriteTimeout(cfg.WriteTimeout),
		gsf.WithHeartbeat(cfg.HeartbeatInterval, cfg.HeartbeatTimeout),
		gsf.WithShutdownDrainTime(cfg.ShutdownDrainTime),
		gsf.WithMaxOutboundBufferSize(uint32(cfg.MaxOutboundBuffer)),
		gsf.WithRateLimit(cfg.RateLimitPerSecond, cfg.RateLimitBurst),
	}

	// 安全选项
	if cfg.XORKey != "" {
		opts = append(opts, gsf.WithXORKey([]byte(cfg.XORKey)))
	}
	if cfg.IPGuardMaxConnPerSec > 0 {
		opts = append(opts, gsf.WithIPGuard(cfg.IPGuardMaxConnPerSec, cfg.IPGuardBanDuration))
	}

	server, err := gsf.NewServer(cfg.GameAddr, router, opts...)
	if err != nil {
		log.Fatalf("服务器创建失败: %v", err)
	}

	// 设置 Codec
	switch cfg.Codec {
	case "protobuf":
		server.SetCodec(gsf.ProtobufCodec{})
	default:
		server.SetCodec(gsf.JSONCodec{})
	}

	// 启动 WebSocket（与 TCP 共享 session 管理）
	// WS 端口 = TCP 端口 + 10000（如 :9000 → :19000）
	if len(cfg.GameAddr) > 1 {
		server.StartWebSocket(":1" + cfg.GameAddr[1:])
	}

	// 注册服务到 etcd（让 Gateway 能发现）
	var discovery *gsf.ServiceDiscovery
	if cfg.Infra.Etcd.Endpoints != nil && cfg.ServiceType != "gateway" {
		var err error
		discovery, err = gsf.NewServiceDiscovery(cfg.Infra.Etcd.Endpoints)
		if err == nil {
			discovery.Register(&gsf.ServiceEntry{
				ServiceType: cfg.ServiceType,
				InstanceID:  cfg.InstanceID,
				GameAddr:    "localhost" + cfg.GameAddr, // :9100 → localhost:9100
			})
			defer discovery.Close()
		}
	}

	// 3. 集群（有 infra 配置 + peer 地址才启用）
	var cluster *gsf.Cluster
	if cfg.Infra.Etcd.Endpoints != nil && cfg.PeerAddr != "" {
		cluster = setupCluster(cfg, server)
		if cluster == nil {
			gsf.Logger.Warn("cluster setup failed, running standalone")
		}
	}

	// 注册重连消息 handler
	router.Handle(gsf.MsgTypeReconnect, func(s *gsf.Session, msg *gsf.Msg) {
		token := string(msg.Data)
		restored := reconnMgr.Restore(token)
		if restored == nil {
			gsf.SendError(s, gsf.ErrCodeUnauthorized, "reconnect token invalid or expired")
			return
		}

		// 恢复 session 数据到新连接
		uid := gsf.GetUID(restored)
		s.Set(gsf.AuthenticatedKey, true)
		s.Set(gsf.AuthUIDKey, uid)
		s.Set(gsf.AuthTimeKey, time.Now())

		// 复制业务数据
		if roomID, ok := gsf.SessionGet[string](restored, "battle_room"); ok && roomID != "" {
			s.Set("battle_room", roomID)
			// 重新绑定 session 到战斗房间
			if battleSvc != nil {
				if br := battleSvc.GetRoom(roomID); br != nil {
					br.room.RebindSession(uid, s)
				}
			}
		}

		// 生成新的重连 token
		reconnMgr.GenerateToken(s)

		// 更新 Redis 在线状态
		if SharedStore != nil {
			ctx := context.Background()
			SharedStore.SetOnline(ctx, uid, cfg.InstanceID)
			SharedStore.BindSession(ctx, uid, s.ID(), cfg.InstanceID)
		}

		gsf.Logger.Info("player reconnected",
			"uid", uid,
			"old_session", restored.ID(),
			"new_session", s.ID(),
		)

		// 通知客户端重连成功
		s.Send(&gsf.Msg{Type: gsf.MsgTypeReconnectToken, Data: []byte("reconnect_ok")})
	})

	// 4. 生命周期
	server.SetHooks(gsf.Hooks{
		OnSessionCreate: func(s *gsf.Session) error {
			// 记录连接时间（用于认证超时检测）
			gsf.SetConnTime(s)

			if cluster != nil {
				cluster.BindSession(s.ID())
			}
			gsf.Logger.Info("player online",
				"service", cfg.InstanceID,
				"session_id", s.ID(),
			)
			return nil
		},
		OnSessionDestroy: func(s *gsf.Session) {
			uid := gsf.GetUID(s)

			// 已认证的 session 暂存等待重连（而不是直接销毁）
			if uid != "" && s.HasReconnectToken() {
				reconnMgr.Park(s)
			}

			// 更新 Redis 状态
			if uid != "" && SharedStore != nil {
				ctx := context.Background()
				SharedStore.SetOffline(ctx, uid)
				SharedStore.UnbindSession(ctx, uid)
			}

			if cluster != nil {
				cluster.UnbindSession(s.ID())
			}
		},
		OnClusterRoomMsg: func(roomID string, msg *gsf.Msg) {
			server.Broadcast(msg)
		},
	})

	// 5. 认证超时监控（Gateway 模式下启用）
	if cfg.ServiceType == "gateway" {
		authWatcher := gsf.NewAuthTimeoutWatcher(server, 10*time.Second)
		authWatcher.Start()
		defer authWatcher.Stop()

		// Gateway: 订阅匹配结果推送
		StartMatchResultSubscription(server)
	}

	// 6. 健康检查
	if cfg.HealthAddr != "" {
		health := gsf.NewHealthServer(server, cfg.HealthAddr)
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

func setupCluster(cfg *ResolvedConfig, server *gsf.Server) *gsf.Cluster {
	registry, err := gsf.NewCombinedRegistry(cfg.Infra.Etcd.Endpoints, cfg.Infra.Redis.Addr)
	if err != nil {
		gsf.Logger.Warn("cluster: registry unavailable", "error", err)
		return nil
	}

	pubsub, err := gsf.NewNatsPubSub(cfg.Infra.Nats.URL)
	if err != nil {
		gsf.Logger.Warn("cluster: NATS unavailable", "error", err)
		return nil
	}

	var peer *gsf.TCPPeerTransport
	if cfg.PeerAddr != "" {
		peer, err = gsf.NewTCPPeerTransport(cfg.PeerAddr)
		if err != nil {
			gsf.Logger.Warn("cluster: peer listen failed", "error", err)
			return nil
		}
		registry.Etcd().SetCallbacks(
			func(info *gsf.NodeInfo) { peer.RegisterPeer(info.NodeID, info.PeerAddr) },
			func(nodeID string) { peer.RemovePeer(nodeID) },
		)
	}

	cluster := gsf.NewCluster(gsf.ClusterConfig{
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
	logCfg := gsf.LogConfig{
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
		return gsf.InitLoggerMultiOutput(logCfg)
	}
	return gsf.InitLogger(logCfg)
}
