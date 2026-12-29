package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// deviceReq 发起带 device_token 与上行防重放头的请求。
func (e *testEnv) deviceReq(method, path, token string, body any, nonce string, ts int64) map[string]any {
	e.t.Helper()
	var rdr *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = strings.NewReader(string(b))
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		if claims, err := parseDeviceToken(token, e.srv.sessionSecret()); err == nil {
			req.Header.Set("X-Install-Id", claims.InstallID)
			req.Header.Set("X-Machine-Id", claims.MachineID)
		}
	}
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", fmt.Sprintf("%d", ts))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	resp["_http_status"] = float64(rec.Code)
	return resp
}

func TestDeviceBridgeHeartbeatAndUnbind(t *testing.T) {
	e := newCloudEnv(t)
	admin := e.adminToken()
	licID := e.issueFor("device-user", "pro_bundle", "MACHINE-OLD-001")
	now := time.Now().Unix()
	install := "install-bridge-001"

	// 1) 激活并签发 device_token（向后兼容既有字段）。
	act := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "MACHINE-OLD-001", "install_id": install,
		"nonce": "n-activate-1", "ts": now,
	}, "")
	actData := dataOf(t, act)
	tok, _ := actData["device_token"].(string)
	if tok == "" || actData["active"] != true {
		t.Fatalf("激活应返回 device_token 与 active=true：%v", actData)
	}
	// 运营会话 token 不能冒充 device_token（typ 隔离）。
	if code, _ := e.doCodeToken("POST", "/api/cloud/heartbeat", map[string]any{"install_id": install}, admin); code != http.StatusUnauthorized {
		t.Fatalf("运营 token 不应通过设备鉴权，实际 %d", code)
	}
	// 缺少设备令牌必须 401。
	if code, _ := e.doCodeToken("POST", "/api/cloud/heartbeat", map[string]any{"install_id": install}, ""); code != http.StatusUnauthorized {
		t.Fatalf("匿名心跳应 401，实际 %d", code)
	}

	// 2) 心跳成功 + nonce 防重放 + 时间戳窗口。
	hb := map[string]any{
		"install_id": install, "machine_id": "MACHINE-OLD-001",
		"core_version": "1.4.2", "state": "online",
		"license_version": "k1-1", "config_fingerprint": "sha256:abc",
		"plugin_versions": map[string]string{"guard-audit": "1.1.3"},
		"uptime_sec":      3600, "pending_actions": []string{}, "ts": now,
	}
	r := e.deviceReq("POST", "/api/cloud/heartbeat", tok, hb, "n-hb-1", now)
	if r["_http_status"] != float64(http.StatusOK) {
		t.Fatalf("心跳失败：%v", r)
	}
	d := r["data"].(map[string]any)
	if d["next_interval_sec"] != float64(60) || len(d["actions"].([]any)) != 0 {
		t.Fatalf("心跳响应字段异常：%v", d)
	}
	dup := e.deviceReq("POST", "/api/cloud/heartbeat", tok, hb, "n-hb-1", now)
	if dup["_http_status"] != float64(http.StatusConflict) || !strings.Contains(fmt.Sprint(dup["message"]), "40901") {
		t.Fatalf("重复 nonce 应 40901：%v", dup)
	}
	stale := e.deviceReq("POST", "/api/cloud/heartbeat", tok, hb, "n-hb-stale", now-1000)
	if stale["_http_status"] != float64(http.StatusConflict) {
		t.Fatalf("过期时间戳应 409：%v", stale)
	}

	// 3) 运营下发动作 → 心跳返回签名信封（用 /public-key 验签）→ 回执确认。
	dispatch := e.doToken("POST", "/api/admin/actions", map[string]any{
		"type": "plugin_update", "payload": map[string]any{"name": "guard-audit", "version": "1.2.0"},
	}, admin)
	if dispatch["success"] != true {
		t.Fatalf("下发动作失败：%v", dispatch)
	}
	actID := dataOf(t, dispatch)["action"].(map[string]any)["action_id"].(string)
	r = e.deviceReq("POST", "/api/cloud/heartbeat", tok, hb, "n-hb-2", now)
	actions := r["data"].(map[string]any)["actions"].([]any)
	if len(actions) != 1 || actions[0].(map[string]any)["action_id"] != actID {
		t.Fatalf("心跳未返回下行动作：%v", actions)
	}
	env := actions[0].(map[string]any)["payload"].(map[string]any)
	sig, err := base64.StdEncoding.DecodeString(env["sig"].(string))
	if err != nil {
		t.Fatal(err)
	}
	canonical, _ := canonicalJSON(env["payload"])
	if !ed25519.Verify(e.pub, canonical, sig) {
		t.Fatal("下行动作信封验签失败")
	}
	// 网关在 pending_actions 中带回该动作时不重复下发。
	hb["pending_actions"] = []string{actID}
	r = e.deviceReq("POST", "/api/cloud/heartbeat", tok, hb, "n-hb-3", now)
	if len(r["data"].(map[string]any)["actions"].([]any)) != 0 {
		t.Fatal("pending_actions 中的动作不应重复下发")
	}
	ack := e.deviceReq("POST", "/api/cloud/action/result", tok, map[string]any{
		"action_id": actID, "success": true, "detail": "已安装",
	}, "n-ack-1", now)
	if ack["_http_status"] != float64(http.StatusOK) {
		t.Fatalf("动作回执失败：%v", ack)
	}
	list := dataOf(t, e.doToken("GET", "/api/admin/actions", nil, admin))["items"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["acked"] != true {
		t.Fatalf("管理端未记录回执：%v", list)
	}

	// 4) 解绑审批：提交 → 幂等 → 拒绝（中文提示、绑定不变）→ 重新提交 → 批准（旧 token 失效）。
	apply := map[string]any{"lic_id": licID, "install_id": install, "machine_id": "MACHINE-OLD-001", "reason": "更换设备"}
	u1 := e.deviceReq("POST", "/api/cloud/license/unbind/apply", tok, apply, "n-unbind-1", now)
	if u1["_http_status"] != float64(http.StatusOK) || u1["data"].(map[string]any)["duplicate"] == true {
		t.Fatalf("解绑申请失败：%v", u1)
	}
	uID := u1["data"].(map[string]any)["request"].(map[string]any)["id"].(string)
	u2 := e.deviceReq("POST", "/api/cloud/license/unbind/apply", tok, apply, "n-unbind-2", now)
	if u2["data"].(map[string]any)["duplicate"] != true {
		t.Fatalf("重复申请应幂等：%v", u2)
	}
	rej := e.doToken("POST", "/api/admin/unbind/"+uID+"/reject", map[string]any{"decision": "资料不全"}, admin)
	if rej["success"] != true || rej["data"].(map[string]any)["request"].(map[string]any)["status"] != "rejected" {
		t.Fatalf("拒绝审批失败：%v", rej)
	}
	u3 := e.deviceReq("POST", "/api/cloud/license/unbind/apply", tok, apply, "n-unbind-3", now)
	uID2 := u3["data"].(map[string]any)["request"].(map[string]any)["id"].(string)
	app := e.doToken("POST", "/api/admin/unbind/"+uID2+"/approve", map[string]any{}, admin)
	if app["success"] != true || app["data"].(map[string]any)["revoked_tokens"].(float64) < 1 {
		t.Fatalf("批准审批失败：%v", app)
	}
	if code, _ := e.doCodeToken("POST", "/api/cloud/heartbeat", hb, tok); code != http.StatusUnauthorized {
		t.Fatalf("解绑后旧 device_token 应 401，实际 %d", code)
	}
	// 旧机器码不可重新换取令牌；新机器码可重新激活并读到增量撤销列表。
	denied := e.doToken("POST", "/api/cloud/device/token", map[string]any{
		"lic_id": licID, "machine_id": "MACHINE-OLD-001", "install_id": install,
		"nonce": "n-newtok-1", "ts": now,
	}, "")
	if denied["success"] != false || !strings.Contains(fmt.Sprint(denied["message"]), "已解绑") {
		t.Fatalf("旧机器码应禁止换取令牌：%v", denied)
	}
	newAct := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "MACHINE-NEW-002", "install_id": "install-new-002",
		"nonce": "n-activate-2", "ts": now,
	}, "")
	if newAct["success"] != true {
		t.Fatalf("新机器码应可重新激活：%v", newAct)
	}
	tok2 := dataOf(t, newAct)["device_token"].(string)
	hb2 := map[string]any{
		"install_id": "install-new-002", "machine_id": "MACHINE-NEW-002",
		"core_version": "1.4.2", "state": "online", "pending_actions": []string{}, "ts": now,
	}
	r = e.deviceReq("POST", "/api/cloud/heartbeat?since=0", tok2, hb2, "n-hb-new-1", now)
	revoked := r["data"].(map[string]any)["revoked_licenses"].([]any)
	foundOldMachine := false
	for _, it := range revoked {
		if m, ok := it.(map[string]any)["machine_id"]; ok && m == "MACHINE-OLD-001" {
			foundOldMachine = true
		}
	}
	if !foundOldMachine {
		t.Fatalf("增量撤销列表应包含已解绑机器码：%v", revoked)
	}
	reqs := dataOf(t, e.doToken("GET", "/api/admin/unbind/requests", nil, admin))["items"].([]any)
	if len(reqs) != 2 {
		t.Fatalf("管理端应有 2 条审批单，实际 %d", len(reqs))
	}
}
