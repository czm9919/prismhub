package gatewaycloud

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func signEnv(t *testing.T, priv ed25519.PrivateKey, kid string, payload map[string]any) Envelope {
	t.Helper()
	canonical, err := canonicalJSON(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Envelope{
		Payload: payload, Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canonical)),
		Kid: kid, IssuedAt: time.Now().Unix(),
	}
}

func makePluginZip(t *testing.T, manifest []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("manifest.json")
	_, _ = f.Write(manifest)
	_ = zw.Close()
	return buf.Bytes()
}

func TestBridgeClientHeartbeatAndPlugins(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "k1"
	manifest := []byte(`{"name":"guard-audit","version":"1.1.3","runtime":"process"}`)
	manifestSig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest))
	zipData := makePluginZip(t, manifest)
	sum := sha256.Sum256(zipData)
	zipSHA := hex.EncodeToString(sum[:])

	actionEnv := signEnv(t, priv, kid, map[string]any{"name": "guard-audit", "version": "1.1.3"})
	pluginList := []map[string]any{{
		"name": "guard-audit", "version": "1.1.3", "required_sku": "prismhub.pro",
		"allowed": true, "compatible": true, "sha256": zipSHA,
	}}
	manifestEnv := signEnv(t, priv, kid, map[string]any{"plugins": pluginList})

	var gotUnbind bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Request-Id") == "" || r.Header.Get("X-Timestamp") == "" || r.Header.Get("X-Nonce") == "" {
			t.Errorf("Cloud Bridge 请求缺少追踪/防重放头：%v", r.Header)
		}
		if r.URL.Path == "/api/cloud/plugin/download" && (r.Header.Get("X-Install-Id") != "inst-1" || r.Header.Get("X-Machine-Id") != "M-1" || r.Header.Get("Authorization") != "Bearer dt-test-token") {
			t.Errorf("插件下载缺少设备身份头：%v", r.Header)
		}
		switch {
		case r.URL.Path == "/api/cloud/device/token":
			if r.Header.Get("X-Install-Id") != "inst-1" || r.Header.Get("X-Timestamp") == "" || r.Header.Get("X-Nonce") == "" {
				t.Errorf("换取令牌缺少设备头：%v", r.Header)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"device_token": "dt-test-token"}})
		case r.URL.Path == "/api/cloud/heartbeat":
			if r.Header.Get("Authorization") != "Bearer dt-test-token" {
				t.Errorf("心跳缺少 device_token：%s", r.Header.Get("Authorization"))
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["install_id"] != "inst-1" || body["machine_id"] != "M-1" || body["ts"] == nil {
				t.Errorf("心跳请求体字段异常：%v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
				"server_time": time.Now().Unix(), "next_interval_sec": 60,
				"actions": []map[string]any{
					{"action_id": "act_ok", "type": "plugin_update", "payload": actionEnv},
					{"action_id": "act_bad", "type": "plugin_update", "payload": Envelope{Payload: map[string]any{"x": 1}, Sig: "AAAA", Kid: kid}},
				},
				"revoked_licenses": []map[string]any{{"machine_id": "M-OLD", "revoked_at": 123}},
			}})
		case r.URL.Path == "/api/cloud/action/result":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"recorded": true}})
		case r.URL.Path == "/api/cloud/license/unbind/apply":
			gotUnbind = true
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"request": map[string]any{"id": "UB-MOCK-1", "status": "pending"}}})
		case r.URL.Path == "/api/cloud/plugin/manifest":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": manifestEnv})
		case r.URL.Path == "/api/cloud/plugin/download":
			w.Header().Set("X-Plugin-SHA256", zipSHA)
			w.Header().Set("X-Plugin-Sig", manifestSig)
			w.Header().Set("X-Kid", kid)
			_, _ = w.Write(zipData)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	c := NewClient(srv.URL, "inst-1", "M-1", "", pub, kid)
	c.CacheDir = cacheDir
	ctx := context.Background()

	tok, err := c.ExchangeDeviceToken(ctx, "LIC-1", "M-1")
	if err != nil || tok != "dt-test-token" {
		t.Fatalf("换取设备令牌失败：tok=%q err=%v", tok, err)
	}
	res, err := c.Heartbeat(ctx, HeartbeatState{CoreVersion: "1.4.2", State: "online"})
	if err != nil {
		t.Fatalf("心跳失败：%v", err)
	}
	if len(res.Actions) != 1 || res.Actions[0].ActionID != "act_ok" {
		t.Fatalf("验签后应仅保留 1 条合法动作：%+v", res.Actions)
	}
	if len(res.SignatureErrors) != 1 || !strings.Contains(res.SignatureErrors[0], "40903") {
		t.Fatalf("应记录 40903 验签失败：%v", res.SignatureErrors)
	}
	if len(res.RevokedLicenses) != 1 || res.RevokedLicenses[0].MachineID != "M-OLD" {
		t.Fatalf("增量撤销列表异常：%v", res.RevokedLicenses)
	}
	if err := c.AckAction(ctx, "act_ok", true, "ok"); err != nil {
		t.Fatalf("动作回执失败：%v", err)
	}
	if id, err := c.RequestUnbind(ctx, "LIC-1", "更换设备"); err != nil || !gotUnbind || id == "" {
		t.Fatalf("解绑申请失败：%v", err)
	}

	items, err := c.PluginManifest(ctx, "pro_bundle", "beta", "1.4.2")
	if err != nil || len(items) != 1 || items[0].Name != "guard-audit" {
		t.Fatalf("插件清单请求失败：items=%v err=%v", items, err)
	}
	dest := filepath.Join(t.TempDir(), "guard-audit.zip")
	if err := c.DownloadPlugin(ctx, "guard-audit", "1.1.3", dest); err != nil {
		t.Fatalf("下载插件验签失败：%v", err)
	}
	if b, _ := os.ReadFile(dest); !bytes.Equal(b, zipData) {
		t.Fatal("落盘插件包内容与源不一致")
	}

	// 断网降级：云端不可达时返回本地缓存且 FromCache=true，不阻塞主流程。
	srv.Close()
	c.HTTP = &http.Client{Timeout: 200 * time.Millisecond}
	cached, err := c.Heartbeat(ctx, HeartbeatState{State: "offline"})
	if err == nil || !cached.FromCache || len(cached.Actions) != 1 {
		t.Fatalf("断网应降级返回缓存：err=%v res=%+v", err, cached)
	}
}

func TestBridgeClientDoJSONUnifiedAndLegacyResponses(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("X-Request-Id") == "" {
			t.Error("请求缺少 X-Request-Id")
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","request_id":"rid-v1","data":{"value":"new"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"message":"ok","data":{"value":"old"}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "i-1", "m-1", "", nil, "")
	var got struct {
		Value string `json:"value"`
	}
	if _, err := c.doJSON(context.Background(), http.MethodGet, "/new", nil, &got); err != nil || got.Value != "new" {
		t.Fatalf("新统一响应解析失败：value=%q err=%v", got.Value, err)
	}
	if _, err := c.doJSON(context.Background(), http.MethodGet, "/old", nil, &got); err != nil || got.Value != "old" {
		t.Fatalf("旧响应兼容失败：value=%q err=%v", got.Value, err)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":40301,"message":"当前套餐不含该插件","request_id":"rid-fail","data":null}`))
	}))
	defer errSrv.Close()
	c.BaseURL = errSrv.URL
	if _, err := c.doJSON(context.Background(), http.MethodGet, "/fail", nil, nil); err == nil || !strings.Contains(err.Error(), "当前套餐") {
		t.Fatalf("HTTP 200 的非零业务码应判失败：%v", err)
	}
}

func TestVerifyEnvelopeRejectsTamper(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	env := signEnv(t, priv, "k1", map[string]any{"a": 1})
	if err := VerifyEnvelope(env, pub, "k1"); err != nil {
		t.Fatalf("合法信封应通过：%v", err)
	}
	env.Payload["a"] = 2
	if err := VerifyEnvelope(env, pub, "k1"); !strings.Contains(err.Error(), "40903") {
		t.Fatalf("篡改载荷应 40903，实际 %v", err)
	}
}
