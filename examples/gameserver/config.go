package main

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// ============================================================
// 统一配置结构
// ============================================================

// RawConfig 原始 yaml 结构
type RawConfig struct {
	Infra    InfraConfig              `yaml:"infra"`
	Log      LogCfg                   `yaml:"log"`
	Defaults ServiceDefaults          `yaml:"defaults"`
	Security SecurityConfig           `yaml:"security"`
	Services map[string]ServiceConfig `yaml:"services"`
}

type SecurityConfig struct {
	XORKey               string `yaml:"xor_key"`
	IPGuardMaxConnPerSec int    `yaml:"ip_guard_max_conn_per_sec"`
	IPGuardBanDuration   string `yaml:"ip_guard_ban_duration"`
	AuthSecret           string `yaml:"auth_secret"`       // Token 签名密钥
	AuthTimeoutSec       int    `yaml:"auth_timeout"`      // 认证超时（秒）
	MaxAuthAttempts      int    `yaml:"max_auth_attempts"` // 最大认证尝试次数
}

type InfraConfig struct {
	Etcd  EtcdConfig  `yaml:"etcd"`
	Redis RedisConfig `yaml:"redis"`
	Nats  NatsConfig  `yaml:"nats"`
}

type EtcdConfig struct {
	Endpoints []string `yaml:"endpoints"`
}

type RedisConfig struct {
	Addr         string `yaml:"addr"`
	Password     string `yaml:"password"`
	DB           int    `yaml:"db"`
	PoolSize     int    `yaml:"pool_size"`
	MinIdleConns int    `yaml:"min_idle_conns"`
	DialTimeout  int    `yaml:"dial_timeout"`  // 秒
	ReadTimeout  int    `yaml:"read_timeout"`  // 秒
	WriteTimeout int    `yaml:"write_timeout"` // 秒
}

type NatsConfig struct {
	URL string `yaml:"url"`
}

type LogCfg struct {
	Level      string `yaml:"level"`
	Format     string `yaml:"format"`
	Output     string `yaml:"output"`
	MaxSize    int    `yaml:"max_size"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAge     int    `yaml:"max_age"`
	Compress   *bool  `yaml:"compress"`
}

type ServiceDefaults struct {
	MaxMsgSize         int    `yaml:"max_msg_size"`
	ReadTimeout        string `yaml:"read_timeout"`
	WriteTimeout       string `yaml:"write_timeout"`
	HeartbeatInterval  string `yaml:"heartbeat_interval"`
	HeartbeatTimeout   string `yaml:"heartbeat_timeout"`
	ShutdownDrainTime  string `yaml:"shutdown_drain_time"`
	MaxOutboundBuffer  int    `yaml:"max_outbound_buffer"`
	RateLimitPerSecond int    `yaml:"rate_limit_per_second"`
	RateLimitBurst     int    `yaml:"rate_limit_burst"`
	Codec              string `yaml:"codec"` // json / protobuf
}

type ServiceConfig struct {
	BasePort       int `yaml:"base_port"`
	PeerBasePort   int `yaml:"peer_base_port"`
	HealthBasePort int `yaml:"health_base_port"`
	Instances      int `yaml:"instances"`

	// 可选覆盖
	MaxConnections     int    `yaml:"max_connections"`
	MaxMsgSize         int    `yaml:"max_msg_size"`
	ReadTimeout        string `yaml:"read_timeout"`
	WriteTimeout       string `yaml:"write_timeout"`
	HeartbeatInterval  string `yaml:"heartbeat_interval"`
	HeartbeatTimeout   string `yaml:"heartbeat_timeout"`
	ShutdownDrainTime  string `yaml:"shutdown_drain_time"`
	MaxOutboundBuffer  int    `yaml:"max_outbound_buffer"`
	RateLimitPerSecond *int   `yaml:"rate_limit_per_second"`
	RateLimitBurst     *int   `yaml:"rate_limit_burst"`
}

// ============================================================
// 解析后的运行时配置（给某个具体实例用）
// ============================================================

type ResolvedConfig struct {
	ServiceType string
	InstanceID  string // e.g. "lobby-2"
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
	Codec              string // "json" / "protobuf"

	// 安全
	XORKey               string
	IPGuardMaxConnPerSec int
	IPGuardBanDuration   time.Duration
	AuthSecret           string
	AuthTimeout          time.Duration
	MaxAuthAttempts      int

	Infra InfraConfig
	Log   LogCfg
}

// LoadAndResolve 加载配置并解析为指定服务+实例的运行时配置
func LoadAndResolve(path, serviceType string, instance int) (*ResolvedConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	// 先设置环境变量供模板替换
	os.Setenv("SERVICE", serviceType)
	os.Setenv("INSTANCE", fmt.Sprintf("%d", instance))
	expanded := os.ExpandEnv(string(data))

	var raw RawConfig
	if err := yaml.Unmarshal([]byte(expanded), &raw); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	svcCfg, ok := raw.Services[serviceType]
	if !ok {
		return nil, fmt.Errorf("service %q not found in config", serviceType)
	}

	// 合并：服务级覆盖 > 默认值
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

	return rc, nil
}

// GetServiceInstances 获取某个服务的默认实例数
func GetAllServices(path string) (map[string]int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw RawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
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

func orInt(val, fallback int) int {
	if val != 0 {
		return val
	}
	return fallback
}

func parseDurOr(s string, fallback time.Duration, defaultVal time.Duration) time.Duration {
	if s == "" {
		if fallback != 0 {
			return fallback
		}
		return defaultVal
	}
	d, err := time.ParseDuration(s)
	if err != nil || d == 0 {
		return defaultVal
	}
	return d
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

// LoadRawConfig 加载原始配置（不解析具体实例）
func LoadRawConfig(path string) (*RawConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw RawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return &raw, nil
}
