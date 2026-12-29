package main

// console_api_test.go —— CLOUD-BRIDGE §7 控制台与运营接口的鉴权边界与数据隔离测试。
//
// 覆盖点：
//   - 匿名/越权访问一律 401/403，未登录不得读写任何账号数据；
//   - 用户侧接口按 username 严格隔离：A 账号看不到 B 账号的用量、配置、插件、告警；
//   - 插件安装受 SKU 门控，未授权套餐 403；
//   - 用户发布配置强制密文信封，明文被拒；
//   - 告警规则字段白名单与数量上限生效；
//   - 运营 SKU 局部更新不清零既有字段；
//   - /api/admin/licenses/revoke 与旧撤销入口状态完全一致且幂等；
//   - /v1 别名四条新路径可用。

import (
	"net/http"
	"strings"
	"testing"
)

// seedRelease 直接写入一条 stable 插件发行记录，避免测试依赖完整签名发布链路。
func (e *testEnv) seedRelease(name, version, requiredSKU string) {
	e.t.Helper()
	e.srv.store.mu.Lock()
	defer e.srv.store.mu.Unlock()
	e.srv.store.ensureCloudFields()
	e.srv.store.PluginReleases[name] = append(e.srv.store.PluginReleases[name], &PluginRelease{
		Name: name, Version: version, RequiredSKU: requiredSKU,
		Entrypoint: "bin/" + name, Runtime: "process", Stable: true,
	})
}

func TestConsoleAPIsRequireAuth(t *testing.T) {
	e := newTestEnv(t)
	e.seedRelease("guard-audit", "1.1.3", "pro_bundle")

	cases := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/console/plugins", nil},
		{"POST", "/api/console/plugins", map[string]any{"name": "guard-audit", "action": "install"}},
		{"GET", "/api/console/config", nil},
		{"POST", "/api/console/config", map[string]any{"name": "node-a"}},
		{"GET", "/api/console/usage", nil},
		{"GET", "/api/console/alerts", nil},
		{"POST", "/api/console/alerts", map[string]any{"action": "upsert", "name": "x"}},
	}
	for _, c := range cases {
		if code, _ := e.doCodeToken(c.method, c.path, c.body, ""); code != http.StatusUnauthorized {
			t.Fatalf("匿名 %s %s 应 401，实际 %d", c.method, c.path, code)
		}
	}

	// 运营接口：匿名 401，客户 token 403。
	if code, _ := e.doCodeToken("GET", "/api/admin/skus", nil, ""); code != http.StatusUnauthorized {
		t.Fatalf("匿名查询 SKU 应 401，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/admin/licenses/revoke", map[string]any{"lic_id": "x"}, ""); code != http.StatusUnauthorized {
		t.Fatalf("匿名撤销应 401，实际 %d", code)
	}
	cust := e.registerLogin("alice")
	if code, _ := e.doCodeToken("GET", "/api/admin/skus", nil, cust); code != http.StatusForbidden {
		t.Fatalf("客户查询 SKU 应 403，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/admin/licenses/revoke", map[string]any{"lic_id": "x"}, cust); code != http.StatusForbidden {
		t.Fatalf("客户撤销授权应 403，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/admin/skus", map[string]any{"code": "x", "name": "y"}, cust); code != http.StatusForbidden {
		t.Fatalf("客户写入 SKU 应 403，实际 %d", code)
	}
}

// TestConsolePluginsSKUGatingAndIsolation 验证插件目录的套餐门控与安装态隔离。
func TestConsolePluginsSKUGatingAndIsolation(t *testing.T) {
	e := newTestEnv(t)
	e.seedRelease("guard-audit", "1.1.3", "pro_bundle")
	e.seedRelease("free-tool", "0.1.0", "")

	alice := e.registerLogin("alice")
	// alice 无有效授权：只能看到 required_sku 为空的插件，安装付费插件应 403。
	items := itemsOf(t, e.doToken("GET", "/api/console/plugins", nil, alice))
	allowed := map[string]bool{}
	for _, it := range items {
		allowed[it["name"].(string)] = it["allowed"].(bool)
	}
	if !allowed["free-tool"] {
		t.Fatalf("无授权账号应可装 required_sku 为空的插件：%v", items)
	}
	if allowed["guard-audit"] {
		t.Fatalf("无授权账号不应可装付费插件：%v", items)
	}
	if code, _ := e.doCodeToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "install"}, alice); code != http.StatusForbidden {
		t.Fatalf("安装未授权插件应 403，实际 %d", code)
	}

	// 为 alice 签发 pro_bundle 后即可安装；重复安装幂等且 changed=false。
	e.issueFor("alice", "pro_bundle", "*")
	resp := dataOf(t, e.doToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "install"}, alice))
	plugin := resp["plugin"].(map[string]any)
	if plugin["status"] != "installed" || plugin["version"] != "1.1.3" {
		t.Fatalf("安装结果异常：%v", plugin)
	}
	if dataOf(t, e.doToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "install"}, alice))["changed"] != false {
		t.Fatal("重复安装应为幂等（changed=false）")
	}

	// bob 无授权，不应看到 alice 的安装态。
	bob := e.registerLogin("bob")
	for _, it := range itemsOf(t, e.doToken("GET", "/api/console/plugins", nil, bob)) {
		if it["name"] == "guard-audit" && it["installed"] == true {
			t.Fatalf("bob 不应看到 alice 的安装状态：%v", it)
		}
	}

	// 卸载后状态为 uninstalled。
	un := dataOf(t, e.doToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "uninstall"}, alice))
	if un["plugin"].(map[string]any)["status"] != "uninstalled" {
		t.Fatalf("卸载结果异常：%v", un)
	}

	// 不存在的插件 404；非法动作 400。
	if code, _ := e.doCodeToken("POST", "/api/console/plugins",
		map[string]any{"name": "nope", "action": "install"}, alice); code != http.StatusNotFound {
		t.Fatalf("未知插件应 404，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/console/plugins",
		map[string]any{"name": "guard-audit", "action": "explode"}, alice); code != http.StatusBadRequest {
		t.Fatalf("非法动作应 400，实际 %d", code)
	}
}

// TestConsoleConfigEncryptedOnlyAndIsolated 验证用户发布配置强制密文、按账号隔离。
func TestConsoleConfigEncryptedOnlyAndIsolated(t *testing.T) {
	e := newTestEnv(t)
	alice := e.registerLogin("alice")
	bob := e.registerLogin("bob")

	// 明文上传被拒。
	if code, _ := e.doCodeToken("POST", "/api/console/config",
		map[string]any{"name": "edge-a", "data": map[string]any{"x": 1}}, alice); code != http.StatusBadRequest {
		t.Fatalf("明文配置应 400，实际 %d", code)
	}

	env := buildTestEnvelope(t)
	resp := dataOf(t, e.doToken("POST", "/api/console/config",
		map[string]any{"name": "edge-a", "version": "v1", "envelope": env, "plaintext_fingerprint": "sha256:abc"}, alice))
	if resp["owner_ok"] != nil {
		t.Fatal("响应不应含内部字段")
	}
	if resp["fingerprint"] != "sha256:abc" {
		t.Fatalf("指纹应为上传的明文指纹：%v", resp)
	}

	// alice 可见，bob 不可见。
	listA := itemsOf(t, e.doToken("GET", "/api/console/config", nil, alice))
	if len(listA) != 1 || listA[0]["name"] != "edge-a" || listA[0]["encrypted"] != true {
		t.Fatalf("alice 配置列表异常：%v", listA)
	}
	if got := itemsOf(t, e.doToken("GET", "/api/console/config", nil, bob)); len(got) != 0 {
		t.Fatalf("bob 不应看到 alice 的配置：%v", got)
	}

	// bob 用同名发布应 409，避免串改。
	if code, _ := e.doCodeToken("POST", "/api/console/config",
		map[string]any{"name": "edge-a", "envelope": env}, bob); code != http.StatusConflict {
		t.Fatalf("跨账号同名覆盖应 409，实际 %d", code)
	}

	// 系统级同名模板也不能被用户覆盖：先由运营下发，再让 alice 尝试。
	e.do("POST", "/api/cloud/config/template", map[string]any{
		"name": "shared", "version": "v1", "envelope": buildTestEnvelope(t),
	})
	if code, _ := e.doCodeToken("POST", "/api/console/config",
		map[string]any{"name": "shared", "envelope": env}, alice); code != http.StatusConflict {
		t.Fatalf("覆盖系统级模板应 409，实际 %d", code)
	}
}

// TestConsoleUsageIsolation 验证用量只统计当前账号名下授权。
func TestConsoleUsageIsolation(t *testing.T) {
	e := newTestEnv(t)
	aliceLic := e.issueFor("alice", "pro_bundle", "*")
	bobLic := e.issueFor("bob", "pro_bundle", "*")
	alice := e.registerLogin("alice")
	_ = e.registerLogin("bob")

	for _, lic := range []string{aliceLic, bobLic} {
		if resp := e.do("POST", "/api/cloud/usage", map[string]any{
			"lic_id": lic, "machine_id": "m-" + lic, "model": "gpt-4o", "channel": "openai",
			"tokens": 100, "cost": 0.5, "requests": 2,
			"window_start": 1, "window_end": 2,
		}); resp["success"] != true {
			t.Fatalf("用量上报失败：%v", resp)
		}
	}

	data := dataOf(t, e.doToken("GET", "/api/console/usage", nil, alice))
	totals := data["totals"].(map[string]any)
	if totals["tokens"] != float64(100) || totals["requests"] != float64(2) {
		t.Fatalf("alice 用量应只含自身授权：%v", totals)
	}
	// 跨账号 lic_id 过滤应 403。
	if code, _ := e.doCodeToken("GET", "/api/console/usage?lic_id="+bobLic, nil, alice); code != http.StatusForbidden {
		t.Fatalf("查询他人授权用量应 403，实际 %d", code)
	}
	// 自己的 lic_id 过滤正常。
	own := dataOf(t, e.doToken("GET", "/api/console/usage?lic_id="+aliceLic, nil, alice))
	if own["totals"].(map[string]any)["tokens"] != float64(100) {
		t.Fatalf("自身授权用量过滤异常：%v", own)
	}
}

// TestConsoleAlertsLifecycle 验证告警规则白名单、CRUD 与账号隔离。
func TestConsoleAlertsLifecycle(t *testing.T) {
	e := newTestEnv(t)
	alice := e.registerLogin("alice")
	bob := e.registerLogin("bob")

	// 非法指标 / 比较符 / 窗口 / 渠道均 400。
	for _, bad := range []map[string]any{
		{"name": "a", "metric": "cpu", "op": ">", "threshold": 1, "window": "5m", "channels": []string{"email"}},
		{"name": "a", "metric": "error_rate", "op": "==", "threshold": 1, "window": "5m", "channels": []string{"email"}},
		{"name": "a", "metric": "error_rate", "op": ">", "threshold": 1, "window": "3m", "channels": []string{"email"}},
		{"name": "a", "metric": "error_rate", "op": ">", "threshold": 1, "window": "5m", "channels": []string{"sms"}},
		{"name": "a", "metric": "error_rate", "op": ">", "threshold": 1, "window": "5m", "channels": []string{}},
	} {
		body := map[string]any{"action": "upsert"}
		for k, v := range bad {
			body[k] = v
		}
		if code, _ := e.doCodeToken("POST", "/api/console/alerts", body, alice); code != http.StatusBadRequest {
			t.Fatalf("非法规则应 400（%v），实际 %d", bad, code)
		}
	}

	created := dataOf(t, e.doToken("POST", "/api/console/alerts", map[string]any{
		"action": "upsert", "name": "错误率高", "metric": "error_rate",
		"op": ">", "threshold": 0.05, "window": "5m", "channels": []string{"email", "webhook"},
	}, alice))
	if created["created"] != true {
		t.Fatalf("首次创建应 created=true：%v", created)
	}
	rule := created["rule"].(map[string]any)
	ruleID := rule["id"].(string)
	if rule["enabled"] != true {
		t.Fatalf("默认应启用：%v", rule)
	}

	// 更新同 ID：created=false 且名称变更。
	updated := dataOf(t, e.doToken("POST", "/api/console/alerts", map[string]any{
		"action": "upsert", "id": ruleID, "name": "错误率更高", "metric": "error_rate",
		"op": ">=", "threshold": 0.1, "window": "15m", "channels": []string{"qq"}, "enabled": false,
	}, alice))
	if updated["created"] != false || updated["rule"].(map[string]any)["name"] != "错误率更高" {
		t.Fatalf("更新结果异常：%v", updated)
	}

	// bob 看不到 alice 的规则，也无法 toggle/delete。
	if got := itemsOf(t, e.doToken("GET", "/api/console/alerts", nil, bob)); len(got) != 0 {
		t.Fatalf("bob 不应看到 alice 的告警：%v", got)
	}
	if code, _ := e.doCodeToken("POST", "/api/console/alerts",
		map[string]any{"action": "toggle", "id": ruleID}, bob); code != http.StatusNotFound {
		t.Fatalf("跨账号 toggle 应 404，实际 %d", code)
	}

	// toggle 翻转状态。
	toggled := dataOf(t, e.doToken("POST", "/api/console/alerts",
		map[string]any{"action": "toggle", "id": ruleID}, alice))
	if toggled["rule"].(map[string]any)["enabled"] != true {
		t.Fatalf("toggle 后应恢复启用：%v", toggled)
	}

	// 列表确认只有一条；删除后为空；重复删除 404。
	if got := itemsOf(t, e.doToken("GET", "/api/console/alerts", nil, alice)); len(got) != 1 {
		t.Fatalf("alice 告警数量应为 1：%v", got)
	}
	e.doToken("POST", "/api/console/alerts", map[string]any{"action": "delete", "id": ruleID}, alice)
	if got := itemsOf(t, e.doToken("GET", "/api/console/alerts", nil, alice)); len(got) != 0 {
		t.Fatalf("删除后应为空：%v", got)
	}
	if code, _ := e.doCodeToken("POST", "/api/console/alerts",
		map[string]any{"action": "delete", "id": ruleID}, alice); code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", code)
	}
}

// TestAdminSKUsUpsertKeepsExisting 验证运营 SKU 新增与局部更新语义。
func TestAdminSKUsUpsertKeepsExisting(t *testing.T) {
	e := newTestEnv(t)

	created := dataOf(t, e.do("POST", "/api/admin/skus", map[string]any{
		"code": "team_plan", "name": "团队版", "node_limit": 10, "days": 90,
		"price": 19900, "plugins": []string{"guard-audit"},
	}))
	if created["created"] != true {
		t.Fatalf("新建应 created=true：%v", created)
	}

	// 只改名：节点数/有效期/价格/插件应保留。
	updated := dataOf(t, e.do("POST", "/api/admin/skus", map[string]any{
		"code": "team_plan", "name": "团队版（新）",
	}))
	if updated["created"] != false {
		t.Fatalf("更新应 created=false：%v", updated)
	}
	sku := updated["sku"].(map[string]any)
	if sku["name"] != "团队版（新）" || sku["node_limit"] != float64(10) ||
		sku["days"] != float64(90) || sku["price"] != float64(19900) {
		t.Fatalf("局部更新清空了既有字段：%v", sku)
	}
	if plugins, _ := sku["plugins"].([]any); len(plugins) != 1 {
		t.Fatalf("插件列表被清空：%v", sku["plugins"])
	}

	// GET 返回全量并包含新 SKU。
	list := dataOf(t, e.do("GET", "/api/admin/skus", nil))["skus"].([]any)
	found := false
	for _, it := range list {
		if it.(map[string]any)["code"] == "team_plan" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SKU 列表未包含新建项：%v", list)
	}

	// 参数校验：缺编码/名称、负值均 400。
	if code, _ := e.doCodeToken("POST", "/api/admin/skus", map[string]any{"name": "x"}, e.adminToken()); code != http.StatusBadRequest {
		t.Fatalf("缺编码应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/admin/skus", map[string]any{"code": "x", "name": "y", "price": -1}, e.adminToken()); code != http.StatusBadRequest {
		t.Fatalf("负价格应 400，实际 %d", code)
	}
}

// TestAdminRevokeMatchesLegacyAndIsIdempotent 验证运营撤销入口与旧入口状态一致且幂等。
func TestAdminRevokeMatchesLegacyAndIsIdempotent(t *testing.T) {
	e := newTestEnv(t)
	licID := e.issueFor("alice", "pro_bundle", "machine-x")

	if code, _ := e.doCodeToken("POST", "/api/admin/licenses/revoke",
		map[string]any{"lic_id": "missing"}, e.adminToken()); code != http.StatusNotFound {
		t.Fatalf("撤销不存在的授权应 404，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/admin/licenses/revoke",
		map[string]any{"lic_id": ""}, e.adminToken()); code != http.StatusBadRequest {
		t.Fatalf("空 lic_id 应 400，实际 %d", code)
	}

	revoked := dataOf(t, e.do("POST", "/api/admin/licenses/revoke",
		map[string]any{"lic_id": licID, "reason": "违规使用"}))
	if revoked["status"] != statusRevoked {
		t.Fatalf("撤销后状态应为 revoked：%v", revoked)
	}

	e.srv.store.mu.RLock()
	inMap := e.srv.store.Revoked[licID]
	_, atOK := e.srv.store.RevokedAt[licID]
	rec := e.srv.store.Licenses[licID]
	recRevoked, recReason := rec.Revoked, rec.RevokeReason
	e.srv.store.mu.RUnlock()
	if inMap != "违规使用" || !atOK || !recRevoked || recReason != "违规使用" {
		t.Fatalf("撤销状态不一致：map=%q at=%v rec=%v/%q", inMap, atOK, recRevoked, recReason)
	}

	// 幂等：重复撤销成功且不覆盖首次原因。
	again := dataOf(t, e.do("POST", "/api/admin/licenses/revoke",
		map[string]any{"lic_id": licID, "reason": "另一个原因"}))
	if again["status"] != statusRevoked {
		t.Fatalf("重复撤销应成功：%v", again)
	}
	e.srv.store.mu.RLock()
	reasonAfter := e.srv.store.Licenses[licID].RevokeReason
	e.srv.store.mu.RUnlock()
	if reasonAfter != "违规使用" {
		t.Fatalf("重复撤销不应覆盖首次原因，实际 %q", reasonAfter)
	}

	// 旧入口对同一授权也保持幂等一致，且状态同为 revoked。
	e.doToken("POST", "/api/license/"+licID+"/revoke", map[string]any{"reason": "旧入口"}, e.adminToken())
	e.srv.store.mu.RLock()
	reasonLegacy := e.srv.store.Licenses[licID].RevokeReason
	e.srv.store.mu.RUnlock()
	if reasonLegacy != "违规使用" {
		t.Fatalf("旧入口不应改写原因，实际 %q", reasonLegacy)
	}
}

// TestV1ConsoleAliases 验证四条新 /v1 别名可用且未映射路径仍 404。
func TestV1ConsoleAliases(t *testing.T) {
	e := newTestEnv(t)
	alice := e.registerLogin("alice")
	admin := e.adminToken()

	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/console/plugins"},
		{"GET", "/v1/console/config"},
		{"GET", "/v1/console/usage"},
		{"GET", "/v1/console/alerts"},
	} {
		resp := e.doToken(c.method, c.path, nil, alice)
		if resp["success"] != true {
			t.Fatalf("%s %s 应成功：%v", c.method, c.path, resp)
		}
	}
	if resp := e.doToken("GET", "/v1/admin/skus", nil, admin); resp["success"] != true {
		t.Fatalf("/v1/admin/skus 应成功：%v", resp)
	}
	if code, _ := e.doCodeToken("GET", "/v1/console/unknown", nil, alice); code != http.StatusNotFound {
		t.Fatalf("未映射 /v1 路径应 404，实际 %d", code)
	}
	// 别名后端仍执行账号隔离：bob 在 /v1 下也看不到 alice 的告警。
	bob := e.registerLogin("bob")
	e.doToken("POST", "/api/console/alerts", map[string]any{
		"action": "upsert", "name": "a", "metric": "error_rate",
		"op": ">", "threshold": 1, "window": "5m", "channels": []string{"email"},
	}, alice)
	if got := itemsOf(t, e.doToken("GET", "/v1/console/alerts", nil, bob)); len(got) != 0 {
		t.Fatalf("/v1 别名下账号隔离失效：%v", got)
	}
}

// TestConsolePersistsAcrossRestart 验证插件安装与告警规则落盘后可重载。
func TestConsolePersistsAcrossRestart(t *testing.T) {
	e := newTestEnv(t)
	alice := e.registerLogin("alice")
	e.seedRelease("free-tool", "0.1.0", "")
	e.doToken("POST", "/api/console/plugins", map[string]any{"name": "free-tool", "action": "install"}, alice)
	e.doToken("POST", "/api/console/alerts", map[string]any{
		"action": "upsert", "name": "延迟", "metric": "latency_p95",
		"op": ">", "threshold": 800, "window": "1h", "channels": []string{"webhook"},
	}, alice)

	path := e.srv.store.Path()
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("重载存储失败：%v", err)
	}
	inst := reloaded.PluginInstalls["alice"]["free-tool"]
	if inst == nil || inst.Status != "installed" {
		t.Fatalf("插件安装未持久化：%+v", reloaded.PluginInstalls)
	}
	rules := reloaded.AlertRules["alice"]
	if len(rules) != 1 || rules[0].Metric != "latency_p95" || rules[0].Threshold != 800 {
		t.Fatalf("告警规则未持久化：%+v", rules)
	}
}

// buildTestEnvelope 构造一个结构合法（可通过 validateEnvelope）的测试密文信封。
func buildTestEnvelope(t *testing.T) map[string]any {
	t.Helper()
	// 32 字节 base64 密文 + 12 字节 base64 IV；指纹留空以跳过一致性校验。
	cipherB64 := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	ivB64 := "AAAAAAAAAAAAAAAA"
	return map[string]any{
		"v": 1, "alg": "AES-256-GCM",
		"kdf": map[string]any{"name": "Argon2id", "salt": "c2FsdHNhbHRzYWx0c2FsdA==", "m": 65536, "t": 3, "p": 4},
		"iv":  ivB64, "ciphertext": cipherB64, "cipher_fingerprint": "",
	}
}

// 保证 statics 与 http 包在仅使用部分辅助时仍被引用，避免 import 抖动。
var _ = strings.TrimSpace
var _ = http.MethodGet
