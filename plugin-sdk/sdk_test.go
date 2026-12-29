package pluginsdk

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTempManifest 将 manifest 序列化写入临时文件，返回路径。
func writeTempManifest(t *testing.T, m *Manifest) string {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("序列化 manifest 失败: %v", err)
	}
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("写入临时 manifest 失败: %v", err)
	}
	return path
}

// readExampleManifests 从示例文件读取插件数组。
func readExampleManifests(t *testing.T) []Manifest {
	t.Helper()
	data, err := os.ReadFile("manifest.example.json")
	if err != nil {
		t.Fatalf("读取示例文件失败: %v", err)
	}
	var ms []Manifest
	if err := json.Unmarshal(data, &ms); err != nil {
		t.Fatalf("解析示例文件失败: %v", err)
	}
	if len(ms) != 2 {
		t.Fatalf("示例应包含 2 个插件，实际 %d 个", len(ms))
	}
	return ms
}

func TestLoadManifestFromExample(t *testing.T) {
	ms := readExampleManifests(t)
	path := writeTempManifest(t, &ms[0])

	m, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("LoadManifest 失败: %v", err)
	}
	if m.Name == "" || m.Version == "" || m.Entrypoint == "" || m.Runtime == "" {
		t.Fatalf("必填字段解析不完整: %+v", m)
	}
	if m.Name == "" {
		t.Fatal("name 不应为空")
	}
	// 确认示例第一个插件为免费插件 price-sync
	if m.Name != "price-sync" {
		t.Fatalf("期望第一个示例插件为 price-sync，实际为 %s", m.Name)
	}
	if m.RequiredSKU != "" {
		t.Fatalf("price-sync 应为免费插件，required_sku 应为空，实际为 %q", m.RequiredSKU)
	}
}

func TestLoadManifestMissingRequiredField(t *testing.T) {
	m := &Manifest{Name: "x", Version: "1.0.0", Entrypoint: "bin/x"}
	path := writeTempManifest(t, m) // 缺少 runtime
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("缺少 runtime 时应返回错误")
	}
}

func TestValidateRejectsUnknownPermission(t *testing.T) {
	m := &Manifest{
		Name:        "bad-plugin",
		Version:     "1.0.0",
		Entrypoint:  "bin/bad",
		Runtime:     "process",
		Permissions: []string{"http_outbound", "super_admin_root"},
	}
	err := Validate(m)
	if err == nil {
		t.Fatal("未知权限应被拒绝")
	}
	if !strings.Contains(err.Error(), "super_admin_root") {
		t.Fatalf("错误信息应包含未知权限名，实际: %v", err)
	}
}

func TestValidateAcceptsValidManifest(t *testing.T) {
	ms := readExampleManifests(t)
	for i := range ms {
		if err := Validate(&ms[i]); err != nil {
			t.Fatalf("示例插件 %s 校验应通过: %v", ms[i].Name, err)
		}
	}
}

func TestValidateRejectsSelfDependency(t *testing.T) {
	m := &Manifest{
		Name:         "loop",
		Version:      "1.0.0",
		Entrypoint:   "bin/loop",
		Runtime:      "process",
		Dependencies: []Dependency{{Name: "loop", Version: "1.0.0"}},
	}
	if err := Validate(m); err == nil {
		t.Fatal("自依赖应被拒绝")
	}
}

func TestCheckCompat(t *testing.T) {
	m := &Manifest{Name: "c", Version: "1.0.0", Entrypoint: "bin/c", Runtime: "process", MinCoreVersion: "1.2.0"}

	cases := []struct {
		core    string
		wantErr bool
	}{
		{"v1.3.0", false},
		{"1.2.0", false},
		{"v1.2.1", false},
		{"v1.1.9", true},
		{"v0.9.0", true},
	}
	for _, c := range cases {
		err := CheckCompat(m, c.core)
		if c.wantErr && err == nil {
			t.Fatalf("核心版本 %q 低于 1.2.0，应报错", c.core)
		}
		if !c.wantErr && err != nil {
			t.Fatalf("核心版本 %q 应满足要求，实际报错: %v", c.core, err)
		}
	}

	// min_core_version 为空时直接放行
	free := &Manifest{Name: "f", Version: "1.0.0", Entrypoint: "bin/f", Runtime: "process"}
	if err := CheckCompat(free, "v0.0.1"); err != nil {
		t.Fatalf("无最低版本要求时应放行: %v", err)
	}
}

func TestCheckSKU(t *testing.T) {
	free := &Manifest{Name: "free", RequiredSKU: ""}
	if !CheckSKU(free, nil) {
		t.Fatal("免费插件（required_sku 为空）应直接放行")
	}

	commercial := &Manifest{Name: "paid", RequiredSKU: "prismhub.pro"}
	if CheckSKU(commercial, nil) {
		t.Fatal("商业插件未授予 SKU 时应拒绝")
	}
	if CheckSKU(commercial, []string{"prismhub.free"}) {
		t.Fatal("授予其它 SKU 时应拒绝")
	}
	if !CheckSKU(commercial, []string{"prismhub.free", "prismhub.pro"}) {
		t.Fatal("授予对应 SKU 时应放行")
	}
}

func TestVerifySignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}

	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	sigPath := filepath.Join(dir, "manifest.sig")

	original := []byte(`{"name":"signed-plugin","version":"1.0.0","entrypoint":"bin/p","runtime":"process"}`)
	if err := os.WriteFile(manifestPath, original, 0600); err != nil {
		t.Fatalf("写入 manifest 失败: %v", err)
	}
	if err := SignManifest(manifestPath, sigPath, priv); err != nil {
		t.Fatalf("签名失败: %v", err)
	}
	if err := VerifySignature(manifestPath, sigPath, pub); err != nil {
		t.Fatalf("正确签名应验证通过: %v", err)
	}

	// 篡改 manifest 内容后，验证应失败
	tampered := []byte(`{"name":"tampered-plugin","version":"1.0.0","entrypoint":"bin/p","runtime":"process"}`)
	if err := os.WriteFile(manifestPath, tampered, 0600); err != nil {
		t.Fatalf("篡改 manifest 失败: %v", err)
	}
	if err := VerifySignature(manifestPath, sigPath, pub); err == nil {
		t.Fatal("篡改内容后签名验证应失败")
	}
}
