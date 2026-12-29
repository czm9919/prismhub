package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prismhub/license"
)

// issueFor 以管理员身份签发授权并返回 lic_id。
func (e *testEnv) issueFor(customer, sku, machineID string) string {
	e.t.Helper()
	data := dataOf(e.t, e.do("POST", "/api/license/issue", map[string]any{
		"customer": customer, "sku": sku, "machine_id": machineID,
	}))
	licID, _ := data["lic_id"].(string)
	if licID == "" {
		e.t.Fatalf("签发未返回 lic_id：%v", data)
	}
	return licID
}

// registerLogin 注册并登录客户账号，返回会话 token。
func (e *testEnv) registerLogin(username string) string {
	e.t.Helper()
	dataOf(e.t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": username, "password": "secret123",
	}, ""))
	login := dataOf(e.t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": username, "password": "secret123",
	}, ""))
	tok, _ := login["token"].(string)
	if tok == "" {
		e.t.Fatalf("客户 %s 登录未返回 token：%v", username, login)
	}
	return tok
}

// itemsOf 取出 data.items 并转为对象切片。
func itemsOf(t *testing.T, resp map[string]any) []map[string]any {
	t.Helper()
	data := dataOf(t, resp)
	raw, ok := data["items"].([]any)
	if !ok {
		t.Fatalf("data.items 不是数组：%v", data)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]any)
		if !ok {
			t.Fatalf("items 元素不是对象：%v", it)
		}
		out = append(out, m)
	}
	return out
}

// itemByLicID 在列表项中按 lic_id 查找，找不到直接失败。
func itemByLicID(t *testing.T, items []map[string]any, licID string) map[string]any {
	t.Helper()
	for _, it := range items {
		if it["lic_id"] == licID {
			return it
		}
	}
	t.Fatalf("列表中未找到授权 %s", licID)
	return nil
}

// TestCORSPreflightAndHeaders 固定跨源策略：默认仅同源，白名单命中才回显 Origin。
// 早期实现无条件回 Access-Control-Allow-Origin: *，等于把带凭证的接口开放给任意站点，
// 这是上线阻塞项，此用例用于防止回退。
func TestCORSPreflightAndHeaders(t *testing.T) {
	// 预检：任意路径统一 204，不鉴权、不进入业务路由（与跨源是否放开无关）。
	preflight := func(h http.Handler, origin string) (int, http.Header, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodOptions, "/api/licenses", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Header(), rec.Body.String()
	}

	// --- 默认（未配置白名单）：仅同源，绝不能出现 ACAO ---
	e := newTestEnv(t)
	code, hdr, body := preflight(e.h, "http://localhost:5173")
	if code != http.StatusNoContent {
		t.Fatalf("OPTIONS 预检应返回 204，实际 %d", code)
	}
	if body != "" {
		t.Fatalf("OPTIONS 预检不应有响应体，实际 %q", body)
	}
	if got := hdr.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("默认不应放开跨源，却回了 Allow-Origin=%q（上线阻塞项，禁止无条件 *）", got)
	}
	if !strings.Contains(hdr.Get("Vary"), "Origin") {
		t.Fatalf("默认也应带 Vary: Origin，实际 %q", hdr.Get("Vary"))
	}
	// 未知路径的预检同样 204，而不是 404/405。
	req := httptest.NewRequest(http.MethodOptions, "/no/such/path", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	urec := httptest.NewRecorder()
	e.h.ServeHTTP(urec, req)
	if urec.Code != http.StatusNoContent {
		t.Fatalf("未知路径 OPTIONS 预检也应 204，实际 %d", urec.Code)
	}

	// --- 配置白名单后：命中的 Origin 回显，未命中的不回 ---
	e.srv.SetCORSOrigins("https://console.example.com, https://admin.example.com/")
	const allowed = "https://console.example.com"
	const denied = "https://evil.example.com"

	code, hdr, _ = preflight(e.h, allowed)
	if code != http.StatusNoContent {
		t.Fatalf("预检应 204，实际 %d", code)
	}
	if got := hdr.Get("Access-Control-Allow-Origin"); got != allowed {
		t.Fatalf("白名单命中的 Origin 应回显 %q，实际 %q", allowed, got)
	}
	if hdr.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("回显 Origin 时必须带 Allow-Credentials: true，实际 %q", hdr.Get("Access-Control-Allow-Credentials"))
	}
	for _, want := range []string{"Content-Type", "Authorization"} {
		if !strings.Contains(hdr.Get("Access-Control-Allow-Headers"), want) {
			t.Fatalf("Allow-Headers 缺少 %s：%q", want, hdr.Get("Access-Control-Allow-Headers"))
		}
	}
	for _, want := range []string{"GET", "POST", "OPTIONS"} {
		if !strings.Contains(hdr.Get("Access-Control-Allow-Methods"), want) {
			t.Fatalf("Allow-Methods 缺少 %s：%q", want, hdr.Get("Access-Control-Allow-Methods"))
		}
	}

	// 白名单外的 Origin 必须被拒；不带 Origin 的请求不受影响。
	if got := preflightMust(t, e.h, denied); got != "" {
		t.Fatalf("白名单外的 Origin 不应获得 ACAO，实际 %q", got)
	}
	// 末尾带斜杠的配置项已规范化，命中时不带斜杠回显。
	if got := preflightMust(t, e.h, "https://admin.example.com"); got != "https://admin.example.com" {
		t.Fatalf("带尾斜杠的配置项应正常命中，实际 %q", got)
	}

	// --- 实际请求：受理与否看业务，跨源头只在命中白名单时出现 ---
	cases := []struct {
		name   string
		path   string
		token  string
		expect int
	}{
		{"公开成功响应", "/api/health", "", http.StatusOK},
		{"未认证错误响应", "/api/licenses", "", http.StatusUnauthorized},
		{"管理端成功响应", "/api/licenses", e.adminToken(), http.StatusOK},
		{"404 响应", "/api/not-exist", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		req.Header.Set("Origin", allowed)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != tc.expect {
			t.Fatalf("%s：期望 HTTP %d，实际 %d", tc.name, tc.expect, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowed {
			t.Fatalf("%s：白名单命中应回显 %q，实际 %q", tc.name, allowed, got)
		}
	}

	// "*" 不是白名单，必须被忽略（否则等于重新放开全网）。
	e.srv.SetCORSOrigins("*")
	if got := preflightMust(t, e.h, allowed); got != "" {
		t.Fatalf("cors-origins 中的 * 应被忽略，实际仍回显 %q", got)
	}
}

// preflightMust 发一次预检并只关心回显的 Allow-Origin。
func preflightMust(t *testing.T, h http.Handler, origin string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodOptions, "/api/health", nil)
	req.Header.Set("Origin", origin)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("预检应 204，实际 %d", rec.Code)
	}
	return rec.Header().Get("Access-Control-Allow-Origin")
}

func TestLicenseStatusCalculation(t *testing.T) {
	e := newTestEnv(t)
	now := time.Now().Unix()
	activeID := e.issueFor("alice", "pro_bundle", "*")
	graceID := e.issueFor("bob", "pro_bundle", "*")
	expiredID := e.issueFor("carol", "enterprise", "*")
	revokedID := e.issueFor("dave", "enterprise", "*")
	frozenID := e.issueFor("erin", "pro_bundle", "*")
	bothID := e.issueFor("frank", "pro_bundle", "*")

	e.srv.store.mu.Lock()
	e.srv.store.Licenses[graceID].ExpiresAt = now - 2*86400   // 过期 2 天，仍在 7 天宽限期内
	e.srv.store.Licenses[expiredID].ExpiresAt = now - 8*86400 // 超过 7 天宽限期
	e.srv.store.Licenses[frozenID].Frozen = true
	e.srv.store.Licenses[bothID].Frozen = true
	e.srv.store.Licenses[bothID].Revoked = true
	e.srv.store.Revoked[bothID] = "先冻结后撤销"
	e.srv.store.save()
	e.srv.store.mu.Unlock()

	// revoked 通过管理 API 设置，覆盖真实路径。
	dataOf(t, e.do("POST", "/api/license/"+revokedID+"/revoke", map[string]any{"reason": "违规使用"}))

	resp := e.do("GET", "/api/licenses", nil)
	all := itemsOf(t, resp)
	if len(all) != 6 || dataOf(t, resp)["total"].(float64) != 6 {
		t.Fatalf("期望 6 条授权，实际 %d", len(all))
	}
	want := map[string]string{
		activeID:  "active",
		graceID:   "grace",
		expiredID: "expired",
		revokedID: "revoked",
		frozenID:  "frozen",
		bothID:    "frozen", // frozen 优先于 revoked
	}
	for id, status := range want {
		if it := itemByLicID(t, all, id); it["status"] != status {
			t.Fatalf("授权 %s 期望状态 %s，实际 %v", id, status, it["status"])
		}
	}
	// 字段完整性检查（以 active 项为例）。
	it := itemByLicID(t, all, activeID)
	if it["customer"] != "alice" || it["sku"] != "pro_bundle" || it["node_limit"].(float64) != 3 ||
		it["grace_days"].(float64) != 7 || it["machine_id"] != "*" || it["frozen"] != false ||
		it["revoked"] != false || it["active"] != false || it["status"] != "active" {
		t.Fatalf("授权视图字段异常：%v", it)
	}
	for _, key := range []string{"issued_at", "expires_at", "last_heartbeat_at", "plugins"} {
		if _, exists := it[key]; !exists {
			t.Fatalf("授权视图缺少字段 %s：%v", key, it)
		}
	}
	if len(it["plugins"].([]any)) != 4 {
		t.Fatalf("插件列表应随签发快照返回 4 项：%v", it["plugins"])
	}
	revIt := itemByLicID(t, all, revokedID)
	if revIt["revoked"] != true || revIt["revoke_reason"] != "违规使用" || revIt["status"] != "revoked" {
		t.Fatalf("撤销项应带 revoked/revoke_reason：%v", revIt)
	}

	// 过滤：status、sku、q（不区分大小写匹配 lic_id 或 customer）。
	graceItems := itemsOf(t, e.do("GET", "/api/licenses?status=grace", nil))
	if len(graceItems) != 1 || graceItems[0]["lic_id"] != graceID {
		t.Fatalf("status=grace 过滤异常：%v", graceItems)
	}
	frozenItems := itemsOf(t, e.do("GET", "/api/licenses?status=FROZEN", nil))
	if len(frozenItems) != 2 {
		t.Fatalf("status=frozen 过滤应命中 2 条（含冻结+撤销项），实际 %d", len(frozenItems))
	}
	entItems := itemsOf(t, e.do("GET", "/api/licenses?sku=enterprise&status=revoked", nil))
	if len(entItems) != 1 || entItems[0]["lic_id"] != revokedID {
		t.Fatalf("sku+status 组合过滤异常：%v", entItems)
	}
	qItems := itemsOf(t, e.do("GET", "/api/licenses?q=ALICE", nil))
	if len(qItems) != 1 || qItems[0]["lic_id"] != activeID {
		t.Fatalf("q 应按 customer 不区分大小写匹配：%v", qItems)
	}
	qID := itemsOf(t, e.do("GET", "/api/licenses?q="+strings.ToLower(graceID), nil))
	if len(qID) != 1 || qID[0]["lic_id"] != graceID {
		t.Fatalf("q 应按 lic_id 不区分大小写匹配：%v", qID)
	}
	if none := dataOf(t, e.do("GET", "/api/licenses?status=unknown", nil)); none["total"].(float64) != 0 {
		t.Fatalf("未知状态过滤应为空：%v", none)
	}
	// 权限：匿名 401，客户 403。
	if code, _ := e.doCodeToken("GET", "/api/licenses", nil, ""); code != http.StatusUnauthorized {
		t.Fatalf("匿名访问 /api/licenses 应 401，实际 %d", code)
	}
	tok := e.registerLogin("alice")
	if code, resp := e.doCodeToken("GET", "/api/licenses", nil, tok); code != http.StatusForbidden {
		t.Fatalf("客户访问 /api/licenses 应 403，实际 %d：%v", code, resp)
	}
}

func TestFreezeUnfreezeAndRevokeEndpoints(t *testing.T) {
	e := newTestEnv(t)
	licID := e.issueFor("alice", "pro_bundle", "*")
	const machine = "sha256:machine-f"

	// 冻结 → frozen；重复冻结幂等成功。
	frozen := dataOf(t, e.do("POST", "/api/license/"+licID+"/freeze", nil))
	if frozen["frozen"] != true || frozen["status"] != "frozen" || frozen["lic_id"] != licID {
		t.Fatalf("冻结结果异常：%v", frozen)
	}
	again := dataOf(t, e.do("POST", "/api/license/"+licID+"/freeze", nil))
	if again["frozen"] != true || again["status"] != "frozen" {
		t.Fatalf("重复冻结应幂等成功：%v", again)
	}
	// 冻结期间激活/离线激活被拒绝。
	if code, resp := e.doCodeToken("POST", "/api/license/activate", map[string]any{"lic_id": licID, "machine_id": machine, "install_id": "t-inst", "nonce": "n-freeze", "ts": time.Now().Unix()}, ""); code != http.StatusConflict || !strings.Contains(resp["message"].(string), "冻结") {
		t.Fatalf("冻结授权激活应 409 拒绝，实际 %d：%v", code, resp)
	}
	if code, resp := e.doCodeToken("POST", "/api/license/offline-activate", map[string]any{"lic_id": licID, "machine_id": machine, "install_id": "t-inst", "nonce": "n-freeze-off", "ts": time.Now().Unix()}, ""); code != http.StatusConflict || !strings.Contains(resp["message"].(string), "冻结") {
		t.Fatalf("冻结授权离线激活应 409 拒绝，实际 %d：%v", code, resp)
	}

	// 解冻 → 恢复 active；重复解冻幂等成功；随后可正常激活。
	unfrozen := dataOf(t, e.do("POST", "/api/license/"+licID+"/unfreeze", nil))
	if unfrozen["frozen"] != false || unfrozen["status"] != "active" {
		t.Fatalf("解冻结果异常：%v", unfrozen)
	}
	if again := dataOf(t, e.do("POST", "/api/license/"+licID+"/unfreeze", nil)); again["frozen"] != false || again["status"] != "active" {
		t.Fatalf("重复解冻应幂等成功：%v", again)
	}
	activated := dataOf(t, e.do("POST", "/api/license/activate", map[string]any{"lic_id": licID, "machine_id": machine, "install_id": "t-inst", "nonce": "n-unfreeze-act", "ts": time.Now().Unix()}))
	if activated["active"] != true {
		t.Fatalf("解冻后应可激活：%v", activated)
	}

	// 撤销（带原因）→ revoked，写入撤销列表，激活被拒，重复撤销幂等且保留首次原因。
	revoked := dataOf(t, e.do("POST", "/api/license/"+licID+"/revoke", map[string]any{"reason": "拒不整改"}))
	if revoked["revoked"] != true || revoked["status"] != "revoked" || revoked["revoke_reason"] != "拒不整改" || revoked["lic_id"] != licID {
		t.Fatalf("撤销结果异常：%v", revoked)
	}
	dup := dataOf(t, e.do("POST", "/api/license/"+licID+"/revoke", map[string]any{"reason": "新原因不应覆盖"}))
	if dup["revoked"] != true || dup["revoke_reason"] != "拒不整改" {
		t.Fatalf("重复撤销应幂等并保留首次原因：%v", dup)
	}
	list := dataOf(t, e.do("GET", "/api/license/revoke-list", nil))["revoked"].([]any)
	found := false
	for _, v := range list {
		if v.(string) == licID {
			found = true
		}
	}
	if !found {
		t.Fatalf("撤销列表缺少 %s：%v", licID, list)
	}
	if code, resp := e.doCodeToken("POST", "/api/license/activate", map[string]any{"lic_id": licID, "machine_id": machine, "install_id": "t-inst", "nonce": "n-revoked-act", "ts": time.Now().Unix()}, ""); code != http.StatusConflict || !strings.Contains(resp["message"].(string), "撤销") {
		t.Fatalf("撤销后激活应 409 拒绝，实际 %d：%v", code, resp)
	}
	// 落盘字段检查。
	e.srv.store.mu.RLock()
	rec := e.srv.store.Licenses[licID]
	okRev, okReason := rec.Revoked, rec.RevokeReason
	e.srv.store.mu.RUnlock()
	if !okRev || okReason != "拒不整改" {
		t.Fatalf("记录未持久化撤销字段：revoked=%t reason=%q", okRev, okReason)
	}
}

func TestNewAdminEndpointsRequireAdmin(t *testing.T) {
	e := newTestEnv(t)
	licID := e.issueFor("alice", "pro_bundle", "*")
	customerTok := e.registerLogin("plainuser")

	// 新增管理端接口清单：匿名必须 401，客户 token 必须 403，管理员不触发 401/403。
	cases := []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/api/licenses", nil},
		{"POST", "/api/license/" + licID + "/revoke", map[string]any{"reason": "x"}},
		{"POST", "/api/license/" + licID + "/freeze", nil},
		{"POST", "/api/license/" + licID + "/unfreeze", nil},
		{"POST", "/api/license/" + licID + "/renew", map[string]any{"days": 1}},
		{"GET", "/api/devices", nil},
		{"GET", "/api/orders", nil},
		{"GET", "/api/audit", nil},
		{"GET", "/api/admin/stats", nil},
	}
	for _, tc := range cases {
		code, resp := e.doCodeToken(tc.method, tc.path, tc.body, "")
		if code != http.StatusUnauthorized || resp["success"] != false {
			t.Fatalf("匿名 %s %s 应 401，实际 %d：%v", tc.method, tc.path, code, resp)
		}
		if msg, _ := resp["message"].(string); msg == "" {
			t.Fatalf("匿名 %s %s 应返回中文错误信息：%v", tc.method, tc.path, resp)
		}
		code, resp = e.doCodeToken(tc.method, tc.path, tc.body, customerTok)
		if code != http.StatusForbidden || resp["success"] != false {
			t.Fatalf("客户 %s %s 应 403，实际 %d：%v", tc.method, tc.path, code, resp)
		}
		if msg, _ := resp["message"].(string); !strings.Contains(msg, "管理员") {
			t.Fatalf("客户 %s %s 应提示需要管理员权限：%v", tc.method, tc.path, resp)
		}
	}
	// 管理端接口对管理员可用（未被上述拒绝影响，token 有效）。
	if code, resp := e.doCodeToken("GET", "/api/admin/stats", nil, e.adminToken()); code != http.StatusOK || resp["success"] != true {
		t.Fatalf("管理员访问 /api/admin/stats 应 200，实际 %d：%v", code, resp)
	}

	// 未知授权 404。
	for _, path := range []string{"/api/license/PRSM-NOT-EXIST/freeze", "/api/license/PRSM-NOT-EXIST/unfreeze"} {
		if code, resp := e.doCodeToken("POST", path, nil, e.adminToken()); code != http.StatusNotFound || resp["success"] != false {
			t.Fatalf("未知授权 %s 应 404，实际 %d：%v", path, code, resp)
		}
	}
	if code, resp := e.doCodeToken("POST", "/api/license/PRSM-NOT-EXIST/renew", map[string]any{"days": 5}, e.adminToken()); code != http.StatusNotFound || resp["success"] != false {
		t.Fatalf("未知授权续期应 404，实际 %d：%v", code, resp)
	}
	if code, resp := e.doCodeToken("POST", "/api/license/PRSM-NOT-EXIST/revoke", map[string]any{"reason": "x"}, e.adminToken()); code != http.StatusNotFound || resp["success"] != false {
		t.Fatalf("未知授权撤销应 404，实际 %d：%v", code, resp)
	}
	// 空请求体的撤销也允许，使用默认原因，并同步写入撤销表。
	emptyBodyID := e.issueFor("bob", "pro_bundle", "*")
	req := httptest.NewRequest(http.MethodPost, "/api/license/"+emptyBodyID+"/revoke", nil)
	req.Header.Set("Authorization", "Bearer "+e.adminToken())
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("空请求体撤销应使用默认原因成功，实际 %d：%s", rec.Code, rec.Body.String())
	}
	e.srv.store.mu.RLock()
	defReason := e.srv.store.Licenses[emptyBodyID].RevokeReason
	inMap := e.srv.store.Revoked[emptyBodyID] != ""
	e.srv.store.mu.RUnlock()
	if defReason == "" || !inMap {
		t.Fatalf("空请求体撤销应写入默认原因并同步撤销表：%q %t", defReason, inMap)
	}
	// 畸形请求体撤销应 400。
	badReq := httptest.NewRequest(http.MethodPost, "/api/license/"+licID+"/revoke", strings.NewReader("{not-json"))
	badReq.Header.Set("Authorization", "Bearer "+e.adminToken())
	badRec := httptest.NewRecorder()
	e.h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("畸形请求体撤销应 400，实际 %d", badRec.Code)
	}
}

func TestRenewLicenseSignature(t *testing.T) {
	e := newTestEnv(t)
	licID := e.issueFor("alice", "pro_bundle", "*")
	e.srv.store.mu.RLock()
	oldExpires := e.srv.store.Licenses[licID].ExpiresAt
	e.srv.store.mu.RUnlock()

	const days = 10
	renewed := dataOf(t, e.do("POST", "/api/license/"+licID+"/renew", map[string]any{"days": days}))
	if renewed["lic_id"] != licID {
		t.Fatalf("续期返回 lic_id 异常：%v", renewed)
	}
	// verifySigned 内部用公钥 + license.Verify 校验 payload/signature。
	p := e.verifySigned(renewed, "*")
	if p.LicID != licID || p.ExpiresAt != oldExpires+days*86400 || p.GraceDays != 7 || p.Customer != "alice" || p.SKU != "pro_bundle" {
		t.Fatalf("续期 Payload 异常：%+v，oldExpires=%d", p, oldExpires)
	}
	if p.NodeLimit != 3 || !license.PluginAllowed(p, "price-sync") || !license.PluginAllowed(p, "advanced-channel") {
		t.Fatalf("续期 Payload 应保留 SKU 节点上限与插件：%+v", p)
	}
	if renewed["expires_at"].(float64) != float64(oldExpires+days*86400) {
		t.Fatalf("续期返回 expires_at 异常：%v", renewed["expires_at"])
	}
	// 存储记录同步更新。
	e.srv.store.mu.RLock()
	stored := e.srv.store.Licenses[licID].ExpiresAt
	e.srv.store.mu.RUnlock()
	if stored != oldExpires+days*86400 {
		t.Fatalf("续期未写回记录：%d", stored)
	}

	// 已过期授权续期后恢复 active。
	expiredID := e.issueFor("bob", "enterprise", "*")
	e.srv.store.mu.Lock()
	e.srv.store.Licenses[expiredID].ExpiresAt = time.Now().Unix() - 20*86400
	e.srv.store.save()
	e.srv.store.mu.Unlock()
	if it := itemByLicID(t, itemsOf(t, e.do("GET", "/api/licenses?status=expired", nil)), expiredID); it["status"] != "expired" {
		t.Fatalf("预备的过期授权状态异常：%v", it)
	}
	renewed2 := dataOf(t, e.do("POST", "/api/license/"+expiredID+"/renew", map[string]any{"days": 30}))
	p2 := e.verifySigned(renewed2, "*")
	if p2.SKU != "enterprise" || p2.NodeLimit != 100 || p2.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("企业版续期 Payload 异常：%+v", p2)
	}
	if it := itemByLicID(t, itemsOf(t, e.do("GET", "/api/licenses?status=active", nil)), expiredID); it["status"] != "active" {
		t.Fatalf("续期后应恢复 active：%v", it)
	}

	// 参数校验：days<=0 / 非整数 / 超过上限 400。
	for _, badDays := range []any{0, -1, 3651, 1.5, "abc", nil} {
		code, resp := e.doCodeToken("POST", "/api/license/"+licID+"/renew", map[string]any{"days": badDays}, e.adminToken())
		if code != http.StatusBadRequest || resp["success"] != false {
			t.Fatalf("days=%v 应 400 拒绝，实际 %d：%v", badDays, code, resp)
		}
	}
}

func TestMeEndpointsScopedToCustomer(t *testing.T) {
	e := newTestEnv(t)
	aliceTok := e.registerLogin("alice")
	bobTok := e.registerLogin("bob")

	aliceLic1 := e.issueFor("alice", "pro_bundle", "*")
	aliceLic2 := e.issueFor("alice", "enterprise", "sha256:alice-box") // 签发即绑定机器码
	bobLic := e.issueFor("bob", "pro_bundle", "sha256:bob-box")
	_ = e.issueFor("alice", "pro_bundle", "*") // 未绑定，不计入设备
	// aliceLic1 通过在线激活绑定机器，也计入设备。
	dataOf(t, e.doToken("POST", "/api/license/activate", map[string]any{"lic_id": aliceLic1, "machine_id": "sha256:alice-laptop", "install_id": "t-inst", "nonce": "n-" + t.Name(), "ts": time.Now().Unix()}, ""))
	// 订单：alice 1 笔、bob 1 笔。
	dataOf(t, e.do("POST", "/api/orders", map[string]any{"customer": "alice", "sku": "pro_bundle"}))
	dataOf(t, e.do("POST", "/api/orders", map[string]any{"customer": "bob", "sku": "enterprise"}))

	// alice 只看到自己的 3 条授权。
	aliceItems := itemsOf(t, e.doToken("GET", "/api/me/licenses", nil, aliceTok))
	if len(aliceItems) != 3 {
		t.Fatalf("alice 应只看到自己的 3 条授权，实际 %d：%v", len(aliceItems), aliceItems)
	}
	for _, it := range aliceItems {
		if it["customer"] != "alice" {
			t.Fatalf("alice 的 /api/me/licenses 泄漏了他人授权：%v", it)
		}
	}
	// 与 /api/licenses 的 items 字段一致；bob 的授权不出现在 alice 的列表里。
	if it := itemByLicID(t, aliceItems, aliceLic2); it["sku"] != "enterprise" || it["node_limit"].(float64) != 100 {
		t.Fatalf("alice 企业版授权字段异常：%v", it)
	}
	for _, it := range aliceItems {
		if it["lic_id"] == bobLic {
			t.Fatalf("alice 列表不应包含 bob 的授权：%v", it)
		}
	}
	adminItems := itemsOf(t, e.do("GET", "/api/licenses", nil))
	if len(adminItems) != 4 {
		t.Fatalf("管理端应看到全部 4 条授权，实际 %d", len(adminItems))
	}
	for _, key := range []string{"lic_id", "customer", "sku", "node_limit", "machine_id", "issued_at", "expires_at", "grace_days", "plugins", "active", "frozen", "revoked", "last_heartbeat_at", "status"} {
		if _, exists := aliceItems[0][key]; !exists {
			t.Fatalf("/api/me/licenses 项缺少字段 %s：%v", key, aliceItems[0])
		}
		if _, exists := adminItems[0][key]; !exists {
			t.Fatalf("/api/licenses 项缺少字段 %s：%v", key, adminItems[0])
		}
	}
	// 可选过滤仍受 username 约束：alice 名下没有 frozen 授权。
	if got := itemsOf(t, e.doToken("GET", "/api/me/licenses?status=frozen", nil, aliceTok)); len(got) != 0 {
		t.Fatalf("alice 不应看到非本人的过滤结果：%v", got)
	}

	// alice 只看到自己的订单。
	aliceOrders := itemsOf(t, e.doToken("GET", "/api/me/orders", nil, aliceTok))
	if len(aliceOrders) != 1 || aliceOrders[0]["customer"] != "alice" {
		t.Fatalf("alice 订单范围异常：%v", aliceOrders)
	}
	bobOrders := itemsOf(t, e.doToken("GET", "/api/me/orders", nil, bobTok))
	if len(bobOrders) != 1 || bobOrders[0]["customer"] != "bob" {
		t.Fatalf("bob 订单范围异常：%v", bobOrders)
	}

	// alice 设备：aliceLic1（激活绑定）+ aliceLic2（签发即绑定）= 2；不包含 bob 与 "*"。
	aliceDevices := itemsOf(t, e.doToken("GET", "/api/me/devices", nil, aliceTok))
	if len(aliceDevices) != 2 {
		t.Fatalf("alice 应看到 2 台设备，实际 %d：%v", len(aliceDevices), aliceDevices)
	}
	for _, d := range aliceDevices {
		if d["customer"] != "alice" || d["machine_id"] == "*" || d["machine_id"] == "" {
			t.Fatalf("alice 设备项异常：%v", d)
		}
	}
	if d := itemByLicID(t, aliceDevices, aliceLic2); d["machine_id"] != "sha256:alice-box" || d["activated_at"].(float64) <= 0 || d["status"] != "active" {
		t.Fatalf("设备项字段异常：%v", d)
	}
	// 管理端设备：3 台（alice 2 + bob 1）。
	allDevices := itemsOf(t, e.do("GET", "/api/devices", nil))
	if len(allDevices) != 3 {
		t.Fatalf("管理端应看到 3 台设备，实际 %d：%v", len(allDevices), allDevices)
	}
	if d := itemByLicID(t, allDevices, bobLic); d["machine_id"] != "sha256:bob-box" || d["customer"] != "bob" {
		t.Fatalf("bob 设备项异常：%v", d)
	}

	// 用内部审计样本验证：未知授权动作与付款回调审计不向客户暴露；Detail 自由文本不返回。
	aliceOrderID := itemsOf(t, e.doToken("GET", "/api/me/orders", nil, aliceTok))[0]["order_id"].(string)
	e.srv.store.mu.Lock()
	e.srv.store.Audit = append(e.srv.store.Audit,
		AuditEntry{Time: time.Now().Unix(), Action: "license.admin.secret", Target: aliceLic1, Detail: "secret=must-not-leak"},
		AuditEntry{Time: time.Now().Unix(), Action: "pay.callback", Target: aliceOrderID, Detail: "raw callback payload"},
	)
	e.srv.store.mu.Unlock()

	// 用户事件仅包含能通过授权/订单记录证明归属的事件；自由文本中的用户名不作为归属凭据。
	aliceEvents := itemsOf(t, e.doToken("GET", "/api/me/events", nil, aliceTok))
	aliceLicenseIDs := make(map[string]bool)
	for _, item := range aliceItems {
		aliceLicenseIDs[item["lic_id"].(string)] = true
	}
	for _, event := range aliceEvents {
		if _, hasDetail := event["detail"]; hasDetail {
			t.Fatalf("客户事件不应暴露自由文本 detail：%v", event)
		}
		if event["action"] == "license.issue" {
			if _, owned := aliceLicenseIDs[event["target"].(string)]; !owned {
				t.Fatalf("alice 事件包含非本人授权：%v", event)
			}
		}
		if event["action"] == "order.create" {
			if event["target"] != aliceOrderID {
				t.Fatalf("alice 事件包含非本人订单：%v", event)
			}
		}
		if event["action"] == "license.admin.secret" || event["action"] == "pay.callback" {
			t.Fatalf("不在客户事件白名单内的动作不应返回：%v", event)
		}
	}
	bobEvents := itemsOf(t, e.doToken("GET", "/api/me/events", nil, bobTok))
	for _, event := range bobEvents {
		if event["action"] == "license.issue" && event["target"] != bobLic {
			t.Fatalf("bob 事件包含非本人授权：%v", event)
		}
	}
	adminTok := e.adminToken()
	adminEventsResp := e.doToken("GET", "/api/me/events", nil, adminTok)
	if got := itemsOf(t, adminEventsResp); len(got) != 0 || dataOf(t, adminEventsResp)["total"].(float64) != 0 {
		t.Fatalf("admin 的自助事件接口应返回真实空数组和 total=0：%v", adminEventsResp)
	}
	if code, _ := e.doCodeToken("GET", "/api/me/events", nil, ""); code != http.StatusUnauthorized {
		t.Fatalf("未认证事件请求应返回 401，实际 %d", code)
	}

	// /api/me/summary 数字。
	sum := dataOf(t, e.doToken("GET", "/api/me/summary", nil, aliceTok))
	if sum["licenses"].(float64) != 3 || sum["devices"].(float64) != 2 || sum["orders"].(float64) != 1 {
		t.Fatalf("alice summary 异常：%v", sum)
	}
	bobSum := dataOf(t, e.doToken("GET", "/api/me/summary", nil, bobTok))
	if bobSum["licenses"].(float64) != 1 || bobSum["devices"].(float64) != 1 || bobSum["orders"].(float64) != 1 {
		t.Fatalf("bob summary 异常：%v", bobSum)
	}
	// admin 调用 /api/me/* 也只看到 username == "admin" 名下的数据（当前为空），并非全量。
	if got := itemsOf(t, e.doToken("GET", "/api/me/licenses", nil, adminTok)); len(got) != 0 {
		t.Fatalf("admin 的 /api/me/licenses 应只返回 admin 名下数据（0 条），实际 %d", len(got))
	}
	if got := dataOf(t, e.doToken("GET", "/api/me/summary", nil, adminTok)); got["licenses"].(float64) != 0 || got["orders"].(float64) != 0 || got["devices"].(float64) != 0 {
		t.Fatalf("admin summary 应为空：%v", got)
	}
	// 匿名与无效 token 访问 /api/me/* 一律 401。
	for _, path := range []string{"/api/me/licenses", "/api/me/orders", "/api/me/devices", "/api/me/events", "/api/me/summary"} {
		if code, resp := e.doCodeToken("GET", path, nil, ""); code != http.StatusUnauthorized || resp["success"] != false {
			t.Fatalf("匿名访问 %s 应 401，实际 %d：%v", path, code, resp)
		}
		if code, _ := e.doCodeToken("GET", path, nil, "forged.token"); code != http.StatusUnauthorized {
			t.Fatalf("无效 token 访问 %s 应 401，实际 %d", path, code)
		}
	}
}

func TestAdminStats(t *testing.T) {
	e := newTestEnv(t)
	// 初始全 0。
	zero := dataOf(t, e.do("GET", "/api/admin/stats", nil))
	for _, key := range []string{"licenses_total", "active", "grace", "expired", "revoked", "frozen", "orders_today", "issued_today", "devices_total"} {
		if v, exists := zero[key]; !exists || v.(float64) != 0 {
			t.Fatalf("初始统计 %s 应为 0：%v", key, zero)
		}
	}

	now := time.Now().Unix()
	activeID := e.issueFor("a1", "pro_bundle", "*")
	graceID := e.issueFor("a2", "pro_bundle", "*")
	expiredID := e.issueFor("a3", "pro_bundle", "*")
	revokedID := e.issueFor("a4", "pro_bundle", "*")
	frozenID := e.issueFor("a5", "pro_bundle", "*")
	oldID := e.issueFor("a6", "pro_bundle", "*") // 昨日签发且已过期，验证 issued_today 边界

	e.srv.store.mu.Lock()
	e.srv.store.Licenses[graceID].ExpiresAt = now - 86400
	e.srv.store.Licenses[expiredID].ExpiresAt = now - 10*86400
	e.srv.store.Licenses[frozenID].Frozen = true
	e.srv.store.Licenses[oldID].IssuedAt = now - 86400
	e.srv.store.Licenses[oldID].ExpiresAt = now - 9*86400
	e.srv.store.save()
	e.srv.store.mu.Unlock()
	dataOf(t, e.do("POST", "/api/license/"+revokedID+"/revoke", map[string]any{"reason": "统计测试"}))
	// active 授权绑定设备。
	dataOf(t, e.do("POST", "/api/license/activate", map[string]any{"lic_id": activeID, "machine_id": "sha256:stat-box", "install_id": "t-inst", "nonce": "n-" + t.Name(), "ts": time.Now().Unix()}))

	// 今日订单 1 笔 + 昨日订单 1 笔（直接写入存储模拟历史数据）。
	dataOf(t, e.do("POST", "/api/orders", map[string]any{"customer": "a1", "sku": "pro_bundle"}))
	e.srv.store.mu.Lock()
	e.srv.store.Orders["ORD-OLD-0001"] = &Order{OrderID: "ORD-OLD-0001", Customer: "a2", SKU: "pro_bundle", Amount: 39, Paid: true, CreatedAt: now - 86400}
	e.srv.store.save()
	e.srv.store.mu.Unlock()

	stats := dataOf(t, e.do("GET", "/api/admin/stats", nil))
	want := map[string]float64{
		"licenses_total": 6,
		"active":         1,
		"grace":          1,
		"expired":        2, // expiredID + oldID
		"revoked":        1,
		"frozen":         1,
		"orders_today":   1,
		"issued_today":   5, // 6 条中 oldID 为昨日签发
		"devices_total":  1,
	}
	for key, w := range want {
		if stats[key].(float64) != w {
			t.Fatalf("统计 %s 期望 %v，实际 %v（全部：%v）", key, w, stats[key], stats)
		}
	}
	// 五个状态桶互斥且之和等于 licenses_total。
	buckets := stats["active"].(float64) + stats["grace"].(float64) + stats["expired"].(float64) + stats["revoked"].(float64) + stats["frozen"].(float64)
	if buckets != stats["licenses_total"].(float64) {
		t.Fatalf("状态桶之和 %v 应等于 licenses_total %v", buckets, stats["licenses_total"])
	}
	// /api/orders 返回全部 2 笔且 created_at 倒序：今日订单在前，昨日订单在后。
	orders := itemsOf(t, e.do("GET", "/api/orders", nil))
	if len(orders) != 2 || orders[1]["order_id"] != "ORD-OLD-0001" {
		t.Fatalf("订单列表应按 created_at 倒序包含历史订单：%v", orders)
	}
	if oid, _ := orders[0]["order_id"].(string); !strings.HasPrefix(oid, "ORD-") || oid == "ORD-OLD-0001" {
		t.Fatalf("订单列表首项应为今日新订单：%v", orders[0])
	}
	// /api/devices 只含已绑定机器码的授权。
	devices := itemsOf(t, e.do("GET", "/api/devices", nil))
	if len(devices) != 1 || devices[0]["lic_id"] != activeID || devices[0]["machine_id"] != "sha256:stat-box" {
		t.Fatalf("设备列表异常：%v", devices)
	}
}

func TestAuditEndpointOrdering(t *testing.T) {
	e := newTestEnv(t)
	// 初始应只有默认管理员创建的审计。
	initResp := e.do("GET", "/api/audit", nil)
	initItems := itemsOf(t, initResp)
	if len(initItems) != 1 || initItems[0]["action"] != "account.seed_admin" {
		t.Fatalf("初始审计应只有 account.seed_admin：%v", initItems)
	}
	if dataOf(t, initResp)["total"].(float64) != 1 {
		t.Fatalf("初始审计 total 应为 1：%v", initResp)
	}

	// 产生真实审计：签发 → 冻结 → 解冻 → 撤销 → 建单。
	_ = e.issueFor("audit-user", "pro_bundle", "*")
	lic2 := e.issueFor("audit-user", "pro_bundle", "*")
	dataOf(t, e.do("POST", "/api/license/"+lic2+"/freeze", nil))
	dataOf(t, e.do("POST", "/api/license/"+lic2+"/unfreeze", nil))
	dataOf(t, e.do("POST", "/api/license/"+lic2+"/revoke", map[string]any{"reason": "审计测试"}))
	dataOf(t, e.do("POST", "/api/orders", map[string]any{"customer": "audit-user", "sku": "pro_bundle"}))

	// 注入乱序时间戳的审计，验证按 time 倒序而非写入顺序。
	base := time.Now().Unix() - 500
	e.srv.store.mu.Lock()
	e.srv.store.Audit = append(e.srv.store.Audit,
		AuditEntry{Time: base + 30, Action: "test.t30", Target: "t30", Detail: "三"},
		AuditEntry{Time: base + 10, Action: "test.t10", Target: "t10", Detail: "一"},
		AuditEntry{Time: base + 20, Action: "test.t20", Target: "t20", Detail: "二"},
	)
	expectedTotal := len(e.srv.store.Audit)
	e.srv.store.mu.Unlock()

	resp := e.do("GET", "/api/audit", nil)
	items := itemsOf(t, resp)
	if data := dataOf(t, resp); data["total"].(float64) != float64(expectedTotal) {
		t.Fatalf("审计 total 应为 %d，实际 %v", expectedTotal, data["total"])
	}
	if len(items) != expectedTotal {
		t.Fatalf("审计条数应为 %d，实际 %d", expectedTotal, len(items))
	}
	// 全程按 time 非递增。
	for i := 1; i < len(items); i++ {
		prev, cur := items[i-1]["time"].(float64), items[i]["time"].(float64)
		if prev < cur {
			t.Fatalf("审计未按 time 倒序：第 %d 条 %v 早于后一条 %v", i, prev, cur)
		}
	}
	// 注入的三条按时间倒序相邻排列：t30 → t20 → t10。
	pos := map[string]int{}
	for i, it := range items {
		if act, ok := it["action"].(string); ok && strings.HasPrefix(act, "test.") {
			pos[act] = i
		}
	}
	if pos["test.t20"] != pos["test.t30"]+1 || pos["test.t10"] != pos["test.t20"]+1 {
		t.Fatalf("注入审计应按时间倒序排列：%v", pos)
	}
	// 真实撤销审计存在且 target 指向 lic_id。
	revokeIdx := -1
	for i, it := range items {
		if it["action"] == "license.revoke" && it["target"] == lic2 {
			revokeIdx = i
		}
	}
	if revokeIdx < 0 {
		t.Fatalf("审计缺少 license.revoke %s：%v", lic2, items)
	}
	// 同一秒内后写入者在前：撤销晚于解冻写入，若同一秒则撤销索引应小于解冻索引。
	unfreezeIdx := -1
	freezeIdx := -1
	for i, it := range items {
		if it["action"] == "license.unfreeze" {
			unfreezeIdx = i
		}
		if it["action"] == "license.freeze" {
			freezeIdx = i
		}
	}
	if unfreezeIdx < 0 || freezeIdx < 0 {
		t.Fatalf("审计缺少 freeze/unfreeze 记录")
	}
	if items[revokeIdx]["time"] == items[unfreezeIdx]["time"] && revokeIdx > unfreezeIdx {
		t.Fatalf("同秒审计应后写入在前：revoke@%d 应在 unfreeze@%d 之前", revokeIdx, unfreezeIdx)
	}
	if items[unfreezeIdx]["time"] == items[freezeIdx]["time"] && unfreezeIdx > freezeIdx {
		t.Fatalf("同秒审计应后写入在前：unfreeze@%d 应在 freeze@%d 之前", unfreezeIdx, freezeIdx)
	}

	// 最多返回 200 条；total 为存储总数。直接追加 260 条模拟超过上限的历史审计。
	e.srv.store.mu.Lock()
	for i := 0; i < 260; i++ {
		e.srv.store.Audit = append(e.srv.store.Audit, AuditEntry{Time: base - 1000 + int64(i), Action: "test.spam", Target: "spam", Detail: "批量"})
	}
	fullTotal := len(e.srv.store.Audit)
	e.srv.store.mu.Unlock()
	big := e.do("GET", "/api/audit", nil)
	bigItems := itemsOf(t, big)
	if len(bigItems) != 200 {
		t.Fatalf("审计应最多返回 200 条，实际 %d", len(bigItems))
	}
	if bigData := dataOf(t, big); bigData["total"].(float64) != float64(fullTotal) {
		t.Fatalf("审计 total 应为存储总数 %d，实际 %v", fullTotal, bigData["total"])
	}
	for i := 1; i < len(bigItems); i++ {
		if bigItems[i-1]["time"].(float64) < bigItems[i]["time"].(float64) {
			t.Fatalf("截断后审计未保持 time 倒序：第 %d 条", i)
		}
	}
}

func TestStoreLegacyCompat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.json")
	// 旧版数据：LicenseRecord 无 frozen/revoked/revoke_reason 字段，撤销只存在于 revoked 表中。
	now := time.Now().Unix()
	legacy := map[string]any{
		"licenses": map[string]any{
			"PRSM-OLD-0001-0002-0003": map[string]any{
				"lic_id": "PRSM-OLD-0001-0002-0003", "customer": "legacy-user", "sku": "pro_bundle",
				"machine_id": "sha256:legacy-box", "issued_at": now - 100, "expires_at": now + 86400*20,
				"plugins": []string{"advanced-channel"}, "active": true, "last_heartbeat_at": 0,
			},
			"PRSM-OLD-0004-0005-0006": map[string]any{
				"lic_id": "PRSM-OLD-0004-0005-0006", "customer": "legacy-user2", "sku": "pro_bundle",
				"machine_id": "*", "issued_at": now - 100, "expires_at": now + 86400*20,
				"plugins": []string{}, "active": false, "last_heartbeat_at": 0,
			},
		},
		"revoked":        map[string]string{"PRSM-OLD-0001-0002-0003": "历史撤销原因"},
		"session_secret": "fixed-secret-for-test",
	}
	b, _ := json.Marshal(legacy)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatalf("写入旧版数据失败：%v", err)
	}
	st, err := NewStore(path)
	if err != nil {
		t.Fatalf("加载旧版数据失败：%v", err)
	}
	// 撤销以 map 为权威：回填到记录。
	rev := st.Licenses["PRSM-OLD-0001-0002-0003"]
	if rev == nil || !rev.Revoked || rev.RevokeReason != "历史撤销原因" || rev.Frozen {
		t.Fatalf("旧数据撤销状态未回填：%+v", rev)
	}
	norm := st.Licenses["PRSM-OLD-0004-0005-0006"]
	if norm == nil || norm.Revoked || norm.Frozen || norm.RevokeReason != "" {
		t.Fatalf("旧数据正常授权字段异常：%+v", norm)
	}
	if st.SessionSecret != "fixed-secret-for-test" {
		t.Fatalf("旧数据 session_secret 应保留：%q", st.SessionSecret)
	}
	// 兼容后应自动落盘回填结果。
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取回写数据失败：%v", err)
	}
	var saved struct {
		Licenses map[string]map[string]any `json:"licenses"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("解析回写数据失败：%v", err)
	}
	r1 := saved.Licenses["PRSM-OLD-0001-0002-0003"]
	if r1["revoked"] != true || r1["revoke_reason"] != "历史撤销原因" {
		t.Fatalf("回填结果未落盘：%v", r1)
	}
	r2 := saved.Licenses["PRSM-OLD-0004-0005-0006"]
	if r2["frozen"] != false || r2["revoked"] != false {
		t.Fatalf("正常授权应显式落盘 frozen=false/revoked=false：%v", r2)
	}
	// 挂载临时密钥的 Server，验证状态计算与激活拒绝。
	signer, pub, err := license.GenerateKey("legacy-k1")
	if err != nil {
		t.Fatalf("生成测试密钥失败：%v", err)
	}
	e := &testEnv{t: t, srv: NewServer(st, signer, pub), pub: pub, kid: "legacy-k1"}
	e.h = e.srv.Handler()
	items := itemsOf(t, e.do("GET", "/api/licenses", nil))
	if len(items) != 2 {
		t.Fatalf("旧数据授权数应为 2，实际 %d", len(items))
	}
	itRev := itemByLicID(t, items, "PRSM-OLD-0001-0002-0003")
	if itRev["status"] != "revoked" || itRev["revoked"] != true || itRev["revoke_reason"] != "历史撤销原因" {
		t.Fatalf("旧数据撤销项状态异常：%v", itRev)
	}
	itNorm := itemByLicID(t, items, "PRSM-OLD-0004-0005-0006")
	if itNorm["status"] != "active" || itNorm["revoked"] != false || itNorm["frozen"] != false {
		t.Fatalf("旧数据正常项状态异常：%v", itNorm)
	}
	code, resp := e.doCodeToken("POST", "/api/license/activate", map[string]any{
		"lic_id": "PRSM-OLD-0001-0002-0003", "machine_id": "sha256:legacy-box",
		"install_id": "t-inst", "nonce": "n-legacy", "ts": time.Now().Unix(),
	}, "")
	if code != http.StatusConflict || !strings.Contains(resp["message"].(string), "撤销") {
		t.Fatalf("旧数据撤销授权应拒绝激活，实际 %d：%v", code, resp)
	}
}
