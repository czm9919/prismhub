package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestConsoleNotifyPrefs 覆盖通知偏好读写、校验与真实 Webhook 测试投递。
func TestConsoleNotifyPrefs(t *testing.T) {
	e := newTestEnv(t)
	tok := e.registerLogin("console-user1")

	// 未认证访问必须 401。
	if code, resp := e.doCodeToken("GET", "/api/me/notifications", nil, ""); code != http.StatusUnauthorized || resp["success"] != false {
		t.Fatalf("未认证应 401，实际 code=%d resp=%v", code, resp)
	}
	// 首次读取返回默认关闭状态。
	def := dataOf(t, e.doToken("GET", "/api/me/notifications", nil, tok))
	if def["email_enabled"] != false || def["webhook_enabled"] != false {
		t.Fatalf("默认通知偏好应全部关闭：%v", def)
	}

	// 启用邮件但邮箱非法 → 400。
	if code, _ := e.doCodeToken("PUT", "/api/me/notifications", map[string]any{
		"email_enabled": true, "email_addr": "not-an-email",
	}, tok); code != http.StatusBadRequest {
		t.Fatalf("非法邮箱应 400，实际 %d", code)
	}
	// 启用 Webhook 但地址非 http(s) → 400。
	if code, _ := e.doCodeToken("PUT", "/api/me/notifications", map[string]any{
		"webhook_enabled": true, "webhook_url": "ftp://example.com/hook",
	}, tok); code != http.StatusBadRequest {
		t.Fatalf("非法 Webhook 地址应 400，实际 %d", code)
	}
	// 启用 QQ 但群组为空 → 400。
	if code, _ := e.doCodeToken("PUT", "/api/me/notifications", map[string]any{
		"qq_enabled": true,
	}, tok); code != http.StatusBadRequest {
		t.Fatalf("QQ 群组为空应 400，实际 %d", code)
	}

	// 启动本地 Webhook 接收器，验证保存与真实投递。
	type hookPayload struct {
		Event string `json:"event"`
		User  string `json:"user"`
	}
	got := make(chan hookPayload, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p hookPayload
		_ = json.Unmarshal(b, &p)
		select {
		case got <- p:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()

	saved := dataOf(t, e.doToken("PUT", "/api/me/notifications", map[string]any{
		"email_enabled": true, "email_addr": "ops@example.com",
		"webhook_enabled": true, "webhook_url": sink.URL + "/hook",
		"qq_enabled": true, "qq_group": "测试群",
	}, tok))
	if saved["email_addr"] != "ops@example.com" || saved["webhook_url"] != sink.URL+"/hook" {
		t.Fatalf("保存后的通知偏好不符：%v", saved)
	}

	tested := dataOf(t, e.doToken("POST", "/api/me/notifications/test", nil, tok))
	if tested["channel"] != "webhook" || tested["delivered"] != true {
		t.Fatalf("Webhook 测试应投递成功：%v", tested)
	}
	select {
	case p := <-got:
		if p.Event != "notify.test" || p.User != "console-user1" {
			t.Fatalf("Webhook 载荷异常：%+v", p)
		}
	default:
		t.Fatalf("本地 Webhook 接收器未收到任何请求")
	}

	// 落盘验证：重新加载数据文件仍保留偏好。
	st2, err := NewStore(e.srv.store.Path())
	if err != nil {
		t.Fatalf("重新加载存储失败：%v", err)
	}
	if p := st2.NotifyPrefs["console-user1"]; p == nil || !p.WebhookEnabled || p.QQGroup != "测试群" {
		t.Fatalf("通知偏好未持久化：%+v", p)
	}
}

// TestConsoleTeamCRUD 覆盖团队成员新增/改角色/删除与 owner 保护。
func TestConsoleTeamCRUD(t *testing.T) {
	e := newTestEnv(t)
	tok := e.registerLogin("console-user2")

	team := dataOf(t, e.doToken("GET", "/api/me/team", nil, tok))
	members, _ := team["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("初始团队应仅含 owner：%v", team)
	}
	owner := members[0].(map[string]any)
	ownerID, _ := owner["id"].(string)
	if owner["owner"] != true || owner["role"] != "管理员" || ownerID == "" {
		t.Fatalf("owner 记录不符：%v", owner)
	}

	// 非法邮箱 / 非法角色 → 400。
	if code, _ := e.doCodeToken("POST", "/api/me/team", map[string]any{"name": "张三", "email": "bad", "role": "开发者"}, tok); code != http.StatusBadRequest {
		t.Fatalf("非法邮箱应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("POST", "/api/me/team", map[string]any{"name": "张三", "email": "a@example.com", "role": "超级管理员"}, tok); code != http.StatusBadRequest {
		t.Fatalf("非法角色应 400，实际 %d", code)
	}

	created := dataOf(t, e.doToken("POST", "/api/me/team", map[string]any{
		"name": "张三", "email": "zhangsan@example.com", "role": "开发者",
	}, tok))
	id, _ := created["id"].(string)
	if id == "" || created["role"] != "开发者" || created["status"] != "正常" {
		t.Fatalf("新增成员响应异常：%v", created)
	}
	// 同邮箱再次邀请 → 409。
	if code, _ := e.doCodeToken("POST", "/api/me/team", map[string]any{
		"name": "张三丰", "email": "ZHANGSAN@example.com", "role": "只读",
	}, tok); code != http.StatusConflict {
		t.Fatalf("重复邮箱应 409，实际 %d", code)
	}

	// 修改角色。
	patched := dataOf(t, e.doToken("PATCH", "/api/me/team/"+id, map[string]any{"role": "运营"}, tok))
	if patched["role"] != "运营" {
		t.Fatalf("角色修改失败：%v", patched)
	}
	// owner 不可改角色/移除。
	if code, _ := e.doCodeToken("PATCH", "/api/me/team/"+ownerID, map[string]any{"role": "只读"}, tok); code != http.StatusBadRequest {
		t.Fatalf("修改 owner 角色应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("DELETE", "/api/me/team/"+ownerID, nil, tok); code != http.StatusBadRequest {
		t.Fatalf("移除 owner 应 400，实际 %d", code)
	}
	// 不存在的成员 → 404。
	if code, _ := e.doCodeToken("DELETE", "/api/me/team/tm-not-exist", nil, tok); code != http.StatusNotFound {
		t.Fatalf("删除不存在成员应 404，实际 %d", code)
	}

	// 删除成员。
	dataOf(t, e.doToken("DELETE", "/api/me/team/"+id, nil, tok))
	after := dataOf(t, e.doToken("GET", "/api/me/team", nil, tok))
	if list, _ := after["members"].([]any); len(list) != 1 {
		t.Fatalf("删除后应仅剩 owner：%v", after)
	}

	// 隔离性：另一账号看不到该团队数据。
	otherTok := e.registerLogin("console-user3")
	other := dataOf(t, e.doToken("GET", "/api/me/team", nil, otherTok))
	if list, _ := other["members"].([]any); len(list) != 1 {
		t.Fatalf("团队数据未按账号隔离：%v", other)
	}
}

// TestConsoleSettingsAndAdminSettings 覆盖个人设置校验与系统设置权限/校验/持久化。
func TestConsoleSettingsAndAdminSettings(t *testing.T) {
	e := newTestEnv(t)
	userTok := e.registerLogin("console-user4")
	adminTok := e.adminToken()

	// 个人设置：默认值 + 校验 + 保存。
	def := dataOf(t, e.doToken("GET", "/api/me/settings", nil, userTok))
	if def["log_level"] != "info" || def["timeout"] != "60" {
		t.Fatalf("个人设置默认值不符：%v", def)
	}
	if code, _ := e.doCodeToken("PUT", "/api/me/settings", map[string]any{"log_level": "trace"}, userTok); code != http.StatusBadRequest {
		t.Fatalf("非法日志级别应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("PUT", "/api/me/settings", map[string]any{"timeout": "9999"}, userTok); code != http.StatusBadRequest {
		t.Fatalf("超范围超时应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("PUT", "/api/me/settings", map[string]any{"api_base": "javascript:alert(1)"}, userTok); code != http.StatusBadRequest {
		t.Fatalf("非法 API 地址应 400，实际 %d", code)
	}
	saved := dataOf(t, e.doToken("PUT", "/api/me/settings", map[string]any{
		"api_base": "https://api.prismhub.cn/v1", "log_level": "warn", "timeout": "45",
	}, userTok))
	if saved["api_base"] != "https://api.prismhub.cn/v1" || saved["log_level"] != "warn" || saved["timeout"] != "45" {
		t.Fatalf("个人设置保存失败：%v", saved)
	}

	// 系统设置：普通用户 403，管理员可读写。
	if code, _ := e.doCodeToken("GET", "/api/admin/settings", nil, userTok); code != http.StatusForbidden {
		t.Fatalf("普通用户访问系统设置应 403，实际 %d", code)
	}
	adminDef := dataOf(t, e.doToken("GET", "/api/admin/settings", nil, adminTok))
	if adminDef["site_name"] != "PrismHub" || adminDef["default_timeout"] != "60" {
		t.Fatalf("系统设置默认值不符：%v", adminDef)
	}
	if code, _ := e.doCodeToken("PUT", "/api/admin/settings", map[string]any{"unknown_key": "1"}, adminTok); code != http.StatusBadRequest {
		t.Fatalf("未知系统设置项应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("PUT", "/api/admin/settings", map[string]any{"notify_webhook_url": "ftp://bad"}, adminTok); code != http.StatusBadRequest {
		t.Fatalf("非法系统设置 URL 应 400，实际 %d", code)
	}
	if code, _ := e.doCodeToken("PUT", "/api/admin/settings", map[string]any{"maintenance_mode": "yes"}, adminTok); code != http.StatusBadRequest {
		t.Fatalf("非布尔系统设置应 400，实际 %d", code)
	}
	updated := dataOf(t, e.doToken("PUT", "/api/admin/settings", map[string]any{
		"site_name": "PrismHub 测试站", "notify_email_enabled": "false",
		"notify_webhook_url": "https://hooks.example.com/prismhub", "default_timeout": "90",
	}, adminTok))
	if updated["site_name"] != "PrismHub 测试站" || updated["notify_email_enabled"] != "false" ||
		updated["notify_webhook_url"] != "https://hooks.example.com/prismhub" || updated["default_timeout"] != "90" {
		t.Fatalf("系统设置保存失败：%v", updated)
	}

	// 重新加载落盘数据 + 审计留痕。
	st2, err := NewStore(e.srv.store.Path())
	if err != nil {
		t.Fatalf("重新加载存储失败：%v", err)
	}
	if st2.SystemSettings["site_name"] != "PrismHub 测试站" {
		t.Fatalf("系统设置未持久化：%v", st2.SystemSettings)
	}
	if st2.UserSettings["console-user4"]["log_level"] != "warn" {
		t.Fatalf("个人设置未持久化：%v", st2.UserSettings["console-user4"])
	}
	foundAudit := false
	for _, a := range st2.Audit {
		if a.Action == "system.settings.update" || a.Action == "settings.user.update" || a.Action == "team.invite" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("控制台写操作缺少审计记录")
	}
}
