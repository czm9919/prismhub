package gatewaylicense

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/prismhub/license"
)

// testBase 是测试用的固定基准时间，避免依赖真实的 time.Now。
var testBase = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

const testMachine = "sha256:machine-0001"

// newPayload 构造一份测试 License 载荷；machine 为 "*" 表示不绑定机器。
func newPayload(machine string, now time.Time) *license.Payload {
	return &license.Payload{
		V:         license.Version,
		LicID:     "PRSM-TEST-0001",
		Customer:  "tester",
		SKU:       "pro_bundle",
		NodeLimit: 3,
		MachineID: machine,
		Plugins:   []string{"advanced-channel", "guard-audit"},
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(30 * 24 * time.Hour).Unix(),
		GraceDays: 7,
		KID:       "k1",
		Nonce:     "fixednonce123",
	}
}

// signAndMarshal 先签出签名，再把载荷序列化为 JSON（Sign 会补全 V/KID/Nonce，必须签后再序列化）。
func signAndMarshal(t *testing.T, signer *license.Signer, p *license.Payload) ([]byte, []byte) {
	t.Helper()
	sig, err := signer.Sign(p)
	if err != nil {
		t.Fatalf("签名失败: %v", err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("序列化载荷失败: %v", err)
	}
	return b, sig
}

// newMgr 用给定的公钥与可变时钟构造 Manager；返回的 setNow 用于推进时间。
func newMgr(t *testing.T, pub ed25519.PublicKey, now time.Time) (*Manager, func(time.Time)) {
	t.Helper()
	cur := now
	m, err := NewManager(Config{
		PublicKeys: map[string]ed25519.PublicKey{"k1": pub},
		MachineID:  testMachine,
		Now:        func() time.Time { return cur },
	})
	if err != nil {
		t.Fatalf("NewManager 失败: %v", err)
	}
	return m, func(t time.Time) { cur = t }
}

// 1. 正常验签 -> StatusActive、PluginAllowed 放行
func TestLoadActiveAndPluginAllowed(t *testing.T) {
	signer, pub, err := license.GenerateKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	p := newPayload(testMachine, testBase)
	body, sig := signAndMarshal(t, signer, p)

	m, _ := newMgr(t, pub, testBase)
	if err := m.LoadLicense(body, sig); err != nil {
		t.Fatalf("正常 License 应验签通过: %v", err)
	}
	if got := m.Status(); got != StatusActive {
		t.Fatalf("期望 StatusActive，实际 %v", got)
	}
	if !m.PluginAllowed("advanced-channel") {
		t.Fatal("advanced-channel 应被放行")
	}
	if m.PluginAllowed("enterprise-sso") {
		t.Fatal("未列出的插件不应被放行")
	}
}

// 2. 篡改 payload 或签名 -> LoadLicense 报错
func TestTamperPayloadAndSignature(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")

	// 篡改 payload：把 sku 改掉但保留原签名
	p := newPayload(testMachine, testBase)
	body, sig := signAndMarshal(t, signer, p)
	var tampered map[string]any
	if err := json.Unmarshal(body, &tampered); err != nil {
		t.Fatal(err)
	}
	tampered["sku"] = "tampered-sku"
	badBody, _ := json.Marshal(tampered)

	m, _ := newMgr(t, pub, testBase)
	if err := m.LoadLicense(badBody, sig); err == nil {
		t.Fatal("篡改 payload 后应验签失败")
	}

	// 篡改签名：翻转一个字节
	badSig := append([]byte(nil), sig...)
	badSig[0] ^= 0xFF
	m2, _ := newMgr(t, pub, testBase)
	if err := m2.LoadLicense(body, badSig); err == nil {
		t.Fatal("篡改签名后应验签失败")
	}
}

// 3. 过期但在宽限内 -> StatusGrace、插件仍放行
func TestGracePeriod(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload(testMachine, testBase)
	p.ExpiresAt = testBase.Add(24 * time.Hour).Unix() // 基准后 1 天到期
	p.GraceDays = 7
	body, sig := signAndMarshal(t, signer, p)

	m, setNow := newMgr(t, pub, testBase)
	if err := m.LoadLicense(body, sig); err != nil {
		t.Fatalf("有效期内应加载成功: %v", err)
	}
	setNow(testBase.Add(3 * 24 * time.Hour)) // 到期后第 2 天，仍在 7 天宽限内
	if got := m.Status(); got != StatusGrace {
		t.Fatalf("期望 StatusGrace，实际 %v", got)
	}
	if !m.PluginAllowed("guard-audit") {
		t.Fatal("宽限期内插件仍应放行")
	}
}

// 4. 过期超宽限 -> StatusExpired、插件禁用
func TestExpiredBeyondGrace(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload(testMachine, testBase)
	p.ExpiresAt = testBase.Add(24 * time.Hour).Unix()
	p.GraceDays = 7
	body, sig := signAndMarshal(t, signer, p)

	m, setNow := newMgr(t, pub, testBase)
	if err := m.LoadLicense(body, sig); err != nil {
		t.Fatalf("有效期内应加载成功: %v", err)
	}
	setNow(testBase.Add(10 * 24 * time.Hour)) // 超过到期+7天宽限
	if got := m.Status(); got != StatusExpired {
		t.Fatalf("期望 StatusExpired，实际 %v", got)
	}
	if m.PluginAllowed("guard-audit") {
		t.Fatal("过期后插件应被禁用")
	}
}

// 5. 机器码不匹配 -> 验签失败
func TestMachineMismatch(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload("sha256:another-machine", testBase)
	body, sig := signAndMarshal(t, signer, p)

	m, _ := newMgr(t, pub, testBase) // 本机为 testMachine
	if err := m.LoadLicense(body, sig); err == nil {
		t.Fatal("机器码不匹配应验签失败")
	}

	// 通配符机器绑定应通过
	p2 := newPayload("*", testBase)
	body2, sig2 := signAndMarshal(t, signer, p2)
	m2, _ := newMgr(t, pub, testBase)
	if err := m2.LoadLicense(body2, sig2); err != nil {
		t.Fatalf("通配符机器绑定应通过: %v", err)
	}
}

// 6. SyncRevocations 命中当前 lic_id -> StatusRevoked
func TestSyncRevocations(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload(testMachine, testBase)
	body, sig := signAndMarshal(t, signer, p)

	m, _ := newMgr(t, pub, testBase)
	if err := m.LoadLicense(body, sig); err != nil {
		t.Fatal(err)
	}
	if err := m.SyncRevocations([]string{"OTHER-LIC", p.LicID}); err != nil {
		t.Fatalf("SyncRevocations 失败: %v", err)
	}
	if got := m.Status(); got != StatusRevoked {
		t.Fatalf("期望 StatusRevoked，实际 %v", got)
	}
	if m.PluginAllowed("advanced-channel") {
		t.Fatal("撤销后插件应被禁用")
	}

	// 从撤销列表移除后恢复 Active
	if err := m.SyncRevocations([]string{"OTHER-LIC"}); err != nil {
		t.Fatal(err)
	}
	if got := m.Status(); got != StatusActive {
		t.Fatalf("移出撤销列表后应恢复 StatusActive，实际 %v", got)
	}
}

// 7. Snapshot -> Restore 后状态保持；断网（Now 推进但仍在新有效期内）仍可用
func TestSnapshotRestoreOffline(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload(testMachine, testBase)
	body, sig := signAndMarshal(t, signer, p)

	m, _ := newMgr(t, pub, testBase)
	if err := m.LoadLicense(body, sig); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Snapshot()
	if err != nil {
		t.Fatalf("生成快照失败: %v", err)
	}

	// 用一个全新的 Manager 模拟网关重启且断网；Restore 不验签。
	restored, setNow := newMgr(t, pub, testBase)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("恢复快照失败: %v", err)
	}
	if got := restored.Status(); got != StatusActive {
		t.Fatalf("恢复后状态应保持 StatusActive，实际 %v", got)
	}
	if !restored.PluginAllowed("advanced-channel") {
		t.Fatal("恢复后插件应可用")
	}

	// 断网场景：把时钟推进 10 天，但仍在 30 天有效期内。
	setNow(testBase.Add(10 * 24 * time.Hour))
	if got := restored.Status(); got != StatusActive {
		t.Fatalf("有效期内断网应仍可用，实际 %v", got)
	}
	if !restored.PluginAllowed("advanced-channel") {
		t.Fatal("有效期内断网插件仍应放行")
	}
}

// 8. 未知 kid -> 报错
func TestUnknownKID(t *testing.T) {
	signer, pub, _ := license.GenerateKey("k1")
	p := newPayload(testMachine, testBase)
	body, sig := signAndMarshal(t, signer, p)

	// 公钥环里只有 k9，载荷的 kid 为 k1。
	m, err := NewManager(Config{
		PublicKeys: map[string]ed25519.PublicKey{"k9": pub},
		MachineID:  testMachine,
		Now:        func() time.Time { return testBase },
	})
	if err != nil {
		t.Fatal(err)
	}
	err = m.LoadLicense(body, sig)
	if err == nil {
		t.Fatal("未知 kid 应报错")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "kid") && !strings.Contains(strings.ToLower(err.Error()), "key id") {
		t.Fatalf("错误信息应提示未知密钥，实际: %v", err)
	}
}

// 9. NewManager 无公钥 -> 报错
func TestNewManagerRequiresPublicKey(t *testing.T) {
	if _, err := NewManager(Config{}); err == nil {
		t.Fatal("无公钥应返回错误")
	}
}

// 10. GenerateMachineID 稳定且可区分
func TestGenerateMachineID(t *testing.T) {
	a := GenerateMachineID("hw1", "install1", "salt1")
	b := GenerateMachineID("hw1", "install1", "salt1")
	c := GenerateMachineID("hw2", "install1", "salt1")
	if a != b {
		t.Fatal("相同输入应产生相同机器码")
	}
	if a == c {
		t.Fatal("不同硬件指纹应产生不同机器码")
	}
}
