package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"server-base/gsf"
)

// ============================================================
// Inventory 服务 — 道具 & 背包管理
//
// 消息类型:
//   30: GetInventory     (客户端 → 获取背包列表)
//   31: GetInventoryResp
//   32: UseItem          (客户端 → 使用道具)
//   33: UseItemResp
//   34: DiscardItem      (客户端 → 丢弃道具)
//   35: DiscardItemResp
//   36: ItemChange       (服务端 → 推送道具变更通知)
// ============================================================

const (
	MsgGetInventory     uint16 = 30
	MsgGetInventoryResp uint16 = 31
	MsgUseItem          uint16 = 32
	MsgUseItemResp      uint16 = 33
	MsgDiscardItem      uint16 = 34
	MsgDiscardItemResp  uint16 = 35
	MsgItemChange       uint16 = 36
)

// 请求/响应结构
type GetInventoryResp struct {
	Items []*gsf.Item `json:"items"`
	Slots int64       `json:"slots"`     // 当前占用
	Max   int         `json:"max_slots"` // 最大容量
}

type UseItemReq struct {
	ItemID     string `json:"item_id"`
	InstanceID string `json:"instance_id,omitempty"` // 唯一道具用
	Count      int64  `json:"count"`
}

type UseItemResp struct {
	Ok     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	Remain int64  `json:"remain"` // 剩余数量
}

type DiscardItemReq struct {
	ItemID     string `json:"item_id"`
	InstanceID string `json:"instance_id,omitempty"`
	Count      int64  `json:"count"`
}

type DiscardItemResp struct {
	Ok     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

type ItemChangeNotify struct {
	Action string    `json:"action"` // "add", "remove", "update"
	Item   *gsf.Item `json:"item"`
	Source string    `json:"source,omitempty"`
}

// 全局背包管理器实例
var inventorySvc *gsf.Inventory

// ============================================================
// 道具配置表（静态数据）
// ============================================================

// SimpleItemMeta 简单道具元数据实现
type SimpleItemMeta struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Type     gsf.ItemType `json:"type"`
	MaxStack int64        `json:"max_stack"`
	Usable   bool         `json:"usable"`   // 是否可使用
	Tradable bool         `json:"tradable"` // 是否可交易
}

func (m *SimpleItemMeta) GetID() string         { return m.ID }
func (m *SimpleItemMeta) GetType() gsf.ItemType { return m.Type }
func (m *SimpleItemMeta) GetMaxStack() int64    { return m.MaxStack }
func (m *SimpleItemMeta) GetName() string       { return m.Name }

// registerItemConfigs 注册道具配置表
func registerItemConfigs(registry *gsf.ItemMetaRegistry) {
	// 可堆叠道具
	items := []*SimpleItemMeta{
		{ID: "coin_gold", Name: "金币", Type: gsf.ItemTypeStackable, MaxStack: 999999999, Usable: false},
		{ID: "coin_diamond", Name: "钻石", Type: gsf.ItemTypeStackable, MaxStack: 999999999, Usable: false},
		{ID: "potion_hp", Name: "生命药水", Type: gsf.ItemTypeStackable, MaxStack: 99, Usable: true},
		{ID: "potion_mp", Name: "法力药水", Type: gsf.ItemTypeStackable, MaxStack: 99, Usable: true},
		{ID: "scroll_exp", Name: "经验卷轴", Type: gsf.ItemTypeStackable, MaxStack: 50, Usable: true},
		{ID: "fragment_weapon", Name: "武器碎片", Type: gsf.ItemTypeStackable, MaxStack: 999, Usable: false},
		{ID: "ticket_match", Name: "匹配入场券", Type: gsf.ItemTypeStackable, MaxStack: 10, Usable: true},
	}

	// 唯一道具（装备类）
	uniques := []*SimpleItemMeta{
		{ID: "weapon_sword", Name: "铁剑", Type: gsf.ItemTypeUnique, MaxStack: 1, Usable: false},
		{ID: "weapon_bow", Name: "长弓", Type: gsf.ItemTypeUnique, MaxStack: 1, Usable: false},
		{ID: "armor_leather", Name: "皮甲", Type: gsf.ItemTypeUnique, MaxStack: 1, Usable: false},
		{ID: "skin_hero_001", Name: "英雄皮肤·烈焰", Type: gsf.ItemTypeUnique, MaxStack: 1, Usable: false},
	}

	for _, m := range items {
		registry.Register(m)
	}
	for _, m := range uniques {
		registry.Register(m)
	}

	fmt.Printf("  道具配置: %d 种 (堆叠 %d, 唯一 %d)\n", len(items)+len(uniques), len(items), len(uniques))
}

// ============================================================
// 注册
// ============================================================

func registerInventory(router *gsf.Router) {
	fmt.Println("  注册: Inventory（背包管理）")

	// 初始化背包管理器
	if SharedStore == nil {
		fmt.Println("  警告: Redis 不可用，背包功能不可用")
		return
	}

	registry := gsf.NewItemMetaRegistry()
	registerItemConfigs(registry)

	inventorySvc = gsf.NewInventory(SharedStore, gsf.InventoryConfig{
		MaxSlots:     200,
		MaxStackSize: 9999,
		EnableExpiry: true,
	}, registry)

	// 设置钩子
	inventorySvc.SetHooks(gsf.InventoryHooks{
		OnItemAdd:    onInventoryItemAdd,
		OnItemRemove: onInventoryItemRemove,
		CanAdd:       canInventoryAdd,
	})

	// 注册消息 handler
	router.Handle(MsgGetInventory, handleGetInventory)
	router.Handle(MsgUseItem, handleUseItem)
	router.Handle(MsgDiscardItem, handleDiscardItem)
}

// ============================================================
// Inventory Hooks（命名函数，方便 debug 时在 stack trace 中定位）
// ============================================================

func onInventoryItemAdd(uid string, item *gsf.Item, source string) {
	pushItemChange(uid, "add", item, source)
}

func onInventoryItemRemove(uid string, itemID string, count int64, reason string) {
	pushItemChange(uid, "remove", &gsf.Item{ID: itemID, Count: count}, reason)
}

func canInventoryAdd(uid string, item *gsf.Item) error {
	// 钻石上限校验
	if item.ID == "coin_diamond" {
		ctx, cancel := redisCtx()
		defer cancel()
		current, _ := inventorySvc.GetItemCount(ctx, uid, "coin_diamond")
		if current+item.Count > 10000 {
			return fmt.Errorf("diamond cap reached (current=%d, adding=%d, max=10000)", current, item.Count)
		}
	}
	// 过期道具不允许再次获得
	if item.ExpireAt > 0 && item.IsExpired() {
		return fmt.Errorf("cannot add already-expired item: %s", item.ID)
	}
	return nil
}

// ============================================================
// Handler
// ============================================================

func handleGetInventory(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	ctx, cancel := redisCtx()
	defer cancel()
	items, err := inventorySvc.GetAll(ctx, uid)
	if err != nil {
		gsf.SendError(s, gsf.ErrCodeInternal, "load inventory failed")
		return
	}

	slots, _ := inventorySvc.SlotCount(ctx, uid)
	resp := &GetInventoryResp{
		Items: items,
		Slots: slots,
		Max:   200,
	}
	data, _ := json.Marshal(resp)
	s.Send(&gsf.Msg{Type: MsgGetInventoryResp, Data: data})
}

func handleUseItem(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	var req UseItemReq
	if err := json.Unmarshal(msg.Data, &req); err != nil {
		gsf.SendError(s, gsf.ErrCodeInvalidMsg, "invalid request")
		return
	}
	if req.Count <= 0 {
		req.Count = 1
	}

	// 检查道具是否可使用
	meta, ok := inventorySvc.Registry().Get(req.ItemID)
	if !ok {
		sendUseItemResp(s, false, "unknown item", 0)
		return
	}
	simMeta, ok := meta.(*SimpleItemMeta)
	if ok && !simMeta.Usable {
		sendUseItemResp(s, false, "item not usable", 0)
		return
	}

	// 扣减道具
	ctx, cancel := redisCtx()
	defer cancel()
	if err := inventorySvc.RemoveItem(ctx, uid, req.ItemID, req.Count, "use"); err != nil {
		sendUseItemResp(s, false, err.Error(), 0)
		return
	}

	// 获取剩余数量
	remain, _ := inventorySvc.GetItemCount(ctx, uid, req.ItemID)

	// 执行使用效果（业务逻辑）
	applyItemEffect(s, uid, req.ItemID, req.Count)

	sendUseItemResp(s, true, "", remain)
}

func handleDiscardItem(s *gsf.Session, msg *gsf.Msg) {
	uid := gsf.GetUID(s)
	if uid == "" {
		gsf.SendError(s, gsf.ErrCodeUnauthorized, "not authenticated")
		return
	}

	var req DiscardItemReq
	if err := json.Unmarshal(msg.Data, &req); err != nil {
		gsf.SendError(s, gsf.ErrCodeInvalidMsg, "invalid request")
		return
	}
	if req.Count <= 0 {
		req.Count = 1
	}

	ctx, cancel := redisCtx()
	defer cancel()
	var err error

	if req.InstanceID != "" {
		err = inventorySvc.RemoveByInstance(ctx, uid, req.InstanceID, "discard")
	} else {
		err = inventorySvc.RemoveItem(ctx, uid, req.ItemID, req.Count, "discard")
	}

	resp := &DiscardItemResp{Ok: err == nil}
	if err != nil {
		resp.Reason = err.Error()
	}
	data, _ := json.Marshal(resp)
	s.Send(&gsf.Msg{Type: MsgDiscardItemResp, Data: data})
}

// ============================================================
// 辅助
// ============================================================

func sendUseItemResp(s *gsf.Session, ok bool, reason string, remain int64) {
	resp := &UseItemResp{Ok: ok, Reason: reason, Remain: remain}
	data, _ := json.Marshal(resp)
	s.Send(&gsf.Msg{Type: MsgUseItemResp, Data: data})
}

// pushItemChange 推送道具变更通知给在线玩家
// 通过 NATS 发布到 Gateway，由 Gateway 找到 session 推送给客户端
func pushItemChange(uid, action string, item *gsf.Item, source string) {
	notify := &ItemChangeNotify{
		Action: action,
		Item:   item,
		Source: source,
	}
	data, _ := json.Marshal(notify)

	if SharedRPC != nil {
		SharedRPC.Publish("item.change."+uid, data)
	}
}

// redisCtx 创建带超时的 context（防止 Redis 阻塞业务）
func redisCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

// applyItemEffect 道具使用效果
func applyItemEffect(s *gsf.Session, uid, itemID string, count int64) {
	switch itemID {
	case "potion_hp":
		healPerPotion := int32(30)
		totalHeal := healPerPotion * int32(count)

		roomID, _ := gsf.SessionGet[string](s, "battle_room")
		if roomID != "" && battleSvc != nil {
			if br := battleSvc.GetRoom(roomID); br != nil {
				p := br.room.ApplyHeal(uid, totalHeal)
				if p != nil {
					gsf.Logger.Info("inventory: HP potion applied",
						"uid", uid, "heal", totalHeal, "hp", p.HP,
					)
				}
				return
			}
		}
		// 不在战斗中 — 记录到玩家数据（下次进战斗时生效）
		gsf.Logger.Info("inventory: HP potion used (not in battle)",
			"uid", uid, "count", count,
		)

	case "scroll_exp":
		expPerScroll := int64(500)
		totalExp := expPerScroll * count

		// 更新玩家经验到 Redis
		if SharedStore != nil {
			ctx, cancel := redisCtx()
			defer cancel()
			playerData, err := SharedStore.LoadPlayer(ctx, uid)
			if err == nil && playerData != nil {
				playerData.Exp += totalExp
				// 简单升级逻辑：每 1000 exp 升 1 级
				for playerData.Exp >= int64(playerData.Level+1)*1000 {
					playerData.Exp -= int64(playerData.Level+1) * 1000
					playerData.Level++
				}
				SharedStore.SavePlayer(ctx, playerData)
				gsf.Logger.Info("inventory: EXP scroll applied",
					"uid", uid, "exp_gained", totalExp,
					"level", playerData.Level, "exp", playerData.Exp,
				)
			}
		}

	case "ticket_match":
		// 使用匹配入场券 → 自动发起匹配
		matchReq, _ := json.Marshal(map[string]string{"mode": "ranked"})
		s.Send(&gsf.Msg{Type: MsgMatchStart, Data: matchReq})
		gsf.Logger.Info("inventory: match ticket used, auto-starting match",
			"uid", uid,
		)
	}
}

// ============================================================
// 公共 API（其他服务调用）
// ============================================================

// GrantItems 发放道具（用于奖励、邮件、GM 操作等）
func GrantItems(uid string, items []*gsf.Item, source string) error {
	if inventorySvc == nil {
		return fmt.Errorf("inventory service not initialized")
	}
	ctx, cancel := redisCtx()
	defer cancel()
	return inventorySvc.AddItems(ctx, uid, items, source)
}

// ConsumeItems 消耗道具（用于合成、兑换等）
func ConsumeItems(uid string, costs map[string]int64, reason string) error {
	if inventorySvc == nil {
		return fmt.Errorf("inventory service not initialized")
	}
	ctx, cancel := redisCtx()
	defer cancel()
	return inventorySvc.RemoveItems(ctx, uid, costs, reason)
}

// HasEnoughItems 检查是否有足够道具（用于前置校验）
func HasEnoughItems(uid string, costs map[string]int64) (bool, error) {
	if inventorySvc == nil {
		return false, fmt.Errorf("inventory service not initialized")
	}
	ctx, cancel := redisCtx()
	defer cancel()
	for itemID, count := range costs {
		has, err := inventorySvc.HasItem(ctx, uid, itemID, count)
		if err != nil {
			return false, err
		}
		if !has {
			return false, nil
		}
	}
	return true, nil
}

// ============================================================
// 输入校验
// ============================================================

func (r *UseItemReq) Validate() error {
	if err := gsf.ValidateRequired("item_id", r.ItemID); err != nil {
		return err
	}
	if r.Count < 0 || r.Count > 99 {
		return &gsf.ValidationError{Field: "count", Message: "must be between 0 and 99"}
	}
	return nil
}

func (r *DiscardItemReq) Validate() error {
	if r.ItemID == "" && r.InstanceID == "" {
		return &gsf.ValidationError{Field: "item_id", Message: "item_id or instance_id required"}
	}
	if r.Count < 0 || r.Count > 9999 {
		return &gsf.ValidationError{Field: "count", Message: "must be between 0 and 9999"}
	}
	return nil
}
