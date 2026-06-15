package gsf

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// ============================================================
// 服务注册与发现
// 后端服务启动时注册，Gateway 通过 watch 实时感知
//
// etcd key 格式: /gsf/services/{service_type}/{instance_id}
// value: ServiceEntry JSON
// ============================================================

const servicePrefix = "/gsf/services/"

// ServiceEntry 服务实例信息
type ServiceEntry struct {
	ServiceType string `json:"service_type"` // lobby / social / match / battle
	InstanceID  string `json:"instance_id"`  // lobby-1, battle-3
	GameAddr    string `json:"game_addr"`    // :9100
}

// ServiceDiscovery 服务发现客户端
type ServiceDiscovery struct {
	client *clientv3.Client

	mu       sync.RWMutex
	services map[string][]*ServiceEntry // service_type → []entries

	// 变更回调
	onChange func(serviceType string, entries []*ServiceEntry)

	cancelFunc context.CancelFunc
}

// NewServiceDiscovery 创建服务发现客户端
func NewServiceDiscovery(endpoints []string) (*ServiceDiscovery, error) {
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("etcd connect: %w", err)
	}

	sd := &ServiceDiscovery{
		client:   client,
		services: make(map[string][]*ServiceEntry),
	}

	return sd, nil
}

// Register 注册服务实例（带 lease 自动续期，进程挂了自动注销）
func (sd *ServiceDiscovery) Register(entry *ServiceEntry) error {
	ctx := context.Background()

	lease, err := sd.client.Grant(ctx, 10)
	if err != nil {
		return err
	}

	keepAliveCh, err := sd.client.KeepAlive(ctx, lease.ID)
	if err != nil {
		return err
	}
	go safeGo("discovery.keepAlive", func() {
		for range keepAliveCh {
		}
	})

	key := servicePrefix + entry.ServiceType + "/" + entry.InstanceID
	data, _ := json.Marshal(entry)
	_, err = sd.client.Put(ctx, key, string(data), clientv3.WithLease(lease.ID))
	if err != nil {
		return err
	}

	Logger.Info("service registered",
		slog.String("key", key),
		slog.String("addr", entry.GameAddr),
	)
	return nil
}

// SetOnChange 设置服务列表变更回调
func (sd *ServiceDiscovery) SetOnChange(fn func(serviceType string, entries []*ServiceEntry)) {
	sd.onChange = fn
}

// Watch 加载已有服务并 watch 变更（非阻塞）
func (sd *ServiceDiscovery) Watch() {
	sd.loadAll()

	ctx, cancel := context.WithCancel(context.Background())
	sd.cancelFunc = cancel
	go safeGo("discovery.watchLoop", func() { sd.watchLoop(ctx) })
}

// GetAddrs 获取某类服务的所有地址
func (sd *ServiceDiscovery) GetAddrs(serviceType string) []string {
	sd.mu.RLock()
	defer sd.mu.RUnlock()

	entries := sd.services[serviceType]
	addrs := make([]string, len(entries))
	for i, e := range entries {
		addrs[i] = e.GameAddr
	}
	return addrs
}

// GetAllServices 获取所有服务类型及其地址
func (sd *ServiceDiscovery) GetAllServices() map[string][]string {
	sd.mu.RLock()
	defer sd.mu.RUnlock()

	result := make(map[string][]string)
	for svcType, entries := range sd.services {
		addrs := make([]string, len(entries))
		for i, e := range entries {
			addrs[i] = e.GameAddr
		}
		result[svcType] = addrs
	}
	return result
}

// Close 关闭
func (sd *ServiceDiscovery) Close() {
	if sd.cancelFunc != nil {
		sd.cancelFunc()
	}
	sd.client.Close()
}

func (sd *ServiceDiscovery) loadAll() {
	ctx := context.Background()
	resp, err := sd.client.Get(ctx, servicePrefix, clientv3.WithPrefix())
	if err != nil {
		Logger.Error("service discovery: load failed", slog.String("error", err.Error()))
		return
	}

	sd.mu.Lock()
	sd.services = make(map[string][]*ServiceEntry)
	for _, kv := range resp.Kvs {
		var entry ServiceEntry
		if json.Unmarshal(kv.Value, &entry) == nil {
			sd.services[entry.ServiceType] = append(sd.services[entry.ServiceType], &entry)
		}
	}
	sd.mu.Unlock()

	Logger.Info("service discovery: loaded",
		slog.Int("services", len(sd.services)),
	)
}

func (sd *ServiceDiscovery) watchLoop(ctx context.Context) {
	watchCh := sd.client.Watch(ctx, servicePrefix, clientv3.WithPrefix())
	for watchResp := range watchCh {
		for _, event := range watchResp.Events {
			switch event.Type {
			case clientv3.EventTypePut:
				var entry ServiceEntry
				if json.Unmarshal(event.Kv.Value, &entry) == nil {
					sd.addEntry(&entry)
					Logger.Info("service discovery: instance up",
						slog.String("service", entry.ServiceType),
						slog.String("instance", entry.InstanceID),
						slog.String("addr", entry.GameAddr),
					)
				}
			case clientv3.EventTypeDelete:
				sd.removeByKey(string(event.Kv.Key))
			}
		}
	}
}

func (sd *ServiceDiscovery) addEntry(entry *ServiceEntry) {
	sd.mu.Lock()
	// 去重
	entries := sd.services[entry.ServiceType]
	for i, e := range entries {
		if e.InstanceID == entry.InstanceID {
			entries[i] = entry
			sd.mu.Unlock()
			sd.notifyChange(entry.ServiceType)
			return
		}
	}
	sd.services[entry.ServiceType] = append(entries, entry)
	sd.mu.Unlock()
	sd.notifyChange(entry.ServiceType)
}

func (sd *ServiceDiscovery) removeByKey(key string) {
	// key: /gsf/services/lobby/lobby-1
	// 解析 service_type 和 instance_id
	trimmed := key[len(servicePrefix):] // "lobby/lobby-1"
	parts := splitFirst(trimmed, '/')
	if len(parts) != 2 {
		return
	}
	svcType := parts[0]
	instID := parts[1]

	sd.mu.Lock()
	entries := sd.services[svcType]
	for i, e := range entries {
		if e.InstanceID == instID {
			sd.services[svcType] = append(entries[:i], entries[i+1:]...)
			Logger.Info("service discovery: instance down",
				slog.String("service", svcType),
				slog.String("instance", instID),
			)
			break
		}
	}
	sd.mu.Unlock()
	sd.notifyChange(svcType)
}

func (sd *ServiceDiscovery) notifyChange(serviceType string) {
	if sd.onChange == nil {
		return
	}
	sd.mu.RLock()
	entries := make([]*ServiceEntry, len(sd.services[serviceType]))
	copy(entries, sd.services[serviceType])
	sd.mu.RUnlock()
	sd.onChange(serviceType, entries)
}

func splitFirst(s string, sep byte) []string {
	for i := range len(s) {
		if s[i] == sep {
			return []string{s[:i], s[i+1:]}
		}
	}
	return []string{s}
}
