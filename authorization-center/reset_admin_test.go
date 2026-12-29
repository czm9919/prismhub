package main

import (
	"path/filepath"
	"testing"
)

func TestResetAdminPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "authcenter.json")
	if _, err := NewStore(path); err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := resetAdminPassword(path, "admin", "NewPass#2026"); err != nil {
		t.Fatalf("重置失败：%v", err)
	}
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("重新加载失败：%v", err)
	}
	acct := s.Accounts["acc-default-admin"]
	if acct == nil {
		t.Fatal("缺少管理员账号")
	}
	if !verifyPassword(acct, "NewPass#2026") {
		t.Fatal("新密码应可校验通过")
	}
	if verifyPassword(acct, "admin123") {
		t.Fatal("旧密码不应仍然有效")
	}
	if acct.TokenVersion != 1 {
		t.Fatalf("TokenVersion 应为 1，实际 %d", acct.TokenVersion)
	}
	found := false
	for _, a := range s.Audit {
		if a.Action == "account.reset_password" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("缺少 account.reset_password 审计")
	}
	if err := resetAdminPassword(path, "nobody", "AnotherPass#2026"); err == nil {
		t.Fatal("不存在的管理员应报错")
	}
	if err := resetAdminPassword(path, "admin", "short"); err == nil {
		t.Fatal("过短密码应报错")
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if err := resetAdminPassword(missing, "admin", "AnotherPass#2026"); err == nil {
		t.Fatal("数据文件不存在时应报错")
	}
}
