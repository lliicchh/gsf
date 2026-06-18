package main

import (
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

// ============================================================
// 统一配置结构
// ============================================================

// RawConfig 原始 yaml 结构
type RawConfig struct {
	Infra    InfraConfig              `koanf:"infra"`
	Log      LogCfg                   `koanf:"log"`
	Defaults ServiceDefaults          `koanf:"defaults"`
	Security SecurityConfig           `koanf:"security"`
	Services map[string]ServiceConfig `koanf:"services"`
}

type SecurityConfig struct {
	XORKey               string `koanf:"xor_key"`
	IPGuardMaxConnPerSec int    `koanf:"ip_guard_max_conn_per_sec"`
	IPGuardBanDuration   string `koanf:"ip_guard_ban_duration"`
	AuthSecret           string `koanf:"auth_secret"`
	AuthTimeoutSec       int    `koanf:"auth_timeout"`
	MaxAuthAttempts      int    `koanf:"max_auth_attempts"`
}

type InfraConfig struct {
	Etcd  EtcdConfig  `koanf:"etcd"`
	Redis RedisConfig `koanf:"redis"`
	Nats  NatsConfig  `koanf:"nats"`
}

type EtcdConfig struct {
	Endpoints []string `koanf:"endpoints"`
}

type RedisConfig struct {
	Addr         string `koanf:"addr"`
	Password     string `koanf:"password"`
	DB           int    `koanf:"db"`
	PoolSize     int    `koanf:"pool_size"`
	MinIdleConns int    `koanf:"min_idle_conns"`
	DialTimeout  int    `koanf:"dial_timeout"`
	ReadTimeout  int    `koanf:"read_timeout"`
	WriteTimeout int    `koanf:"write_timeout"`
}

type NatsConfig struct {
	URL string `koanf:"url"`
}

type LogCfg struct {
	Level      string `koanf:"level"`
	Format     string `koanf:"format"`
	Output     string `koanf:"output"`
	MaxSize    int    `koanf:"max_size"`
	MaxBackups int    `koanf:"max_backups"`
	MaxAge     int    `koanf:"max_age"`
	Compress   *bool  `koanf:"compress"`
}

type ServiceDefaults struct {
	MaxMsgSize         int    `koanf:"max_msg_size"`
	ReadTimeout        string `koanf:"read_timeout"`
	WriteTimeout       string `koanf:"write_timeout"`
	HeartbeatInterval  string `koanf:"heartbeat_interval"`
	HeartbeatTimeout   string `koanf:"heartbeat_timeout"`
	ShutdownDrainTime  string `koanf:"shutdown_drain_time"`
	MaxOutboundBuffer  int    `koanf:"max_outbound_buffer"`
	RateLimitPerSecond int    `koanf:"rate_limit_per_second"`
	RateLimitBurst     int    `koanf:"rate_limit_burst"`
	Codec              string `koanf:"codec"`
}

type ServiceConfig struct {
	BasePort       int `koanf:"base_port"`
	PeerBasePort   int `koanf:"peer_base_port"`
	HealthBasePort int `koanf:"health_base_port"`
	Instances      int `koanf:"instances"`

	MaxConnections     int    `koanf:"max_connections"`
	MaxMsgSize         int    `koanf:"max_msg_size"`
	ReadTimeout        string `koanf:"read_timeout"`
	WriteTimeout       string `koanf:"write_timeout"`
	HeartbeatInterval  string `koanf:"heartbeat_interval"`
	HeartbeatTimeout   string `koanf:"heartbeat_timeout"`
	ShutdownDrainTime  string `koanf:"shutdown_drain_time"`
	MaxOutboundBuffer  int    `koanf:"max_outbound_buffer"`
	RateLimitPerSecond *int   `koanf:"rate_limit_per_second"`
	RateLimitBurst     *int   `koanf:"rate_limit_burst"`

	// Gateway 专用
	ForwardQueueSize int `koanf:"forward_queue_size"`
	ForwardWorkers   int `koanf:"forward_workers"`
}

// ============================================================
// 解析后的运行时配置（给某个具体实例用）
// ============================================================

type ResolvedConfig struct {
	ServiceType string
	InstanceID  string
	Instance    int

	GameAddr   string
	PeerAddr   string
	HealthAddr string

	MaxConnections     int
	MaxMsgSize         int
	ReadTimeout        time.Duration
	WriteTimeout       time.Duration
	HeartbeatInterval  time.Duration
	HeartbeatTimeout   time.Duration
	ShutdownDrainTime  time.Duration
	MaxOutboundBuffer  int
	RateLimitPerSecond int
	RateLimitBurst     int
	Codec              string

	// 安全
	XORKey               string
	IPGuardMaxConnPerSec int
	IPGuardBanDuration   time.Duration
	AuthSecret           string
	AuthTimeout          time.Duration
	MaxAuthAttempts      int

	// Gateway 专用
	ForwardQueueSize int
	ForwardWorkers   int

	Infra InfraConfig
	Log   LogCfg
}

// ============================================================
// 全局 koanf 实例 + 热更新
// ============================================================

var (
	// K 全局 koanf 实例指针，进程生命期内通过原子替换实现热更新
	K   *koanf.Koanf
	kMu sync.RWMutex

	// configCallbacks 热更新回调列表
	configCallbacks   []func(*RawConfig)
	configCallbacksMu sync.Mutex
)

// InitConfig 初始化配置：首次加载 + 启动 file watch 热更新。
// 必须在 main 的最早期调用一次。
func InitConfig(path string) {
	if err := loadFromFile(path); err != nil {
		log.Fatalf("配置加载失败: %v", err)
	}

	// 启动 file watch，配置文件修改时自动 reload
	f := file.Provider(path)
	if err := f.Watch(func(event interface{}, err error) {
		if err != nil {
			log.Printf("[config] watch error: %v", err)
			return
		}

		// Retry with backoff: 文件可能正在写入中（truncate → write），
		// 等文件内容稳定后再 reload。最多重试 5 次，间隔递增。
		var lastErr error
		delays := []time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond, 1 * time.Second}
		for _, d := range delays {
			time.Sleep(d)
			lastErr = loadFromFile(path)
			if lastErr == nil {
				break
			}
		}
		if lastErr != nil {
			log.Printf("[config] 热更新失败（保留旧配置）: %v", lastErr)
			return
		}

		// 触发所有回调
		raw, _ := GetRawConfig()
		configCallbacksMu.Lock()
		cbs := append([]func(*RawConfig){}, configCallbacks...)
		configCallbacksMu.Unlock()
		for _, cb := range cbs {
			cb(raw)
		}
		log.Printf("[config] 热更新完成")
	}); err != nil {
		// watch 不是必须的，启动不失败，只打日志
		log.Printf("[config] file watch 启动失败（热更新不可用）: %v", err)
	}
}

// OnConfigChange 注册热更新回调，配置文件变更时被调用。
// 回调在独立 goroutine 中串行执行，不要阻塞太久。
func OnConfigChange(fn func(*RawConfig)) {
	configCallbacksMu.Lock()
	configCallbacks = append(configCallbacks, fn)
	configCallbacksMu.Unlock()
}

// loadFromFile 从文件加载到全局 koanf 实例。
// 加载失败或配置为空时保留旧配置不替换（防止文件写入中间态导致服务异常）。
func loadFromFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}

	// 防止读到空文件（truncate 中间态）
	if len(data) == 0 {
		return fmt.Errorf("config file is empty (possible truncate in progress)")
	}

	// 环境变量替换
	expanded := os.ExpandEnv(string(data))

	// 加载到新实例
	newK := koanf.New(".")
	if err := newK.Load(rawProvider(expanded), yaml.Parser()); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	// 校验：至少要有 services 配置，否则视为无效
	var raw RawConfig
	if err := newK.Unmarshal("", &raw); err != nil {
		return fmt.Errorf("unmarshal validation failed: %w", err)
	}
	if len(raw.Services) == 0 {
		return fmt.Errorf("config validation failed: no services defined (partial write?)")
	}

	// 原子替换指针
	kMu.Lock()
	K = newK
	kMu.Unlock()
	return nil
}

// rawProvider 实现 koanf.Provider，从内存中的 raw bytes 加载
type rawProviderData struct {
	data string
}

func rawProvider(data string) *rawProviderData {
	return &rawProviderData{data: data}
}

func (r *rawProviderData) ReadBytes() ([]byte, error) {
	return []byte(r.data), nil
}

func (r *rawProviderData) Read() (map[string]interface{}, error) {
	return nil, fmt.Errorf("use ReadBytes")
}

// ============================================================
// 配置读取 API
// ============================================================

// GetRawConfig 从全局 koanf 实例解析出 RawConfig（线程安全）
func GetRawConfig() (*RawConfig, error) {
	kMu.RLock()
	k := K
	kMu.RUnlock()

	if k == nil {
		return nil, fmt.Errorf("config not initialized, call InitConfig first")
	}

	var raw RawConfig
	if err := k.Unmarshal("", &raw); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	return &raw, nil
}

// LoadRawConfig 兼容旧接口：从全局 koanf 读取（忽略 path 参数，配置已在 InitConfig 时加载）。
// 如果全局配置未初始化（测试场景），降级为直接读文件。
func LoadRawConfig(path string) (*RawConfig, error) {
	// 优先从全局 koanf 读
	kMu.RLock()
	k := K
	kMu.RUnlock()

	if k != nil {
		return GetRawConfig()
	}
	// 降级：直接读文件（兼容单元测试 / 未调用 InitConfig 的场景）
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	expanded := os.ExpandEnv(string(data))
	newK := koanf.New(".")
	if err := newK.Load(rawProvider(expanded), yaml.Parser()); err != nil {
		return nil, err
	}
	var raw RawConfig
	if err := newK.Unmarshal("", &raw); err != nil {
		return nil, err
	}
	return &raw, nil
}

// LoadAndResolve 加载配置并解析为指定服务+实例的运行时配置
func LoadAndResolve(path, serviceType string, instance int) (*ResolvedConfig, error) {
	// 设置环境变量供 ExpandEnv 使用
	os.Setenv("SERVICE", serviceType)
	os.Setenv("INSTANCE", fmt.Sprintf("%d", instance))

	// 初始化全局 koanf（首次调用）
	InitConfig(path)

	raw, err := GetRawConfig()
	if err != nil {
		return nil, err
	}

	return resolveConfig(raw, serviceType, instance)
}

// resolveConfig 从 RawConfig 解析为具体实例的运行时配置
func resolveConfig(raw *RawConfig, serviceType string, instance int) (*ResolvedConfig, error) {
	svcCfg, ok := raw.Services[serviceType]
	if !ok {
		return nil, fmt.Errorf("service %q not found in config", serviceType)
	}

	rc := &ResolvedConfig{
		ServiceType: serviceType,
		Instance:    instance,
		InstanceID:  fmt.Sprintf("%s-%d", serviceType, instance),
		Infra:       raw.Infra,
		Log:         raw.Log,
	}

	// 端口计算：base_port + instance - 1
	offset := instance - 1
	rc.GameAddr = fmt.Sprintf(":%d", svcCfg.BasePort+offset)
	if svcCfg.PeerBasePort > 0 {
		rc.PeerAddr = fmt.Sprintf(":%d", svcCfg.PeerBasePort+offset)
	}
	if svcCfg.HealthBasePort > 0 {
		rc.HealthAddr = fmt.Sprintf(":%d", svcCfg.HealthBasePort+offset)
	}

	// 合并数值配置
	rc.MaxConnections = orInt(svcCfg.MaxConnections, 10000)
	rc.MaxMsgSize = orInt(orInt(svcCfg.MaxMsgSize, raw.Defaults.MaxMsgSize), 65536)
	rc.MaxOutboundBuffer = orInt(orInt(svcCfg.MaxOutboundBuffer, raw.Defaults.MaxOutboundBuffer), 1048576)

	if svcCfg.RateLimitPerSecond != nil {
		rc.RateLimitPerSecond = *svcCfg.RateLimitPerSecond
	} else {
		rc.RateLimitPerSecond = raw.Defaults.RateLimitPerSecond
	}
	if svcCfg.RateLimitBurst != nil {
		rc.RateLimitBurst = *svcCfg.RateLimitBurst
	} else {
		rc.RateLimitBurst = raw.Defaults.RateLimitBurst
	}

	// 合并 duration 配置
	rc.ReadTimeout = parseDurChain(svcCfg.ReadTimeout, raw.Defaults.ReadTimeout, 60*time.Second)
	rc.WriteTimeout = parseDurChain(svcCfg.WriteTimeout, raw.Defaults.WriteTimeout, 10*time.Second)
	rc.HeartbeatInterval = parseDurChain(svcCfg.HeartbeatInterval, raw.Defaults.HeartbeatInterval, 10*time.Second)
	rc.HeartbeatTimeout = parseDurChain(svcCfg.HeartbeatTimeout, raw.Defaults.HeartbeatTimeout, 30*time.Second)
	rc.ShutdownDrainTime = parseDurChain(svcCfg.ShutdownDrainTime, raw.Defaults.ShutdownDrainTime, 5*time.Second)

	// Codec
	rc.Codec = raw.Defaults.Codec
	if rc.Codec == "" {
		rc.Codec = "json"
	}

	// Security
	rc.XORKey = raw.Security.XORKey
	rc.IPGuardMaxConnPerSec = raw.Security.IPGuardMaxConnPerSec
	if raw.Security.IPGuardBanDuration != "" {
		if d, err := time.ParseDuration(raw.Security.IPGuardBanDuration); err == nil {
			rc.IPGuardBanDuration = d
		}
	}
	if rc.IPGuardBanDuration == 0 {
		rc.IPGuardBanDuration = 5 * time.Minute
	}

	// Auth
	rc.AuthSecret = raw.Security.AuthSecret
	if rc.AuthSecret == "" {
		rc.AuthSecret = "change-me-in-production"
	}
	if raw.Security.AuthTimeoutSec > 0 {
		rc.AuthTimeout = time.Duration(raw.Security.AuthTimeoutSec) * time.Second
	} else {
		rc.AuthTimeout = 10 * time.Second
	}
	rc.MaxAuthAttempts = raw.Security.MaxAuthAttempts
	if rc.MaxAuthAttempts <= 0 {
		rc.MaxAuthAttempts = 5
	}

	// Gateway 专用参数
	rc.ForwardQueueSize = orInt(svcCfg.ForwardQueueSize, 8192)
	rc.ForwardWorkers = orInt(svcCfg.ForwardWorkers, 128)

	return rc, nil
}

// GetAllServices 获取所有服务的实例数
func GetAllServices(path string) (map[string]int, error) {
	raw, err := LoadRawConfig(path)
	if err != nil {
		return nil, err
	}
	result := make(map[string]int)
	for name, svc := range raw.Services {
		n := svc.Instances
		if n <= 0 {
			n = 1
		}
		result[name] = n
	}
	return result, nil
}

// ============================================================
// 工具函数
// ============================================================

func orInt(val, fallback int) int {
	if val != 0 {
		return val
	}
	return fallback
}

// parseDurChain 优先用 svc 级，没有则用 defaults 级，都没有用 fallback
func parseDurChain(svcVal, defaultVal string, fallback time.Duration) time.Duration {
	if svcVal != "" {
		if d, err := time.ParseDuration(svcVal); err == nil && d > 0 {
			return d
		}
	}
	if defaultVal != "" {
		if d, err := time.ParseDuration(defaultVal); err == nil && d > 0 {
			return d
		}
	}
	return fallback
}
