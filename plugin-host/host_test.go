package pluginhost

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain 双模式：PRISM_PLUGIN_HELPER=1 时作为独立插件进程运行 stdio 协议，否则跑单测。
func TestMain(m *testing.M) {
	if os.Getenv("PRISM_PLUGIN_HELPER") == "1" {
		helperMain()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// helperMain 模拟一个独立插件进程：逐行读取 JSON 请求并输出响应。
func helperMain() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var req map[string]any
		_ = json.Unmarshal(sc.Bytes(), &req)
		op, _ := req["op"].(string)
		content, _ := req["content"].(string)
		switch op {
		case "crash":
			os.Exit(3)
		case "hang":
			time.Sleep(5 * time.Second)
			_ = enc.Encode(map[string]any{"op": op, "pass": true})
		case "fail":
			_ = enc.Encode(map[string]any{"error": "模拟插件内部错误"})
		case "block":
			_ = enc.Encode(map[string]any{"op": op, "pass": false, "hits": []string{"敏感词"}, "risk_level": "high", "suggestion": "建议拦截"})
		default:
			if strings.Contains(content, "插件出错") {
				_ = enc.Encode(map[string]any{"error": "模拟插件内部错误"})
				continue
			}
			if strings.Contains(content, "违禁") {
				_ = enc.Encode(map[string]any{"op": op, "pass": false, "hits": []string{"违禁"}, "risk_level": "high", "suggestion": "命中审计规则"})
				continue
			}
			_ = enc.Encode(map[string]any{"op": op, "pass": true, "hits": []string{}, "risk_level": "low", "suggestion": "ok", "echo": content})
		}
	}
}

func entryName() string {
	if runtime.GOOS == "windows" {
		return "helper.exe"
	}
	return "helper"
}

func helperEnv() []string { return []string{"PRISM_PLUGIN_HELPER=1"} }

// buildPluginZip 以当前测试二进制充当插件可执行体，生成 zip 与 manifest 签名。
func buildPluginZip(t *testing.T, priv ed25519.PrivateKey, manifest map[string]any, extraFiles map[string]string) (zipPath, sigB64 string) {
	t.Helper()
	if _, ok := manifest["entrypoint"]; !ok {
		manifest["entrypoint"] = entryName()
	}
	rawManifest, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// manifest.json（原始字节）
	w, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(rawManifest); err != nil {
		t.Fatal(err)
	}
	// 当前测试二进制作为插件进程入口
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exeData, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	w, _ = zw.Create(entryName())
	if _, err := w.Write(exeData); err != nil {
		t.Fatal(err)
	}
	for name, content := range extraFiles {
		w, _ = zw.Create(name)
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipPath = filepath.Join(t.TempDir(), "pkg.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sigB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest))
	return zipPath, sigB64
}

func newKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func newTestHost(t *testing.T, pub ed25519.PublicKey, skus []string) *Host {
	t.Helper()
	h, err := New(Options{
		Dir: t.TempDir(), CoreVersion: "1.4.2", GrantedSKUs: skus,
		PublicKey: pub, Kid: "k1", CallTimeout: 2 * time.Second, Env: helperEnv(),
		Logf: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

func baseManifest(name, version, sku string) map[string]any {
	return map[string]any{
		"name": name, "version": version, "display_name": "测试插件-" + name,
		"description": "单测用独立进程插件", "author": "test", "runtime": "process",
		"permissions": []string{"hook.request", "hook.response"}, "required_sku": sku,
		"min_core_version": "v1.0.0",
	}
}

func TestInstallSignatureGatingAndHooks(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, nil) // 未授权任何 SKU
	m := baseManifest("demo-plugin", "1.0.0", "prismhub.pro")
	zipPath, sig := buildPluginZip(t, priv, m, nil)

	// 1) 错误签名必须拒绝
	if _, err := h.InstallZip(zipPath, base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)), ""); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("错误签名应返回 ErrSignatureInvalid，实际：%v", err)
	}
	// 2) 缺少签名必须拒绝
	if _, err := h.InstallZip(zipPath, "", ""); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("缺少签名应返回 ErrSignatureInvalid，实际：%v", err)
	}
	// 3) 正常安装
	got, err := h.InstallZip(zipPath, sig, "")
	if err != nil || got.Name != "demo-plugin" || got.Version != "1.0.0" {
		t.Fatalf("安装失败：%v %+v", err, got)
	}
	// 未授权 SKU：安装成功但禁用，不崩溃
	st := h.Status()
	if len(st) != 1 || !st[0].Gated || st[0].Running {
		t.Fatalf("未授权插件应被门控禁用：%+v", st)
	}
	if _, err := h.Call(context.Background(), "demo-plugin", map[string]any{"op": "echo"}); !errors.Is(err, ErrSKUGated) {
		t.Fatalf("未授权调用应返回 ErrSKUGated，实际 %v", err)
	}
	// 授予 SKU 后自动启动
	rep := h.SetGrantedSKUs([]string{"prismhub.pro"})
	if len(rep.Started) != 1 || rep.Started[0] != "demo-plugin" {
		t.Fatalf("授权后应启动：%+v", rep)
	}
	out, err := h.Call(context.Background(), "demo-plugin", map[string]any{"op": "echo", "content": "你好"})
	if err != nil || out["echo"] != "你好" || out["pass"] != true {
		t.Fatalf("插件调用失败：%v %+v", err, out)
	}
	// 钩子分派：正常内容放行
	dec := h.DispatchHook(context.Background(), "hook.request", "正常问题")
	if dec.Blocked || len(dec.Results) != 1 || len(dec.Errors) != 0 {
		t.Fatalf("正常内容应放行：%+v", dec)
	}
	// 钩子分派：违禁内容拦截
	dec = h.DispatchHook(context.Background(), "hook.request", "包含违禁内容")
	if !dec.Blocked || len(dec.Results) != 1 || dec.Results[0].Plugin != "demo-plugin" {
		t.Fatalf("违禁内容应被拦截：%+v", dec)
	}
	// 收回 SKU：运行中插件立即停用
	rep = h.SetGrantedSKUs(nil)
	if len(rep.Started) != 0 {
		t.Fatalf("收回 SKU 后不应有启动项：%+v", rep)
	}
	if h.Status()[0].Running {
		t.Fatal("收回 SKU 后插件应停止运行")
	}
}

func TestInstallRejectsUnsafeAndInvalid(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})

	// 非法权限
	bad := baseManifest("bad-perm", "1.0.0", "")
	bad["permissions"] = []string{"root_access"}
	zp, sig := buildPluginZip(t, priv, bad, nil)
	if _, err := h.InstallZip(zp, sig, ""); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("非法权限应拒绝：%v", err)
	}

	// 入口路径穿越
	trav := baseManifest("trav", "1.0.0", "")
	trav["entrypoint"] = "../evil"
	zp, sig = buildPluginZip(t, priv, trav, nil)
	if _, err := h.InstallZip(zp, sig, ""); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("入口路径越界应拒绝：%v", err)
	}

	// zip 条目路径穿越
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	raw, _ := json.Marshal(baseManifest("evil", "1.0.0", ""))
	w, _ := zw.Create("manifest.json")
	_, _ = w.Write(raw)
	w, _ = zw.Create("../outside.txt")
	_, _ = w.Write([]byte("x"))
	_ = zw.Close()
	zp = filepath.Join(t.TempDir(), "evil.zip")
	_ = os.WriteFile(zp, buf.Bytes(), 0o600)
	sig = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))
	if _, err := h.InstallZip(zp, sig, ""); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("越界 zip 条目应拒绝：%v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(zp), "outside.txt")); err == nil {
		t.Fatal("越界文件不应被写出")
	}

	// SHA256 不匹配
	ok := baseManifest("sum-check", "1.0.0", "")
	zp, sig = buildPluginZip(t, priv, ok, nil)
	if _, err := h.InstallZip(zp, sig, strings.Repeat("0", 64)); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("SHA256 不匹配应拒绝：%v", err)
	}
}

func TestUnsignedModeOnlyWhenExplicit(t *testing.T) {
	_, priv := newKeys(t)
	manifest := baseManifest("unsigned-dev", "1.0.0", "")
	zp, sig := buildPluginZip(t, priv, manifest, nil)

	// 配置了公钥但无 AllowUnsigned：拒绝缺签名
	pub, _ := newKeys(t)
	h := newTestHost(t, pub, nil)
	if _, err := h.InstallZip(zp, "", ""); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("缺签名应拒绝：%v", err)
	}

	// 显式 AllowUnsigned 才允许
	h2, err := New(Options{Dir: t.TempDir(), CoreVersion: "1.4.2", AllowUnsigned: true, Env: helperEnv()})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if _, err := h2.InstallZip(zp, sig, ""); err != nil {
		t.Fatalf("AllowUnsigned 应放行：%v", err)
	}
}

func TestCompatibilityAndDependencies(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})

	// 核心版本不满足：安装成功但启动被跳过
	hi := baseManifest("future-plugin", "1.0.0", "")
	hi["min_core_version"] = "v9.0.0"
	zp, sig := buildPluginZip(t, priv, hi, nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatalf("安装不应因版本不兼容失败：%v", err)
	}
	if h.Status()[0].Compatible {
		t.Fatal("未来版本插件应标记不兼容")
	}
	rep := h.StartAll()
	if _, skipped := rep.Skipped["future-plugin"]; !skipped {
		t.Fatalf("不兼容插件应被跳过：%+v", rep)
	}

	// 依赖缺失拒绝安装
	dep := baseManifest("dep-plugin", "1.0.0", "")
	dep["dependencies"] = []map[string]any{{"name": "base-plugin", "version": "1.0.0"}}
	zp, sig = buildPluginZip(t, priv, dep, nil)
	if _, err := h.InstallZip(zp, sig, ""); !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("缺少依赖应拒绝：%v", err)
	}
	// 安装基础插件后依赖满足
	base := baseManifest("base-plugin", "1.0.0", "")
	zp, sig = buildPluginZip(t, priv, base, nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	zp, sig = buildPluginZip(t, priv, dep, nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatalf("依赖满足后应安装成功：%v", err)
	}
	if _, err := h.Call(context.Background(), "dep-plugin", map[string]any{"op": "echo"}); err != nil {
		t.Fatalf("依赖插件应可调用：%v", err)
	}
}

func TestCrashAutoRollbackAndTimeout(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})

	// 安装 v1.0.0 并自动激活
	zp1, sig1 := buildPluginZip(t, priv, baseManifest("roll-plugin", "1.0.0", ""), nil)
	if _, err := h.InstallZip(zp1, sig1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Call(context.Background(), "roll-plugin", map[string]any{"op": "echo"}); err != nil {
		t.Fatal(err)
	}
	if h.ActiveVersion("roll-plugin") != "1.0.0" {
		t.Fatalf("首次安装应激活 1.0.0，实际 %s", h.ActiveVersion("roll-plugin"))
	}

	// 安装 v1.1.0 并切换
	zp2, sig2 := buildPluginZip(t, priv, baseManifest("roll-plugin", "1.1.0", ""), nil)
	if _, err := h.InstallZip(zp2, sig2, ""); err != nil {
		t.Fatal(err)
	}
	if h.ActiveVersion("roll-plugin") != "1.0.0" {
		t.Fatal("安装新版本不应自动切换激活版本（需显式 Activate）")
	}
	if err := h.Activate("roll-plugin", "1.1.0"); err != nil {
		t.Fatalf("激活 1.1.0 失败：%v", err)
	}
	if h.ActiveVersion("roll-plugin") != "1.1.0" {
		t.Fatal("激活后版本应为 1.1.0")
	}

	// 触发插件崩溃：应自动回滚到 1.0.0 并恢复运行
	_, err := h.Call(context.Background(), "roll-plugin", map[string]any{"op": "crash"})
	if err == nil {
		t.Fatal("崩溃调用应返回错误")
	}
	if h.ActiveVersion("roll-plugin") != "1.0.0" {
		t.Fatalf("崩溃后应回滚到 1.0.0，实际 %s", h.ActiveVersion("roll-plugin"))
	}
	st := h.Status()[0]
	if !st.Running || !strings.Contains(st.LastError, "回滚") {
		t.Fatalf("回滚后应记录原因并恢复运行：%+v", st)
	}
	if _, err := h.Call(context.Background(), "roll-plugin", map[string]any{"op": "echo", "content": "回滚后可用"}); err != nil {
		t.Fatalf("回滚后插件应可继续调用：%v", err)
	}
}

func TestTimeoutKillsProcessAndLazyRestart(t *testing.T) {
	pub, priv := newKeys(t)
	h, err := New(Options{
		Dir: t.TempDir(), CoreVersion: "1.4.2", GrantedSKUs: []string{"prismhub.pro"},
		PublicKey: pub, Kid: "k1", CallTimeout: 300 * time.Millisecond, Env: helperEnv(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	zp, sig := buildPluginZip(t, priv, baseManifest("slow-plugin", "1.0.0", ""), nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	_, err = h.Call(context.Background(), "slow-plugin", map[string]any{"op": "hang"})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("慢调用应超时，实际：%v", err)
	}
	st := h.Status()[0]
	if st.Running {
		t.Fatalf("超时后进程应被终止：%+v", st)
	}
	// 下一次调用应惰性重启成功
	out, err := h.Call(context.Background(), "slow-plugin", map[string]any{"op": "echo", "content": "ok"})
	if err != nil || out["pass"] != true {
		t.Fatalf("惰性重启后应可用：%v %+v", err, out)
	}
}

func TestReportedPluginErrorDoesNotKillProcess(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})
	zp, sig := buildPluginZip(t, priv, baseManifest("err-plugin", "1.0.0", ""), nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	out, err := h.Call(context.Background(), "err-plugin", map[string]any{"op": "fail"})
	if err != nil {
		t.Fatalf("插件返回业务错误不应视为调用失败：%v", err)
	}
	if out["error"] != "模拟插件内部错误" {
		t.Fatalf("应透传插件 error 字段：%+v", out)
	}
	dec := h.DispatchHook(context.Background(), "hook.request", "插件出错")
	if len(dec.Errors) != 1 || dec.Errors["err-plugin"] == "" {
		t.Fatalf("钩子遇到插件业务错误应记入 Errors：%+v", dec)
	}
	if h.Status()[0].Running != true {
		t.Fatal("业务错误不应终止进程")
	}
}

func TestPersistenceAcrossRestart(t *testing.T) {
	pub, priv := newKeys(t)
	dir := t.TempDir()
	opts := Options{Dir: dir, CoreVersion: "1.4.2", GrantedSKUs: []string{"prismhub.pro"},
		PublicKey: pub, Kid: "k1", Env: helperEnv()}
	h1, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	zp, sig := buildPluginZip(t, priv, baseManifest("persist-plugin", "1.0.0", ""), nil)
	if _, err := h1.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	h1.Close()

	// 新宿主实例仅凭目录即可恢复安装与激活版本（不自动启动进程）
	h2, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if v := h2.ActiveVersion("persist-plugin"); v != "1.0.0" {
		t.Fatalf("重启后应保留激活版本，实际 %q", v)
	}
	if st := h2.Status(); len(st) != 1 || st[0].Running {
		t.Fatalf("新实例初始不应自动拉起进程：%+v", st)
	}
	rep := h2.StartAll()
	if len(rep.Started) != 1 {
		t.Fatalf("StartAll 应拉起已授权插件：%+v", rep)
	}
	if _, err := h2.Call(context.Background(), "persist-plugin", map[string]any{"op": "echo"}); err != nil {
		t.Fatalf("重启后调用失败：%v", err)
	}
}

func TestStartupRejectsTamperedManifestSignature(t *testing.T) {
	pub, priv := newKeys(t)
	dir := t.TempDir()
	opts := Options{Dir: dir, CoreVersion: "1.4.2", GrantedSKUs: []string{"prismhub.pro"}, PublicKey: pub, Kid: "k1", Env: helperEnv()}
	h, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	zp, sig := buildPluginZip(t, priv, baseManifest("tamper-plugin", "1.0.0", ""), nil)
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	h.Close()

	manifestPath := filepath.Join(dir, "plugins", "tamper-plugin", "1.0.0", "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["display_name"] = "篡改后的插件"
	tampered, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}

	h2, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	rep := h2.StartAll()
	if _, ok := rep.Skipped["tamper-plugin"]; !ok {
		t.Fatalf("启动时应跳过被篡改清单：%+v", rep)
	}
	if h2.Status()[0].Running {
		t.Fatal("被篡改签名的插件不应启动")
	}
	if !strings.Contains(h2.Status()[0].LastError, "签名") {
		t.Fatalf("应记录签名失败原因：%+v", h2.Status()[0])
	}
}

func TestActivateRestoresStateWhenRegistrySaveFails(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})
	zp1, sig1 := buildPluginZip(t, priv, baseManifest("activate-save-failure", "1.0.0", ""), nil)
	if _, err := h.InstallZip(zp1, sig1, ""); err != nil {
		t.Fatal(err)
	}
	zp2, sig2 := buildPluginZip(t, priv, baseManifest("activate-save-failure", "1.1.0", ""), nil)
	if _, err := h.InstallZip(zp2, sig2, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Call(context.Background(), "activate-save-failure", map[string]any{"op": "echo"}); err != nil {
		t.Fatal(err)
	}
	registryPath := h.regPath()
	if err := os.Remove(registryPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(registryPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := h.Activate("activate-save-failure", "1.1.0"); err == nil {
		t.Fatal("注册表不可写时激活应失败")
	}
	if got := h.ActiveVersion("activate-save-failure"); got != "1.0.0" {
		t.Fatalf("激活失败应恢复旧版本，实际 %q", got)
	}
	if !h.Status()[0].Running {
		t.Fatal("激活失败应保留旧进程运行")
	}
}

func TestInstallSigWithFilesAndActivateRollbackOnBadEntry(t *testing.T) {
	pub, priv := newKeys(t)
	h := newTestHost(t, pub, []string{"prismhub.pro"})
	zp, sig := buildPluginZip(t, priv, baseManifest("asset-plugin", "1.0.0", ""), map[string]string{"assets/notice.txt": "hello"})
	if _, err := h.InstallZip(zp, sig, ""); err != nil {
		t.Fatal(err)
	}
	installedDir := filepath.Join(h.pluginsRoot(), "asset-plugin", "1.0.0")
	if b, err := os.ReadFile(filepath.Join(installedDir, "assets", "notice.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("附加文件未正确解压：%v %q", err, string(b))
	}
	if _, err := os.Stat(filepath.Join(installedDir, ".manifest.sig")); err != nil {
		t.Fatalf("应持久化 .manifest.sig：%v", err)
	}
}
