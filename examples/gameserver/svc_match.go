package main

import (
	"fmt"

	"server-base/gsf"
)

// ============================================================
// Match 服务 — 匹配系统
// ============================================================

func registerMatch(router *gsf.Router) {
	fmt.Println("  注册: Match（匹配系统）")

	router.Handle(100, func(s *gsf.Session, msg *gsf.Msg) {
		fmt.Printf("[Match] 开始匹配 session=%d\n", s.ID())
		s.Send(&gsf.Msg{Type: 101, Data: []byte(`{"status":"matching"}`)})
	})

	router.Handle(102, func(s *gsf.Session, msg *gsf.Msg) {
		fmt.Printf("[Match] 取消匹配 session=%d\n", s.ID())
		s.Send(&gsf.Msg{Type: 103, Data: []byte(`{"status":"cancelled"}`)})
	})
}
