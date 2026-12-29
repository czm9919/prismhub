package main

// plugin_seed_test.go —— 启动期随包插件播种的回归测试。
//
// 为什么必须有这条测试：
//   seed() 只写 SKU 与旧版 Plugins 兼容视图，从不写 PluginReleases；
//   而控制台插件页与云端下行清单都只读 PluginReleases。
//   若播种逻辑失效，全新数据库的控制台插件页会恒为空、安装恒 404，
//   商业插件永远发不下去 —— 这是阻塞上线的真实缺陷，必须被测试锁死。
//
// 覆盖点：
//   - 从含 manifest.json 的真实 zip 播种后，PluginReleases 出现 stable 记录；
//   - zip 与 .sig 确实落盘到 <数据目录>/packages/，且签名可用公钥验签；
//   - 播种幂等：重复调用不新增记录、不改动已有版本；
//   - 缺 manifest.json / manifest 字段非法的包被跳过，且不污染数据；
//   - 目录不存在视为「无随包插件」，不报错。

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

const seedManifestPro = `{
  "name": "guard-audit",
  "display_name": "风控与内容审计",
  "version": "1.1.4",
  "entrypoint": "bin/guard-audit",
  "runtime": "process",
  "permissions": ["hook.request"],
  "required_sku": "prismhub.pro"
}`

// TestSeedPluginsFromDirMakesConsoleUsable 是「全新库 + 已装商业插件」的端到端前置条件。
func TestSeedPluginsFromDirMakesConsoleUsable(t *testing.T) {
	e := newTestEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "guard-audit-1.1.4.zip"), buildPluginZip(t, []byte(seedManifestPro), ""), 0644); err != nil {
		t.Fatalf("写入测试插件包失败：%v", err)
	}

	n, err := e.srv.seedPluginsFromDir(dir)
	if err != nil {
		t.Fatalf("播种应成功，实际报错：%v", err)
	}
	if n != 1 {
		t.Fatalf("应新增 1 个发行版本，实际 %d", n)
	}

	e.srv.store.mu.RLock()
	rels := e.srv.store.PluginReleases["guard-audit"]
	e.srv.store.mu.RUnlock()
	if len(rels) != 1 || rels[0] == nil || !rels[0].Stable || rels[0].Version != "1.1.4" {
		t.Fatalf("播种后 PluginReleases 异常：%+v", rels)
	}
	// required_sku 应被归一为产品编码（内部编码 prismhub.pro 与 pro_bundle 等价）。
	if rels[0].RequiredSKU != "prismhub.pro" {
		t.Fatalf("required_sku 应为 prismhub.pro，实际 %q", rels[0].RequiredSKU)
	}
	if rels[0].SHA256 == "" || rels[0].Size == 0 || rels[0].URL == "" {
		t.Fatalf("播种记录缺少 sha256/size/url：%+v", rels[0])
	}

	// zip 与 .sig 必须落盘到 <数据目录>/packages/，下载接口才拿得到。
	pkgDir := e.srv.pluginPackagesDir()
	if _, err := os.Stat(filepath.Join(pkgDir, "guard-audit-1.1.4.zip")); err != nil {
		t.Fatalf("插件 zip 未落盘：%v", err)
	}
	sigRaw, err := os.ReadFile(filepath.Join(pkgDir, "guard-audit-1.1.4.sig"))
	if err != nil {
		t.Fatalf("插件签名未落盘：%v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(sigRaw)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		t.Fatalf("签名文件格式非法：%v", err)
	}
	// 签的是 manifest 原始字节，必须能用公钥验过。
	if !ed25519.Verify(e.pub, []byte(seedManifestPro), sig) {
		t.Fatal("播种签名无法用公钥验签")
	}

	// 真实业务链路：客户拿到 pro_bundle 后应能在控制台看到且装得上。
	alice := e.registerLogin("alice")
	items := itemsOf(t, e.doToken("GET", "/api/console/plugins", nil, alice))
	var seen bool
	for _, it := range items {
		if it["name"] == "guard-audit" {
			seen = true
			if it["allowed"] != false {
				t.Fatalf("未授权账号不应可装付费插件：%v", it)
			}
		}
	}
	if !seen {
		t.Fatalf("播种的插件未出现在控制台目录：%v", items)
	}
	e.issueFor("alice", "pro_bundle", "*")
	allowed := false
	for _, it := range itemsOf(t, e.doToken("GET", "/api/console/plugins", nil, alice)) {
		if it["name"] == "guard-audit" {
			allowed = it["allowed"].(bool)
		}
	}
	if !allowed {
		t.Fatal("签发 pro_bundle 后 pro 档插件应 allowed=true（SKU 编码归一失败）")
	}
	if code, resp := e.doCodeToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "install"}, alice); code != http.StatusOK {
		t.Fatalf("安装播种插件应 200，实际 %d：%v", code, resp)
	}
}

// TestSeedPluginsIdempotent 验证重复启动不重复入库、不覆盖既有版本。
func TestSeedPluginsIdempotent(t *testing.T) {
	e := newTestEnv(t)
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "guard-audit-1.1.4.zip")
	if err := os.WriteFile(zipPath, buildPluginZip(t, []byte(seedManifestPro), ""), 0644); err != nil {
		t.Fatalf("写入测试插件包失败：%v", err)
	}
	if n, err := e.srv.seedPluginsFromDir(dir); err != nil || n != 1 {
		t.Fatalf("首次播种应新增 1 个，实际 %d / %v", n, err)
	}
	// 第二次：同名同版本，不应新增。
	if n, err := e.srv.seedPluginsFromDir(dir); err != nil || n != 0 {
		t.Fatalf("重复播种不应新增，实际 %d / %v", n, err)
	}
	e.srv.store.mu.RLock()
	total := len(e.srv.store.PluginReleases["guard-audit"])
	e.srv.store.mu.RUnlock()
	if total != 1 {
		t.Fatalf("重复播种后版本数应为 1，实际 %d", total)
	}

	// 被人为撤销的版本不应被播种复活。
	e.srv.store.mu.Lock()
	e.srv.store.PluginReleases["guard-audit"][0].Revoked = true
	e.srv.store.mu.Unlock()
	if n, err := e.srv.seedPluginsFromDir(dir); err != nil || n != 0 {
		t.Fatalf("已撤销版本不应被复活，实际 %d / %v", n, err)
	}
	e.srv.store.mu.RLock()
	revoked := e.srv.store.PluginReleases["guard-audit"][0].Revoked
	e.srv.store.mu.RUnlock()
	if !revoked {
		t.Fatal("撤销状态被播种覆盖")
	}
}

// TestSeedPluginsSkipsBadPackages 验证坏包被跳过且不影响其他包与数据一致性。
func TestSeedPluginsSkipsBadPackages(t *testing.T) {
	e := newTestEnv(t)
	dir := t.TempDir()
	// 1) 没有 manifest.json 的包
	if err := os.WriteFile(filepath.Join(dir, "broken-1.0.0.zip"), buildPluginZip(t, []byte("{}"), ""), 0644); err != nil {
		t.Fatalf("写入坏包失败：%v", err)
	}
	// 2) 不是 zip 的包
	if err := os.WriteFile(filepath.Join(dir, "notzip-1.0.0.zip"), []byte("not a zip"), 0644); err != nil {
		t.Fatalf("写入非 zip 失败：%v", err)
	}
	// 3) 合法包应与上面两个共存
	if err := os.WriteFile(filepath.Join(dir, "guard-audit-1.1.4.zip"), buildPluginZip(t, []byte(seedManifestPro), ""), 0644); err != nil {
		t.Fatalf("写入合法包失败：%v", err)
	}
	n, err := e.srv.seedPluginsFromDir(dir)
	if err != nil {
		t.Fatalf("坏包不应让整体播种报错：%v", err)
	}
	if n != 1 {
		t.Fatalf("应只上架 1 个合法包，实际 %d", n)
	}
	e.srv.store.mu.RLock()
	_, hasBroken := e.srv.store.PluginReleases["broken"]
	_, hasNotZip := e.srv.store.PluginReleases["notzip"]
	e.srv.store.mu.RUnlock()
	if hasBroken || hasNotZip {
		t.Fatal("坏包不应进入发行表")
	}

	// 目录不存在：视为无随包插件，不报错。
	if n, err := e.srv.seedPluginsFromDir(filepath.Join(dir, "missing")); err != nil || n != 0 {
		t.Fatalf("目录不存在应返回 0/nil，实际 %d / %v", n, err)
	}
	if n, err := e.srv.seedPluginsFromDir(""); err != nil || n != 0 {
		t.Fatalf("空目录参数应返回 0/nil，实际 %d / %v", n, err)
	}
}
