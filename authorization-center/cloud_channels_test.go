package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// channelTestDeviceToken 为六条 Cloud Bridge 通道签发已绑定设备令牌。
func channelTestDeviceToken(t *testing.T, e *testEnv) string {
	t.Helper()
	licID := e.issueFor("channel-device-user", "pro_bundle", "CHANNEL-MACHINE-001")
	resp := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "CHANNEL-MACHINE-001", "install_id": "channel-install-001",
		"nonce": "channel-device-activate", "ts": time.Now().Unix(),
	}, "")
	return dataOf(t, resp)["device_token"].(string)
}

// TestCloudChannelsSixEndpoints 覆盖 P2-13 六条次要通道与管理写入接口。
func TestCloudChannelsSixEndpoints(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()

	deviceToken := channelTestDeviceToken(t, e)

	// 1) 脱敏日志上报 + 敏感字段拒收。
	ok := e.deviceReq("POST", "/api/cloud/logs", deviceToken, map[string]any{
		"machine_id": "M-CH-1", "level": "info",
		"entries": []map[string]any{{"msg": "upstream ok", "latency_ms": 120}},
	}, "channel-log-1", time.Now().Unix())
	if ok["success"] != true || ok["data"].(map[string]any)["entries"] != float64(1) {
		t.Fatalf("日志上报失败：%v", ok)
	}
	badLog := e.deviceReq("POST", "/api/cloud/logs", deviceToken, map[string]any{
		"machine_id": "M-CH-1", "entries": []map[string]any{{"api_key": "sk-secret"}},
	}, "channel-log-2", time.Now().Unix())
	if badLog["success"] != false || !strings.Contains(badLog["message"].(string), "敏感字段") {
		t.Fatalf("应拒绝敏感字段日志：%v", badLog)
	}

	// 2) 自检报告。
	diag := e.deviceReq("POST", "/api/cloud/diagnostics", deviceToken, map[string]any{
		"machine_id": "M-CH-1", "status": "warning",
		"checks": []map[string]any{{"name": "disk", "ok": false}},
	}, "channel-diag-1", time.Now().Unix())
	if diag["success"] != true || diag["data"].(map[string]any)["status"] != "warning" {
		t.Fatalf("自检上报失败：%v", diag)
	}

	// 3) 策略管理 + 签名信封下发。
	rule := e.doToken("POST", "/api/cloud/policy", map[string]any{
		"id": "pol-1", "type": "rate_limit", "enabled": true, "payload": map[string]any{"rpm": 60},
	}, admin)
	if rule["success"] != true {
		t.Fatalf("策略写入失败：%v", rule)
	}
	pull := e.deviceReq("GET", "/api/cloud/policy/pull?machine_id=M-CH-1", deviceToken, nil, "channel-policy-1", time.Now().Unix())
	env := verifySignedEnvelope(t, e, pull)
	rules, _ := env["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("策略下拉异常：%v", env)
	}

	// 4) 升级指令 + 签名信封查询。
	up := e.doToken("POST", "/api/cloud/upgrade", map[string]any{
		"target_version": "v1.2.0", "force": false, "rollout_tag": "beta",
	}, admin)
	if up["success"] != true {
		t.Fatalf("升级指令写入失败：%v", up)
	}
	chk := e.deviceReq("GET", "/api/cloud/upgrade/check?current_version=v1.1.0&tag=beta", deviceToken, nil, "channel-upgrade-1", time.Now().Unix())
	env2 := verifySignedEnvelope(t, e, chk)
	if env2["available"] != true {
		t.Fatalf("升级指令应命中灰度标签：%v", env2)
	}
	chk2 := e.deviceReq("GET", "/api/cloud/upgrade/check?current_version=v1.1.0&tag=stable", deviceToken, nil, "channel-upgrade-2", time.Now().Unix())
	if verifySignedEnvelope(t, e, chk2)["available"] != false {
		t.Fatal("非灰度标签不应命中升级")
	}

	// 5) 远程会话一次性码校验 + 命令拉取/回执。
	created := e.doToken("POST", "/api/cloud/remote/session", map[string]any{"scope": "diagnose"}, admin)
	code := dataOf(t, created)["code"].(string)
	ver := e.deviceReq("GET", "/api/cloud/remote-session/verify?code="+code, deviceToken, nil, "channel-remote-verify-1", time.Now().Unix())
	if ver["success"] != true || ver["data"].(map[string]any)["status"] != "pending" {
		t.Fatalf("授权码校验失败：%v", ver)
	}
	cmd := e.doToken("POST", "/api/cloud/remote/confirm", map[string]any{"code": code, "scope": "diagnose"}, "")
	if cmd["success"] != true {
		t.Fatalf("确认会话失败：%v", cmd)
	}
	// 直接写入一条 pending 诊断命令并拉取、回执。
	e.srv.store.mu.Lock()
	e.srv.store.RemoteCommands = append(e.srv.store.RemoteCommands, &RemoteCommand{
		ID: "rc-1", Code: code, Command: "ping", Status: "pending", CreatedAt: time.Now().Unix(),
	})
	e.srv.store.save()
	e.srv.store.mu.Unlock()
	pulled := e.deviceReq("POST", "/api/cloud/remote-session/commands", deviceToken, map[string]any{"code": code}, "channel-remote-pull-1", time.Now().Unix())
	cmds := pulled["data"].(map[string]any)["commands"].([]any)
	if len(cmds) != 1 || cmds[0].(map[string]any)["command"] != "ping" {
		t.Fatalf("命令拉取失败：%v", pulled)
	}
	ack := e.deviceReq("POST", "/api/cloud/remote-session/commands", deviceToken, map[string]any{
		"code": code, "command_id": "rc-1", "result": "pong",
	}, "channel-remote-ack-1", time.Now().Unix())
	if ack["success"] != true || ack["data"].(map[string]any)["command"].(map[string]any)["status"] != "executed" {
		t.Fatalf("命令回执失败：%v", ack)
	}
}

func TestCloudChannelsRequireDeviceIdentity(t *testing.T) {
	e := newCloudEnv(t)
	deviceToken := channelTestDeviceToken(t, e)
	paths := []struct {
		method string
		path   string
		body   any
	}{
		{"POST", "/api/cloud/logs", map[string]any{"machine_id": "CHANNEL-MACHINE-001", "entries": []any{map[string]any{"msg": "ok"}}}},
		{"POST", "/api/cloud/diagnostics", map[string]any{"machine_id": "CHANNEL-MACHINE-001", "status": "ok"}},
		{"GET", "/api/cloud/policy/pull?machine_id=CHANNEL-MACHINE-001", nil},
		{"GET", "/api/cloud/upgrade/check?current_version=v1.0.0", nil},
		{"GET", "/api/cloud/remote-session/verify?code=missing", nil},
		{"POST", "/api/cloud/remote-session/commands", map[string]any{"code": "missing"}},
	}
	for _, tc := range paths {
		if code, _ := e.doCodeToken(tc.method, tc.path, tc.body, ""); code != 401 {
			t.Errorf("%s %s 匿名请求应 401，实际 %d", tc.method, tc.path, code)
		}
	}

	for _, header := range []string{"X-Install-Id", "X-Machine-Id"} {
		req := httptest.NewRequest("GET", "/api/cloud/upgrade/check?current_version=v1.0.0", nil)
		req.Header.Set("Authorization", "Bearer "+deviceToken)
		req.Header.Set("X-Timestamp", fmt.Sprintf("%d", time.Now().Unix()))
		req.Header.Set("X-Nonce", "channel-binding-"+header)
		req.Header.Set("X-Install-Id", "channel-install-001")
		req.Header.Set("X-Machine-Id", "CHANNEL-MACHINE-001")
		req.Header.Set(header, "wrong-device")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("错误 %s 应 403，实际 %d：%s", header, rec.Code, rec.Body.String())
		}
	}
}

func verifySignedEnvelope(t *testing.T, e *testEnv, resp map[string]any) map[string]any {
	t.Helper()
	if resp["success"] != true || resp["code"] != float64(0) || resp["request_id"] == "" {
		t.Fatalf("统一响应包字段缺失：%v", resp)
	}
	sig, err := base64.StdEncoding.DecodeString(resp["sig"].(string))
	if err != nil || len(sig) != ed25519.SignatureSize {
		t.Fatalf("信封签名非法：%v", err)
	}
	payload, ok := resp["payload"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 payload：%v", resp)
	}
	canonical, _ := canonicalJSON(payload)
	if !ed25519.Verify(e.pub, canonical, sig) {
		t.Fatal("签名信封验签失败")
	}
	return payload
}

// TestUnifiedResponseContract 验证 P1-8：code/request_id 与 X-Request-Id，含错误码映射。
func TestUnifiedResponseContract(t *testing.T) {
	e := newCloudEnv(t)
	// 自定义 X-Request-Id 透传。
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.Header.Set("X-Request-Id", "req-custom-123")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Header().Get("X-Request-Id") != "req-custom-123" || body["request_id"] != "req-custom-123" || body["code"] != float64(0) {
		t.Fatalf("请求 ID/业务码异常：headers=%v body=%v", rec.Header(), body)
	}
	// 未授权 → 40101；签名错误 → 40903。
	if resp := e.doToken("GET", "/api/me/licenses", nil, ""); resp["code"] != float64(40101) || resp["request_id"] == "" {
		t.Fatalf("401 业务码异常：%v", resp)
	}
	if resp := e.doToken("GET", "/api/cloud/config/template", nil, ""); resp["code"] != float64(40001) {
		t.Fatalf("400 业务码异常：%v", resp)
	}
}
