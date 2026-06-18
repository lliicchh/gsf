// 统一服务入口（从 examples/ 目录运行,或 `make -C examples run`）
//
// 用法:
//   go run ./gameserver -service=lobby                  # lobby 第 1 个实例
//   go run ./gameserver -service=lobby -instance=2      # lobby 第 2 个实例
//   go run ./gameserver -service=dev                    # 开发模式（单进程全量）
//   go run ./gameserver -service=battle -instance=3     # battle 第 3 个实例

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

	"server-base/rorm/store"
)

var (
	configPath  = flag.String("config", "config/config.yaml", "配置文件路径")
	serviceType = flag.String("service", "dev", "服务类型: gateway/lobby/social/match/battle/dev")
	instance    = flag.Int("instance", 1, "实例编号 (从 1 开始)")
)

func main() {
	flag.Parse()

	cfg, err := LoadAndResolve(*configPath, *serviceType, *instance)
	if err != nil {
		log.Fatalf("配置加载失败: %v", err)
	}

	logCloser := initLogger(cfg)
	if logCloser != nil {
		defer logCloser.Close()
	}

	fmt.Printf("=== [%s] %s 启动中 ===\n", cfg.ServiceType, cfg.InstanceID)

	initSharedResources(cfg)
	if SharedStore != nil {
		defer SharedStore.Close()
	}
	if SharedPData != nil {
		defer SharedPData.Close(context.Background())
	}
	defer SharedReconnMgr.Stop()
	defer func() {
		if battleSvc != nil {
			battleSvc.Close()
		}
	}()

	router := gsf.NewRouter()
	RegisterService(cfg.ServiceType, router)

	server := createServer(cfg, router)
	cluster := setupOptionalCluster(cfg, server)

	registerReconnectHandler(router, cfg)
	setupLifecycleHooks(server, cfg, cluster)
	setupGatewayExtras(cfg, server)
	startHealthCheck(cfg, server)
	setupConfigHotReload(server)
	setupGracefulShutdown(cfg, server, cluster)
	printStartupInfo(cfg)

	if err := server.Start(); err != nil {
		log.Fatalf("启动失败: %v", err)
	}
}

// ============================================================
// 初始化子步骤
// ============================================================

func initSharedResources(cfg *ResolvedConfig) {
	// Redis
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
			// 初始化 rorm 玩家数据缓存，复用 SharedStore 的 Redis 连接
			SharedPData = store.NewStore(SharedStore.Client(), store.Options{
				FlushInterval: time.Second,
				FlushBatch:    100,
			})
		}
	}

	// NATS RPC（所有服务共享，用于跨服推送）
	if cfg.Infra.Nats.URL != "" {
		var err error
		SharedRPC, err = gsf.NewServiceRPC(cfg.Infra.Nats.URL, cfg.InstanceID)
		if err != nil {
			gsf.Logger.Warn("nats unavailable", "error", err)
		}
	}

	// 断线重连
	SharedReconnMgr = gsf.NewReconnectManager(30 * time.Second)
	SharedInstanceID = cfg.InstanceID
}

func createServer(cfg *ResolvedConfig, router *gsf.Router) *gsf.Server {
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
	server.Metrics().ServiceID = cfg.InstanceID

	switch cfg.Codec {
	case "msgpack":
		server.SetCodec(gsf.MsgpackCodec{})
	default:
		server.SetCodec(gsf.JSONCodec{})
	}

	// WebSocket 端口 = TCP 端口 + 10000
	if len(cfg.GameAddr) > 1 {
		server.StartWebSocket(":1" + cfg.GameAddr[1:])
	}

	// 注册到 etcd
	if cfg.Infra.Etcd.Endpoints != nil && cfg.ServiceType != "gateway" {
		discovery, err := gsf.NewServiceDiscovery(cfg.Infra.Etcd.Endpoints)
		if err == nil {
			discovery.Register(&gsf.ServiceEntry{
				ServiceType: cfg.ServiceType,
				InstanceID:  cfg.InstanceID,
				GameAddr:    "localhost" + cfg.GameAddr,
			})
			// Note: discovery.Close() handled by graceful shutdown
		}
	}

	return server
}

func setupOptionalCluster(cfg *ResolvedConfig, server *gsf.Server) *gsf.Cluster {
	if cfg.Infra.Etcd.Endpoints == nil || cfg.PeerAddr == "" {
		return nil
	}
	cluster := setupCluster(cfg, server)
	if cluster == nil {
		gsf.Logger.Warn("cluster setup failed, running standalone")
	}
	return cluster
}

func registerReconnectHandler(router *gsf.Router, cfg *ResolvedConfig) {
	router.Handle(gsf.MsgTypeReconnect, func(s *gsf.Session, msg *gsf.Msg) {
		token := string(msg.Data)
		restored := SharedReconnMgr.Restore(token)
		if restored == nil {
			gsf.SendError(s, gsf.ErrCodeUnauthorized, "reconnect token invalid or expired")
			return
		}

		uid := gsf.GetUID(restored)
		s.Set(gsf.AuthenticatedKey, true)
		s.BindUID(uid) // 重建 UID→Session 索引,指向重连后的新会话(否则 FindSessionByUID 找不到)
		s.Set(gsf.AuthTimeKey, time.Now())

		// 恢复战斗房间绑定
		if roomID, ok := gsf.SessionGet[string](restored, "battle_room"); ok && roomID != "" {
			s.Set("battle_room", roomID)
			if battleSvc != nil {
				if br := battleSvc.GetRoom(roomID); br != nil {
					br.room.RebindSession(uid, s)
				}
			}
		}

		SharedReconnMgr.GenerateToken(s)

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
		s.Send(&gsf.Msg{Type: gsf.MsgTypeReconnectToken, Data: []byte("reconnect_ok")})
	})
}

func setupLifecycleHooks(server *gsf.Server, cfg *ResolvedConfig, cluster *gsf.Cluster) {
	server.SetHooks(gsf.Hooks{
		OnSessionCreate: func(s *gsf.Session) error {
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
			// 该会话销毁时,框架已做过 UID 索引清理。若此刻仍能按 UID 找到会话,
			// 说明玩家已被同 UID 的新会话(快速重连)接管,本会话是被取代的旧会话,
			// 不能把玩家标记离线/卸载数据,只做连接级清理。
			if uid != "" && server.FindSessionByUID(uid) != nil {
				if cluster != nil {
					cluster.UnbindSession(s.ID())
				}
				return
			}

			if uid != "" && s.HasReconnectToken() {
				SharedReconnMgr.Park(s)
			}
			if uid != "" && SharedStore != nil {
				ctx := context.Background()
				SharedStore.SetOffline(ctx, uid)
				SharedStore.UnbindSession(ctx, uid)
			}
			// rorm: 玩家下线,刷 dirty blob 并释放缓存
			if uid != "" && SharedPData != nil {
				SharedPData.UnloadPlayer(context.Background(), uid)
			}
			if cluster != nil {
				cluster.UnbindSession(s.ID())
			}
		},
		OnClusterRoomMsg: func(roomID string, msg *gsf.Msg) {
			server.Broadcast(msg)
		},
	})
}

func setupGatewayExtras(cfg *ResolvedConfig, server *gsf.Server) {
	if cfg.ServiceType != "gateway" {
		return
	}
	authWatcher := gsf.NewAuthTimeoutWatcher(server, 10*time.Second)
	authWatcher.Start()
	StartMatchResultSubscription(server)
	StartItemChangeSubscription(server)
}

func startHealthCheck(cfg *ResolvedConfig, server *gsf.Server) {
	if cfg.HealthAddr == "" {
		return
	}
	health := gsf.NewHealthServer(server, cfg.HealthAddr)
	health.Start()
}

// setupConfigHotReload 注册配置热更新回调，运行期间修改 config.yaml 可动态生效的参数：
//   - 限流参数（rate_limit_per_second / rate_limit_burst）
//   - 日志级别（log.level）
func setupConfigHotReload(server *gsf.Server) {
	OnConfigChange(func(raw *RawConfig) {
		// 热更新限流参数
		rps := raw.Defaults.RateLimitPerSecond
		burst := raw.Defaults.RateLimitBurst
		if rps > 0 || burst > 0 {
			server.HotConfig().UpdateRateLimit(rps, burst)
			gsf.Logger.Info("config hot-reload: rate limit updated",
				"rate_limit_per_second", rps,
				"rate_limit_burst", burst,
			)
		}

		// 热更新日志级别
		if raw.Log.Level != "" {
			gsf.SetLogLevel(raw.Log.Level)
			gsf.Logger.Info("config hot-reload: log level updated", "level", raw.Log.Level)
		}
	})
}

func setupGracefulShutdown(cfg *ResolvedConfig, server *gsf.Server, cluster *gsf.Cluster) {
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		sig := <-sigCh
		fmt.Printf("\n[%s] 收到信号 %v，正在优雅停止...\n", cfg.InstanceID, sig)
		if cluster != nil {
			cluster.Stop()
		}
		server.Stop() // drain + 关闭连接 → Start() 返回 → main 退出 → defer 执行清理
	}()
}

func printStartupInfo(cfg *ResolvedConfig) {
	fmt.Printf("  服务: %s (实例 %d)\n", cfg.ServiceType, cfg.Instance)
	fmt.Printf("  游戏: %s\n", cfg.GameAddr)
	if cfg.PeerAddr != "" {
		fmt.Printf("  直连: %s\n", cfg.PeerAddr)
	}
	if cfg.HealthAddr != "" {
		fmt.Printf("  健康: %s\n", cfg.HealthAddr)
	}
	fmt.Println()
}

// ============================================================
// 集群 & 日志
// ============================================================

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
