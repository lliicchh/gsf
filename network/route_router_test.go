package network

import (
	"sync/atomic"
	"testing"
)

func TestRouter_Dispatch(t *testing.T) {
	router := NewRouter()

	var called atomic.Bool
	router.Handle(10, func(s *Session, msg *Msg) {
		called.Store(true)
	})

	// 需要一个假的 session
	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}

	router.Dispatch(s, &Msg{Type: 10, Data: []byte("test")})
	if !called.Load() {
		t.Fatal("handler should have been called")
	}
}

func TestRouter_NotFound(t *testing.T) {
	router := NewRouter()

	var notFoundCalled atomic.Bool
	router.SetNotFound(func(s *Session, msg *Msg) {
		notFoundCalled.Store(true)
	})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	router.Dispatch(s, &Msg{Type: 99})

	if !notFoundCalled.Load() {
		t.Fatal("notFound handler should have been called")
	}
}

func TestRouter_PanicRecover(t *testing.T) {
	router := NewRouter()

	var panicCaught atomic.Bool
	router.SetPanicHandler(func(s *Session, msg *Msg, err any) {
		panicCaught.Store(true)
	})

	router.Handle(10, func(s *Session, msg *Msg) {
		panic("intentional panic")
	})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}

	// 不应该 panic 到外面
	router.Dispatch(s, &Msg{Type: 10})

	if !panicCaught.Load() {
		t.Fatal("panic should have been caught")
	}
}

func TestRouter_Middleware(t *testing.T) {
	router := NewRouter()

	var order []string

	router.Use(func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			order = append(order, "global_before")
			next(s, msg)
			order = append(order, "global_after")
		}
	})

	router.Handle(10, func(s *Session, msg *Msg) {
		order = append(order, "handler")
	}, func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			order = append(order, "route_before")
			next(s, msg)
			order = append(order, "route_after")
		}
	})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	router.Dispatch(s, &Msg{Type: 10})

	expected := []string{"global_before", "route_before", "handler", "route_after", "global_after"}
	if len(order) != len(expected) {
		t.Fatalf("expected %v, got %v", expected, order)
	}
	for i, v := range expected {
		if order[i] != v {
			t.Fatalf("at index %d: expected %q, got %q", i, v, order[i])
		}
	}
}

func TestRouter_Group(t *testing.T) {
	router := NewRouter()

	var order []string

	router.Use(func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			order = append(order, "global")
			next(s, msg)
		}
	})

	g := router.Group(func(next HandlerFunc) HandlerFunc {
		return func(s *Session, msg *Msg) {
			order = append(order, "group")
			next(s, msg)
		}
	})

	g.Handle(20, func(s *Session, msg *Msg) {
		order = append(order, "handler")
	})

	s := &Session{id: 1, srv: &Server{metrics: &Metrics{}, codec: JSONCodec{}}}
	router.Dispatch(s, &Msg{Type: 20})

	expected := []string{"global", "group", "handler"}
	if len(order) != len(expected) {
		t.Fatalf("expected %v, got %v", expected, order)
	}
	for i, v := range expected {
		if order[i] != v {
			t.Fatalf("at index %d: expected %q, got %q", i, v, order[i])
		}
	}
}
