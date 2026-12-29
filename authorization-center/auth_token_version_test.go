package main

import (
	"net/http"
	"testing"
)

// TestChangePasswordInvalidatesOldToken 验证改密后旧会话令牌立即失效，
// 且改密响应返回的新令牌可继续访问需要鉴权的接口。
func TestChangePasswordInvalidatesOldToken(t *testing.T) {
	e := newTestEnv(t)
	tok := e.registerLogin("pwveruser")

	// 旧令牌在改密前可正常访问 /api/auth/me。
	if code, resp := e.doCodeToken("GET", "/api/auth/me", nil, tok); code != http.StatusOK || resp["success"] != true {
		t.Fatalf("改密前 /api/auth/me 应 200，实际 %d：%v", code, resp)
	}

	changed := dataOf(t, e.doToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "secret123", "new_password": "newsecret9",
	}, tok))
	newTok, _ := changed["token"].(string)
	if newTok == "" {
		t.Fatalf("改密响应应返回新的会话令牌：%v", changed)
	}
	if newTok == tok {
		t.Fatalf("改密后会话令牌不应与旧令牌相同")
	}

	// 旧令牌应被拒绝。
	if code, _ := e.doCodeToken("GET", "/api/auth/me", nil, tok); code != http.StatusUnauthorized {
		t.Fatalf("改密后旧令牌应 401，实际 %d", code)
	}
	// 新令牌可继续访问。
	if code, resp := e.doCodeToken("GET", "/api/auth/me", nil, newTok); code != http.StatusOK || resp["success"] != true {
		t.Fatalf("改密后新令牌应 200，实际 %d：%v", code, resp)
	}
	// 再次改密时，上一轮返回的新令牌也应随之失效。
	if code, _ := e.doCodeToken("POST", "/api/auth/change-password", map[string]any{
		"old_password": "newsecret9", "new_password": "thirdsecret1",
	}, newTok); code != http.StatusOK {
		t.Fatalf("使用新令牌再次改密应 200，实际 %d", code)
	}
	if code, _ := e.doCodeToken("GET", "/api/auth/me", nil, newTok); code != http.StatusUnauthorized {
		t.Fatalf("二次改密后上一轮令牌应 401，实际 %d", code)
	}
}
