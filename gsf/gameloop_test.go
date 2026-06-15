package gsf

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestGameLoop_TickRate(t *testing.T) {
	loop := NewGameLoop(20) // 20Hz = 50ms per tick

	var count atomic.Uint64
	loop.OnTick(func(tick uint64, dt time.Duration) {
		count.Add(1)
	})

	loop.Start()
	time.Sleep(250 * time.Millisecond)
	loop.Stop()

	// 250ms at 20Hz should be ~5 ticks (allow some tolerance)
	ticks := count.Load()
	if ticks < 3 || ticks > 7 {
		t.Fatalf("expected ~5 ticks in 250ms at 20Hz, got %d", ticks)
	}
}

func TestGameLoop_PushAndDrainInputs(t *testing.T) {
	loop := NewGameLoop(10)

	var drained int
	loop.OnTick(func(tick uint64, dt time.Duration) {
		events := loop.DrainInputs()
		drained += len(events)
	})

	// Push inputs before starting
	for i := range 5 {
		loop.PushInput(InputEvent{
			SessionID: uint64(i),
			UID:       "player",
			Msg:       &Msg{Type: 10, Data: []byte("test")},
			Timestamp: time.Now(),
		})
	}

	loop.Start()
	time.Sleep(150 * time.Millisecond)
	loop.Stop()

	if drained != 5 {
		t.Fatalf("expected 5 drained inputs, got %d", drained)
	}
}

func TestGameLoop_Stop(t *testing.T) {
	loop := NewGameLoop(100)

	var count atomic.Uint64
	loop.OnTick(func(tick uint64, dt time.Duration) {
		count.Add(1)
	})

	loop.Start()
	time.Sleep(50 * time.Millisecond)
	loop.Stop()

	// After stop, no more ticks should happen
	countAfterStop := count.Load()
	time.Sleep(50 * time.Millisecond)
	if count.Load() != countAfterStop {
		t.Fatal("loop should not tick after Stop()")
	}
}

func TestGameRoom_ApplyMove_SpeedClamp(t *testing.T) {
	room := NewGameRoom("test-room", "normal")
	room.AddPlayer("p1", nil)

	// Try to move way beyond speed limit
	state := room.ApplyMove("p1", 100, 100, 0, 1)
	if state == nil {
		t.Fatal("player should exist")
	}

	// Speed is 5.0, starting at 0,0 → clamped to 5,5
	if state.X != 5.0 || state.Y != 5.0 {
		t.Fatalf("expected (5.0, 5.0), got (%.1f, %.1f)", state.X, state.Y)
	}

	// Move again with small delta (within speed)
	state = room.ApplyMove("p1", 7, 7, 0, 2)
	if state.X != 7.0 || state.Y != 7.0 {
		t.Fatalf("expected (7.0, 7.0), got (%.1f, %.1f)", state.X, state.Y)
	}
}

func TestGameRoom_ApplyMove_RejectOldTick(t *testing.T) {
	room := NewGameRoom("test-room", "normal")
	room.AddPlayer("p1", nil)

	// Tick 5: move to (3, 3)
	room.ApplyMove("p1", 3, 3, 0, 5)

	// Try tick 3 (old): should be rejected
	state := room.ApplyMove("p1", 0, 0, 0, 3)
	if state.X != 3.0 || state.Y != 3.0 {
		t.Fatalf("old tick should not change state, got (%.1f, %.1f)", state.X, state.Y)
	}
}

func TestGameRoom_Snapshot(t *testing.T) {
	room := NewGameRoom("test-room", "normal")
	room.AddPlayer("p1", nil)
	room.AddPlayer("p2", nil)

	room.ApplyMove("p1", 1, 2, 0, 1)
	room.ApplyMove("p2", 3, 4, 0, 1)

	snapshot := room.Snapshot()
	if len(snapshot) != 2 {
		t.Fatalf("expected 2 players in snapshot, got %d", len(snapshot))
	}
}

func TestGameRoom_RemovePlayer(t *testing.T) {
	room := NewGameRoom("test-room", "normal")
	room.AddPlayer("p1", nil)
	room.AddPlayer("p2", nil)

	room.RemovePlayer("p1")
	if room.PlayerCount() != 1 {
		t.Fatalf("expected 1 player, got %d", room.PlayerCount())
	}

	if p := room.GetPlayer("p1"); p != nil {
		t.Fatal("removed player should not exist")
	}
}
