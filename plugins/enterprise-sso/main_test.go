package main

import (
	"strings"
	"testing"
	"time"
)

func TestVerifyValidToken(t *testing.T) {
	const key = "test-secret"
	t.Setenv("PRISM_SSO_SECRET", key)
	c := Claims{UserID: "u-1001", Role: "admin", Groups: []string{"custom"}, Exp: time.Now().Add(time.Hour).Unix()}
	tok := makeToken(c, key)
	resp := handleRequest(Request{Op: "verify", Token: tok})
	if resp.Valid == nil || !*resp.Valid {
		t.Fatalf("期望有效令牌，实际：%+v", resp)
	}
	if resp.User == nil || resp.User.ID != "u-1001" || resp.User.Role != "admin" {
		t.Fatalf("用户信息错误：%+v", resp.User)
	}
	hasCustom, hasAdmin := false, false
	for _, g := range resp.User.Groups {
		if g == "custom" {
			hasCustom = true
		}
		if g == "all-models" {
			hasAdmin = true
		}
	}
	if !hasCustom || !hasAdmin {
		t.Errorf("应合并令牌自带组与角色映射组，实际 %v", resp.User.Groups)
	}
}

func TestVerifyTamperedToken(t *testing.T) {
	const key = "test-secret"
	t.Setenv("PRISM_SSO_SECRET", key)
	c := Claims{UserID: "u-1002", Role: "member", Exp: time.Now().Add(time.Hour).Unix()}
	tok := makeToken(c, key)
	parts := strings.Split(tok, ".")
	b := []byte(parts[0])
	if b[len(b)-1] == 'A' {
		b[len(b)-1] = 'B'
	} else {
		b[len(b)-1] = 'A'
	}
	bad := string(b) + "." + parts[1]
	resp := handleRequest(Request{Op: "verify", Token: bad})
	if resp.Valid == nil || *resp.Valid {
		t.Fatalf("篡改令牌应无效，实际：%+v", resp)
	}
	if !strings.Contains(resp.Reason, "签名") {
		t.Errorf("应提示签名校验失败，实际：%s", resp.Reason)
	}
}

func TestVerifyExpiredToken(t *testing.T) {
	const key = "test-secret"
	t.Setenv("PRISM_SSO_SECRET", key)
	c := Claims{UserID: "u-1003", Role: "guest", Exp: time.Now().Add(-time.Hour).Unix()}
	tok := makeToken(c, key)
	resp := handleRequest(Request{Op: "verify", Token: tok})
	if resp.Valid == nil || *resp.Valid {
		t.Fatalf("过期令牌应无效，实际：%+v", resp)
	}
	if !strings.Contains(resp.Reason, "过期") {
		t.Errorf("应提示令牌已过期，实际：%s", resp.Reason)
	}
}

func TestGroupsQuery(t *testing.T) {
	resp := handleRequest(Request{Op: "groups"})
	if resp.Groups == nil || len(resp.Groups) == 0 {
		t.Fatal("groups op 应返回角色组映射")
	}
	if _, ok := resp.Groups["admin"]; !ok {
		t.Error("应包含 admin 角色映射")
	}
	if _, ok := resp.Groups["enterprise"]; ok {
		t.Error("不应包含未知角色")
	}
}

func TestVerifyMalformedToken(t *testing.T) {
	t.Setenv("PRISM_SSO_SECRET", "test-secret")
	resp := handleRequest(Request{Op: "verify", Token: "not-a-token"})
	if resp.Valid == nil || *resp.Valid {
		t.Fatalf("格式错误令牌应无效，实际：%+v", resp)
	}
	if !strings.Contains(resp.Reason, "格式错误") {
		t.Errorf("应提示格式错误，实际：%s", resp.Reason)
	}
}
