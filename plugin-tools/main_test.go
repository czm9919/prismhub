package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// sampleManifest 是测试用的合法 manifest v2（单个对象）。
const sampleManifest = `{
  "name": "demo-plugin",
  "version": "1.0.0",
  "display_name": "演示插件",
  "description": "仅用于单元测试的假插件",
  "author": "PrismHub 测试",
  "entrypoint": "main.go",
  "runtime": "process",
  "permissions": ["config_read", "log_write"],
  "required_sku": "prismhub.pro",
  "min_core_version": "v1.0.0",
  "dependencies": [],
  "signature": ""
}`

// fixture 提供一套临时目录：插件源码 + manifest + 密钥 + 输出路径。
type fixture struct {
	root, pluginDir, manifest, priv, pub, out string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root:      root,
		pluginDir: filepath.Join(root, "demo"),
		priv:      filepath.Join(root, "priv.key"),
		pub:       filepath.Join(root, "pub.key"),
		out:       filepath.Join(root, "dist", "demo.zip"),
	}
	f.manifest = filepath.Join(f.pluginDir, "manifest.json")
	mustMkdir(t, f.pluginDir)
	mustMkdir(t, filepath.Join(f.pluginDir, ".git"))
	mustWrite(t, filepath.Join(f.pluginDir, ".git", "config"), []byte("[core]\nsecret=1\n"))
	mustWrite(t, filepath.Join(f.pluginDir, "stale.sig"), []byte("stale-signature"))
	mustWrite(t, f.manifest, []byte(sampleManifest))
	mustWrite(t, filepath.Join(f.pluginDir, "main.go"), []byte("package main\n\nfunc main() {}\n"))
	if err := keygen("k1", f.priv, f.pub); err != nil {
		t.Fatalf("keygen 失败：%v", err)
	}
	return f
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("创建目录 %s 失败：%v", path, err)
	}
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("写入文件 %s 失败：%v", path, err)
	}
}

// assertKeyPerm 校验密钥文件权限。Windows 无 POSIX 权限位（Go 恒返回 0666），
// 因此仅在非 Windows 上断言精确权限，Windows 上断言文件可写。
func assertKeyPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取文件 %s 属性失败：%v", path, err)
	}
	if runtime.GOOS == "windows" {
		if fi.Mode()&0200 == 0 {
			t.Fatalf("文件 %s 不可写", path)
		}
		return
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("文件 %s 权限错误：期望 %v，实际 %v", path, want, got)
	}
}

func TestKeygenPermissions(t *testing.T) {
	f := newFixture(t)

	assertKeyPerm(t, f.priv, 0600)
	assertKeyPerm(t, f.pub, 0644)

	privB, err := os.ReadFile(f.priv)
	if err != nil {
		t.Fatal(err)
	}
	privRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(privB)))
	if err != nil {
		t.Fatalf("私钥不是合法 base64：%v", err)
	}
	if len(privRaw) != ed25519.PrivateKeySize {
		t.Fatalf("私钥长度错误：期望 %d，实际 %d", ed25519.PrivateKeySize, len(privRaw))
	}
	pubB, err := os.ReadFile(f.pub)
	if err != nil {
		t.Fatal(err)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubB)))
	if err != nil {
		t.Fatalf("公钥不是合法 base64：%v", err)
	}
	if len(pubRaw) != ed25519.PublicKeySize {
		t.Fatalf("公钥长度错误：期望 %d，实际 %d", ed25519.PublicKeySize, len(pubRaw))
	}
	if b, err := os.ReadFile(f.priv + ".kid"); err != nil || strings.TrimSpace(string(b)) != "k1" {
		t.Fatalf("私钥 kid 旁路文件错误：%q, %v", string(b), err)
	}
}

func TestPackProducesArtifacts(t *testing.T) {
	f := newFixture(t)
	res, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out})
	if err != nil {
		t.Fatalf("pack 失败：%v", err)
	}
	if res.Manifest.Name != "demo-plugin" || res.Manifest.Version != "1.0.0" {
		t.Fatalf("manifest 解析错误：%+v", res.Manifest)
	}
	if res.Manifest.RequiredSKU != "prismhub.pro" || res.KID != "k1" {
		t.Fatalf("SKU/kid 错误：sku=%q kid=%q", res.Manifest.RequiredSKU, res.KID)
	}

	for _, p := range []string{f.out, f.out + ".sig", f.out + ".sha256"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("产物不存在 %s：%v", p, err)
		}
		if fi.Size() == 0 {
			t.Fatalf("产物为空 %s", p)
		}
	}
	sum, _, err := sha256File(f.out)
	if err != nil || sum != res.SHA256 {
		t.Fatalf("SHA256 不一致：计算=%s 结果=%s err=%v", sum, res.SHA256, err)
	}

	entries, err := listZipFiles(f.out)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, e := range entries {
		names[e.Name] = true
	}
	for _, want := range []string{"manifest.json", "main.go"} {
		if !names[want] {
			t.Fatalf("zip 缺少文件 %s，实际：%v", want, names)
		}
	}
	if names[".git/config"] || names["stale.sig"] {
		t.Fatalf("zip 未排除 .git 或 *.sig：%v", names)
	}
}

func TestVerifyCorrectSignature(t *testing.T) {
	f := newFixture(t)
	if _, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out}); err != nil {
		t.Fatal(err)
	}
	m, err := verify(verifyConfig{Zip: f.out, Manifest: f.manifest, Sig: f.out + ".sig", Pub: f.pub, SHA: f.out + ".sha256"})
	if err != nil {
		t.Fatalf("verify 正确签名失败：%v", err)
	}
	if m.Name != "demo-plugin" {
		t.Fatalf("verify 返回的 manifest 错误：%q", m.Name)
	}
	// 不提供 -sha 时只验签名，也应通过。
	if _, err := verify(verifyConfig{Zip: f.out, Manifest: f.manifest, Sig: f.out + ".sig", Pub: f.pub}); err != nil {
		t.Fatalf("仅验签名失败：%v", err)
	}
}

func TestVerifyTamperedManifest(t *testing.T) {
	f := newFixture(t)
	if _, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out}); err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(sampleManifest, `"version": "1.0.0"`, `"version": "9.9.9"`, 1)
	mustWrite(t, f.manifest, []byte(tampered))
	_, err := verify(verifyConfig{Zip: f.out, Manifest: f.manifest, Sig: f.out + ".sig", Pub: f.pub})
	if err == nil || !strings.Contains(err.Error(), "签名不匹配") {
		t.Fatalf("篡改 manifest 后应报签名不匹配，实际：%v", err)
	}
}

func TestVerifyTamperedZipWithSHA(t *testing.T) {
	f := newFixture(t)
	if _, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out}); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(f.out, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("tampered-bytes"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()

	_, err = verify(verifyConfig{Zip: f.out, Manifest: f.manifest, Sig: f.out + ".sig", Pub: f.pub, SHA: f.out + ".sha256"})
	if err == nil || !strings.Contains(err.Error(), "校验值不一致") {
		t.Fatalf("篡改 zip 后带 -sha 应报校验值不一致，实际：%v", err)
	}
}

func TestInfoListsFiles(t *testing.T) {
	f := newFixture(t)
	if _, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out}); err != nil {
		t.Fatal(err)
	}
	entries, err := listZipFiles(f.out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("info 文件数量过少：%d", len(entries))
	}
	found := false
	for _, e := range entries {
		if e.Name == "manifest.json" {
			found = true
		}
		if e.Size == 0 {
			t.Fatalf("info 返回空大小条目：%s", e.Name)
		}
	}
	if !found {
		t.Fatalf("info 未列出 manifest.json：%v", entries)
	}
}

func TestPackRejectsInvalidManifest(t *testing.T) {
	f := newFixture(t)
	bad := strings.Replace(sampleManifest, `"config_read", "log_write"`, `"evil_permission"`, 1)
	mustWrite(t, f.manifest, []byte(bad))
	_, err := pack(packConfig{Dir: f.pluginDir, Manifest: f.manifest, Key: f.priv, Out: f.out})
	if err == nil || !strings.Contains(err.Error(), "未知权限") {
		t.Fatalf("非法权限应被拒绝，实际：%v", err)
	}
}
