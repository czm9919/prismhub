package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestLoginGuardBasics 校验阈值、锁定、到期解锁与 Reset 语义。
func TestLoginGuardBasics(t *testing.T) {
	g := NewLoginGuard()
	now := time.Now()
	key := "alice|127.0.0.1"
	if _, locked := g.Locked(key, now); locked {
		t.Fatalf("初始不应锁定")
	}
	for i := 0; i < loginMaxFailures-1; i++ {
		g.Fail(key, now)
		if _, locked := g.Locked(key, now); locked {
			t.Fatalf("第 %d 次失败不应锁定", i+1)
		}
	}
	g.Fail(key, now)
	remain, locked := g.Locked(key, now)
	if !locked || remain <= 0 || remain > loginBaseLockout+time.Second {
		t.Fatalf("达到阈值应锁定：locked=%t remain=%v", locked, remain)
	}
	if _, stillLocked := g.Locked(key, now.Add(loginBaseLockout+time.Second)); stillLocked {
		t.Fatalf("锁定到期后应自动解锁")
	}
	g.Reset(key)
	if _, locked := g.Locked(key, now); locked {
		t.Fatalf("Reset 后不应锁定")
	}
}

// TestLoginGuardEscalates 校验二次锁定比首次更长（指数退避）。
func TestLoginGuardEscalates(t *testing.T) {
	g := NewLoginGuard()
	now := time.Now()
	key := "bob|10.0.0.1"
	for i := 0; i < loginMaxFailures; i++ {
		g.Fail(key, now)
	}
	remain1, locked := g.Locked(key, now)
	if !locked {
		t.Fatalf("首次锁定应生效")
	}
	now2 := now.Add(remain1 + time.Second)
	for i := 0; i < loginMaxFailures; i++ {
		g.Fail(key, now2)
	}
	remain2, locked := g.Locked(key, now2)
	if !locked || remain2 <= remain1 {
		t.Fatalf("二次锁定应更长：first=%v second=%v locked=%t", remain1, remain2, locked)
	}
}

// TestLoginRateLimitEndpoint 校验接口层：连续失败后 429、锁定期间正确密码也被拒、解锁后可登录。
func TestLoginRateLimitEndpoint(t *testing.T) {
	e := newTestEnv(t)
	wrong := map[string]any{"username": "admin", "password": "wrong-password"}
	for i := 0; i < loginMaxFailures; i++ {
		code, resp := e.doCodeToken("POST", "/api/auth/login", wrong, "")
		if code != http.StatusUnauthorized || resp["success"] != false {
			t.Fatalf("第 %d 次错误登录应 401，实际 %d：%v", i+1, code, resp)
		}
	}
	code, resp := e.doCodeToken("POST", "/api/auth/login", map[string]any{"username": "admin", "password": "admin123"}, "")
	if code != http.StatusTooManyRequests || resp["success"] != false {
		t.Fatalf("锁定期间即使密码正确也应 429，实际 %d：%v", code, resp)
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "频繁") {
		t.Fatalf("429 应给出中文限流提示：%v", resp)
	}
	// httptest 默认来源地址为 192.0.2.1，用同结构请求计算节流 key 后清除锁定。
	resetKey := loginKey(httptest.NewRequest(http.MethodPost, "/api/auth/login", nil), "admin")
	e.srv.login.Reset(resetKey)
	login := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{"username": "admin", "password": "admin123"}, ""))
	if tok, _ := login["token"].(string); tok == "" {
		t.Fatalf("解锁后应能登录：%v", login)
	}
	// 成功登录会清零计数：未达阈值前仍可正常登录。
	e.srv.login.Reset(resetKey)
	for i := 0; i < loginMaxFailures-1; i++ {
		e.doCodeToken("POST", "/api/auth/login", wrong, "")
	}
	if code, resp := e.doCodeToken("POST", "/api/auth/login", map[string]any{"username": "admin", "password": "admin123"}, ""); code != http.StatusOK {
		t.Fatalf("未达阈值时应允许登录，实际 %d：%v", code, resp)
	}
}
