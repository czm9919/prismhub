package pluginhost

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"testing"
	"time"
)

// TestLiveOfficialPlugin 用线上授权中心真实下发的插件包做端到端验证：
// 仅当同时设置 PRISMHUB_LIVE_ZIP（zip 路径）、PRISMHUB_LIVE_SIG（Base64 签名）、
// PRISMHUB_LIVE_PUBKEY（Base64 Ed25519 公钥）时运行，否则跳过。
func TestLiveOfficialPlugin(t *testing.T) {
	zipPath, sig, pubB64 := os.Getenv("PRISMHUB_LIVE_ZIP"), os.Getenv("PRISMHUB_LIVE_SIG"), os.Getenv("PRISMHUB_LIVE_PUBKEY")
	if zipPath == "" || sig == "" || pubB64 == "" {
		t.Skip("未配置 PRISMHUB_LIVE_ZIP / PRISMHUB_LIVE_SIG / PRISMHUB_LIVE_PUBKEY，跳过真实插件包联调")
	}
	pub, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("公钥解析失败：%v", err)
	}
	h, err := New(Options{
		Dir: t.TempDir(), CoreVersion: "1.4.2", GrantedSKUs: []string{"prismhub.pro"},
		PublicKey: pub, Kid: "k1", CallTimeout: 3 * time.Second,
		Logf: t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	m, err := h.InstallZip(zipPath, sig, "")
	if err != nil {
		t.Fatalf("真实插件包安装失败：%v", err)
	}
	t.Logf("已安装：%s@%s（SKU=%s，权限=%v）", m.Name, m.Version, m.RequiredSKU, m.Permissions)
	if !h.Status()[0].Running {
		t.Fatalf("已授权插件应自动启动：%+v", h.Status())
	}
	// guard-audit 的实际操作：命中高风险词应 pass=false
	out, err := h.Call(context.Background(), m.Name, map[string]any{"op": "hook.request", "content": "这里有赌博相关内容"})
	if err != nil {
		t.Fatalf("调用真实插件失败：%v", err)
	}
	if pass, _ := out["pass"].(bool); pass {
		t.Fatalf("高风险内容应被拦截：%+v", out)
	}
	dec := h.DispatchHook(context.Background(), "hook.request", "这是一条正常的技术问题")
	if dec.Blocked || len(dec.Errors) != 0 || len(dec.Results) != 1 {
		t.Fatalf("正常内容应放行：%+v", dec)
	}
	t.Logf("真实插件进程调用通过：hits=%v risk=%v suggestion=%v", out["hits"], out["risk_level"], out["suggestion"])
}
