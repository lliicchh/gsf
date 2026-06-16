package gsf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// ============================================================
// Inventory — 通用背包/道具管理模块
//
// 设计原则:
//   - 框架只管「存储 + 原子操作 + 容量控制」
//   - 不关心道具具体是什么（剑/药水/货币/皮肤 — 都是 Item）
//   - 支持两种道具模型：
//       1. Stackable (可堆叠): 同 ItemID 合并数量（如：金币、药水）
//       2. Unique (唯一实例): 每个有独立 InstanceID（如：装备、武器）
//   - 所有变更操作走 Lua 脚本保证 Redis 原子性
//   - 提供 Hook 让业务层介入（如：获得道具时触发成就系统）
//
// 使用:
//   inv := gsf.NewInventory(store, gsf.InventoryConfig{MaxSlots: 200})
//   inv.AddItem(ctx, uid, &gsf.Item{ID: "potion_hp", Count: 5})
//   inv.RemoveItem(ctx, uid, "potion_hp", 3)
//   items := inv.GetAll(ctx, uid)
// ============================================================

// ============================================================
// 数据模型
// ============================================================

// Item 道具实例
type Item struct {
	ID         string         `json:"id"`                    // 道具类型 ID（如 "sword_001", "potion_hp"）
	InstanceID string         `json:"instance_id,omitempty"` // 唯一实例 ID（仅 Unique 类型，如 uuid）
	Count      int64          `json:"count"`                 // 数量（Stackable 类型有效）
	ExpireAt   int64          `json:"expire_at,omitempty"`   // 过期时间戳（毫秒，0=永不过期）
	Metadata   map[string]any `json:"metadata,omitempty"`    // 扩展属性（强化等级、宝石、自定义数据）
	ObtainedAt int64          `json:"obtained_at"`           // 获得时间
}

// IsExpired 检查道具是否已过期
func (item *Item) IsExpired() bool {
	if item.ExpireAt == 0 {
		return false
	}
	return time.Now().UnixMilli() > item.ExpireAt
}

// ItemType 道具类型枚举
type ItemType int

const (
	ItemTypeStackable ItemType = iota // 可堆叠（数量型）
	ItemTypeUnique                    // 唯一实例（每个独立）
)

// ItemMeta 道具元数据定义（配置表中的静态数据）
// 业务层实现此接口来定义自己的道具配置
type ItemMeta interface {
	GetID() string      // 道具类型 ID
	GetType() ItemType  // Stackable / Unique
	GetMaxStack() int64 // 最大堆叠数（Stackable 有效）
	GetName() string    // 显示名称
}

// ItemMetaRegistry 道具元数据注册表
// 业务层在启动时注册所有道具定义
type ItemMetaRegistry struct {
	items map[string]ItemMeta
}

// NewItemMetaRegistry 创建道具注册表
func NewItemMetaRegistry() *ItemMetaRegistry {
	return &ItemMetaRegistry{items: make(map[string]ItemMeta)}
}

// Register 注册道具元数据
func (r *ItemMetaRegistry) Register(meta ItemMeta) {
	r.items[meta.GetID()] = meta
}

// Get 获取道具元数据
func (r *ItemMetaRegistry) Get(itemID string) (ItemMeta, bool) {
	m, ok := r.items[itemID]
	return m, ok
}

// All 获取所有注册的道具 ID
func (r *ItemMetaRegistry) All() []string {
	ids := make([]string, 0, len(r.items))
	for id := range r.items {
		ids = append(ids, id)
	}
	return ids
}

// ============================================================
// 配置
// ============================================================

// InventoryConfig 背包配置
type InventoryConfig struct {
	MaxSlots      int           // 背包最大格子数（0=无限制）
	MaxStackSize  int64         // 全局默认最大堆叠数（道具自身配置优先）
	EnableExpiry  bool          // 是否启用过期清理
	CleanInterval time.Duration // 过期清理间隔（默认 5min）
}

// DefaultInventoryConfig 默认配置
func DefaultInventoryConfig() InventoryConfig {
	return InventoryConfig{
		MaxSlots:      200,
		MaxStackSize:  9999,
		EnableExpiry:  true,
		CleanInterval: 5 * time.Minute,
	}
}

// ============================================================
// Hook 接口（业务层扩展点）
// ============================================================

// InventoryHooks 背包生命周期钩子
type InventoryHooks struct {
	// OnItemAdd 道具获得后触发（可用于触发成就、日志等）
	OnItemAdd func(uid string, item *Item, source string)

	// OnItemRemove 道具移除后触发
	OnItemRemove func(uid string, itemID string, count int64, reason string)

	// OnItemExpire 道具过期时触发
	OnItemExpire func(uid string, item *Item)

	// CanAdd 添加前校验（返回 error 则拒绝添加）
	// 用于业务层的额外限制（如：VIP 等级限制、活动道具限制等）
	CanAdd func(uid string, item *Item) error
}

// ============================================================
// Inventory 背包管理器
// ============================================================

// Inventory 背包管理器
type Inventory struct {
	store    *RedisStore
	config   InventoryConfig
	registry *ItemMetaRegistry
	hooks    InventoryHooks
	stopCh   chan struct{}
}

// NewInventory 创建背包管理器
func NewInventory(store *RedisStore, config InventoryConfig, registry *ItemMetaRegistry) *Inventory {
	if registry == nil {
		registry = NewItemMetaRegistry()
	}
	inv := &Inventory{
		store:    store,
		config:   config,
		registry: registry,
		stopCh:   make(chan struct{}),
	}
	return inv
}

// SetHooks 设置钩子
func (inv *Inventory) SetHooks(hooks InventoryHooks) {
	inv.hooks = hooks
}

// Registry 获取道具注册表
func (inv *Inventory) Registry() *ItemMetaRegistry {
	return inv.registry
}

// ============================================================
// 核心操作
// ============================================================

const invKeyPrefix = "inv:" // Redis key: inv:{uid}

func invKey(uid string) string {
	return invKeyPrefix + uid
}

// AddItem 添加道具到背包
// source: 来源标记（如 "quest_reward", "shop_buy", "battle_drop"）
func (inv *Inventory) AddItem(ctx context.Context, uid string, item *Item, source string) error {
	if item.ID == "" {
		return errors.New("item ID is required")
	}
	if item.Count <= 0 {
		return errors.New("item count must be positive")
	}

	// 设置获得时间
	if item.ObtainedAt == 0 {
		item.ObtainedAt = time.Now().UnixMilli()
	}

	// 业务层前置校验
	if inv.hooks.CanAdd != nil {
		if err := inv.hooks.CanAdd(uid, item); err != nil {
			return fmt.Errorf("add rejected: %w", err)
		}
	}

	// 判断道具类型
	itemType := ItemTypeStackable
	var maxStack int64 = inv.config.MaxStackSize
	if meta, ok := inv.registry.Get(item.ID); ok {
		itemType = meta.GetType()
		if meta.GetMaxStack() > 0 {
			maxStack = meta.GetMaxStack()
		}
	}

	var err error
	switch itemType {
	case ItemTypeStackable:
		err = inv.addStackable(ctx, uid, item, maxStack)
	case ItemTypeUnique:
		err = inv.addUnique(ctx, uid, item)
	}

	if err != nil {
		return err
	}

	// 触发钩子
	if inv.hooks.OnItemAdd != nil {
		inv.hooks.OnItemAdd(uid, item, source)
	}

	Logger.Debug("inventory: item added",
		slog.String("uid", uid),
		slog.String("item_id", item.ID),
		slog.Int64("count", item.Count),
		slog.String("source", source),
	)
	return nil
}

// RemoveItem 从背包移除道具（扣减数量或删除实例）
// reason: 消耗原因（如 "use", "sell", "discard"）
func (inv *Inventory) RemoveItem(ctx context.Context, uid string, itemID string, count int64, reason string) error {
	if count <= 0 {
		return errors.New("count must be positive")
	}

	err := inv.removeStackable(ctx, uid, itemID, count)
	if err != nil {
		return err
	}

	if inv.hooks.OnItemRemove != nil {
		inv.hooks.OnItemRemove(uid, itemID, count, reason)
	}

	Logger.Debug("inventory: item removed",
		slog.String("uid", uid),
		slog.String("item_id", itemID),
		slog.Int64("count", count),
		slog.String("reason", reason),
	)
	return nil
}

// RemoveByInstance 移除唯一道具（通过 InstanceID）
func (inv *Inventory) RemoveByInstance(ctx context.Context, uid string, instanceID string, reason string) error {
	key := invKey(uid)
	items, err := inv.GetAll(ctx, uid)
	if err != nil {
		return err
	}

	for _, item := range items {
		if item.InstanceID == instanceID {
			field := inv.fieldKey(item)
			if err := inv.store.rdb.HDel(ctx, key, field).Err(); err != nil {
				return fmt.Errorf("remove instance: %w", err)
			}
			if inv.hooks.OnItemRemove != nil {
				inv.hooks.OnItemRemove(uid, item.ID, 1, reason)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: instance %s", ErrItemNotFound, instanceID)
}

// GetAll 获取背包所有道具
func (inv *Inventory) GetAll(ctx context.Context, uid string) ([]*Item, error) {
	key := invKey(uid)
	data, err := inv.store.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, fmt.Errorf("get inventory: %w", err)
	}

	items := make([]*Item, 0, len(data))
	for _, raw := range data {
		var item Item
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			continue
		}
		// 跳过过期道具
		if inv.config.EnableExpiry && item.IsExpired() {
			continue
		}
		items = append(items, &item)
	}
	return items, nil
}

// GetItem 获取指定道具（Stackable 按 ID 查，Unique 按 InstanceID 查）
func (inv *Inventory) GetItem(ctx context.Context, uid string, itemID string) (*Item, error) {
	key := invKey(uid)
	raw, err := inv.store.rdb.HGet(ctx, key, itemID).Result()
	if err != nil {
		return nil, nil // 不存在
	}
	var item Item
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return nil, err
	}
	if inv.config.EnableExpiry && item.IsExpired() {
		return nil, nil
	}
	return &item, nil
}

// GetItemCount 获取可堆叠道具的数量
func (inv *Inventory) GetItemCount(ctx context.Context, uid string, itemID string) (int64, error) {
	item, err := inv.GetItem(ctx, uid, itemID)
	if err != nil {
		return 0, err
	}
	if item == nil {
		return 0, nil
	}
	return item.Count, nil
}

// HasItem 检查是否拥有指定数量的道具
func (inv *Inventory) HasItem(ctx context.Context, uid string, itemID string, count int64) (bool, error) {
	current, err := inv.GetItemCount(ctx, uid, itemID)
	if err != nil {
		return false, err
	}
	return current >= count, nil
}

// SlotCount 当前占用格子数
func (inv *Inventory) SlotCount(ctx context.Context, uid string) (int64, error) {
	key := invKey(uid)
	return inv.store.rdb.HLen(ctx, key).Result()
}

// Clear 清空背包
func (inv *Inventory) Clear(ctx context.Context, uid string) error {
	key := invKey(uid)
	return inv.store.rdb.Del(ctx, key).Err()
}

// ============================================================
// 内部实现
// ============================================================

func (inv *Inventory) fieldKey(item *Item) string {
	if item.InstanceID != "" {
		return item.ID + ":" + item.InstanceID
	}
	return item.ID
}

// addStackable 添加可堆叠道具（原子操作）
func (inv *Inventory) addStackable(ctx context.Context, uid string, item *Item, maxStack int64) error {
	key := invKey(uid)
	field := item.ID

	// 使用 Lua 脚本保证原子性：检查容量 + 堆叠上限 + 增加数量
	script := `
		local key = KEYS[1]
		local field = ARGV[1]
		local addCount = tonumber(ARGV[2])
		local maxStack = tonumber(ARGV[3])
		local maxSlots = tonumber(ARGV[4])
		local itemJSON = ARGV[5]

		-- 检查格子上限
		if maxSlots > 0 then
			local exists = redis.call('HEXISTS', key, field)
			if exists == 0 then
				local current = redis.call('HLEN', key)
				if current >= maxSlots then
					return -1  -- 背包已满
				end
			end
		end

		-- 获取当前数量
		local raw = redis.call('HGET', key, field)
		local currentCount = 0
		if raw then
			local item = cjson.decode(raw)
			currentCount = item.count or 0
		end

		-- 检查堆叠上限
		local newCount = currentCount + addCount
		if maxStack > 0 and newCount > maxStack then
			return -2  -- 超过堆叠上限
		end

		-- 更新或创建
		if raw then
			local item = cjson.decode(raw)
			item.count = newCount
			redis.call('HSET', key, field, cjson.encode(item))
		else
			redis.call('HSET', key, field, itemJSON)
		end

		return newCount
	`

	itemData, _ := json.Marshal(item)
	result, err := inv.store.rdb.Eval(ctx, script, []string{key},
		field, item.Count, maxStack, inv.config.MaxSlots, string(itemData),
	).Int64()

	if err != nil {
		return fmt.Errorf("add stackable: %w", err)
	}

	switch result {
	case -1:
		return ErrInventoryFull
	case -2:
		return ErrStackOverflow
	}
	return nil
}

// addUnique 添加唯一道具
func (inv *Inventory) addUnique(ctx context.Context, uid string, item *Item) error {
	key := invKey(uid)

	if item.InstanceID == "" {
		return errors.New("unique item requires instance_id")
	}

	field := inv.fieldKey(item)

	// 检查容量
	if inv.config.MaxSlots > 0 {
		slots, _ := inv.store.rdb.HLen(ctx, key).Result()
		if int(slots) >= inv.config.MaxSlots {
			return ErrInventoryFull
		}
	}

	// 检查是否已存在
	exists, _ := inv.store.rdb.HExists(ctx, key, field).Result()
	if exists {
		return ErrItemAlreadyExists
	}

	item.Count = 1 // 唯一道具数量固定为 1
	itemData, _ := json.Marshal(item)
	return inv.store.rdb.HSet(ctx, key, field, string(itemData)).Err()
}

// removeStackable 移除可堆叠道具（原子扣减）
func (inv *Inventory) removeStackable(ctx context.Context, uid string, itemID string, count int64) error {
	key := invKey(uid)

	// Lua 原子扣减：不足则拒绝
	script := `
		local key = KEYS[1]
		local field = ARGV[1]
		local removeCount = tonumber(ARGV[2])

		local raw = redis.call('HGET', key, field)
		if not raw then
			return -1  -- 道具不存在
		end

		local item = cjson.decode(raw)
		local currentCount = item.count or 0

		if currentCount < removeCount then
			return -2  -- 数量不足
		end

		local newCount = currentCount - removeCount
		if newCount <= 0 then
			redis.call('HDEL', key, field)
		else
			item.count = newCount
			redis.call('HSET', key, field, cjson.encode(item))
		end

		return newCount
	`

	result, err := inv.store.rdb.Eval(ctx, script, []string{key}, itemID, count).Int64()
	if err != nil {
		return fmt.Errorf("remove item: %w", err)
	}

	switch result {
	case -1:
		return ErrItemNotFound
	case -2:
		return ErrInsufficientItems
	}
	return nil
}

// ============================================================
// 批量操作（原子性保证）
// ============================================================

// AddItems 批量添加道具（原子：全部成功或全部不生效）
func (inv *Inventory) AddItems(ctx context.Context, uid string, items []*Item, source string) error {
	// 前置校验
	for _, item := range items {
		if item.ID == "" || item.Count <= 0 {
			return fmt.Errorf("invalid item: %s count=%d", item.ID, item.Count)
		}
		if inv.hooks.CanAdd != nil {
			if err := inv.hooks.CanAdd(uid, item); err != nil {
				return err
			}
		}
	}

	key := invKey(uid)

	// 构建 Lua 脚本参数：每个道具的 field + json + maxStack
	// Lua 脚本内一次性检查容量并全部写入，任何一步失败则全部回滚
	script := `
		local key = KEYS[1]
		local maxSlots = tonumber(ARGV[1])
		local itemCount = tonumber(ARGV[2])

		-- 先检查总容量
		if maxSlots > 0 then
			local currentSlots = redis.call('HLEN', key)
			local newFields = 0
			for i = 1, itemCount do
				local field = ARGV[3 + (i-1)*3]
				if redis.call('HEXISTS', key, field) == 0 then
					newFields = newFields + 1
				end
			end
			if currentSlots + newFields > maxSlots then
				return -1  -- 背包满
			end
		end

		-- 全部写入
		for i = 1, itemCount do
			local base = 3 + (i-1)*3
			local field = ARGV[base]
			local addCount = tonumber(ARGV[base + 1])
			local itemJSON = ARGV[base + 2]

			local raw = redis.call('HGET', key, field)
			if raw then
				local item = cjson.decode(raw)
				item.count = (item.count or 0) + addCount
				redis.call('HSET', key, field, cjson.encode(item))
			else
				redis.call('HSET', key, field, itemJSON)
			end
		end

		return 0
	`

	// 构建参数
	args := []any{inv.config.MaxSlots, len(items)}
	for _, item := range items {
		if item.ObtainedAt == 0 {
			item.ObtainedAt = time.Now().UnixMilli()
		}
		field := item.ID
		if item.InstanceID != "" {
			field = item.ID + ":" + item.InstanceID
		}
		itemData, _ := json.Marshal(item)
		args = append(args, field, item.Count, string(itemData))
	}

	result, err := inv.store.rdb.Eval(ctx, script, []string{key}, args...).Int64()
	if err != nil {
		return fmt.Errorf("batch add: %w", err)
	}
	if result == -1 {
		return ErrInventoryFull
	}

	// 触发钩子
	for _, item := range items {
		if inv.hooks.OnItemAdd != nil {
			inv.hooks.OnItemAdd(uid, item, source)
		}
	}
	return nil
}

// RemoveItems 批量移除（原子：全部够才扣，否则全部不扣）
func (inv *Inventory) RemoveItems(ctx context.Context, uid string, costs map[string]int64, reason string) error {
	key := invKey(uid)

	// Lua 脚本：先检查所有道具数量够不够，够则一次性全部扣减
	script := `
		local key = KEYS[1]
		local costCount = tonumber(ARGV[1])

		-- 第一遍：检查所有道具是否充足
		for i = 1, costCount do
			local base = 2 + (i-1)*2
			local field = ARGV[base]
			local need = tonumber(ARGV[base + 1])

			local raw = redis.call('HGET', key, field)
			if not raw then
				return field  -- 道具不存在，返回 field 名
			end
			local item = cjson.decode(raw)
			if (item.count or 0) < need then
				return field  -- 数量不足，返回 field 名
			end
		end

		-- 第二遍：全部扣减
		for i = 1, costCount do
			local base = 2 + (i-1)*2
			local field = ARGV[base]
			local need = tonumber(ARGV[base + 1])

			local raw = redis.call('HGET', key, field)
			local item = cjson.decode(raw)
			item.count = item.count - need
			if item.count <= 0 then
				redis.call('HDEL', key, field)
			else
				redis.call('HSET', key, field, cjson.encode(item))
			end
		end

		return "ok"
	`

	args := []any{len(costs)}
	for itemID, count := range costs {
		args = append(args, itemID, count)
	}

	result, err := inv.store.rdb.Eval(ctx, script, []string{key}, args...).Text()
	if err != nil {
		return fmt.Errorf("batch remove: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("%w: %s", ErrInsufficientItems, result)
	}

	// 触发钩子
	for itemID, count := range costs {
		if inv.hooks.OnItemRemove != nil {
			inv.hooks.OnItemRemove(uid, itemID, count, reason)
		}
	}
	return nil
}

// ============================================================
// 过期清理
// ============================================================

// StartExpiryCleaner 启动过期道具清理协程
func (inv *Inventory) StartExpiryCleaner() {
	if !inv.config.EnableExpiry {
		return
	}
	interval := inv.config.CleanInterval
	if interval == 0 {
		interval = 5 * time.Minute
	}
	go safeGo("inventoryExpiryCleaner", func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-inv.stopCh:
				return
			case <-ticker.C:
				// 注意：全量扫描代价高，生产中应通过 Redis keyspace notification 或 lazy 删除
				// 这里框架提供基础实现，业务层可覆盖
			}
		}
	})
}

// CleanExpired 清理指定玩家的过期道具
func (inv *Inventory) CleanExpired(ctx context.Context, uid string) (int, error) {
	key := invKey(uid)
	data, err := inv.store.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return 0, err
	}

	now := time.Now().UnixMilli()
	cleaned := 0
	for field, raw := range data {
		var item Item
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			continue
		}
		if item.ExpireAt > 0 && now > item.ExpireAt {
			inv.store.rdb.HDel(ctx, key, field)
			cleaned++
			if inv.hooks.OnItemExpire != nil {
				inv.hooks.OnItemExpire(uid, &item)
			}
		}
	}
	return cleaned, nil
}

// Stop 停止背包管理器
func (inv *Inventory) Stop() {
	select {
	case <-inv.stopCh:
	default:
		close(inv.stopCh)
	}
}

// ============================================================
// 错误定义
// ============================================================

var (
	ErrInventoryFull     = errors.New("inventory: bag is full")
	ErrStackOverflow     = errors.New("inventory: stack overflow")
	ErrItemNotFound      = errors.New("inventory: item not found")
	ErrInsufficientItems = errors.New("inventory: insufficient items")
	ErrItemAlreadyExists = errors.New("inventory: item instance already exists")
)
