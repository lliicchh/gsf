package gsf

import (
	"net"
	"testing"
	"time"
)

type fakeAddr struct{ addr string }

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return a.addr }

type fakeConn struct{ remoteAddr net.Addr }

func (c fakeConn) RemoteAddr() net.Addr { return c.remoteAddr }

// implement net.Conn interface minimally
func (c fakeConn) Read([]byte) (int, error)         { return 0, nil }
func (c fakeConn) Write([]byte) (int, error)        { return 0, nil }
func (c fakeConn) Close() error                     { return nil }
func (c fakeConn) LocalAddr() net.Addr              { return fakeAddr{"127.0.0.1:9000"} }
func (c fakeConn) SetDeadline(time.Time) error      { return nil }
func (c fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c fakeConn) SetWriteDeadline(time.Time) error { return nil }

func TestIPGuard_RateLimit(t *testing.T) {
	g := NewIPGuard(3, 1*time.Second)

	conn := fakeConn{remoteAddr: &net.TCPAddr{IP: net.ParseIP("1.2.3.4"), Port: 1234}}

	// 前 3 次应该通过
	for i := range 3 {
		if !g.Allow(conn) {
			t.Fatalf("connection %d should be allowed", i+1)
		}
	}

	// 第 4 次应该被拒绝
	if g.Allow(conn) {
		t.Fatal("4th connection should be denied")
	}

	// 应该被 ban 了
	if !g.IsBanned("1.2.3.4") {
		t.Fatal("IP should be banned")
	}
}

func TestIPGuard_Ban_Unban(t *testing.T) {
	g := NewIPGuard(100, 1*time.Minute)

	g.Ban("5.6.7.8", 100*time.Millisecond)
	if !g.IsBanned("5.6.7.8") {
		t.Fatal("should be banned")
	}

	// 等过期
	time.Sleep(150 * time.Millisecond)
	if g.IsBanned("5.6.7.8") {
		t.Fatal("ban should have expired")
	}
}

func TestIPGuard_Unban(t *testing.T) {
	g := NewIPGuard(100, 1*time.Minute)

	g.BanPermanent("9.9.9.9")
	if !g.IsBanned("9.9.9.9") {
		t.Fatal("should be banned")
	}

	g.Unban("9.9.9.9")
	if g.IsBanned("9.9.9.9") {
		t.Fatal("should be unbanned")
	}
}

func TestIPGuard_Disabled(t *testing.T) {
	g := NewIPGuard(1, 1*time.Minute)
	g.SetEnabled(false)

	conn := fakeConn{remoteAddr: &net.TCPAddr{IP: net.ParseIP("1.1.1.1"), Port: 1}}

	// 无论多少次都应该通过（已禁用）
	for range 10 {
		if !g.Allow(conn) {
			t.Fatal("should always allow when disabled")
		}
	}
}
