package main

import (
	"sync"
	"time"
)

// rateLimitRule 描述一条来源限流规则：window 内最多放行 limit 次，超限后锁定 lockout。
//
// 与 LoginGuard 的区别在语义：LoginGuard 只统计「失败」，成功即清零；
// RateGuard 统计「所有已受理的请求」，用于那些只要发生就有成本的接口（例如开放注册）。
type rateLimitRule struct {
	window  time.Duration
	limit   int
	lockout time.Duration
}

// 自助注册限流规则。
//
// 阈值为什么取宽松值（10 分钟 10 次）：默认部署下 nginx 用 $remote_addr 覆盖 XFF，
// 若前面还挂了一层 TLS 反代，所有客户端看到的来源 IP 都是反代地址，这条限流会退化成
// 「全站共享配额」。因此阈值必须同时满足两个目标：
//   - 挡住脚本刷号：原本这个接口完全没有限流，可以无限创建账号，而账号表是全量驻留内存、
//     每次写盘整体重写、重名检查线性扫描，几千个账号就能把授权中心拖慢；
//   - 不卡住真实用户：同一个办公网/家用宽带下多人同时注册不应被误伤。
const (
	registerWindow  = 10 * time.Minute
	registerLimit   = 10
	registerLockout = 10 * time.Minute
	rateMaxEntries  = 20000
)

// rateEntry 记录单个 key 在窗口内的计数与锁定状态。
type rateEntry struct {
	windowStart time.Time
	count       int
	lockedUntil time.Time
}

// RateGuard 是通用来源限流器：按 key 在滑动窗口内计数，超阈值后锁定一段时间。
type RateGuard struct {
	mu         sync.Mutex
	entries    map[string]*rateEntry
	rule       rateLimitRule
	maxEntries int
}

// NewRateGuard 构造限流器；window/limit 非正数时视为禁用（Blocked 永远放行）。
func NewRateGuard(window time.Duration, limit int, lockout time.Duration) *RateGuard {
	return &RateGuard{
		entries:    make(map[string]*rateEntry),
		rule:       rateLimitRule{window: window, limit: limit, lockout: lockout},
		maxEntries: rateMaxEntries,
	}
}

// newRegisterGuard 返回自助注册用的限流器。
func newRegisterGuard() *RateGuard {
	return NewRateGuard(registerWindow, registerLimit, registerLockout)
}

// Blocked 返回剩余锁定时长；blocked=false 表示当前可受理。
func (g *RateGuard) Blocked(key string, now time.Time) (time.Duration, bool) {
	if g == nil || g.rule.limit <= 0 {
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

// Hit 记录一次已受理的请求；窗口内达到上限后锁定，并把计数清零等待下个窗口。
func (g *RateGuard) Hit(key string, now time.Time) {
	if g == nil || g.rule.limit <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.entries[key]
	if !ok {
		g.evictLocked(now)
		a = &rateEntry{}
		g.entries[key] = a
	}
	// 已过锁定期的记录：重新起一个窗口，避免解锁后立刻又因为旧计数被判超限。
	if !a.lockedUntil.IsZero() && !now.Before(a.lockedUntil) {
		a.lockedUntil = time.Time{}
		a.windowStart = now
		a.count = 0
	}
	if a.windowStart.IsZero() || now.Sub(a.windowStart) > g.rule.window {
		a.windowStart = now
		a.count = 0
	}
	a.count++
	if a.count >= g.rule.limit {
		a.lockedUntil = now.Add(g.rule.lockout)
		a.windowStart = now
		a.count = 0
	}
}

// Reset 清空某个 key 的计数与锁定（例如管理员手工解封或测试收尾）。
func (g *RateGuard) Reset(key string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.entries, key)
	g.mu.Unlock()
}

// evictLocked 在条目过多时清理已解锁且窗口过期的记录，避免内存无限增长（调用方需持锁）。
func (g *RateGuard) evictLocked(now time.Time) {
	max := g.maxEntries
	if max <= 0 {
		max = rateMaxEntries
	}
	if len(g.entries) < max {
		return
	}
	for k, a := range g.entries {
		if !now.Before(a.lockedUntil) && now.Sub(a.windowStart) > g.rule.window {
			delete(g.entries, k)
		}
	}
	if len(g.entries) < max {
		return
	}
	for k := range g.entries {
		delete(g.entries, k)
		if len(g.entries) < max {
			return
		}
	}
}
