package main

import (
	"path/filepath"
	"testing"
)

// seedAdmin 在未设置环境变量时必须保持仓库默认 admin/admin123，
// 保证本地骨架与既有测试的行为不变。
func TestSeedAdminDefaultsToAdmin123(t *testing.T) {
	t.Setenv("PRISMHUB_ADMIN_USERNAME", "")
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "")

	s, err := NewStore(filepath.Join(t.TempDir(), "authcenter.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	acct := s.Accounts["acc-default-admin"]
	if acct == nil {
		t.Fatal("期望自动创建 acc-default-admin")
	}
	if acct.Username != "admin" {
		t.Fatalf("默认用户名应为 admin，实际 %q", acct.Username)
	}
	if !verifyPassword(acct, "admin123") {
		t.Fatal("默认密码应为 admin123")
	}
}

// 设置 PRISMHUB_ADMIN_USERNAME / PRISMHUB_ADMIN_PASSWORD 时，
// 初始管理员必须改用环境变量中的值，且仓库默认口令不再可用。
func TestSeedAdminFromEnv(t *testing.T) {
	t.Setenv("PRISMHUB_ADMIN_USERNAME", "opsroot")
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "S3cure#Pass!2026")

	s, err := NewStore(filepath.Join(t.TempDir(), "authcenter.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	acct := s.Accounts["acc-default-admin"]
	if acct == nil {
		t.Fatal("期望自动创建 acc-default-admin")
	}
	if acct.Username != "opsroot" {
		t.Fatalf("用户名应来自 PRISMHUB_ADMIN_USERNAME，实际 %q", acct.Username)
	}
	if !verifyPassword(acct, "S3cure#Pass!2026") {
		t.Fatal("密码应来自 PRISMHUB_ADMIN_PASSWORD")
	}
	if verifyPassword(acct, "admin123") {
		t.Fatal("设置环境变量后默认口令 admin123 不应仍然有效")
	}
}
