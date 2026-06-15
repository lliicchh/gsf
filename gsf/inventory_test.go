package gsf

import (
	"testing"
	"time"
)

// testItemMeta 实现 ItemMeta 接口（测试用）
type testItemMeta struct {
	id       string
	itemType ItemType
	maxStack int64
	name     string
}

func (m *testItemMeta) GetID() string      { return m.id }
func (m *testItemMeta) GetType() ItemType  { return m.itemType }
func (m *testItemMeta) GetMaxStack() int64 { return m.maxStack }
func (m *testItemMeta) GetName() string    { return m.name }

func TestItem_IsExpired(t *testing.T) {
	// 未设置过期时间 → 永不过期
	item := &Item{ID: "test", ExpireAt: 0}
	if item.IsExpired() {
		t.Fatal("item with ExpireAt=0 should not be expired")
	}

	// 设置过去的时间 → 已过期
	item.ExpireAt = time.Now().Add(-1 * time.Hour).UnixMilli()
	if !item.IsExpired() {
		t.Fatal("item with past ExpireAt should be expired")
	}

	// 设置未来的时间 → 未过期
	item.ExpireAt = time.Now().Add(1 * time.Hour).UnixMilli()
	if item.IsExpired() {
		t.Fatal("item with future ExpireAt should not be expired")
	}
}

func TestItemMetaRegistry(t *testing.T) {
	registry := NewItemMetaRegistry()

	m1 := &testItemMeta{id: "potion_hp", name: "HP Potion", itemType: ItemTypeStackable, maxStack: 99}
	m2 := &testItemMeta{id: "sword_001", name: "Iron Sword", itemType: ItemTypeUnique, maxStack: 1}

	registry.Register(m1)
	registry.Register(m2)

	// 查找存在的
	got, ok := registry.Get("potion_hp")
	if !ok || got.GetID() != "potion_hp" {
		t.Fatal("should find potion_hp")
	}
	if got.GetType() != ItemTypeStackable {
		t.Fatal("potion_hp should be stackable")
	}
	if got.GetMaxStack() != 99 {
		t.Fatalf("expected max_stack=99, got %d", got.GetMaxStack())
	}

	// 查找不存在的
	_, ok = registry.Get("nonexistent")
	if ok {
		t.Fatal("should not find nonexistent")
	}

	// All
	all := registry.All()
	if len(all) != 2 {
		t.Fatalf("expected 2 items, got %d", len(all))
	}
}

func TestDefaultInventoryConfig(t *testing.T) {
	cfg := DefaultInventoryConfig()
	if cfg.MaxSlots != 200 {
		t.Fatalf("expected MaxSlots=200, got %d", cfg.MaxSlots)
	}
	if cfg.MaxStackSize != 9999 {
		t.Fatalf("expected MaxStackSize=9999, got %d", cfg.MaxStackSize)
	}
	if !cfg.EnableExpiry {
		t.Fatal("expected EnableExpiry=true")
	}
}

func TestInventoryErrors(t *testing.T) {
	if ErrInventoryFull.Error() != "inventory: bag is full" {
		t.Fatalf("unexpected: %s", ErrInventoryFull.Error())
	}
	if ErrStackOverflow.Error() != "inventory: stack overflow" {
		t.Fatalf("unexpected: %s", ErrStackOverflow.Error())
	}
	if ErrItemNotFound.Error() != "inventory: item not found" {
		t.Fatalf("unexpected: %s", ErrItemNotFound.Error())
	}
	if ErrInsufficientItems.Error() != "inventory: insufficient items" {
		t.Fatalf("unexpected: %s", ErrInsufficientItems.Error())
	}
	if ErrItemAlreadyExists.Error() != "inventory: item instance already exists" {
		t.Fatalf("unexpected: %s", ErrItemAlreadyExists.Error())
	}
}
