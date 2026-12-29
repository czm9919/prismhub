package gatewaycloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveBridgeE2E 跨服务联调：仅在设置 PRISMHUB_LIVE_BASE 与 PRISMHUB_LIVE_ADMIN_PW 时运行。
// 覆盖授权中心签发 → 激活 → 网关侧心跳/动作验签/插件清单/下载验签 → 解绑审批 → 旧令牌失效。
func TestLiveBridgeE2E(t *testing.T) {
	base := strings.TrimRight(os.Getenv("PRISMHUB_LIVE_BASE"), "/")
	pw := os.Getenv("PRISMHUB_LIVE_ADMIN_PW")
	if base == "" || pw == "" {
		t.Skip("未配置联调环境变量 PRISMHUB_LIVE_BASE / PRISMHUB_LIVE_ADMIN_PW")
	}
	ctx := context.Background()
	cli := &http.Client{Timeout: 10 * time.Second}
	post := func(path string, body any, token string) map[string]any {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("POST %s 失败：%v", path, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	getResp, err := cli.Get(base + "/public-key")
	if err != nil {
		t.Fatalf("获取公钥失败：%v", err)
	}
	var pubResp map[string]any
	_ = json.NewDecoder(getResp.Body).Decode(&pubResp)
	_ = getResp.Body.Close()
	pubData := pubResp["data"].(map[string]any)
	pub, err := base64.StdEncoding.DecodeString(pubData["public_key"].(string))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("公钥解析失败：%v", err)
	}
	kid := pubData["kid"].(string)
	login := post("/api/auth/login", map[string]any{"username": "admin", "password": pw}, "")
	if login["success"] != true {
		t.Fatalf("登录失败：%v", login["message"])
	}
	admin := login["data"].(map[string]any)["token"].(string)

	issue := post("/api/license/issue", map[string]any{"customer": "gw-e2e", "sku": "pro_bundle", "machine_id": "*"}, admin)
	if issue["success"] != true {
		t.Fatalf("签发失败：%v", issue["message"])
	}
	licID := issue["data"].(map[string]any)["lic_id"].(string)
	// 每次联调使用独立机器码与设备标识，避免与历史解绑记录冲突。
	suffix := strings.ToUpper(NewNonce()[:8])
	installID := "gw-e2e-install-" + suffix
	machineID := "GW-E2E-M-" + suffix
	now := time.Now().Unix()
	act := post("/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": machineID, "install_id": installID,
		"nonce": NewNonce(), "ts": now,
	}, "")
	if act["success"] != true {
		t.Fatalf("激活失败：%v", act["message"])
	}
	devTok := act["data"].(map[string]any)["device_token"].(string)

	c := NewClient(base, installID, machineID, devTok, pub, kid)
	c.CacheDir = t.TempDir()
	res, err := c.Heartbeat(ctx, HeartbeatState{CoreVersion: "1.4.2", State: "online", Since: 0})
	if err != nil || len(res.SignatureErrors) != 0 {
		t.Fatalf("心跳失败或信封验签异常：err=%v res=%+v", err, res)
	}
	items, err := c.PluginManifest(ctx, "pro_bundle", "", "1.4.2")
	if err != nil || len(items) < 2 {
		t.Fatalf("插件清单失败：err=%v items=%+v", err, items)
	}
	// 版本必须从清单里取，不能硬编码：插件版本会随发布升级（曾硬编码 1.1.3，
	// 而实际播种已是 1.1.4，导致联调以「HTTP 404 插件版本不存在」假失败）。
	// 这样改还顺带验证了「清单下发的版本」与「下载可取的版本」一致。
	guardVer := ""
	for _, it := range items {
		if it.Name == "guard-audit" {
			guardVer = it.Version
			break
		}
	}
	if guardVer == "" {
		t.Fatalf("清单未下发 guard-audit：items=%+v", items)
	}
	zipPath := filepath.Join(t.TempDir(), "guard-audit.zip")
	if err := c.DownloadPlugin(ctx, "guard-audit", guardVer, zipPath); err != nil {
		t.Fatalf("插件下载验签失败（version=%s）：%v", guardVer, err)
	}
	// 校验下载到的确实是清单声明的那个版本，且文件非空（验签已含 SHA256 比对）。
	if st, err := os.Stat(zipPath); err != nil || st.Size() == 0 {
		t.Fatalf("插件包落盘异常：err=%v", err)
	}
	uid, err := c.RequestUnbind(ctx, licID, "gw-e2e 联调")
	if err != nil || uid == "" {
		t.Fatalf("解绑申请失败：uid=%q err=%v", uid, err)
	}
	appr := post("/api/admin/unbind/"+uid+"/approve", map[string]any{}, admin)
	if appr["success"] != true {
		t.Fatalf("审批失败：%v", appr["message"])
	}
	_, err = c.Heartbeat(ctx, HeartbeatState{CoreVersion: "1.4.2", State: "online"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("解绑后旧设备令牌应 40101，实际 %v", err)
	}
}
