package gsf

import "testing"

// 复现并锁定 P0:重连后老会话关闭,不能删掉新会话的 UID 索引。
func TestUIDIndex_ReconnectDoesNotEvictNewSession(t *testing.T) {
	s := &Server{
		sessions: make(map[uint64]*Session),
		uidIndex: make(map[string]*Session),
	}
	// quit 由 newSession 创建;此处手搓会话需自行初始化,供 removeSession→stopDispatcher 关闭
	sessA := &Session{id: 1, srv: s, quit: make(chan struct{})}
	sessB := &Session{id: 2, srv: s, quit: make(chan struct{})}

	// A 上线认证 → 索引指向 A
	sessA.BindUID("u1")
	if s.FindSessionByUID("u1") != sessA {
		t.Fatal("BindUID 后应能按 UID 找到 A")
	}

	// B 同 UID 重连 → 索引应改指向 B
	sessB.BindUID("u1")
	if s.FindSessionByUID("u1") != sessB {
		t.Fatal("重连后索引应指向新会话 B")
	}

	// 老会话 A 关闭(走完整 removeSession):绝不能删掉 B 的索引
	s.removeSession(sessA)
	if got := s.FindSessionByUID("u1"); got != sessB {
		t.Fatalf("removeSession(A) 误删了 B 的索引: got %v, want B", got)
	}

	// B 正常下线 → 索引应被清除
	s.removeSession(sessB)
	if got := s.FindSessionByUID("u1"); got != nil {
		t.Fatalf("removeSession(B) 后索引应为空, got %v", got)
	}
}

// 显式登出用的无条件删除仍按预期工作。
func TestUIDIndex_RemoveSessionUID_Unconditional(t *testing.T) {
	s := &Server{uidIndex: make(map[string]*Session)}
	sess := &Session{id: 1, srv: s}
	sess.BindUID("u2")

	s.RemoveSessionUID("u2")
	if s.FindSessionByUID("u2") != nil {
		t.Fatal("RemoveSessionUID 应无条件清除索引")
	}
}
