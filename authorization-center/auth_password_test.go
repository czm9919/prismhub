package main

import (
	"net/http"
	"strings"
	"testing"
)

// TestChangePassword 覆盖 POST /api/auth/change-password 的鉴权、参数校验与改密后登录行为。
func TestChangePassword(t *testing.T) {
	e := newTestEnv(t)
	tok := e.registerLogin("pwuser")

	// 匿名访问应 401。
	if code, resp := e.doCodeToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "secret123", "new_password": "newsecret1",
	}, ""); code != http.StatusUnauthorized || resp["success"] != false {
		t.Fatalf("匿名改密应 401，实际 %d：%v", code, resp)
	}

	// 新密码至少 8 位。
	if code, resp := e.doCodeToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "secret123", "new_password": "short7x",
	}, tok); code != http.StatusBadRequest || !strings.Contains(resp["message"].(string), "8") {
		t.Fatalf("过短新密码应 400，实际 %d：%v", code, resp)
	}

	// 新密码不能与旧密码相同。
	if code, resp := e.doCodeToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "secret123", "new_password": "secret123",
	}, tok); code != http.StatusBadRequest || !strings.Contains(resp["message"].(string), "相同") {
		t.Fatalf("新旧相同应 400，实际 %d：%v", code, resp)
	}

	// 旧密码错误应 401。
	if code, resp := e.doCodeToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "wrong-old", "new_password": "newsecret1",
	}, tok); code != http.StatusUnauthorized || !strings.Contains(resp["message"].(string), "旧密码") {
		t.Fatalf("旧密码错误应 401，实际 %d：%v", code, resp)
	}

	// 正确旧密码改密成功。
	changed := dataOf(t, e.doToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "secret123", "new_password": "newsecret1",
	}, tok))
	if changed["changed"] != true || changed["username"] != "pwuser" {
		t.Fatalf("改密响应异常：%v", changed)
	}

	// 旧密码登录失败。
	oldLogin := e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "pwuser", "password": "secret123",
	}, "")
	if oldLogin["success"] != false {
		t.Fatalf("旧密码登录应失败：%v", oldLogin)
	}

	// 新密码登录成功。
	newLogin := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "pwuser", "password": "newsecret1",
	}, ""))
	if newLogin["username"] != "pwuser" || newLogin["token"] == "" {
		t.Fatalf("新密码登录响应异常：%v", newLogin)
	}

	// 改密应写入审计。
	e.srv.store.mu.RLock()
	found := false
	for _, a := range e.srv.store.Audit {
		if a.Action == "account.change_password" {
			found = true
			break
		}
	}
	e.srv.store.mu.RUnlock()
	if !found {
		t.Fatalf("审计缺少 account.change_password")
	}
}
