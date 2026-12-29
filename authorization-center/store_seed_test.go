package main

import (
	"os"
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

// 开启严格播种后，未设置口令必须直接报错，而不是静默落成 admin123。
// 这是线上最容易踩的坑：.env.example 里的 PRISMHUB_ADMIN_PASSWORD 是空的，
// 忘配一次就等于把管理员口令公开。
func TestSeedAdminStrictRejectsDefaultPassword(t *testing.T) {
	t.Setenv("PRISMHUB_ADMIN_USERNAME", "")
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "")

	path := filepath.Join(t.TempDir(), "authcenter.json")
	s, err := NewStore(path, WithStrictSeed(true))
	if err == nil {
		t.Fatal("严格播种下未设置口令应报错，实际构造成功")
	}
	if s != nil {
		t.Fatal("严格播种失败时不应返回半成品 Store")
	}
	// 失败必须是真的没落盘，否则下次启动会读到带默认口令的库。
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("严格播种失败后不应写入数据文件，实际 stat err=%v", statErr)
	}
}

// 开启严格播种但已正确设置口令时，必须正常创建。
func TestSeedAdminStrictAcceptsEnvPassword(t *testing.T) {
	t.Setenv("PRISMHUB_ADMIN_USERNAME", "opsroot")
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "S3cure#Pass!2026")

	s, err := NewStore(filepath.Join(t.TempDir(), "authcenter.json"), WithStrictSeed(true))
	if err != nil {
		t.Fatalf("严格播种 + 已设口令应成功，实际 %v", err)
	}
	acct := s.Accounts["acc-default-admin"]
	if acct == nil || !verifyPassword(acct, "S3cure#Pass!2026") {
		t.Fatal("严格播种下应按环境变量创建管理员")
	}
}

// 已存在管理员时，严格播种不应再次拦截（改密后的库必须能正常重启）。
func TestSeedAdminStrictAllowsExistingAdmin(t *testing.T) {
	t.Setenv("PRISMHUB_ADMIN_USERNAME", "")
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "")

	path := filepath.Join(t.TempDir(), "authcenter.json")
	// 第一次用环境变量建库。
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "S3cure#Pass!2026")
	if _, err := NewStore(path); err != nil {
		t.Fatalf("首次建库失败：%v", err)
	}
	// 第二次模拟线上重启：环境变量已移除，但库里已有管理员，不该被拦。
	t.Setenv("PRISMHUB_ADMIN_PASSWORD", "")
	s, err := NewStore(path, WithStrictSeed(true))
	if err != nil {
		t.Fatalf("已有管理员时严格播种不应拦截重启：%v", err)
	}
	if !s.hasAdmin() {
		t.Fatal("应保留既有管理员")
	}
}
