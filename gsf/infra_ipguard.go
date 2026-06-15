package gsf

import (
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================
// IP 防护：连接频率限制 + IP 黑名单
// ============================================================

// IPGuard IP 级别的安全防护
type IPGuard struct {
	// 黑名单
	blacklist sync.Map // map[string]int64 (IP → 过期时间 unix nano)

	// 连接频率限制 per IP
	connRates sync.Map // map[string]*ipRateEntry

	// 配置
	maxConnPerSecond int
	banDuration      time.Duration
	enabled          atomic.Bool
	stopCh           chan struct{}
}

type ipRateEntry struct {
	tokens     atomic.Int64
	lastRefill atomic.Int64
}

// NewIPGuard 创建 IP 防护实例
// maxConnPerSecond: 每个 IP 每秒最大建连数
// banDuration: 被 ban 的持续时间
func NewIPGuard(maxConnPerSecond int, banDuration time.Duration) *IPGuard {
	g := &IPGuard{
		maxConnPerSecond: maxConnPerSecond,
		banDuration:      banDuration,
		stopCh:           make(chan struct{}),
	}
	g.enabled.Store(true)
	go safeGo("ipGuard.cleanupLoop", g.cleanupLoop)
	return g
}

// Stop 停止 IPGuard 后台 goroutine
func (g *IPGuard) Stop() {
	select {
	case <-g.stopCh:
	default:
		close(g.stopCh)
	}
}

// Allow 检查该连接是否允许通过
// 返回 false 表示应拒绝
func (g *IPGuard) Allow(conn net.Conn) bool {
	if !g.enabled.Load() {
		return true
	}

	ip := extractIP(conn.RemoteAddr())

	// 检查黑名单
	if g.IsBanned(ip) {
		return false
	}

	// 检查连接频率
	if !g.checkConnRate(ip) {
		// 超频，加入黑名单
		g.Ban(ip, g.banDuration)
		Logger.Warn("ip banned due to connection flood",
			slog.String("ip", ip),
			slog.Duration("duration", g.banDuration),
		)
		return false
	}

	return true
}

// Ban 将 IP 加入黑名单
func (g *IPGuard) Ban(ip string, duration time.Duration) {
	expireAt := time.Now().Add(duration).UnixNano()
	g.blacklist.Store(ip, expireAt)
}

// BanPermanent 永久封禁 IP
func (g *IPGuard) BanPermanent(ip string) {
	// 用一个很远的未来时间表示永久
	g.blacklist.Store(ip, int64(^uint64(0)>>1))
}

// Unban 解除封禁
func (g *IPGuard) Unban(ip string) {
	g.blacklist.Delete(ip)
}

// IsBanned 检查 IP 是否在黑名单中
func (g *IPGuard) IsBanned(ip string) bool {
	v, ok := g.blacklist.Load(ip)
	if !ok {
		return false
	}
	expireAt := v.(int64)
	if time.Now().UnixNano() > expireAt {
		g.blacklist.Delete(ip)
		return false
	}
	return true
}

// SetEnabled 启用/禁用 IP 防护
func (g *IPGuard) SetEnabled(enabled bool) {
	g.enabled.Store(enabled)
}

func (g *IPGuard) checkConnRate(ip string) bool {
	v, _ := g.connRates.LoadOrStore(ip, &ipRateEntry{})
	entry := v.(*ipRateEntry)

	// 尝试消费一个 token
	for {
		current := entry.tokens.Load()
		if current > 0 {
			if entry.tokens.CompareAndSwap(current, current-1) {
				return true
			}
			continue
		}

		// token 用完，尝试 refill
		now := time.Now().UnixNano()
		last := entry.lastRefill.Load()
		elapsed := now - last

		if last == 0 {
			// 首次访问，初始化
			if entry.lastRefill.CompareAndSwap(0, now) {
				entry.tokens.Store(int64(g.maxConnPerSecond) - 1)
				return true
			}
			continue
		}

		if elapsed < int64(time.Second) {
			return false
		}

		// 补充 token
		if entry.lastRefill.CompareAndSwap(last, now) {
			refill := elapsed * int64(g.maxConnPerSecond) / int64(time.Second)
			newTokens := min(refill, int64(g.maxConnPerSecond)) - 1
			entry.tokens.Store(newTokens)
			return true
		}
	}
}

func (g *IPGuard) cleanupLoop() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-g.stopCh:
			return
		case <-ticker.C:
			now := time.Now().UnixNano()
			g.blacklist.Range(func(key, value any) bool {
				if now > value.(int64) {
					g.blacklist.Delete(key)
				}
				return true
			})
			g.connRates.Range(func(key, value any) bool {
				entry := value.(*ipRateEntry)
				if now-entry.lastRefill.Load() > int64(5*time.Minute) {
					g.connRates.Delete(key)
				}
				return true
			})
		}
	}
}

func extractIP(addr net.Addr) string {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP.String()
	default:
		host, _, err := net.SplitHostPort(addr.String())
		if err != nil {
			return addr.String()
		}
		return host
	}
}
