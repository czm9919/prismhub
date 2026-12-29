package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prismhub/license"
)

type testEnv struct {
	t   *testing.T
	srv *Server
	h   http.Handler
	pub ed25519.PublicKey
	kid string
}

// newTestEnv 在临时目录生成独立密钥与 JSON 存储，不依赖外部文件。
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	const kid = "test-k1"
	signer, pub, err := license.GenerateKey(kid)
	if err != nil {
		t.Fatalf("生成测试密钥失败：%v", err)
	}
	st, err := NewStore(filepath.Join(t.TempDir(), "authcenter.json"))
	if err != nil {
		t.Fatalf("初始化测试存储失败：%v", err)
	}
	srv := NewServer(st, signer, pub)
	return &testEnv{t: t, srv: srv, h: srv.Handler(), pub: pub, kid: kid}
}

// adminToken 直接为默认管理员签发 token，供既有匿名用例在新增鉴权下继续通过。
func (e *testEnv) adminToken() string {
	e.t.Helper()
	e.srv.store.mu.RLock()
	var target *Account
	for _, a := range e.srv.store.Accounts {
		if a != nil && a.Role == "admin" && a.Status == "active" {
			cp := *a
			target = &cp
			break
		}
	}
	secret := e.srv.sessionSecret()
	e.srv.store.mu.RUnlock()
	if target == nil {
		e.t.Fatalf("未找到默认管理员账号")
	}
	return newToken(target, secret)
}

// doCodeToken 发起请求并同时返回 HTTP 状态码，用于验证 401/403 边界。
func (e *testEnv) doCodeToken(method, path string, body any, token string) (int, map[string]any) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("编码请求失败：%v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		e.t.Fatalf("解析响应失败（HTTP %d，响应 %s）：%v", rec.Code, rec.Body.String(), err)
	}
	return rec.Code, resp
}

func (e *testEnv) doToken(method, path string, body any, token string) map[string]any {
	e.t.Helper()
	_, resp := e.doCodeToken(method, path, body, token)
	return resp
}

// do 为既有 5 个用例自动附加管理员 token，保持原调用方式不变。
func (e *testEnv) do(method, path string, body any) map[string]any {
	e.t.Helper()
	return e.doToken(method, path, body, e.adminToken())
}

func dataOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if resp["success"] != true {
		t.Fatalf("期望 success=true，实际响应：%v", resp)
	}
	data, ok := resp["data"].(map[string]any)
	if !ok {
		t.Fatalf("期望 data 为对象，实际响应：%v", resp)
	}
	return data
}

// verifySigned 用服务端公钥按 License v1 规范验证返回的 payload 与 signature。
func (e *testEnv) verifySigned(data map[string]any, machineID string) *license.Payload {
	e.t.Helper()
	payloadBytes, err := json.Marshal(data["payload"])
	if err != nil {
		e.t.Fatalf("编码 payload 失败：%v", err)
	}
	var p license.Payload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		e.t.Fatalf("解析 payload 失败：%v", err)
	}
	sigStr, _ := data["signature"].(string)
	sig, err := base64.StdEncoding.DecodeString(sigStr)
	if err != nil {
		e.t.Fatalf("解码签名失败：%v", err)
	}
	ring := license.KeyRing{e.kid: e.pub}
	if err := license.Verify(&p, sig, ring, machineID, time.Now()); err != nil {
		e.t.Fatalf("License v1 验签失败：%v", err)
	}
	if p.KID != e.kid {
		e.t.Fatalf("签名 kid 不匹配：%s", p.KID)
	}
	return &p
}

func TestPublicEndpoints(t *testing.T) {
	e := newTestEnv(t)
	health := dataOf(t, e.do("GET", "/api/health", nil))
	if health["status"] != "ok" {
		t.Fatalf("健康检查异常：%v", health)
	}
	pub := dataOf(t, e.do("GET", "/public-key", nil))
	if pub["kid"] != e.kid {
		t.Fatalf("公钥 kid 不匹配：%v", pub)
	}
	raw, err := base64.StdEncoding.DecodeString(pub["public_key"].(string))
	if err != nil || !bytes.Equal(raw, e.pub) {
		t.Fatalf("公钥内容不匹配：%v %v", pub, err)
	}
	skus := dataOf(t, e.do("GET", "/api/skus", nil))["skus"].([]any)
	if len(skus) != 2 {
		t.Fatalf("期望 2 个 SKU，实际 %d", len(skus))
	}
	plugins := dataOf(t, e.do("GET", "/api/plugins/list?sku=pro_bundle", nil))["plugins"].([]any)
	if len(plugins) != 2 {
		t.Fatalf("期望 pro_bundle 有 2 个插件包，实际 %d", len(plugins))
	}
	badResp := e.do("GET", "/api/plugins/list?sku=unknown", nil)
	if badResp["success"] != false || !strings.Contains(badResp["message"].(string), "SKU 不存在") {
		t.Fatalf("期望中文 SKU 错误，实际：%v", badResp)
	}
}

func TestIssueActivateAndHeartbeat(t *testing.T) {
	e := newTestEnv(t)
	const machine = "sha256:machine-a"
	issued := dataOf(t, e.do("POST", "/api/license/issue", map[string]any{
		"customer":   "alice",
		"sku":        "pro_bundle",
		"machine_id": "*",
	}))
	licID := issued["lic_id"].(string)
	p := e.verifySigned(issued, machine)
	if p.LicID != licID || p.Customer != "alice" || p.SKU != "pro_bundle" || !license.PluginAllowed(p, "advanced-channel") {
		t.Fatalf("签发 Payload 字段异常：%+v", p)
	}

	activated := dataOf(t, e.do("POST", "/api/license/activate", map[string]any{
		"lic_id":     licID,
		"machine_id": machine,
		"install_id": "t-inst", "nonce": "n-act", "ts": time.Now().Unix(),
	}))
	p = e.verifySigned(activated, machine)
	if p.MachineID != machine || activated["active"] != true {
		t.Fatalf("激活结果异常：%+v", activated)
	}

	wrong := e.do("POST", "/api/license/activate", map[string]any{
		"lic_id":     licID,
		"machine_id": "sha256:other",
		"install_id": "t-inst", "nonce": "n-wrong-machine", "ts": time.Now().Unix(),
	})
	if wrong["success"] != false || !strings.Contains(wrong["message"].(string), "机器码") {
		t.Fatalf("期望机器码不匹配被拒，实际：%v", wrong)
	}

	hb := dataOf(t, e.do("POST", "/api/license/heartbeat", map[string]any{
		"lic_id":     licID,
		"machine_id": machine,
		"install_id": "t-inst", "nonce": "n-hb", "ts": time.Now().Unix(),
	}))
	if hb["revoked"] != false || hb["heartbeat_at"].(float64) <= 0 {
		t.Fatalf("心跳结果异常：%v", hb)
	}
	renewal := hb["renewal"].(map[string]any)
	if renewal["sku"] != "pro_bundle" || renewal["days_remaining"].(float64) < 0 {
		t.Fatalf("续期信息异常：%v", renewal)
	}
}

func TestRevokeBlocksActivateAndAppearsInList(t *testing.T) {
	e := newTestEnv(t)
	issued := dataOf(t, e.do("POST", "/api/license/issue", map[string]any{
		"customer": "bob", "sku": "enterprise", "machine_id": "*",
	}))
	licID := issued["lic_id"].(string)

	e.srv.store.mu.Lock()
	e.srv.store.Revoked[licID] = "测试撤销"
	e.srv.store.save()
	e.srv.store.mu.Unlock()

	activate := e.do("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "sha256:machine-b",
		"install_id": "t-inst", "nonce": "n-act-revoked", "ts": time.Now().Unix(),
	})
	if activate["success"] != false || !strings.Contains(activate["message"].(string), "撤销") {
		t.Fatalf("期望撤销授权拒绝激活，实际：%v", activate)
	}
	offline := e.do("POST", "/api/license/offline-activate", map[string]any{
		"lic_id": licID, "machine_id": "sha256:machine-b",
		"install_id": "t-inst", "nonce": "n-off-revoked", "ts": time.Now().Unix(),
	})
	if offline["success"] != false || !strings.Contains(offline["message"].(string), "撤销") {
		t.Fatalf("期望撤销授权拒绝离线激活，实际：%v", offline)
	}
	hb := dataOf(t, e.do("POST", "/api/license/heartbeat", map[string]any{
		"lic_id": licID, "machine_id": "sha256:machine-b",
		"install_id": "t-inst", "nonce": "n-hb-revoked", "ts": time.Now().Unix(),
	}))
	if hb["revoked"] != true {
		t.Fatalf("心跳应上报已撤销：%v", hb)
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
}

func TestOfflineActivateSignature(t *testing.T) {
	e := newTestEnv(t)
	const offlineMachine = "sha256:offline-box"
	issued := dataOf(t, e.do("POST", "/api/license/issue", map[string]any{
		"customer": "carol", "sku": "pro_bundle", "machine_id": "*",
	}))
	licID := issued["lic_id"].(string)
	offline := dataOf(t, e.do("POST", "/api/license/offline-activate", map[string]any{
		"lic_id": licID, "machine_id": offlineMachine,
		"install_id": "t-inst", "nonce": "n-off-sig", "ts": time.Now().Unix(),
	}))
	p := e.verifySigned(offline, offlineMachine)
	if p.LicID != licID || p.MachineID != offlineMachine || !license.PluginAllowed(p, "guard-audit") {
		t.Fatalf("离线激活 Payload 异常：%+v", p)
	}
	// 离线激活不应修改服务端绑定状态，后续仍可绑定其它机器。
	activated := dataOf(t, e.do("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "sha256:online-box",
		"install_id": "t-inst", "nonce": "n-online-box", "ts": time.Now().Unix(),
	}))
	e.verifySigned(activated, "sha256:online-box")
}

func TestPayCallbackIdempotent(t *testing.T) {
	e := newTestEnv(t)
	order := dataOf(t, e.do("POST", "/api/orders", map[string]any{
		"customer": "dave", "sku": "pro_bundle",
	}))
	orderID := order["order_id"].(string)
	if order["paid"] != false || order["amount"].(float64) != 39 {
		t.Fatalf("创建订单结果异常：%v", order)
	}

	cbReq := map[string]any{"order_id": orderID, "sku": "pro_bundle", "customer": "dave"}
	first := dataOf(t, e.do("POST", "/api/pay/callback", cbReq))
	if first["paid"] != true || first["idempotent"] != false || first["lic_id"] == "" {
		t.Fatalf("首次支付回调结果异常：%v", first)
	}
	e.verifySigned(first, "*")
	licID := first["lic_id"].(string)

	second := dataOf(t, e.do("POST", "/api/pay/callback", cbReq))
	if second["paid"] != true || second["idempotent"] != true || second["lic_id"] != licID {
		t.Fatalf("重复支付回调应幂等：%v", second)
	}

	e.srv.store.mu.RLock()
	count := len(e.srv.store.Licenses)
	paid := e.srv.store.Orders[orderID].Paid
	e.srv.store.mu.RUnlock()
	if count != 1 || !paid {
		t.Fatalf("幂等失败：授权数=%d，订单已支付=%t", count, paid)
	}
}

func TestAdminLogin(t *testing.T) {
	e := newTestEnv(t)
	resp := e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "admin", "password": "admin123",
	}, "")
	data := dataOf(t, resp)
	if data["role"] != "admin" || data["username"] != "admin" {
		t.Fatalf("默认管理员登录响应异常：%v", data)
	}
	token, ok := data["token"].(string)
	if !ok || token == "" {
		t.Fatalf("登录未返回 token：%v", data)
	}
	c, err := parseToken(token, e.srv.sessionSecret())
	if err != nil || c.Role != "admin" || c.AccountID == "" {
		t.Fatalf("token 解析异常：%v %v", c, err)
	}
	me := dataOf(t, e.doToken("GET", "/api/auth/me", nil, token))
	if me["username"] != "admin" || me["role"] != "admin" {
		t.Fatalf("/api/auth/me 响应异常：%v", me)
	}
	wrong := e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "admin", "password": "wrong-password",
	}, "")
	if wrong["success"] != false {
		t.Fatalf("错误密码应被拒绝，实际：%v", wrong)
	}
}

func TestCustomerRegisterAndLogin(t *testing.T) {
	e := newTestEnv(t)
	created := dataOf(t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "customer1", "password": "secret123",
	}, ""))
	if created["role"] != "customer" || created["username"] != "customer1" {
		t.Fatalf("注册响应异常：%v", created)
	}
	// 请求中伪造 role=admin 也必须降级为 customer。
	forged := dataOf(t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "customer2", "password": "secret123", "role": "admin",
	}, ""))
	if forged["role"] != "customer" {
		t.Fatalf("注册不得开放 admin：%v", forged)
	}
	dup := e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "customer1", "password": "secret123",
	}, "")
	if dup["success"] != false || !strings.Contains(dup["message"].(string), "已存在") {
		t.Fatalf("重复注册应被拒绝，实际：%v", dup)
	}
	login := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "customer1", "password": "secret123",
	}, ""))
	if login["role"] != "customer" || login["username"] != "customer1" {
		t.Fatalf("客户登录响应异常：%v", login)
	}
	me := dataOf(t, e.doToken("GET", "/api/auth/me", nil, login["token"].(string)))
	if me["role"] != "customer" {
		t.Fatalf("客户 /api/auth/me 响应异常：%v", me)
	}
	code, accounts := e.doCodeToken("GET", "/api/admin/accounts", nil, login["token"].(string))
	if code != http.StatusForbidden {
		t.Fatalf("客户访问账号列表应 403，实际 %d：%v", code, accounts)
	}
}

func TestCustomerCannotIssueLicense(t *testing.T) {
	e := newTestEnv(t)
	dataOf(t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "cust", "password": "secret123",
	}, ""))
	login := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "cust", "password": "secret123",
	}, ""))
	token := login["token"].(string)
	body := map[string]any{"customer": "cust", "sku": "pro_bundle", "machine_id": "*"}
	code, resp := e.doCodeToken("POST", "/api/license/issue", body, token)
	if code != http.StatusForbidden || resp["success"] != false || !strings.Contains(resp["message"].(string), "管理员") {
		t.Fatalf("客户签发授权应 403 拒绝，实际 %d：%v", code, resp)
	}
	anonCode, anon := e.doCodeToken("POST", "/api/license/issue", body, "")
	if anonCode != http.StatusUnauthorized || anon["success"] != false {
		t.Fatalf("匿名签发授权应 401 拒绝，实际 %d：%v", anonCode, anon)
	}
	// 网关侧接口保持匿名可用。
	public := dataOf(t, e.doToken("GET", "/api/license/revoke-list", nil, ""))
	if public["count"] == nil {
		t.Fatalf("匿名撤销列表应可用：%v", public)
	}
}

func TestInvalidTokenRejected(t *testing.T) {
	e := newTestEnv(t)
	for _, token := range []string{"not-a-token", "aaa.bbb", "x.y"} {
		code, resp := e.doCodeToken("GET", "/api/auth/me", nil, token)
		if code != http.StatusUnauthorized || resp["success"] != false {
			t.Fatalf("无效 token %q 应 401 拒绝，实际 %d：%v", token, code, resp)
		}
	}
	// 篡改签名必须被 HMAC 校验拦下。
	valid := e.adminToken()
	parts := strings.Split(valid, ".")
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte("forged-signature"))
	code, resp := e.doCodeToken("GET", "/api/auth/me", nil, strings.Join(parts, "."))
	if code != http.StatusUnauthorized || resp["success"] != false {
		t.Fatalf("篡改签名应 401 拒绝，实际 %d：%v", code, resp)
	}
	// 账号被禁用后，其此前签发的 token 立即失效。
	reg := dataOf(t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "banned", "password": "secret123",
	}, ""))
	login := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "banned", "password": "secret123",
	}, ""))
	bannedToken := login["token"].(string)
	code, disabled := e.doCodeToken("POST", "/api/admin/accounts/"+reg["id"].(string)+"/disable", nil, e.adminToken())
	if code != http.StatusOK || disabled["success"] != true {
		t.Fatalf("管理员禁用账号失败，实际 %d：%v", code, disabled)
	}
	code, resp = e.doCodeToken("GET", "/api/auth/me", nil, bannedToken)
	if code != http.StatusUnauthorized || resp["success"] != false {
		t.Fatalf("被禁用账号 token 应 401 拒绝，实际 %d：%v", code, resp)
	}
}
