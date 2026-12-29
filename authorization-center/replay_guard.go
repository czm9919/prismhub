package main

// replay_guard.go —— 上行写操作防重放（CLOUD-BRIDGE.md §2.1）
//
// 设备类上行请求必须携带 nonce + ts（Unix 秒）；服务端在 ±300s 时间窗口内对
// (install_id, nonce) 去重，重复返回业务码 40901（REPLAY_DETECTED）。
// 骨架阶段去重表存内存（进程生命周期内有效）；重启后窗口重新计算，
// 攻击者最多能重放一次历史请求且仍受 ts 窗口约束。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	replayWindow     = 300 * time.Second // ts 允许偏差 ±300s
	replayRetention  = 10 * time.Minute  // nonce 记录保留时长（覆盖最大时钟偏差窗口）
	replayMaxEntries = 100_000           // 去重表上限，超出丢弃最旧，防止内存膨胀
)

// ReplayGuard 维护 (install_id, nonce) 去重表。
// path 非空时每次登记都原子落盘，进程重启后时间窗口内仍可拒绝重放（P0-3 验收标准）。
type ReplayGuard struct {
	mu    sync.Mutex
	path  string
	seen  map[string]time.Time
	order []string // 简单 FIFO 淘汰队列
}

// NewReplayGuard 创建纯内存防重放守卫（单测使用）。
func NewReplayGuard() *ReplayGuard {
	return &ReplayGuard{seen: make(map[string]time.Time)}
}

// NewPersistentReplayGuard 创建落盘防重放守卫：启动时加载未过期记录。
func NewPersistentReplayGuard(path string) *ReplayGuard {
	g := &ReplayGuard{path: path, seen: make(map[string]time.Time)}
	if path == "" {
		return g
	}
	if b, err := os.ReadFile(path); err == nil {
		var saved map[string]int64
		if json.Unmarshal(b, &saved) == nil {
			now := time.Now()
			for k, exp := range saved {
				t := time.Unix(exp, 0)
				if now.Before(t) {
					g.seen[k] = t
					g.order = append(g.order, k)
				}
			}
		}
	}
	return g
}

// saveLocked 原子落盘去重表（调用方持锁）。
func (g *ReplayGuard) saveLocked() error {
	if g.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(g.path), 0700); err != nil {
		return err
	}
	m := make(map[string]int64, len(g.seen))
	for k, exp := range g.seen {
		m[k] = exp.Unix()
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := g.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, g.path)
}

// Check 校验一次上行写操作：ts 偏差、nonce 缺失、重复。通过即登记该 nonce。
// 返回 nil 表示放行；返回 error 为面向用户的中文提示（含业务码）。
func (g *ReplayGuard) Check(installID, nonce string, ts int64, now time.Time) error {
	if nonce == "" {
		return fmt.Errorf("缺少 nonce（40901 REPLAY_DETECTED）")
	}
	if ts <= 0 {
		return fmt.Errorf("缺少 ts 时间戳（40901 REPLAY_DETECTED）")
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if diff > int64(replayWindow/time.Second) {
		return fmt.Errorf("时间戳偏差超过 ±300s（40901 REPLAY_DETECTED）")
	}
	key := installID + "|" + nonce
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.seen[key]; dup {
		return fmt.Errorf("请求重复或已提交（40901 REPLAY_DETECTED）")
	}
	g.seen[key] = now.Add(replayRetention)
	g.order = append(g.order, key)
	// 惰性清理：过期项 + 超量淘汰最旧
	if len(g.order) > replayMaxEntries {
		drop := len(g.order) - replayMaxEntries
		for i := 0; i < drop; i++ {
			delete(g.seen, g.order[i])
		}
		g.order = g.order[drop:]
	}
	for k, exp := range g.seen {
		if now.After(exp) {
			delete(g.seen, k)
		}
	}
	return g.saveLocked()
}

// Len 返回当前去重表条数（测试与运维观测用）。
func (g *ReplayGuard) Len() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.seen)
}
