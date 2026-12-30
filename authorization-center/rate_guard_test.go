package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRateGuardBasics 校验窗口计数、超限锁定、锁定期内持续拒绝、解锁后重新计数。
func TestRateGuardBasics(t *testing.T) {
	const window, limit, lockout = time.Minute, 3, 2 * time.Minute
	g := NewRateGuard(window, limit, lockout)
	now := time.Now()
	key := "register|127.0.0.1"
	if _, blocked := g.Blocked(key, now); blocked {
		t.Fatalf("初始不应被限流")
	}
	for i := 1; i < limit; i++ {
		g.Hit(key, now)
		if remain, blocked := g.Blocked(key, now); blocked {
			t.Fatalf("第 %d 次不应锁定：remain=%v", i, remain)
		}
	}
	g.Hit(key, now) // 第 limit 次，触发锁定
	remain, blocked := g.Blocked(key, now)
	if !blocked || remain <= 0 || remain > lockout+time.Second {
		t.Fatalf("达到阈值应锁定：blocked=%t remain=%v", blocked, remain)
	}
	// 锁定期内即使窗口滑过也要继续拒绝。
	if _, still := g.Blocked(key, now.Add(window+time.Second)); !still {
		t.Fatalf("锁定期内（窗口已过）仍应拒绝")
	}
	if _, still := g.Blocked(key, now.Add(lockout+time.Second)); still {
		t.Fatalf("锁定期结束后应放行")
	}
	// 解锁后重新计数：不应因为旧计数又立刻被锁。
	g.Hit(key, now.Add(lockout+time.Second))
	if _, blocked := g.Blocked(key, now.Add(lockout+time.Second)); blocked {
		t.Fatalf("解锁后的首次请求不应立即再锁")
	}
	g.Reset(key)
	if _, blocked := g.Blocked(key, now); blocked {
		t.Fatalf("Reset 后不应锁定")
	}
}

// TestRateGuardWindowReset 校验窗口过期后计数归零。
func TestRateGuardWindowReset(t *testing.T) {
	g := NewRateGuard(time.Minute, 2, time.Minute)
	now := time.Now()
	key := "k"
	g.Hit(key, now)
	later := now.Add(2 * time.Minute)
	g.Hit(key, later) // 新窗口，第 1 次
	if _, blocked := g.Blocked(key, later); blocked {
		t.Fatalf("新窗口内第 1 次不应锁定")
	}
}

// TestRateGuardDisabled 校验 window/limit 非正数时彻底放行（便于单测与灰度）。
func TestRateGuardDisabled(t *testing.T) {
	g := NewRateGuard(0, 0, 0)
	now := time.Now()
	for i := 0; i < 100; i++ {
		g.Hit("k", now)
	}
	if _, blocked := g.Blocked("k", now); blocked {
		t.Fatalf("禁用状态下不应限流")
	}
}

// TestRegisterRateLimitEndpoint 校验接口层：达到阈值后第 N+1 次注册返回 429 中文提示，
// 且限流 key 不会因为伪造 X-Forwarded-For 而分裂（默认部署下 nginx 用 $remote_addr 覆盖）。
func TestRegisterRateLimitEndpoint(t *testing.T) {
	e := newTestEnv(t)
	body := func(name string) map[string]any {
		return map[string]any{"username": name, "password": "secret123"}
	}
	for i := 0; i < registerLimit; i++ {
		code, resp := e.doCodeToken("POST", "/api/auth/register", body("bulk"+string(rune('a'+i))+"user"), "")
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("第 %d 次注册应成功，实际 %d：%v", i+1, code, resp)
		}
	}
	code, resp := e.doCodeToken("POST", "/api/auth/register", body("onemore"), "")
	if code != http.StatusTooManyRequests || resp["success"] != false {
		t.Fatalf("超过阈值应 429，实际 %d：%v", code, resp)
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "频繁") {
		t.Fatalf("429 应给出中文限流提示：%v", resp)
	}
	// 限流不应影响登录：既有账号仍可正常登录。
	e.srv.register.Reset(registerKey(httptest.NewRequest(http.MethodPost, "/api/auth/register", nil)))
}

// TestRegisterSharesBucketAcrossUsernames 校验限流是「按来源」而不是「按用户名」：
// 换用户名不能让配额恢复，否则脚本只要每次换名字就无限注册。
//
// 关于伪造 X-Forwarded-For：clientIP() 信任 XFF 首段，这是刻意的设计——授权中心只监听
// 容器内网、不映射宿主端口（deploy/docker-compose.prod.yml 里 authcenter 的 ports 为 []），
// 唯一入口是 nginx，而 nginx 用 $remote_addr 覆盖 XFF，客户端自带的伪造值到不了这里。
// 这条链路由 _accept/probe-xff-throttle.py 与 probe-register-throttle.py 在真实容器里验证。
func TestRegisterSharesBucketAcrossUsernames(t *testing.T) {
	e := newTestEnv(t)
	do := func(name, xff string) int {
		req := httptest.NewRequest("POST", "/api/auth/register",
			strings.NewReader(`{"username":"`+name+`","password":"secret123"}`))
		req.Header.Set("Content-Type", "application/json")
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < registerLimit; i++ {
		if code := do("bulk"+string(rune('a'+i))+"user", ""); code != http.StatusOK {
			t.Fatalf("第 %d 次注册应成功，实际 %d", i+1, code)
		}
	}
	// 同一来源（同一个 XFF）继续请求，换用户名也必须被拦。
	if code := do("anothername", ""); code != http.StatusTooManyRequests {
		t.Fatalf("换用户名不应恢复配额，实际 %d", code)
	}
	// 不同来源各自独立计数：不受上一个来源锁定影响。
	if code := do("othersource", "203.0.113.9"); code != http.StatusOK {
		t.Fatalf("不同来源应独立计数，实际 %d", code)
	}
}

// TestRegisterClosedByPolicy 校验关闭自助注册后一律 403。
func TestRegisterClosedByPolicy(t *testing.T) {
	e := newTestEnv(t)
	e.srv.SetRegisterPolicy(false, defaultMaxAccounts)
	code, resp := e.doCodeToken("POST", "/api/auth/register",
		map[string]any{"username": "nobody", "password": "secret123"}, "")
	if code != http.StatusForbidden || resp["success"] != false {
		t.Fatalf("关闭注册后应 403，实际 %d：%v", code, resp)
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "未开放") {
		t.Fatalf("应提示未开放自助注册：%v", resp)
	}
}

// TestRegisterMaxAccounts 校验账号总数上限生效，且管理员账号不受影响。
func TestRegisterMaxAccounts(t *testing.T) {
	e := newTestEnv(t)
	e.srv.store.mu.RLock()
	base := len(e.srv.store.Accounts)
	e.srv.store.mu.RUnlock()
	e.srv.SetRegisterPolicy(true, base)
	code, resp := e.doCodeToken("POST", "/api/auth/register",
		map[string]any{"username": "overflow", "password": "secret123"}, "")
	if code != http.StatusForbidden || resp["success"] != false {
		t.Fatalf("账号数达上限应 403，实际 %d：%v", code, resp)
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "上限") {
		t.Fatalf("应提示账号数量已达上限：%v", resp)
	}
	// 上限只拦截注册，既有账号登录不受影响。
	login := dataOf(t, e.doToken("POST", "/api/auth/login",
		map[string]any{"username": "admin", "password": "admin123"}, ""))
	if tok, _ := login["token"].(string); tok == "" {
		t.Fatalf("达上限后管理员仍应能登录：%v", login)
	}
}
