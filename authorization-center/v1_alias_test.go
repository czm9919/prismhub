package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// v1DeviceRequest 与 testEnv.deviceReq 类似，但可覆盖设备身份头，供 /v1 鉴权边界测试使用。
func v1DeviceRequest(e *testEnv, method, path, token, installID, machineID, nonce string, body any) (int, map[string]any) {
	e.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		e.t.Fatalf("编码请求体失败：%v", err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Install-Id", installID)
	req.Header.Set("X-Machine-Id", machineID)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", fmt.Sprintf("%d", time.Now().Unix()))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		e.t.Fatalf("解析响应失败（HTTP %d）：%v", rec.Code, err)
	}
	return rec.Code, resp
}

// TestV1DeviceAuthContract 验证 /v1 device 路由需要设备令牌且绑定 payload 身份；旧 /api 保持兼容。
func TestV1DeviceAuthContract(t *testing.T) {
	e := newCloudEnv(t)
	const machine = "M-V1-DEVICE-1"
	const install = "install-v1-device-1"
	licID := e.issueFor("v1-device-user", "pro_bundle", machine)
	activation := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": machine, "install_id": install,
		"nonce": "v1-activate", "ts": time.Now().Unix(),
	}, "")
	token := dataOf(t, activation)["device_token"].(string)
	// 遥测必须显式 opt-in；该设置是用户授权前置条件，与设备鉴权分开验证。
	e.doToken("POST", "/api/cloud/telemetry/optin", map[string]any{"machine_id": machine, "enabled": true}, "")

	cases := []struct {
		method string
		path   string
		body   any
	}{
		{"POST", "/v1/usage", map[string]any{"model": "gpt-test", "tokens": 1}},
		{"POST", "/v1/health", map[string]any{"channel": "ch-test", "success_rate": 1.0, "sample_count": 1}},
		{"POST", "/v1/telemetry/report", map[string]any{"report": map[string]any{"sample": 1}}},
		{"GET", "/v1/license/revoke-list", nil},
	}
	for i, tc := range cases {
		code, _ := e.doCodeToken(tc.method, tc.path, tc.body, "")
		if code != http.StatusUnauthorized {
			t.Fatalf("%s 匿名应 401，实际 %d", tc.path, code)
		}
		code, _ = v1DeviceRequest(e, tc.method, tc.path, token, install, machine, fmt.Sprintf("v1-valid-%d", i), tc.body)
		if code != http.StatusOK {
			t.Fatalf("%s 有效设备令牌应通过，实际 %d", tc.path, code)
		}
		code, _ = v1DeviceRequest(e, tc.method, tc.path, token, install, "M-OTHER", fmt.Sprintf("v1-mismatch-%d", i), tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s 设备身份头不匹配应 403，实际 %d", tc.path, code)
		}
	}

	// 设备令牌不能代替合法授权对象身份：usage/health/telemetry payload 的 machine_id 必须绑定该设备。
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/v1/usage", map[string]any{"machine_id": "M-OTHER", "model": "gpt-test"}},
		{"/v1/health", map[string]any{"machine_id": "M-OTHER", "channel": "ch-test", "success_rate": 1.0, "sample_count": 1}},
		{"/v1/telemetry/report", map[string]any{"machine_id": "M-OTHER", "report": map[string]any{"sample": 1}}},
	} {
		code, _ := v1DeviceRequest(e, "POST", tc.path, token, install, machine, "v1-payload-mismatch-"+tc.path, tc.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s payload 身份不匹配应 403，实际 %d", tc.path, code)
		}
	}

	// 兼容边界：旧 /api usage 与 revoke-list 仍保持原有匿名行为。
	if code, _ := e.doCodeToken("POST", "/api/cloud/usage", map[string]any{"machine_id": machine, "model": "gpt-test"}, ""); code != http.StatusOK {
		t.Fatalf("旧 /api/cloud/usage 匿名兼容被破坏：%d", code)
	}
	if code, _ := e.doCodeToken("GET", "/api/license/revoke-list", nil, ""); code != http.StatusOK {
		t.Fatalf("旧 /api/license/revoke-list 匿名兼容被破坏：%d", code)
	}
}

func TestV1UsageBatchIsAtomicAndKeepsSingleRecordCompatibility(t *testing.T) {
	e := newCloudEnv(t)
	machine := "M-V1-USAGE-BATCH"
	install := "install-v1-usage-batch"
	licID := e.issueFor("v1-usage-user", "pro_bundle", machine)
	activation := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": machine, "install_id": install,
		"nonce": "v1-usage-activate", "ts": time.Now().Unix(),
	}, "")
	token := dataOf(t, activation)["device_token"].(string)

	good := map[string]any{"model": "m1", "channel": "ch1", "tokens": 12, "requests": 2, "window_start": 100, "window_end": 200}
	batchCode, batch := v1DeviceRequest(e, "POST", "/v1/usage", token, install, machine, "v1-usage-batch", map[string]any{
		"reports": []any{good, map[string]any{"model": "m2", "tokens": 3, "requests": 1, "window_start": 200, "window_end": 300}},
	})
	if batchCode != http.StatusOK || batch["success"] != true || dataOf(t, batch)["accepted"] != float64(2) {
		t.Fatalf("有效批次应接受两条记录：HTTP %d，%v", batchCode, batch)
	}

	// 单条 /v1/usage 载荷继续兼容已有客户端。
	singleCode, single := v1DeviceRequest(e, "POST", "/v1/usage", token, install, machine, "v1-usage-single", good)
	if singleCode != http.StatusOK || single["success"] != true || dataOf(t, single)["record"] == nil {
		t.Fatalf("单条 /v1/usage 兼容失败：HTTP %d，%v", singleCode, single)
	}

	e.srv.store.mu.RLock()
	before := len(e.srv.store.UsageReports)
	e.srv.store.mu.RUnlock()
	badCode, _ := v1DeviceRequest(e, "POST", "/v1/usage", token, install, machine, "v1-usage-invalid-batch", map[string]any{
		"reports": []any{good, map[string]any{"model": "m3", "tokens": -1, "requests": 1}},
	})
	if badCode != http.StatusBadRequest {
		t.Fatalf("包含非法项的批次应整体拒绝，HTTP %d", badCode)
	}
	e.srv.store.mu.RLock()
	after := len(e.srv.store.UsageReports)
	e.srv.store.mu.RUnlock()
	if after != before {
		t.Fatalf("非法批次应原子拒绝，记录数从 %d 变为 %d", before, after)
	}
}

func TestV1OfflineRequestAndConfigPull(t *testing.T) {
	e := newCloudEnv(t)
	machine := "M-V1-CONFIG-1"
	install := "install-v1-config-1"
	licID := e.issueFor("v1-config-user", "pro_bundle", machine)
	activation := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": machine, "install_id": install,
		"nonce": "v1-bootstrap-activate", "ts": time.Now().Unix(),
	}, "")
	tok := dataOf(t, activation)["device_token"].(string)

	// offline-request 复用旧签名离线激活 handler，但 /v1 入口必须先通过 device auth。
	offlineCode, offline := v1DeviceRequest(e, "POST", "/v1/license/offline-request", tok, install, machine, "v1-offline-header", map[string]any{
		"lic_id": licID, "machine_id": machine, "nonce": "v1-offline-body", "ts": time.Now().Unix(),
	})
	if offlineCode != http.StatusOK || offline["success"] != true {
		t.Fatalf("/v1/license/offline-request 应返回签名授权：HTTP %d，%v", offlineCode, offline)
	}
	if _, ok := dataOf(t, offline)["signature"]; !ok {
		t.Fatalf("离线请求响应缺少签名授权字段：%v", offline)
	}

	seedCloudTemplate(t, e, "main", "sha256:v1-config")
	configCode, config := v1DeviceRequest(e, "GET", "/v1/config/pull?name=main", tok, install, machine, "v1-config-pull", nil)
	if configCode != http.StatusOK || config["success"] != true {
		t.Fatalf("/v1/config/pull 应返回配置模板：HTTP %d，%v", configCode, config)
	}
	configData := dataOf(t, config)
	if configData["name"] != "main" || configData["fingerprint"] != "sha256:v1-config" {
		t.Fatalf("/v1/config/pull payload 不匹配：%v", configData)
	}
}

func TestV1AliasMapping(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()

	// 1) GET 公开/设备接口：/v1 与 /api 结果结构一致
	for _, pair := range [][2]string{
		{"/v1/prices", "/api/cloud/prices"},
		{"/v1/plugin/manifest?sku=pro_bundle&core_version=1.4.2", "/api/cloud/plugin/manifest?sku=pro_bundle&core_version=1.4.2"},
		{"/v1/policy/pull?machine_id=M-V1", "/api/cloud/policy/pull?machine_id=M-V1"},
	} {
		a := e.doToken("GET", pair[0], nil, "")
		b := e.doToken("GET", pair[1], nil, "")
		if a["success"] != b["success"] || a["code"] != b["code"] {
			t.Fatalf("%s 与 %s 响应不一致：%v vs %v", pair[0], pair[1], a, b)
		}
		if _, ok := a["request_id"]; !ok {
			t.Fatalf("%s 缺少 request_id 统一响应字段", pair[0])
		}
	}

	// 2) 运营接口：未带 token 同样被鉴权拦截（40101），带 token 一致通过
	noAuth := e.doToken("GET", "/v1/admin/plugins", nil, "")
	if noAuth["success"] != false || noAuth["code"] != float64(40101) {
		t.Fatalf("/v1 管理接口应复用鉴权：%v", noAuth)
	}
	withAuth := e.doToken("GET", "/v1/admin/plugins", nil, admin)
	if withAuth["success"] != true {
		t.Fatalf("/v1 管理接口带管理员 token 应通过：%v", withAuth)
	}

	// 3) 设备心跳：复用设备鉴权链（无设备头被拒绝，非 200 且带统一响应字段）
	hb := e.doToken("POST", "/v1/heartbeat", map[string]any{"machine_id": "M-V1"}, "")
	hbDirect := e.doToken("POST", "/api/cloud/heartbeat", map[string]any{"machine_id": "M-V1"}, "")
	if hb["success"] != hbDirect["success"] || hb["code"] != hbDirect["code"] {
		t.Fatalf("/v1/heartbeat 应与 /api/cloud/heartbeat 行为一致：%v vs %v", hb, hbDirect)
	}

	// 4) 未映射的 /v1 路径返回统一 40401，而不是透传到无路由
	nf := e.doToken("GET", "/v1/not-exists", nil, "")
	if nf["success"] != false || nf["code"] != float64(40401) || !strings.Contains(nf["message"].(string), "尚未映射") {
		t.Fatalf("未映射 /v1 路径应返回 40401：%v", nf)
	}
}
