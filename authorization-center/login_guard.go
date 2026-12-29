package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// 登录失败节流参数：防止公网入口被在线暴力破解。
const (
	loginFailWindow  = 15 * time.Minute // 失败计数窗口
	loginMaxFailures = 5                // 窗口内允许的失败次数
	loginBaseLockout = 2 * time.Minute  // 首次锁定时长
	loginMaxLockout  = time.Hour        // 锁定时长上限
	loginMaxEntries  = 20000            // 内存中最多保留的节流 key 数
)

// loginAttempt 记录单个 (用户名, 来源 IP) 的失败与锁定状态。
type loginAttempt struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
	lockLevel   int
}

// LoginGuard 是登录失败节流器：同一用户名 + 来源 IP 连续失败达到阈值后按指数退避锁定。
type LoginGuard struct {
	mu      sync.Mutex
	entries map[string]*loginAttempt
}

// NewLoginGuard 构造登录节流器。
func NewLoginGuard() *LoginGuard {
	return &LoginGuard{entries: make(map[string]*loginAttempt)}
}

// loginKey 由用户名与客户端 IP 组合节流 key；用户名统一小写，避免大小写绕过。
func loginKey(r *http.Request, username string) string {
	return strings.ToLower(strings.TrimSpace(username)) + "|" + clientIP(r)
}

// clientIP 优先取 nginx 透传的 X-Forwarded-For 首个地址，其次 RemoteAddr。
func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			xff = xff[:i]
		}
		if ip := strings.TrimSpace(xff); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

// Locked 返回剩余锁定时长；locked=false 表示当前可尝试登录。
func (g *LoginGuard) Locked(key string, now time.Time) (time.Duration, bool) {
	if g == nil {
		return 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.entries[key]
	if !ok {
		return 0, false
	}
	if now.Before(a.lockedUntil) {
		return a.lockedUntil.Sub(now), true
	}
	return 0, false
}

// Fail 记录一次失败；达到阈值后按指数退避设置锁定。
func (g *LoginGuard) Fail(key string, now time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.entries[key]
	if !ok {
		g.evictLocked(now)
		a = &loginAttempt{}
		g.entries[key] = a
	}
	if a.windowStart.IsZero() || now.Sub(a.windowStart) > loginFailWindow {
		a.windowStart = now
		a.failures = 0
	}
	a.failures++
	if a.failures >= loginMaxFailures {
		a.lockLevel++
		lockout := loginBaseLockout
		for i := 1; i < a.lockLevel && lockout < loginMaxLockout; i++ {
			lockout *= 2
		}
		if lockout > loginMaxLockout {
			lockout = loginMaxLockout
		}
		a.lockedUntil = now.Add(lockout)
		a.failures = 0
		a.windowStart = now
	}
}

// Reset 在登录成功后清空该 key 的失败记录。
func (g *LoginGuard) Reset(key string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.entries, key)
	g.mu.Unlock()
}

// evictLocked 在条目过多时清理已解锁且窗口过期的记录，避免内存无限增长（调用方需持锁）。
func (g *LoginGuard) evictLocked(now time.Time) {
	if len(g.entries) < loginMaxEntries {
		return
	}
	for k, a := range g.entries {
		if !now.Before(a.lockedUntil) && now.Sub(a.windowStart) > loginFailWindow {
			delete(g.entries, k)
		}
	}
	if len(g.entries) < loginMaxEntries {
		return
	}
	for k := range g.entries {
		delete(g.entries, k)
		if len(g.entries) < loginMaxEntries {
			return
		}
	}
}
