package main

import (
	"net/http"
	"strings"
	"testing"
)

// 本文件覆盖「管理员开通账号」这条运营通路（POST /api/admin/accounts 与 enable）。
// 为什么单独成组：关闭自助注册（PRISMHUB_REGISTER_OPEN=0）后，它是唯一能新增账号的入口，
// 一旦坏掉，运营者既不能开客户账号也不能加同事，站点等于只能自己用。
// 同时它必须比开放注册更严（只能管理员调用、可以指定角色、不受公开注册上限约束）。

func (e *testEnv) createAccount(token, username, password, role string) (int, map[string]any) {
	e.t.Helper()
	body := map[string]any{"username": username, "password": password}
	if role != "" {
		body["role"] = role
	}
	return e.doCodeToken("POST", "/api/admin/accounts", body, token)
}

func (e *testEnv) loginAs(username, password string) (int, map[string]any) {
	e.t.Helper()
	return e.doCodeToken("POST", "/api/auth/login", map[string]any{"username": username, "password": password}, "")
}

// TestAdminCreateAccountThenLogin 管理员开通的账号必须能立刻登录，且角色按请求生效。
func TestAdminCreateAccountThenLogin(t *testing.T) {
	e := newTestEnv(t)

	code, resp := e.createAccount(e.adminToken(), "acme-ops", "passw0rd!", "customer")
	if code != http.StatusOK {
		t.Fatalf("管理员建号应返回 200，实际 %d：%v", code, resp)
	}
	acct := dataOf(t, resp)
	if acct["username"] != "acme-ops" || acct["role"] != "customer" || acct["status"] != "active" {
		t.Fatalf("建号响应字段异常：%v", acct)
	}
	if _, ok := acct["password_hash"]; ok {
		t.Fatalf("建号响应不应包含口令哈希：%v", acct)
	}

	code, login := e.loginAs("acme-ops", "passw0rd!")
	if code != http.StatusOK {
		t.Fatalf("新建账号应能登录，实际 %d：%v", code, login)
	}
	if got := dataOf(t, login)["role"]; got != "customer" {
		t.Fatalf("登录返回角色应为 customer，实际 %v", got)
	}

	// 客户账号不能调用管理员接口。
	code, _ = e.doCodeToken("GET", "/api/admin/accounts", nil, dataOf(t, login)["token"].(string))
	if code != http.StatusForbidden {
		t.Fatalf("客户账号访问管理员接口应 403，实际 %d", code)
	}

	// role 缺省时按 customer 处理。
	code, resp = e.createAccount(e.adminToken(), "acme-default", "passw0rd!", "")
	if code != http.StatusOK {
		t.Fatalf("缺省角色建号应返回 200，实际 %d：%v", code, resp)
	}
	if got := dataOf(t, resp)["role"]; got != "customer" {
		t.Fatalf("缺省角色应为 customer，实际 %v", got)
	}

	// 管理员账号可以访问管理员接口，便于加同事。
	code, resp = e.createAccount(e.adminToken(), "acme-admin", "passw0rd!", "admin")
	if code != http.StatusOK {
		t.Fatalf("创建管理员账号应返回 200，实际 %d：%v", code, resp)
	}
	code, login = e.loginAs("acme-admin", "passw0rd!")
	if code != http.StatusOK {
		t.Fatalf("新建管理员应能登录，实际 %d：%v", code, login)
	}
	code, _ = e.doCodeToken("GET", "/api/admin/accounts", nil, dataOf(t, login)["token"].(string))
	if code != http.StatusOK {
		t.Fatalf("新建管理员访问管理员接口应 200，实际 %d", code)
	}
}

// TestAdminCreateAccountValidation 参数校验必须逐项给出可读中文提示，且不能真的落库。
func TestAdminCreateAccountValidation(t *testing.T) {
	e := newTestEnv(t)
	token := e.adminToken()
	before := len(e.srv.store.Accounts)

	cases := []struct {
		name     string
		username string
		password string
		role     string
		wantCode int
		wantMsg  string
	}{
		{"用户名过短", "ab", "passw0rd!", "customer", http.StatusBadRequest, "至少 3"},
		{"密码过短", "okname", "1234567", "customer", http.StatusBadRequest, "至少 8"},
		{"角色非法", "okname", "passw0rd!", "root", http.StatusBadRequest, "admin 或 customer"},
	}
	for _, c := range cases {
		code, resp := e.createAccount(token, c.username, c.password, c.role)
		if code != c.wantCode {
			t.Fatalf("%s：期望 %d，实际 %d（%v）", c.name, c.wantCode, code, resp)
		}
		if msg, _ := resp["message"].(string); !strings.Contains(msg, c.wantMsg) {
			t.Fatalf("%s：提示应包含「%s」，实际「%s」", c.name, c.wantMsg, msg)
		}
	}

	if code, resp := e.createAccount(token, "dup-user", "passw0rd!", "customer"); code != http.StatusOK {
		t.Fatalf("首次建号应成功，实际 %d：%v", code, resp)
	}
	// 重名判断大小写不敏感，与开放注册保持一致。
	code, resp := e.createAccount(token, "DUP-User", "passw0rd!", "customer")
	if code != http.StatusConflict {
		t.Fatalf("重名建号应 409，实际 %d：%v", code, resp)
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "已存在") {
		t.Fatalf("重名提示应包含「已存在」，实际「%s」", msg)
	}

	if after := len(e.srv.store.Accounts); after != before+1 {
		t.Fatalf("校验失败的请求不应落库：期望 %d 个账号，实际 %d", before+1, after)
	}
}

// TestAdminCreateAccountRequiresAdmin 匿名与客户账号都不得调用建号接口。
func TestAdminCreateAccountRequiresAdmin(t *testing.T) {
	e := newTestEnv(t)

	if code, _ := e.createAccount("", "anon-user", "passw0rd!", "customer"); code != http.StatusUnauthorized {
		t.Fatalf("匿名建号应 401，实际 %d", code)
	}

	code, reg := e.doCodeToken("POST", "/api/auth/register", map[string]any{"username": "plain-cust", "password": "pass123"}, "")
	if code != http.StatusOK {
		t.Fatalf("客户自助注册应成功，实际 %d：%v", code, reg)
	}
	_, login := e.loginAs("plain-cust", "pass123")
	tok, _ := dataOf(t, login)["token"].(string)
	if code, resp := e.createAccount(tok, "escalate", "passw0rd!", "admin"); code != http.StatusForbidden {
		t.Fatalf("客户账号建号应 403，实际 %d：%v", code, resp)
	}
}

// TestAdminCreateAccountIgnoresMaxAccounts 账号总数上限只约束公开注册。
// 这条边界很关键：上限被刷满之后，运营者必须仍能开通客户账号，否则只能改数据文件。
func TestAdminCreateAccountIgnoresMaxAccounts(t *testing.T) {
	e := newTestEnv(t)
	e.srv.SetRegisterPolicy(true, len(e.srv.store.Accounts)) // 上限 = 当前账号数，公开注册必然 403

	code, resp := e.doCodeToken("POST", "/api/auth/register", map[string]any{"username": "blocked-by-cap", "password": "pass123"}, "")
	if code != http.StatusForbidden || !strings.Contains(resp["message"].(string), "上限") {
		t.Fatalf("到达上限时公开注册应 403，实际 %d：%v", code, resp)
	}

	if code, resp := e.createAccount(e.adminToken(), "cap-bypass", "passw0rd!", "customer"); code != http.StatusOK {
		t.Fatalf("管理员建号不应受账号上限约束，实际 %d：%v", code, resp)
	}
	if code, _ := e.loginAs("cap-bypass", "passw0rd!"); code != http.StatusOK {
		t.Fatalf("上限外新建的账号应能登录，实际 %d", code)
	}
}

// TestAdminDisableEnableAccount 禁用 → 恢复的闭环，且禁用必须立刻让旧 token 失效。
func TestAdminDisableEnableAccount(t *testing.T) {
	e := newTestEnv(t)
	token := e.adminToken()

	code, resp := e.createAccount(token, "toggle-user", "passw0rd!", "customer")
	if code != http.StatusOK {
		t.Fatalf("建号应成功，实际 %d：%v", code, resp)
	}
	id := dataOf(t, resp)["id"].(string)

	_, login := e.loginAs("toggle-user", "passw0rd!")
	userTok, _ := dataOf(t, login)["token"].(string)
	if code, _ := e.doCodeToken("GET", "/api/auth/me", nil, userTok); code != http.StatusOK {
		t.Fatalf("新账号的会话应可用，实际 %d", code)
	}

	if code, resp := e.doCodeToken("POST", "/api/admin/accounts/"+id+"/disable", nil, token); code != http.StatusOK {
		t.Fatalf("禁用应成功，实际 %d：%v", code, resp)
	}
	if code, _ := e.doCodeToken("GET", "/api/auth/me", nil, userTok); code != http.StatusUnauthorized {
		t.Fatalf("禁用后旧会话应立即失效（401），实际 %d", code)
	}
	code, resp = e.loginAs("toggle-user", "passw0rd!")
	if code != http.StatusUnauthorized {
		t.Fatalf("禁用后登录应 401，实际 %d：%v", code, resp)
	}

	// 禁用后列表里状态应如实反映。
	_, list := e.doCodeToken("GET", "/api/admin/accounts", nil, token)
	found := false
	for _, item := range list["data"].(map[string]any)["accounts"].([]any) {
		row := item.(map[string]any)
		if row["id"] == id {
			found = true
			if row["status"] != "disabled" {
				t.Fatalf("列表状态应为 disabled，实际 %v", row["status"])
			}
		}
	}
	if !found {
		t.Fatalf("账号列表应包含刚创建的账号 %s", id)
	}

	if code, resp := e.doCodeToken("POST", "/api/admin/accounts/"+id+"/enable", nil, token); code != http.StatusOK {
		t.Fatalf("恢复应成功，实际 %d：%v", code, resp)
	}
	if code, _ := e.loginAs("toggle-user", "passw0rd!"); code != http.StatusOK {
		t.Fatalf("恢复后应能重新登录，实际 %d", code)
	}
	// 幂等：重复恢复返回 200 且 changed=false。
	code, resp = e.doCodeToken("POST", "/api/admin/accounts/"+id+"/enable", nil, token)
	if code != http.StatusOK || dataOf(t, resp)["changed"] != false {
		t.Fatalf("重复恢复应 200 且 changed=false，实际 %d：%v", code, resp)
	}
	// 不存在的账号返回 404。
	if code, _ := e.doCodeToken("POST", "/api/admin/accounts/acc-missing/enable", nil, token); code != http.StatusNotFound {
		t.Fatalf("恢复不存在的账号应 404，实际 %d", code)
	}
}

// TestAdminCreateAccountAudited 建号、禁用、恢复都要留痕，否则出问题无法追溯是谁开的号。
func TestAdminCreateAccountAudited(t *testing.T) {
	e := newTestEnv(t)
	token := e.adminToken()
	_, resp := e.createAccount(token, "audit-target", "passw0rd!", "customer")
	id := dataOf(t, resp)["id"].(string)
	e.doCodeToken("POST", "/api/admin/accounts/"+id+"/disable", nil, token)
	e.doCodeToken("POST", "/api/admin/accounts/"+id+"/enable", nil, token)

	_, audit := e.doCodeToken("GET", "/api/audit", nil, token)
	items, _ := audit["data"].(map[string]any)["items"].([]any)
	seen := map[string]bool{}
	for _, it := range items {
		row, ok := it.(map[string]any)
		if !ok {
			continue
		}
		action, _ := row["action"].(string)
		target, _ := row["target"].(string)
		if target != id {
			continue
		}
		switch action {
		case "account.create", "account.disable", "account.enable":
			seen[action] = true
		}
	}
	for _, want := range []string{"account.create", "account.disable", "account.enable"} {
		if !seen[want] {
			t.Fatalf("审计日志缺少 %s 记录（已记录：%v）", want, seen)
		}
	}
}
