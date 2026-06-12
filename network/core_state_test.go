package network

import "testing"

func TestStateMachine_Transition(t *testing.T) {
	var sm stateMachine
	sm.set(StateConnecting)

	if sm.get() != StateConnecting {
		t.Fatalf("expected StateConnecting, got %v", sm.get())
	}

	// Valid transition
	if !sm.transition(StateConnecting, StateHandshaking) {
		t.Fatal("transition Connecting -> Handshaking should succeed")
	}
	if sm.get() != StateHandshaking {
		t.Fatalf("expected StateHandshaking, got %v", sm.get())
	}

	// Invalid transition (from wrong state)
	if sm.transition(StateConnecting, StateActive) {
		t.Fatal("transition from wrong state should fail")
	}

	// Valid transition
	if !sm.transition(StateHandshaking, StateActive) {
		t.Fatal("transition Handshaking -> Active should succeed")
	}
	if !sm.isActive() {
		t.Fatal("should be active")
	}
}

func TestStateMachine_String(t *testing.T) {
	tests := []struct {
		state ConnState
		want  string
	}{
		{StateConnecting, "connecting"},
		{StateHandshaking, "handshaking"},
		{StateActive, "active"},
		{StateClosing, "closing"},
		{StateClosed, "closed"},
		{ConnState(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.state.String(); got != tt.want {
			t.Errorf("ConnState(%d).String() = %q, want %q", tt.state, got, tt.want)
		}
	}
}
