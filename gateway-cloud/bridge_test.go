package gatewaycloud

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化测试数据失败：%v", err)
	}
	return b
}

// 1. 指纹稳定性与顺序无关，且排除易变字段。
func TestFingerprintStableAndOrderIndependent(t *testing.T) {
	a := map[string]any{
		"z":          1,
		"a":          map[string]any{"y": "中文", "x": []any{1, 2}},
		"updated_at": int64(100),
	}
	b := map[string]any{
		"a":          map[string]any{"x": []any{1, 2}, "y": "中文"},
		"z":          1,
		"updated_at": int64(999),
	}
	fa, fb := Fingerprint(a), Fingerprint(b)
	if !strings.HasPrefix(fa, "sha256:") || len(fa) != len("sha256:")+64 {
		t.Fatalf("指纹格式不正确：%s", fa)
	}
	if fa != fb {
		t.Fatalf("相同配置不同键顺序应得到相同指纹：%s != %s", fa, fb)
	}
	c := map[string]any{"z": 1, "a": map[string]any{"x": []any{1, 2}, "y": "不同"}}
	if Fingerprint(c) == fa {
		t.Fatal("配置内容不同却得到相同指纹")
	}
}

// 2. ApplyCloud 指纹不符必须被拒绝，合法配置才可生效。
func TestApplyCloudRejectsFingerprintMismatch(t *testing.T) {
	m := NewConfigManager()
	data := map[string]any{"rate_limit": 100, "routes": []any{"a", "b"}}
	payload := mustJSON(t, map[string]any{
		"version":     3,
		"fingerprint": Fingerprint(data),
		"data":        data,
	})
	if err := m.ApplyCloud(payload, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("指纹不符应被拒绝")
	}
	if m.Current() != nil {
		t.Fatal("指纹校验失败后不应改变当前配置")
	}
	if err := m.ApplyCloud(payload, Fingerprint(data)); err != nil {
		t.Fatalf("合法云端配置应用失败：%v", err)
	}
	cur := m.Current()
	if cur == nil || cur.Source != SourceCloud || cur.Version != 3 || cur.Fingerprint != Fingerprint(data) {
		t.Fatalf("应用结果不符合预期：%+v", cur)
	}
	if m.TelemetryEnabled() {
		t.Fatal("遥测默认必须关闭")
	}
	// 缺少期望指纹也应拒绝（防篡改）
	if err := m.ApplyCloud(mustJSON(t, data), ""); err == nil {
		t.Fatal("缺少期望指纹应拒绝应用")
	}
}

// 3. LocalEdit 后漂移检测返回 Drifted；一致返回 InSync；云端更新返回 LocalAhead。
func TestDetectDriftAfterLocalEdit(t *testing.T) {
	m := NewConfigManager()
	cloud := map[string]any{"rate_limit": 100}
	cloudFP := Fingerprint(cloud)
	if err := m.ApplyCloud(mustJSON(t, map[string]any{
		"version": 1, "fingerprint": cloudFP, "data": cloud,
	}), cloudFP); err != nil {
		t.Fatalf("应用云端配置失败：%v", err)
	}
	st, err := m.DetectDrift(cloudFP)
	if err != nil || st != InSync {
		t.Fatalf("期望 InSync，得到 %v, %v", st, err)
	}

	local := map[string]any{"rate_limit": 200}
	if err := m.LocalEdit(local); err != nil {
		t.Fatalf("本地编辑失败：%v", err)
	}
	st, err = m.DetectDrift(cloudFP)
	if err != nil || st != Drifted {
		t.Fatalf("本地手改后期望 Drifted，得到 %v, %v", st, err)
	}
	if m.Current().Source != SourceLocal || m.Current().Fingerprint != Fingerprint(local) {
		t.Fatal("本地编辑未正确标记来源或重算指纹")
	}
	if st, err := m.DetectDrift(Fingerprint(local)); err != nil || st != InSync {
		t.Fatalf("采纳本地变更后应恢复 InSync，得到 %v, %v", st, err)
	}

	// 重新应用云端版本后，若云端指纹更新而本地未改，则判定 LocalAhead（云端领先）。
	if err := m.ApplyCloud(mustJSON(t, map[string]any{
		"version": 2, "fingerprint": Fingerprint(local), "data": local,
	}), Fingerprint(local)); err != nil {
		t.Fatalf("重新应用云端配置失败：%v", err)
	}
	if st, err := m.DetectDrift("sha256:" + strings.Repeat("a", 64)); err != nil || st != LocalAhead {
		t.Fatalf("期望 LocalAhead，得到 %v, %v", st, err)
	}
	if st, err := m.DetectDrift(""); err == nil || st != Unknown {
		t.Fatalf("空云端指纹期望 Unknown 与错误，得到 %v, %v", st, err)
	}
}

// 4. Rollback 恢复上一版本，无历史时报错。
func TestRollbackRestoresPreviousVersion(t *testing.T) {
	m := NewConfigManager()
	if err := m.Rollback(); err == nil {
		t.Fatal("无历史版本时回滚应报错")
	}
	v1 := map[string]any{"rate_limit": 100}
	fp1 := Fingerprint(v1)
	if err := m.ApplyCloud(mustJSON(t, map[string]any{"version": 1, "fingerprint": fp1, "data": v1}), fp1); err != nil {
		t.Fatal(err)
	}
	v2 := map[string]any{"rate_limit": 200}
	fp2 := Fingerprint(v2)
	if err := m.ApplyCloud(mustJSON(t, map[string]any{"version": 2, "fingerprint": fp2, "data": v2}), fp2); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(); err != nil {
		t.Fatalf("回滚失败：%v", err)
	}
	cur := m.Current()
	if cur.Fingerprint != fp1 || cur.Data["rate_limit"] != float64(100) {
		t.Fatalf("回滚未恢复到上一版本：%+v", cur)
	}
	if cur.Version != 3 {
		t.Fatalf("回滚应生成新的最高版本号，得到 %d", cur.Version)
	}
	// 历史窗口最多保留 3 个
	for i := 0; i < 6; i++ {
		d := map[string]any{"rate_limit": 300 + i}
		if err := m.LocalEdit(d); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.History()) > maxHistory {
		t.Fatalf("历史窗口超过 %d：%d", maxHistory, len(m.History()))
	}
}

// 5. Sanitize 仅保留白名单并递归剔除密钥类字段。
func TestSanitizeRemovesSecrets(t *testing.T) {
	input := map[string]any{
		"channel_id":     "ch_42",
		"model":          "gpt-4o",
		"api_key":        "sk-should-not-leak",
		"API_TOKEN":      "tok-secret",
		"myPassword":     "pwd",
		"license_secret": "sec",
		"extra_field":    "unknown",
		"error_types": map[string]any{
			"timeout":     4,
			"channel_key": "nested-secret",
			"TOKEN_COUNT": 9,
		},
		"nested_list": []any{
			map[string]any{"ok": "yes", "secret_info": "no"},
		},
	}
	wl := append(DefaultWhitelist(), "nested_list")
	out := Sanitize(input, wl)
	if out["channel_id"] != "ch_42" || out["model"] != "gpt-4o" {
		t.Fatalf("白名单字段丢失：%+v", out)
	}
	for _, forbidden := range []string{"api_key", "API_TOKEN", "myPassword", "license_secret", "extra_field"} {
		if _, ok := out[forbidden]; ok {
			t.Fatalf("禁止字段 %s 未被剔除：%+v", forbidden, out)
		}
	}
	errTypes, ok := out["error_types"].(map[string]any)
	if !ok || errTypes["timeout"] != 4 {
		t.Fatalf("error_types 清洗异常：%+v", out["error_types"])
	}
	if _, ok := errTypes["channel_key"]; ok {
		t.Fatal("嵌套密钥字段未被剔除")
	}
	if _, ok := errTypes["TOKEN_COUNT"]; ok {
		t.Fatal("大小写不敏感过滤失败")
	}
	list := out["nested_list"].([]any)
	nested := list[0].(map[string]any)
	if nested["ok"] != "yes" || len(nested) != 1 {
		t.Fatalf("数组内嵌套对象清洗异常：%+v", nested)
	}
	if len(Sanitize(input, nil)) != 0 {
		t.Fatal("空白名单应不放行任何字段")
	}
}

// 6. HealthAggregator 按 sample_count 加权平均。
func TestHealthAggregatorWeightedAverage(t *testing.T) {
	agg := NewHealthAggregator()
	if err := agg.Add(ChannelHealth{Channel: "ch_1", SuccessRate: 1.0, AvgLatencyMS: 100, SampleCount: 10, ErrorTypes: map[string]int{"timeout": 1}, ReportedAt: 100}); err != nil {
		t.Fatal(err)
	}
	if err := agg.Add(ChannelHealth{Channel: "ch_1", SuccessRate: 0.5, AvgLatencyMS: 400, SampleCount: 30, ErrorTypes: map[string]int{"timeout": 3, "429": 2}, ReportedAt: 200}); err != nil {
		t.Fatal(err)
	}
	avg := agg.Average()
	// (1.0*10 + 0.5*30)/40 = 0.625；(100*10 + 400*30)/40 = 325
	if math.Abs(avg.SuccessRate-0.625) > 1e-9 || math.Abs(avg.AvgLatencyMS-325) > 1e-9 {
		t.Fatalf("加权平均结果错误：%+v", avg)
	}
	if avg.SampleCount != 40 || avg.Channel != "ch_1" || avg.ReportedAt != 200 {
		t.Fatalf("聚合元信息错误：%+v", avg)
	}
	if avg.ErrorTypes["timeout"] != 4 || avg.ErrorTypes["429"] != 2 {
		t.Fatalf("错误类型合并错误：%+v", avg.ErrorTypes)
	}
	if err := agg.Add(ChannelHealth{Channel: "", SampleCount: 1}); err == nil {
		t.Fatal("空渠道样本应被拒绝")
	}
	if err := agg.Add(ChannelHealth{Channel: "ch_2", SampleCount: 0}); err == nil {
		t.Fatal("零样本应被拒绝")
	}
	empty := NewHealthAggregator().Average()
	if empty.SampleCount != 0 {
		t.Fatal("空聚合器应返回零值")
	}
}

// 7. Backoff 指数增长与 5 分钟上限（关闭抖动检验确定性序列，再检验抖动边界）。
func TestBackoffExponentialGrowthAndCap(t *testing.T) {
	b := NewBackoff(time.Second, 5*time.Minute)
	b.Jitter = 0
	want := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, 64 * time.Second, 128 * time.Second,
		256 * time.Second, 5 * time.Minute,
	}
	for i, w := range want {
		if got := b.Next(); got != w {
			t.Fatalf("第 %d 次退避期望 %v，得到 %v", i+1, w, got)
		}
	}
	if got := b.Next(); got != 5*time.Minute {
		t.Fatalf("超过上限应封顶，得到 %v", got)
	}
	b.Reset()
	if b.Failures() != 0 || b.Next() != time.Second {
		t.Fatal("Reset 后应从 base 重新开始")
	}
	// 默认 ±20% 抖动下仍不得超过 max
	j := NewBackoff(time.Second, 5*time.Minute)
	for i := 0; i < 20; i++ {
		d := j.Next()
		if d < time.Second || d > 5*time.Minute {
			t.Fatalf("抖动退避超出范围：%v", d)
		}
	}
}

// 心跳/用量 sender 注入测试（不发起 HTTP）。
func TestReportUsageHealthAndTelemetryHTTP(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer device-token" || r.Header.Get("X-Install-Id") != "install-1" || r.Header.Get("X-Machine-Id") != "machine-1" {
			t.Errorf("设备鉴权头缺失：%v", r.Header)
		}
		if r.Header.Get("X-Nonce") == "" || r.Header.Get("X-Timestamp") == "" || r.Header.Get("X-Request-Id") == "" {
			t.Errorf("防重放/请求追踪头缺失：%v", r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("解码请求失败：%v", err)
		}
		switch r.URL.Path {
		case "/v1/usage":
			if body["machine_id"] != "machine-1" || body["model"] != "m1" {
				t.Errorf("usage payload 不符：%v", body)
			}
		case "/v1/health":
			if body["machine_id"] != "machine-1" || body["channel"] != "ch1" {
				t.Errorf("health payload 不符：%v", body)
			}
		case "/v1/telemetry/report":
			if body["machine_id"] != "machine-1" || body["channel_id"] != "ch1" {
				t.Errorf("telemetry payload 不符：%v", body)
			}
			if _, ok := body["api_key"]; ok {
				t.Errorf("敏感字段泄露：%v", body)
			}
		default:
			t.Errorf("请求路径错误：%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","request_id":"r1","data":{}}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "install-1", "machine-1", "device-token", nil, "")
	if err := client.ReportUsage(context.Background(), UsageReport{Model: "m1", Requests: 2, Tokens: 5, WindowStart: 1, WindowEnd: 2}); err != nil {
		t.Fatalf("usage HTTP 上报失败：%v", err)
	}
	if err := client.ReportHealth(context.Background(), ChannelHealth{Channel: "ch1", SuccessRate: .9, SampleCount: 10}); err != nil {
		t.Fatalf("health HTTP 上报失败：%v", err)
	}
	cfg := NewTelemetryConfig()
	if err := client.ReportTelemetry(context.Background(), cfg, map[string]any{"channel_id": "ch1"}); err != nil {
		t.Fatalf("关闭遥测时应直接 no-op：%v", err)
	}
	if calls != 2 {
		t.Fatalf("遥测关闭时不应发请求，调用数=%d", calls)
	}
	cfg.Enabled = true
	if err := client.ReportTelemetry(context.Background(), cfg, map[string]any{"channel_id": "ch1", "api_key": "must-not-send", "unknown": "drop"}); err != nil {
		t.Fatalf("telemetry HTTP 上报失败：%v", err)
	}
	if calls != 3 {
		t.Fatalf("启用遥测后应恰好发一次，调用数=%d", calls)
	}
}

func TestReportUsageBatchHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/usage" {
			t.Errorf("批量 usage 路径错误：%s", r.URL.Path)
		}
		var body struct {
			Reports []UsageReport `json:"reports"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Reports) != 2 {
			t.Errorf("批量 usage 请求体不符：%+v err=%v", body, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","request_id":"r1","data":{"accepted":2}}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "install-1", "machine-1", "token", nil, "")
	if err := client.ReportUsageBatch(context.Background(), []UsageReport{
		{Model: "m1", Requests: 1, WindowStart: 1, WindowEnd: 2},
		{Model: "m2", Requests: 2, WindowStart: 2, WindowEnd: 3},
	}); err != nil {
		t.Fatalf("批量 usage HTTP 上报失败：%v", err)
	}
}

func TestReportUsageHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":50301,"message":"degraded"}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "install-1", "machine-1", "token", nil, "")
	if err := client.ReportUsage(context.Background(), UsageReport{Requests: 1, WindowStart: 1, WindowEnd: 2}); err == nil {
		t.Fatal("HTTP 503 应作为失败返回")
	}
}

func TestHeartbeatAndUsageInjectedSenders(t *testing.T) {
	var got HeartbeatRequest
	b := NewBackoff(time.Second, 5*time.Minute)
	b.Jitter = 0
	err := SendHeartbeat(func(req HeartbeatRequest) error {
		got = req
		return errors.New("云端不可达")
	}, b, HeartbeatRequest{MachineID: "sha256:abc", Version: "1.0.0", Status: "offline"})
	if err == nil || got.Nonce == "" || got.Timestamp == 0 || b.Failures() != 1 {
		t.Fatalf("心跳注入发送失败：err=%v req=%+v failures=%d", err, got, b.Failures())
	}
	if err := SendHeartbeat(func(req HeartbeatRequest) error { return nil }, b, HeartbeatRequest{MachineID: "sha256:abc"}); err != nil || b.Failures() != 0 {
		t.Fatalf("心跳成功应重置退避：err=%v failures=%d", err, b.Failures())
	}
	var report UsageReport
	if err := SendUsage(func(r UsageReport) error { report = r; return nil }, UsageReport{
		MachineID: "sha256:abc", Model: "gpt-4o", Channel: "ch_1",
		Tokens: 100, Requests: 2, WindowStart: 100, WindowEnd: 400,
	}); err != nil || report.Tokens != 100 {
		t.Fatalf("用量上报失败：err=%v report=%+v", err, report)
	}
	if err := SendUsage(func(r UsageReport) error { return nil }, UsageReport{WindowStart: 400, WindowEnd: 100}); err == nil {
		t.Fatal("非法时间窗口应被拒绝")
	}
}

// 8. 远程会话：未确认不可用 / 确认后可用 / 撤销后失效 / 过期失效。
func TestSessionLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	m := NewSessionManager()
	m.Now = func() time.Time { return now }

	code := m.IssueCode()
	if len(code) != SessionCodeLength {
		t.Fatalf("授权码长度应为 %d，得到 %q", SessionCodeLength, code)
	}
	if m.IsActive(code) {
		t.Fatal("未经用户确认的会话不可用")
	}
	if m.CommandAllowed(code, "ping") {
		t.Fatal("未确认会话 CommandAllowed 应为 false")
	}
	if err := m.Confirm(code, "log_read,diagnostics_run"); err != nil {
		t.Fatalf("用户确认失败：%v", err)
	}
	if !m.IsActive(code) {
		t.Fatal("确认后会话应可用")
	}
	if err := m.Confirm(code, "log_read"); err == nil {
		t.Fatal("一次性授权码不允许重复确认")
	}
	if !m.CommandAllowed(code, "ping") || !m.CommandAllowed(code, "health") {
		t.Fatal("白名单诊断命令应被允许")
	}
	if m.CommandAllowed(code, "rm -rf /") {
		t.Fatal("非白名单命令必须拒绝")
	}
	if err := m.Revoke(code); err != nil {
		t.Fatalf("用户中断会话失败：%v", err)
	}
	if m.IsActive(code) {
		t.Fatal("撤销后会话必须立即失效")
	}
	if err := m.Revoke(code); err == nil {
		t.Fatal("重复撤销应报错")
	}

	// 过期自动失效（会话 30 分钟后过期）
	code2 := m.IssueCode()
	if err := m.Confirm(code2, "diagnostics_run"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(m.SessionTTL + time.Second)
	if m.IsActive(code2) {
		t.Fatal("超过会话有效期应自动失效")
	}
	// 授权码 5 分钟未确认过期
	code3 := m.IssueCode()
	now = now.Add(m.CodeTTL + time.Second)
	if m.IsActive(code3) || m.Confirm(code3, "log_read") == nil {
		t.Fatal("未确认授权码过期后不得确认或激活")
	}

	audit := m.Audit()
	if len(audit) < 5 {
		t.Fatalf("审计链不完整：%d 条", len(audit))
	}
	var hasTerminate, hasVerify, hasRequest bool
	for _, a := range audit {
		if strings.Contains(a.Code, "****") == false && a.Code != "" {
			t.Fatalf("审计中授权码未打码：%s", a.Code)
		}
		switch a.Action {
		case "session.request":
			hasRequest = true
		case "session.verify":
			hasVerify = true
		case "session.terminate":
			hasTerminate = true
		}
	}
	if !hasRequest || !hasVerify || !hasTerminate {
		t.Fatal("审计缺少 request/verify/terminate 动作")
	}
}

// 快照持久化与恢复（断网降级场景）。
func TestSnapshotAndRestore(t *testing.T) {
	m := NewConfigManager()
	m.SetTelemetryEnabled(true)
	data := map[string]any{"rate_limit": 42}
	fp := Fingerprint(data)
	if err := m.ApplyCloud(mustJSON(t, map[string]any{
		"version": 1, "fingerprint": fp, "data": data,
	}), fp); err != nil {
		t.Fatal(err)
	}
	b, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := NewConfigManager()
	if err := restored.Restore(b); err != nil {
		t.Fatalf("恢复快照失败：%v", err)
	}
	if restored.Current().Fingerprint != fp || !restored.TelemetryEnabled() {
		t.Fatal("恢复后配置或遥测开关不一致")
	}
	var corrupted map[string]any
	if err := json.Unmarshal(b, &corrupted); err != nil {
		t.Fatal(err)
	}
	corrupted["current"].(map[string]any)["fingerprint"] = "sha256:bad"
	if err := restored.Restore(mustJSON(t, corrupted)); err == nil {
		t.Fatal("被篡改的快照应拒绝恢复")
	}
}
