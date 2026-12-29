package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// newCloudEnv 复用 server_test.go 的 testEnv，并单独挂载 cloud_api.go 的路由。
// 这样本文件用例不依赖调用方是否已在 server.go 的 Handler() 里注册云端路由。
func newCloudEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	cloud := http.NewServeMux()
	RegisterCloudRoutes(cloud, e.srv)
	base := e.h
	e.h = e.srv.withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/cloud/") {
			cloud.ServeHTTP(w, r)
			return
		}
		base.ServeHTTP(w, r)
	}))
	return e
}

// newCloudCustomerToken 注册并登录一个普通客户，返回其 token，用于鉴权边界用例。
func newCloudCustomerToken(t *testing.T, e *testEnv) string {
	t.Helper()
	dataOf(t, e.doToken("POST", "/api/auth/register", map[string]any{
		"username": "cloud-customer", "password": "secret123",
	}, ""))
	login := dataOf(t, e.doToken("POST", "/api/auth/login", map[string]any{
		"username": "cloud-customer", "password": "secret123",
	}, ""))
	return login["token"].(string)
}

// seedCloudTemplate 直接在 Store 中预置配置模板（管理端发布模板不属于本批接口范围）。
func seedCloudTemplate(t *testing.T, e *testEnv, name, fingerprint string) {
	t.Helper()
	e.srv.store.mu.Lock()
	defer e.srv.store.mu.Unlock()
	e.srv.store.ensureCloudFields()
	e.srv.store.ConfigTemplates["tpl-"+name] = &ConfigTemplate{
		ID: "tpl-" + name, Name: name, Version: "v1",
		Data: map[string]any{"model": "gpt-4o"}, Fingerprint: fingerprint,
		UpdatedAt: time.Now().Unix(), Enabled: true,
	}
	e.srv.store.save()
}

// TestCloudConfigTemplateAndFingerprint 验证配置模板下发与指纹上报的 in_sync/drifted 漂移状态。
func TestCloudConfigTemplateAndFingerprint(t *testing.T) {
	e := newCloudEnv(t)
	const fp = "sha256:3d21abc"
	seedCloudTemplate(t, e, "main", fp)

	// 匿名下发模板（含 fingerprint）。
	tpl := dataOf(t, e.doToken("GET", "/api/cloud/config/template?name=main", nil, ""))
	if tpl["fingerprint"] != fp || tpl["name"] != "main" || tpl["enabled"] != true {
		t.Fatalf("配置模板下发异常：%v", tpl)
	}
	missing := e.doToken("GET", "/api/cloud/config/template?name=unknown", nil, "")
	if missing["success"] != false || !strings.Contains(missing["message"].(string), "不存在") {
		t.Fatalf("未知模板应 404 中文错误，实际：%v", missing)
	}
	emptyName := e.doToken("GET", "/api/cloud/config/template", nil, "")
	if emptyName["success"] != false || !strings.Contains(emptyName["message"].(string), "不能为空") {
		t.Fatalf("缺少 name 应被拒，实际：%v", emptyName)
	}

	// 指纹一致 → in_sync。
	licID := e.issueFor("fingerprint-user", "pro_bundle", "sha256:m1")
	act := e.doToken("POST", "/api/license/activate", map[string]any{
		"lic_id": licID, "machine_id": "sha256:m1", "install_id": "install-fp-1",
		"nonce": "nonce-fp-act", "ts": time.Now().Unix(),
	}, "")
	tok := dataOf(t, act)["device_token"].(string)
	syncResp := dataOf(t, e.deviceReq("POST", "/api/cloud/config/fingerprint", tok, map[string]any{
		"name": "main", "fingerprint": fp, "machine_id": "sha256:m1",
	}, "nonce-fp-1", time.Now().Unix()))
	if syncResp["status"] != "in_sync" || syncResp["in_sync"] != true || syncResp["drift_state"] != "in_sync" {
		t.Fatalf("指纹一致应 in_sync，实际：%v", syncResp)
	}
	// 指纹不一致 → drifted；config_fingerprint 别名亦应识别。
	drift := dataOf(t, e.deviceReq("POST", "/api/cloud/config/fingerprint", tok, map[string]any{
		"name": "main", "config_fingerprint": "sha256:changed", "config_version": "12",
	}, "nonce-fp-2", time.Now().Unix()))
	if drift["status"] != "drifted" || drift["in_sync"] != false {
		t.Fatalf("指纹不一致应 drifted，实际：%v", drift)
	}
	e.srv.store.mu.RLock()
	lastAudit := e.srv.store.Audit[len(e.srv.store.Audit)-1]
	e.srv.store.mu.RUnlock()
	if lastAudit.Action != "cloud.config.fingerprint" || !strings.Contains(lastAudit.Detail, "drifted") {
		t.Fatalf("指纹上报未审计留痕：%+v", lastAudit)
	}
}

// TestCloudPricesUpdateAndValidation 验证价格表公开下发、管理员更新与正数倍率校验。
func TestCloudPricesUpdateAndValidation(t *testing.T) {
	e := newCloudEnv(t)
	// 公开匿名读取。
	pub := dataOf(t, e.doToken("GET", "/api/cloud/prices", nil, ""))
	if len(pub["models"].(map[string]any)) != 0 || pub["version"] != float64(0) {
		t.Fatalf("初始价格表异常：%v", pub)
	}

	updated := dataOf(t, e.do("POST", "/api/cloud/prices", map[string]any{
		"models": map[string]float64{"gpt-4o": 1.5, "claude-sonnet": 2.0},
	}))
	if updated["version"] != float64(1) || updated["updated_at"].(float64) <= 0 {
		t.Fatalf("价格表更新结果异常：%v", updated)
	}
	got := dataOf(t, e.doToken("GET", "/api/cloud/prices", nil, ""))
	models := got["models"].(map[string]any)
	if models["gpt-4o"].(float64) != 1.5 || models["claude-sonnet"].(float64) != 2.0 {
		t.Fatalf("下发价格表与更新不一致：%v", got)
	}

	// 显式版本号 + 倍率为 0 / 负数应拒绝，且不污染已有数据。
	badRate := e.do("POST", "/api/cloud/prices", map[string]any{
		"models": map[string]float64{"gpt-4o": 0}, "version": 9,
	})
	if badRate["success"] != false || !strings.Contains(badRate["message"].(string), "正数") {
		t.Fatalf("零倍率应被拒，实际：%v", badRate)
	}
	negRate := e.do("POST", "/api/cloud/prices", map[string]any{
		"models": map[string]float64{"gpt-4o": -1.2},
	})
	if negRate["success"] != false || !strings.Contains(negRate["message"].(string), "正数") {
		t.Fatalf("负倍率应被拒，实际：%v", negRate)
	}
	empty := e.do("POST", "/api/cloud/prices", map[string]any{"models": map[string]float64{}})
	if empty["success"] != false || !strings.Contains(empty["message"].(string), "不能为空") {
		t.Fatalf("空价格表应被拒，实际：%v", empty)
	}
	got = dataOf(t, e.doToken("GET", "/api/cloud/prices", nil, ""))
	if got["version"] != float64(1) || got["models"].(map[string]any)["gpt-4o"].(float64) != 1.5 {
		t.Fatalf("非法更新不应改变价格表：%v", got)
	}
}

// TestCloudUsageReportAndSummary 验证匿名用量上报与按 model/channel 汇总。
func TestCloudUsageReportAndSummary(t *testing.T) {
	e := newCloudEnv(t)
	for _, rec := range []map[string]any{
		{"lic_id": "LIC-1", "machine_id": "sha256:m1", "model": "gpt-4o", "channel": "ch_a",
			"tokens": 100, "cost": 1.5, "requests": 10},
		{"lic_id": "LIC-1", "machine_id": "sha256:m2", "model": "gpt-4o", "channel": "ch_a",
			"tokens": 200, "cost": 2.5, "requests": 20},
		{"lic_id": "LIC-1", "machine_id": "sha256:m1", "model": "claude", "channel": "ch_b",
			"tokens": 50, "cost": 0.5, "requests": 5},
		{"lic_id": "LIC-OTHER", "model": "gpt-4o", "channel": "ch_a", "tokens": 999, "requests": 99},
	} {
		resp := dataOf(t, e.doToken("POST", "/api/cloud/usage", rec, ""))
		if resp["record"] == nil || resp["reported_at"].(float64) <= 0 {
			t.Fatalf("用量上报失败：%v", resp)
		}
	}
	// 缺少 machine_id 与 lic_id 应拒绝。
	noID := e.doToken("POST", "/api/cloud/usage", map[string]any{"model": "gpt-4o"}, "")
	if noID["success"] != false || !strings.Contains(noID["message"].(string), "至少提供一个") {
		t.Fatalf("缺少标识应被拒，实际：%v", noID)
	}

	sum := dataOf(t, e.do("GET", "/api/cloud/usage?lic_id=LIC-1", nil))
	items := sum["items"].([]any)
	if len(items) != 2 || sum["count"] != float64(2) {
		t.Fatalf("应按 model/channel 分 2 组，实际：%v", sum)
	}
	var gpt map[string]any
	for _, raw := range items {
		it := raw.(map[string]any)
		if it["model"] == "gpt-4o" && it["channel"] == "ch_a" {
			gpt = it
		}
	}
	if gpt == nil || gpt["tokens"] != float64(300) || gpt["requests"] != float64(30) ||
		gpt["cost"] != float64(4) || gpt["reports"] != float64(2) {
		t.Fatalf("gpt-4o/ch_a 汇总异常：%v", gpt)
	}
	totals := sum["totals"].(map[string]any)
	if totals["tokens"] != float64(350) || totals["requests"] != float64(35) {
		t.Fatalf("汇总总计异常：%v", totals)
	}
}

// TestCloudTelemetryOptInAndReport 验证遥测默认关闭拒绝上报，optin 后接受。
func TestCloudTelemetryOptInAndReport(t *testing.T) {
	e := newCloudEnv(t)
	const machine = "sha256:telemetry-m1"
	report := map[string]any{
		"machine_id": machine,
		"report": map[string]any{"ts_bucket": 1797850200, "channel_id": "ch_42",
			"model": "gpt-4o", "request_count": 120, "success_count": 114},
	}
	// 默认关闭：查询 false，上报 403。
	off := dataOf(t, e.doToken("GET", "/api/cloud/telemetry/optin?machine_id="+machine, nil, ""))
	if off["enabled"] != false {
		t.Fatalf("遥测应默认关闭，实际：%v", off)
	}
	code, denied := e.doCodeToken("POST", "/api/cloud/telemetry/report", report, "")
	if code != http.StatusForbidden || denied["success"] != false ||
		!strings.Contains(denied["message"].(string), "未开启") {
		t.Fatalf("未 optin 上报应 403，实际 %d：%v", code, denied)
	}
	e.srv.store.mu.RLock()
	before := len(e.srv.store.TelemetryReports)
	e.srv.store.mu.RUnlock()

	on := dataOf(t, e.doToken("POST", "/api/cloud/telemetry/optin", map[string]any{
		"machine_id": machine, "enabled": true,
	}, ""))
	if on["enabled"] != true {
		t.Fatalf("optin 开启失败：%v", on)
	}
	onQ := dataOf(t, e.doToken("GET", "/api/cloud/telemetry/optin?machine_id="+machine, nil, ""))
	if onQ["enabled"] != true {
		t.Fatalf("optin 状态查询失败：%v", onQ)
	}
	accepted := dataOf(t, e.doToken("POST", "/api/cloud/telemetry/report", report, ""))
	if accepted["accepted"] != true {
		t.Fatalf("optin 后上报应被接受：%v", accepted)
	}
	e.srv.store.mu.RLock()
	after := len(e.srv.store.TelemetryReports)
	stored := e.srv.store.TelemetryReports[after-1]
	e.srv.store.mu.RUnlock()
	if after != before+1 || stored.MachineID != machine || stored.Payload["report"] == nil {
		t.Fatalf("遥测记录未落盘：before=%d after=%d rec=%+v", before, after, stored)
	}

	// 关闭后再次上报应再次被拒。
	e.doToken("POST", "/api/cloud/telemetry/optin", map[string]any{"machine_id": machine, "enabled": false}, "")
	code, denied = e.doCodeToken("POST", "/api/cloud/telemetry/report", report, "")
	if code != http.StatusForbidden {
		t.Fatalf("关闭后上报应 403，实际 %d：%v", code, denied)
	}
}

// TestCloudTelemetryRejectsSecretFields 验证遥测含 key/password/token/secret 字段被字段级拒绝。
func TestCloudTelemetryRejectsSecretFields(t *testing.T) {
	e := newCloudEnv(t)
	const machine = "sha256:telemetry-m2"
	e.doToken("POST", "/api/cloud/telemetry/optin", map[string]any{"machine_id": machine, "enabled": true}, "")
	e.srv.store.mu.RLock()
	before := len(e.srv.store.TelemetryReports)
	e.srv.store.mu.RUnlock()

	for _, badReport := range []map[string]any{
		{"machine_id": machine, "report": map[string]any{"channel_id": "ch", "api_key": "sk-xxx"}},
		{"machine_id": machine, "report": map[string]any{"nested": map[string]any{"password": "p"}}},
		{"machine_id": machine, "report": map[string]any{"items": []any{map[string]any{"secret": "s"}}}},
		{"machine_id": machine, "report": map[string]any{"token": "t"}},
	} {
		code, resp := e.doCodeToken("POST", "/api/cloud/telemetry/report", badReport, "")
		if code != http.StatusBadRequest || resp["success"] != false ||
			!strings.Contains(resp["message"].(string), "禁止") {
			t.Fatalf("含密钥字段应被拒，实际 %d：%v", code, resp)
		}
	}
	e.srv.store.mu.RLock()
	after := len(e.srv.store.TelemetryReports)
	e.srv.store.mu.RUnlock()
	if after != before {
		t.Fatalf("被拒的遥测不应落盘：before=%d after=%d", before, after)
	}
}

// TestCloudHealthAggregateWeighted 验证渠道健康按 sample_count 加权平均。
func TestCloudHealthAggregateWeighted(t *testing.T) {
	e := newCloudEnv(t)
	reports := []map[string]any{
		{"machine_id": "m1", "channel": "ch_a", "success_rate": 0.8, "avg_latency_ms": 100,
			"sample_count": 10, "error_types": map[string]int{"timeout": 2}},
		{"machine_id": "m2", "channel": "ch_a", "success_rate": 0.4, "avg_latency_ms": 300,
			"sample_count": 30, "error_types": map[string]int{"429": 3, "timeout": 1}},
		{"machine_id": "m3", "channel": "ch_b", "success_rate": 1.0, "avg_latency_ms": 50, "sample_count": 5},
	}
	for _, rep := range reports {
		dataOf(t, e.doToken("POST", "/api/cloud/health/report", rep, ""))
	}
	bad := e.doToken("POST", "/api/cloud/health/report", map[string]any{
		"channel": "ch_a", "success_rate": 1.2, "sample_count": 1,
	}, "")
	if bad["success"] != false || !strings.Contains(bad["message"].(string), "0~1") {
		t.Fatalf("非法成功率应被拒，实际：%v", bad)
	}

	agg := dataOf(t, e.do("GET", "/api/cloud/health/aggregate", nil))
	items := agg["items"].([]any)
	if len(items) != 2 || agg["count"] != float64(2) {
		t.Fatalf("应按 channel 聚合为 2 组，实际：%v", agg)
	}
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	if first["channel"] != "ch_a" || second["channel"] != "ch_b" {
		t.Fatalf("聚合结果未按 channel 排序：%v", items)
	}
	// (0.8*10 + 0.4*30)/40 = 0.5；(100*10 + 300*30)/40 = 250。
	if diff(first["success_rate"].(float64), 0.5) > 1e-9 ||
		diff(first["avg_latency_ms"].(float64), 250) > 1e-9 ||
		first["sample_count"] != float64(40) || first["reports"] != float64(2) || first["machines"] != float64(2) {
		t.Fatalf("ch_a 加权平均异常：%v", first)
	}
	errTypes := first["error_types"].(map[string]any)
	if errTypes["timeout"] != float64(3) || errTypes["429"] != float64(3) {
		t.Fatalf("错误类型未按 channel 合并：%v", errTypes)
	}
}

func diff(a, b float64) float64 {
	if a > b {
		return a - b
	}
	return b - a
}

// TestCloudRemoteSessionLifecycle 验证远程会话 生成→确认→撤销 全流程与一次性约束。
func TestCloudRemoteSessionLifecycle(t *testing.T) {
	e := newCloudEnv(t)
	badScope := e.do("POST", "/api/cloud/remote/session", map[string]any{"scope": "write_config"})
	if badScope["success"] != false || !strings.Contains(badScope["message"].(string), "scope") {
		t.Fatalf("非法 scope 应被拒，实际：%v", badScope)
	}

	// scope 以 docs/REMOTE-SESSION.md §4 的规范名落库：传入旧名 read_log 会被归一化为 log_read。
	created := dataOf(t, e.do("POST", "/api/cloud/remote/session", map[string]any{
		"scope": "read_log", "requested_by": "support-ticket-88",
	}))
	code, _ := created["code"].(string)
	if len(code) != 8 || created["status"] != "pending" || created["scope"] != "log_read" {
		t.Fatalf("生成授权码异常（scope 应归一化为 log_read）：%v", created)
	}
	path := "/api/cloud/remote/session/" + code
	st := dataOf(t, e.doToken("GET", path, nil, ""))
	if st["status"] != "pending" || st["code"] != code {
		t.Fatalf("查询待确认状态异常：%v", st)
	}

	// 确认时回传旧名 read_log，归一化后应与会话里的 log_read 一致，不能被判「不一致」。
	confirmed := dataOf(t, e.doToken("POST", "/api/cloud/remote/confirm", map[string]any{
		"code": code, "scope": "read_log",
	}, ""))
	if confirmed["status"] != "active" || confirmed["confirmed_at"].(float64) <= 0 {
		t.Fatalf("确认会话失败：%v", confirmed)
	}
	// 一次性：再次确认应 409。
	code2, again := e.doCodeToken("POST", "/api/cloud/remote/confirm", map[string]any{"code": code}, "")
	if code2 != http.StatusConflict || again["success"] != false {
		t.Fatalf("重复确认应 409，实际 %d：%v", code2, again)
	}

	revoked := dataOf(t, e.doToken("POST", "/api/cloud/remote/revoke", map[string]any{
		"code": code, "reason": "排障结束",
	}, ""))
	if revoked["status"] != "revoked" || revoked["reason"] != "排障结束" {
		t.Fatalf("中断会话失败：%v", revoked)
	}
	st = dataOf(t, e.doToken("GET", path, nil, ""))
	if st["status"] != "revoked" {
		t.Fatalf("中断后状态应 revoked：%v", st)
	}
	// 撤销幂等：重复撤销仍返回成功。
	idem := dataOf(t, e.doToken("POST", "/api/cloud/remote/revoke", map[string]any{"code": code}, ""))
	if idem["status"] != "revoked" {
		t.Fatalf("重复撤销应幂等：%v", idem)
	}

	// 不存在的授权码应 404。
	code3, missing := e.doCodeToken("GET", "/api/cloud/remote/session/00000000", nil, "")
	if code3 != http.StatusNotFound {
		t.Fatalf("未知授权码应 404，实际 %d：%v", code3, missing)
	}
}

// TestCloudRemoteSessionExpiry 验证 expires_at 到点自动标记 expired。
func TestCloudRemoteSessionExpiry(t *testing.T) {
	e := newCloudEnv(t)
	created := dataOf(t, e.do("POST", "/api/cloud/remote/session", map[string]any{"scope": "diagnostics_run"}))
	code := created["code"].(string)

	e.srv.store.mu.Lock()
	e.srv.store.RemoteSessions[code].ExpiresAt = time.Now().Unix() - 1
	e.srv.store.save()
	e.srv.store.mu.Unlock()

	st := dataOf(t, e.doToken("GET", "/api/cloud/remote/session/"+code, nil, ""))
	if st["status"] != "expired" || st["expired"] != true {
		t.Fatalf("会话到期应自动标记 expired：%v", st)
	}
	code2, resp := e.doCodeToken("POST", "/api/cloud/remote/confirm", map[string]any{"code": code}, "")
	if code2 != http.StatusConflict || !strings.Contains(resp["message"].(string), "过期") {
		t.Fatalf("过期会话不可确认，实际 %d：%v", code2, resp)
	}
}

// TestCloudAdminEndpointsAuth 验证云端管理接口匿名 401、客户 403、管理员 200 的鉴权边界。
func TestCloudAdminEndpointsAuth(t *testing.T) {
	e := newCloudEnv(t)
	customer := newCloudCustomerToken(t, e)
	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"更新价格表", "POST", "/api/cloud/prices", map[string]any{"models": map[string]float64{"gpt": 1.0}}},
		{"查询用量", "GET", "/api/cloud/usage", nil},
		{"聚合渠道健康", "GET", "/api/cloud/health/aggregate", nil},
		{"生成远程会话", "POST", "/api/cloud/remote/session", map[string]any{"scope": "read_log"}},
	}
	for _, tc := range cases {
		code, resp := e.doCodeToken(tc.method, tc.path, tc.body, "")
		if code != http.StatusUnauthorized || resp["success"] != false {
			t.Fatalf("%s：匿名应 401，实际 %d：%v", tc.name, code, resp)
		}
		code, resp = e.doCodeToken(tc.method, tc.path, tc.body, customer)
		if code != http.StatusForbidden || resp["success"] != false {
			t.Fatalf("%s：客户应 403，实际 %d：%v", tc.name, code, resp)
		}
		code, resp = e.doCodeToken(tc.method, tc.path, tc.body, e.adminToken())
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("%s：管理员应 200，实际 %d：%v", tc.name, code, resp)
		}
	}
}

// TestCloudTemplateUpsertAndFingerprintConsistency 验证管理端发布模板：
// 管理员可创建/更新模板并拿到服务端计算的指纹；指纹与 gateway-cloud 端算法一致
// （剔除易变字段 + 字典序规范化 JSON + SHA256）；非管理员 403；缺参 400。
func TestCloudTemplateUpsertAndFingerprintConsistency(t *testing.T) {
	e := newCloudEnv(t)
	adminTok := e.adminToken()

	body := map[string]any{
		"name": "prod-baseline",
		"data": map[string]any{
			"log_level": "info", "updated_at": 999999, "nonce": "should-be-ignored",
			"rate_limit": map[string]any{"qps": 50, "burst": 100},
		},
	}
	up := dataOf(t, e.doToken("POST", "/api/cloud/config/template", body, adminTok))
	fp, okFP := up["fingerprint"].(string)
	if !okFP || !strings.HasPrefix(fp, "sha256:") || len(fp) != len("sha256:")+64 {
		t.Fatalf("指纹格式异常: %v", up["fingerprint"])
	}
	// 与本地独立实现比对：剔除 updated_at/nonce 后 Marshal（map key 字典序）。
	expect := templateFingerprint(map[string]any{
		"log_level":  "info",
		"rate_limit": map[string]any{"qps": 50, "burst": 100},
	})
	if fp != expect {
		t.Fatalf("指纹与 gateway-cloud 算法不一致: got %s want %s", fp, expect)
	}
	if up["enabled"] != true {
		t.Fatalf("默认 enabled 应为 true: %v", up["enabled"])
	}

	// 更新同模板：指纹随内容变化，data 易变字段不影响指纹。
	body["data"].(map[string]any)["log_level"] = "debug"
	up2 := dataOf(t, e.doToken("POST", "/api/cloud/config/template", body, adminTok))
	if up2["fingerprint"] == fp {
		t.Fatal("更新内容后指纹应变化")
	}

	// 匿名 GET 可拉取，返回服务端指纹。
	got := dataOf(t, e.do("GET", "/api/cloud/config/template?name=prod-baseline", nil))
	if got["fingerprint"] != up2["fingerprint"] {
		t.Fatalf("下发指纹与服务端不一致: %v vs %v", got["fingerprint"], up2["fingerprint"])
	}

	// 非 admin 403；缺 name / 缺 data 400。
	if st, _ := e.doCodeToken("POST", "/api/cloud/config/template", body, newCloudCustomerToken(t, e)); st != http.StatusForbidden {
		t.Fatalf("非管理员应 403，got %d", st)
	}
	noName := map[string]any{"data": map[string]any{"a": 1}}
	if st, _ := e.doCodeToken("POST", "/api/cloud/config/template", noName, adminTok); st != http.StatusBadRequest {
		t.Fatalf("缺 name 应 400，got %d", st)
	}
	noData := map[string]any{"name": "x"}
	if st, _ := e.doCodeToken("POST", "/api/cloud/config/template", noData, adminTok); st != http.StatusBadRequest {
		t.Fatalf("缺 data 应 400，got %d", st)
	}
}

// TestRemoteScopeMatchesProtocol 固定远程会话 scope 集合与 docs/REMOTE-SESSION.md §4 一致。
// 历史缺陷：云端只认 read_log / diagnose，而网关侧按文档实现 log_read / diagnostics_run，
// 两端命名分歧会让合法 scope 在真实联调时被判非法、会话建不起来。
func TestRemoteScopeMatchesProtocol(t *testing.T) {
	e := newCloudEnv(t)

	// 文档表格里「允许=是」的四个 scope，云端都必须接受。
	for _, scope := range []string{"log_read", "diagnostics_run", "config_read", "metrics_read"} {
		created := dataOf(t, e.do("POST", "/api/cloud/remote/session", map[string]any{"scope": scope}))
		if created["scope"] != scope {
			t.Fatalf("规范 name %q 应原样落库，实际 %v", scope, created["scope"])
		}
	}

	// 旧名作为兼容别名接受，但落库归一化为规范名。
	aliases := map[string]string{"read_log": "log_read", "diagnose": "diagnostics_run"}
	for alias, canonical := range aliases {
		created := dataOf(t, e.do("POST", "/api/cloud/remote/session", map[string]any{"scope": alias}))
		if created["scope"] != canonical {
			t.Fatalf("别名 %q 应归一化为 %q，实际 %v", alias, canonical, created["scope"])
		}
	}

	// 文档表格里「允许=否」的动作必须被拒：写配置、装插件、读密钥、任意 shell。
	for _, scope := range []string{"write_config", "install_plugin", "read_secret", "shell_exec", "*"} {
		resp := e.do("POST", "/api/cloud/remote/session", map[string]any{"scope": scope})
		if resp["success"] != false {
			t.Fatalf("非法 scope %q 必须被拒，实际：%v", scope, resp)
		}
		msg, _ := resp["message"].(string)
		if !strings.Contains(msg, "log_read") {
			t.Fatalf("拒绝提示应列出合法取值，实际 %q", msg)
		}
	}
}
