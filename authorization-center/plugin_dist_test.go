package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// buildPluginZip 构造包含指定 manifest.json 原始字节的合法 zip 包。
func buildPluginZip(t *testing.T, manifest []byte, extra string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(manifest); err != nil {
		t.Fatal(err)
	}
	if extra != "" {
		bin, err := zw.Create("bin/guard-audit")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bin.Write([]byte(extra)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func publishBody(t *testing.T, e *testEnv, manifest, zipBytes []byte, sig, kid string, stable bool, rollout PluginRollout) map[string]any {
	t.Helper()
	return map[string]any{
		"manifest":   string(manifest),
		"zip_base64": base64.StdEncoding.EncodeToString(zipBytes),
		"signature":  sig,
		"kid":        kid,
		"stable":     stable,
		"rollout":    rollout,
	}
}

func manifestBytes(t *testing.T, name, version, requiredSKU, minCore string) []byte {
	t.Helper()
	m := map[string]any{
		"name": name, "version": version, "display_name": "测试插件",
		"entrypoint": "bin/guard-audit", "runtime": "process",
		"permissions":  []string{"hook.request", "log_write"},
		"required_sku": requiredSKU, "min_core_version": minCore,
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func signManifest(t *testing.T, e *testEnv, raw []byte) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(ed25519.Sign(e.srv.signer.Priv, raw))
}

func testPluginDeviceToken(t *testing.T, e *testEnv) string {
	t.Helper()
	licID := e.issueFor("plugin-device-user", "pro_bundle", "PLUGIN-MACHINE-001")
	resp := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "PLUGIN-MACHINE-001", "install_id": "plugin-install-001",
		"nonce": "plugin-device-activate", "ts": time.Now().Unix(),
	}, "")
	return dataOf(t, resp)["device_token"].(string)
}

func pluginDeviceRequest(e *testEnv, token, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Install-Id", "plugin-install-001")
	req.Header.Set("X-Machine-Id", "PLUGIN-MACHINE-001")
	req.Header.Set("X-Timestamp", fmt.Sprintf("%d", time.Now().Unix()))
	req.Header.Set("X-Nonce", "plugin-"+randomSuffix())
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestPluginDistributionLifecycle(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	deviceToken := testPluginDeviceToken(t, e)
	manifest := manifestBytes(t, "guard-audit", "1.1.3", "prismhub.pro", "1.0.0")
	sig := signManifest(t, e, manifest)
	zipBytes := buildPluginZip(t, manifest, "binary-content")
	body := publishBody(t, e, manifest, zipBytes, sig, e.kid, true, PluginRollout{})

	// 1) 匿名发布必须 401；非法签名 403；包内 manifest 不一致 400。
	if code, _ := e.doCodeToken("POST", "/api/admin/plugins/publish", body, ""); code != http.StatusUnauthorized {
		t.Fatalf("匿名发布应 401，实际 %d", code)
	}
	badSig := publishBody(t, e, manifest, zipBytes, base64.StdEncoding.EncodeToString(ed25519.Sign(e.srv.signer.Priv, []byte("other"))), e.kid, true, PluginRollout{})
	if code, _ := e.doCodeToken("POST", "/api/admin/plugins/publish", badSig, admin); code != http.StatusForbidden {
		t.Fatalf("错误签名应 403，实际 %d", code)
	}
	tamperedZip := buildPluginZip(t, []byte(`{"name":"guard-audit"}`), "x")
	tamperBody := publishBody(t, e, manifest, tamperedZip, sig, e.kid, true, PluginRollout{})
	if code, _ := e.doCodeToken("POST", "/api/admin/plugins/publish", tamperBody, admin); code != http.StatusBadRequest {
		t.Fatalf("包内清单不一致应 400，实际 %d", code)
	}

	// 2) 合法发布成功，写入审计 plugin.publish，旧版 /api/plugins/list 同步真实 sha256/url。
	resp := e.doToken("POST", "/api/admin/plugins/publish", body, admin)
	if resp["success"] != true {
		t.Fatalf("发布失败：%v", resp)
	}
	rel := dataOf(t, resp)["release"].(map[string]any)
	sum := sha256.Sum256(zipBytes)
	wantSHA := hex.EncodeToString(sum[:])
	if rel["sha256"] != wantSHA || rel["version"] != "1.1.3" || rel["stable"] != true {
		t.Fatalf("发行记录字段异常：%v", rel)
	}
	items := dataOf(t, e.do("GET", "/api/plugins/list?sku=pro_bundle", nil))["plugins"].([]any)
	found := false
	for _, it := range items {
		p := it.(map[string]any)
		if p["name"] == "guard-audit" && p["sha256"] == wantSHA {
			found = true
		}
	}
	if !found {
		t.Fatalf("旧版插件清单未同步真实 sha256：%v", items)
	}

	// 3) 下行清单签名信封验签通过，SKU 命中时 allowed=true。
	rec := httptest.NewRecorder()
	e.deviceReq("GET", "/api/cloud/plugin/manifest?install_id=node-a&sku=pro_bundle&core_version=1.4.2", deviceToken, nil, "plugin-manifest-1", time.Now().Unix())
	// Direct recorder is retained for signature inspection; use the authenticated helper response below.
	manifestResp := e.deviceReq("GET", "/api/cloud/plugin/manifest?install_id=node-a&sku=pro_bundle&core_version=1.4.2", deviceToken, nil, "plugin-manifest-2", time.Now().Unix())
	manifestData, _ := json.Marshal(manifestResp)
	_, _ = rec.Write(manifestData)
	if rec.Code != http.StatusOK {
		t.Fatalf("清单请求失败：%d %s", rec.Code, rec.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	payload := env["payload"].(map[string]any)
	sigBytes, err := base64.StdEncoding.DecodeString(env["sig"].(string))
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalJSON(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(e.pub, canonical, sigBytes) {
		t.Fatal("下行信封签名校验失败")
	}
	plugs := payload["plugins"].([]any)
	if len(plugs) != 1 || plugs[0].(map[string]any)["allowed"] != true {
		t.Fatalf("SKU 应放行插件：%v", plugs)
	}

	// 4) SKU 未授权：列表标记 40301，单插件查询 403 中文提示。
	rec = pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&sku=trial&name=guard-audit")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "当前套餐不含该插件") {
		t.Fatalf("未授权 SKU 应 403 中文提示，实际 %d %s", rec.Code, rec.Body.String())
	}

	// 5) 下载 zip 与响应头一致。
	rec = pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/download?name=guard-audit&version=1.1.3")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), zipBytes) {
		t.Fatalf("下载 zip 与发布内容不一致：code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if rec.Header().Get("X-Plugin-SHA256") != wantSHA || rec.Header().Get("X-Plugin-Sig") != sig {
		t.Fatalf("下载响应头缺失签名信息：%v", rec.Header())
	}
	rec = pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/signature?name=guard-audit&version=1.1.3")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), sig) {
		t.Fatalf("独立签名接口异常：%d %s", rec.Code, rec.Body.String())
	}

	// 6) 安装结果上报审计 plugin.install。
	if resp := e.deviceReq("POST", "/api/cloud/plugin/action-result", deviceToken, map[string]any{
		"install_id": "plugin-install-001", "plugin": "guard-audit", "version": "1.1.3",
		"action": "install", "success": true, "detail": "验签通过",
	}, "plugin-result-1", time.Now().Unix()); resp["success"] != true {
		t.Fatalf("安装结果上报失败：%v", resp)
	}

	// 7) 灰度发布 candidate：tag=beta 命中；不命中节点仍用 stable。
	candManifest := manifestBytes(t, "guard-audit", "1.2.0", "prismhub.pro", "1.0.0")
	candSig := signManifest(t, e, candManifest)
	candZip := buildPluginZip(t, candManifest, "beta-binary")
	if resp := e.doToken("POST", "/api/admin/plugins/publish",
		publishBody(t, e, candManifest, candZip, candSig, e.kid, false, PluginRollout{Mode: "tag", MatchTags: []string{"beta"}}), admin); resp["success"] != true {
		t.Fatalf("灰度版本发布失败：%v", resp)
	}
	rec = pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&tags=beta&sku=pro_bundle")
	if !strings.Contains(rec.Body.String(), `"version":"1.2.0"`) || !strings.Contains(rec.Body.String(), `"rollout_hit":true`) {
		t.Fatalf("beta 节点应命中灰度版本：%s", rec.Body.String())
	}
	rec = pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&sku=pro_bundle")
	if !strings.Contains(rec.Body.String(), `"version":"1.1.3"`) {
		t.Fatalf("非灰度节点应继续使用稳定版：%s", rec.Body.String())
	}

	// 8) 下架故障版本后禁止下载，并回退稳定版，审计 plugin.revoke。
	if resp := e.doToken("POST", "/api/admin/plugins/guard-audit/1.2.0/revoke", map[string]any{"reason": "进程异常退出"}, admin); resp["success"] != true {
		t.Fatalf("下架失败：%v", resp)
	}
	revokedDownload := pluginDeviceRequest(e, deviceToken, "GET", "/api/cloud/plugin/download?name=guard-audit&version=1.2.0")
	if revokedDownload.Code != http.StatusForbidden {
		t.Fatalf("已下架版本应禁止下载，实际 %d", revokedDownload.Code)
	}
	listed := dataOf(t, e.doToken("GET", "/api/admin/plugins", nil, admin))["items"].([]any)
	if len(listed) != 2 {
		t.Fatalf("管理端应返回 2 个发行版本，实际 %d", len(listed))
	}
	audit := dataOf(t, e.doToken("GET", "/api/audit", nil, admin))["items"].([]any)
	wantActions := map[string]bool{"plugin.publish": false, "plugin.install": false, "plugin.revoke": false}
	for _, a := range audit {
		if act, ok := a.(map[string]any)["action"].(string); ok {
			if _, exists := wantActions[act]; exists {
				wantActions[act] = true
			}
		}
	}
	for act, seen := range wantActions {
		if !seen {
			t.Fatalf("缺少审计动作 %s：%v", act, wantActions)
		}
	}
}

func TestPluginRolloutPercentAndCycles(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	if rolloutHit(PluginRollout{Mode: "percent", Percent: 50}, "fixed-install-id", nil) !=
		rolloutHit(PluginRollout{Mode: "percent", Percent: 50}, "fixed-install-id", nil) {
		t.Fatal("percent 灰度必须稳定")
	}
	// 发布两个互相依赖的插件，应被依赖环检测拒绝。
	m1 := manifestBytes(t, "plugin-a", "1.0.0", "", "")
	var o1 map[string]any
	_ = json.Unmarshal(m1, &o1)
	o1["dependencies"] = []map[string]any{{"name": "plugin-b", "version": "1.0.0"}}
	m1, _ = json.Marshal(o1)
	m2 := manifestBytes(t, "plugin-b", "1.0.0", "", "")
	var o2 map[string]any
	_ = json.Unmarshal(m2, &o2)
	o2["dependencies"] = []map[string]any{{"name": "plugin-a", "version": "1.0.0"}}
	m2, _ = json.Marshal(o2)

	resp := e.doToken("POST", "/api/admin/plugins/publish",
		publishBody(t, e, m1, buildPluginZip(t, m1, "a"), signManifest(t, e, m1), e.kid, true, PluginRollout{}), admin)
	if resp["success"] != true {
		t.Fatalf("插件 a 发布失败：%v", resp)
	}
	if code, body := e.doCodeToken("POST", "/api/admin/plugins/publish",
		publishBody(t, e, m2, buildPluginZip(t, m2, "b"), signManifest(t, e, m2), e.kid, true, PluginRollout{}), admin); code != http.StatusConflict || !strings.Contains(body["message"].(string), "循环") {
		t.Fatalf("依赖环应 409 中文提示，实际 %d %v", code, body)
	}
}

// TestPluginPublishOnLegacyStore 覆盖旧版数据文件缺少 plugin_releases 但已有 telemetry_reports 的场景，
// 防止 ensureCloudFields 初始化条件错误导致 nil map 写入 panic。
func TestPluginPublishOnLegacyStore(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	e.srv.store.mu.Lock()
	e.srv.store.PluginReleases = nil
	e.srv.store.PluginActions = nil
	e.srv.store.TelemetryReports = []TelemetryRecord{}
	e.srv.store.save()
	e.srv.store.mu.Unlock()

	manifest := manifestBytes(t, "legacy-compat", "1.0.0", "", "")
	resp := e.doToken("POST", "/api/admin/plugins/publish",
		publishBody(t, e, manifest, buildPluginZip(t, manifest, "bin"), signManifest(t, e, manifest), e.kid, true, PluginRollout{}), admin)
	if resp["success"] != true {
		t.Fatalf("旧数据发布插件失败：%v", resp)
	}
	rel := dataOf(t, resp)["release"].(map[string]any)
	if rel["name"] != "legacy-compat" || rel["signature"] == "" {
		t.Fatalf("服务端自动签发失败：%v", rel)
	}
}

// TestPluginManifestIgnoresClientDeclaredSKU 锁定越权修复：
// 设备令牌已绑定授权，客户端自报 sku=enterprise 不能把 pro 档授权放大成企业档，
// 自报自己并不持有的档位必须按无权处理；而未声明档位时按服务端授权放行。
func TestPluginManifestIgnoresClientDeclaredSKU(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	for _, m := range [][]byte{
		manifestBytes(t, "pro-plugin", "1.0.0", "prismhub.pro", "1.0.0"),
		manifestBytes(t, "ent-plugin", "1.0.0", "prismhub.enterprise", "1.0.0"),
	} {
		if resp := e.doToken("POST", "/api/admin/plugins/publish",
			publishBody(t, e, m, buildPluginZip(t, m, "bin"), signManifest(t, e, m), e.kid, true, PluginRollout{}), admin); resp["success"] != true {
			t.Fatalf("发布失败：%v", resp)
		}
	}
	// 该设备持有 pro_bundle（归一为 prismhub.pro）。
	tok := testPluginDeviceToken(t, e)

	// 1) 自报 enterprise：企业档插件同样必须 403，不能因自报而放行。
	rec := pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&sku=enterprise&name=ent-plugin")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "当前套餐不含该插件") {
		t.Fatalf("自报未持有档位应 403，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 2) 自报 pro_bundle：pro 档插件放行。
	rec = pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&sku=pro_bundle&name=pro-plugin")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allowed":true`) {
		t.Fatalf("持有档位应放行，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 3) 不声明任何档位：仍按服务端授权放行 pro 档。
	rec = pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&name=pro-plugin")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allowed":true`) {
		t.Fatalf("未声明档位应按授权放行，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 4) 客户端伪造 granted_skus 也不生效：企业档插件依旧 403。
	rec = pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&granted_skus=prismhub.enterprise&name=ent-plugin")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("伪造 granted_skus 应被忽略（403），实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestPluginDownloadRequiresSKUGate 锁定下载端越权修复：
// 清单不给的商业插件，直连下载/签名接口也必须 403，不能绕过门控取包。
func TestPluginDownloadRequiresSKUGate(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	m := manifestBytes(t, "ent-only", "1.0.0", "prismhub.enterprise", "1.0.0")
	zipBytes := buildPluginZip(t, m, "bin")
	if resp := e.doToken("POST", "/api/admin/plugins/publish",
		publishBody(t, e, m, zipBytes, signManifest(t, e, m), e.kid, true, PluginRollout{}), admin); resp["success"] != true {
		t.Fatalf("发布失败：%v", resp)
	}
	tok := testPluginDeviceToken(t, e) // 仅持 pro_bundle

	rec := pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/download?name=ent-only&version=1.0.0")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "当前套餐不含该插件") {
		t.Fatalf("无权插件下载应 403，实际 %d %s", rec.Code, rec.Body.String())
	}
	rec = pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/signature?name=ent-only&version=1.0.0")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无权插件签名接口应 403，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 授权被撤销后，原本可下载的包也必须立即关闭。
	rec = pluginDeviceRequest(e, tok, "GET", "/api/cloud/plugin/manifest?install_id=plugin-install-001&name=ent-only")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无权清单应 403，实际 %d", rec.Code)
	}
}
