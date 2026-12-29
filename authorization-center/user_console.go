package main

// user_console.go —— 用户控制台与运营后台「真实数据」收口：
//   - 通知偏好：GET/PUT /api/me/notifications，POST /api/me/notifications/test（真实 Webhook 投递测试）
//   - 团队成员：GET/POST /api/me/team，PATCH/DELETE /api/me/team/{id}
//   - 个人设置：GET/PUT /api/me/settings
//   - 系统设置：GET/PUT /api/admin/settings
//
// 全部数据按账号 username 隔离并落盘到 authcenter.json（随 prismhub_authdata 卷持久化），
// 旧数据文件缺字段时由 ensureConsoleFields 惰性补齐，保持向后兼容。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// NotifyPref 为单个账号的通知渠道偏好。
type NotifyPref struct {
	EmailEnabled   bool   `json:"email_enabled"`
	EmailAddr      string `json:"email_addr"`
	WebhookEnabled bool   `json:"webhook_enabled"`
	WebhookURL     string `json:"webhook_url"`
	QQEnabled      bool   `json:"qq_enabled"`
	QQGroup        string `json:"qq_group"`
	UpdatedAt      int64  `json:"updated_at"`
}

// TeamMember 为账号名下的团队成员记录（owner 为账号自身，不可移除/改角色）。
type TeamMember struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Role     string `json:"role"`   // 管理员 / 开发者 / 运营 / 只读
	Status   string `json:"status"` // 正常 / 已停用
	JoinedAt int64  `json:"joined_at"`
	Owner    bool   `json:"owner,omitempty"`
}

// 团队角色白名单（与前端下拉选项一致）。
var teamRoles = map[string]bool{"管理员": true, "开发者": true, "运营": true, "只读": true}

// 个人设置键与默认值。
var userSettingDefaults = map[string]string{
	"api_base":  "",
	"log_level": "info",
	"timeout":   "60",
}

// 系统设置白名单与默认值（运营后台「系统设置」真实存储）。
var systemSettingDefaults = map[string]string{
	"site_name":              "PrismHub",
	"support_email":          "ops@prismhub.cn",
	"default_timeout":        "60",
	"maintenance_mode":       "false",
	"notify_email_enabled":   "true",
	"notify_email_target":    "ops@prismhub.cn",
	"notify_gotify_enabled":  "false",
	"notify_gotify_url":      "",
	"notify_webhook_enabled": "false",
	"notify_webhook_url":     "",
	"pay_alipay_enabled":     "true",
	"pay_wechat_enabled":     "true",
	"pay_bank_enabled":       "true",
}

// ensureConsoleFields 为旧版数据文件补齐控制台扩展字段（调用方需持有 Store 写锁或处于初始化阶段）。
func (s *Store) ensureConsoleFields() {
	if s.NotifyPrefs == nil {
		s.NotifyPrefs = map[string]*NotifyPref{}
	}
	if s.TeamMembers == nil {
		s.TeamMembers = map[string][]*TeamMember{}
	}
	if s.UserSettings == nil {
		s.UserSettings = map[string]map[string]string{}
	}
	if s.SystemSettings == nil {
		s.SystemSettings = map[string]string{}
	}
	// 系统设置缺省键补齐；已有值不覆盖。
	for k, v := range systemSettingDefaults {
		if _, ok := s.SystemSettings[k]; !ok {
			s.SystemSettings[k] = v
		}
	}
}

// validEmail 校验邮箱格式（允许空串由调用方决定是否必填）。
func validEmail(s string) bool {
	if strings.ContainsAny(s, "\r\n") {
		return false
	}
	_, err := mail.ParseAddress(s)
	return err == nil
}

var httpURLPattern = regexp.MustCompile(`^https?://[^\s/]+`)

// validHTTPURL 校验 Webhook 地址为 http/https 且带主机名。
func validHTTPURL(raw string) bool {
	if len(raw) > 512 || !httpURLPattern.MatchString(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// cloneNotifyPref 返回偏好的深拷贝，避免响应编码期间与写锁竞争。
func cloneNotifyPref(p *NotifyPref) *NotifyPref {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// defaultNotifyPref 首次访问时按账号生成默认通知偏好。
func defaultNotifyPref(acct *Account) *NotifyPref {
	return &NotifyPref{
		EmailEnabled: false,
		EmailAddr:    "",
		QQEnabled:    false,
		QQGroup:      "",
		UpdatedAt:    time.Now().Unix(),
	}
}

// ownerMember 构造账号所有者对应的团队记录。
func ownerMember(acct *Account) *TeamMember {
	if acct == nil {
		return nil
	}
	return &TeamMember{
		ID:       "owner-" + acct.ID,
		Name:     acct.Username,
		Email:    "",
		Role:     "管理员",
		Status:   "正常",
		JoinedAt: acct.CreatedAt,
		Owner:    true,
	}
}

// viewTeamLocked 返回当前账号的团队列表（无数据时惰性写入 owner）。
func (s *Store) viewTeamLocked(acct *Account) []*TeamMember {
	list := s.TeamMembers[acct.Username]
	if len(list) == 0 {
		owner := ownerMember(acct)
		list = []*TeamMember{owner}
		s.TeamMembers[acct.Username] = list
		s.saveLocked()
	}
	out := make([]*TeamMember, 0, len(list))
	for _, m := range list {
		if m != nil {
			cp := *m
			out = append(out, &cp)
		}
	}
	return out
}

// handleMeNotifications 处理 GET/PUT /api/me/notifications。
func (s *Server) handleMeNotifications(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		pref, exists := s.store.NotifyPrefs[acct.Username]
		if !exists || pref == nil {
			pref = defaultNotifyPref(acct)
			s.store.NotifyPrefs[acct.Username] = pref
			s.store.saveLocked()
		}
		cp := cloneNotifyPref(pref)
		s.store.mu.Unlock()
		ok(w, cp)
	case http.MethodPut:
		var req NotifyPref
		if err := decodeJSON(r, &req); err != nil {
			bad(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		req.EmailAddr = strings.TrimSpace(req.EmailAddr)
		req.WebhookURL = strings.TrimSpace(req.WebhookURL)
		req.QQGroup = strings.TrimSpace(req.QQGroup)
		if req.EmailEnabled {
			if req.EmailAddr == "" || !validEmail(req.EmailAddr) {
				bad(w, http.StatusBadRequest, "启用邮件通知时必须填写合法邮箱地址")
				return
			}
		} else if req.EmailAddr != "" && !validEmail(req.EmailAddr) {
			bad(w, http.StatusBadRequest, "邮箱地址格式不正确")
			return
		}
		if req.WebhookEnabled {
			if req.WebhookURL == "" || !validHTTPURL(req.WebhookURL) {
				bad(w, http.StatusBadRequest, "启用 Webhook 时必须填写 http(s) 地址")
				return
			}
		} else if req.WebhookURL != "" && !validHTTPURL(req.WebhookURL) {
			bad(w, http.StatusBadRequest, "Webhook 地址格式不正确")
			return
		}
		if req.QQEnabled && req.QQGroup == "" {
			bad(w, http.StatusBadRequest, "启用 QQ 机器人时必须填写通知群组")
			return
		}
		if len(req.EmailAddr) > 254 || len(req.WebhookURL) > 512 || len(req.QQGroup) > 128 {
			bad(w, http.StatusBadRequest, "字段长度超出限制")
			return
		}
		if req.QQGroup != "" && !validText(req.QQGroup) {
			bad(w, http.StatusBadRequest, "通知群组包含非法字符")
			return
		}
		req.UpdatedAt = time.Now().Unix()
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		cp := req
		s.store.NotifyPrefs[acct.Username] = &cp
		s.store.audit("notify.update", acct.Username,
			"email="+strconv.FormatBool(req.EmailEnabled)+" webhook="+strconv.FormatBool(req.WebhookEnabled)+" qq="+strconv.FormatBool(req.QQEnabled))
		s.store.save()
		s.store.mu.Unlock()
		ok(w, cp)
	default:
		bad(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

// validText 过滤控制字符，避免审计日志与通知内容被注入。
func validText(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f {
			return false
		}
	}
	return true
}

// handleMeNotificationsTest 处理 POST /api/me/notifications/test：
// 启用 Webhook 时真实投递一次 JSON 测试通知（5 秒超时），未启用时返回已记录状态。
func (s *Server) handleMeNotificationsTest(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	s.store.mu.Lock()
	s.store.ensureConsoleFields()
	pref := s.store.NotifyPrefs[acct.Username]
	if pref == nil {
		pref = defaultNotifyPref(acct)
		s.store.NotifyPrefs[acct.Username] = pref
		s.store.saveLocked()
	}
	cp := cloneNotifyPref(pref)
	s.store.mu.Unlock()

	channel, delivered, detail, status := "", false, "", 0
	switch {
	case cp.WebhookEnabled && cp.WebhookURL != "":
		channel = "webhook"
		payload, _ := json.Marshal(map[string]any{
			"event": "notify.test",
			"site":  "PrismHub",
			"user":  acct.Username,
			"text":  "PrismHub 通知渠道测试：Webhook 投递成功",
			"time":  time.Now().Unix(),
		})
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Post(cp.WebhookURL, "application/json", bytes.NewReader(payload))
		if err != nil {
			detail = "Webhook 投递失败：" + err.Error()
		} else {
			status = resp.StatusCode
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				delivered = true
				detail = "测试通知已投递到 Webhook"
			} else {
				detail = "Webhook 返回非 2xx 状态码：" + strconv.Itoa(resp.StatusCode)
			}
		}
	case cp.EmailEnabled && cp.EmailAddr != "":
		channel = "email"
		detail = "邮件通知已记录（授权中心未配置 SMTP 时不会实际发送）"
	case cp.QQEnabled:
		channel = "qq"
		detail = "QQ 机器人通知已记录（需网关侧机器人投递）"
	default:
		channel = "none"
		detail = "尚未启用任何通知渠道"
	}

	s.store.mu.Lock()
	s.store.audit("notify.test", acct.Username, "channel="+channel+" delivered="+strconv.FormatBool(delivered))
	s.store.save()
	s.store.mu.Unlock()

	ok(w, map[string]any{
		"channel":   channel,
		"delivered": delivered,
		"status":    status,
		"detail":    detail,
		"time":      time.Now().Unix(),
	})
}

// handleMeTeam 处理 GET/POST /api/me/team。
func (s *Server) handleMeTeam(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		list := s.store.viewTeamLocked(acct)
		s.store.mu.Unlock()
		ok(w, map[string]any{"members": list, "total": len(list)})
	case http.MethodPost:
		var req struct {
			Name  string `json:"name"`
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		if err := decodeJSON(r, &req); err != nil {
			bad(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Email = strings.TrimSpace(req.Email)
		req.Role = strings.TrimSpace(req.Role)
		if req.Name == "" || len(req.Name) > 64 || !validText(req.Name) {
			bad(w, http.StatusBadRequest, "成员姓名不能为空且不超过 64 字符")
			return
		}
		if !validEmail(req.Email) {
			bad(w, http.StatusBadRequest, "成员邮箱格式不正确")
			return
		}
		if req.Role == "" {
			req.Role = "只读"
		}
		if !teamRoles[req.Role] {
			bad(w, http.StatusBadRequest, "角色仅支持：管理员 / 开发者 / 运营 / 只读")
			return
		}
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		list := s.store.TeamMembers[acct.Username]
		if len(list) == 0 {
			list = []*TeamMember{ownerMember(acct)}
		}
		lower := strings.ToLower(req.Email)
		for _, m := range list {
			if m != nil && strings.ToLower(m.Email) == lower {
				s.store.mu.Unlock()
				bad(w, http.StatusConflict, "该邮箱已在团队中")
				return
			}
		}
		member := &TeamMember{
			ID:       "tm-" + randomHex(6),
			Name:     req.Name,
			Email:    req.Email,
			Role:     req.Role,
			Status:   "正常",
			JoinedAt: time.Now().Unix(),
		}
		list = append(list, member)
		s.store.TeamMembers[acct.Username] = list
		s.store.audit("team.invite", acct.Username, "member="+member.Email+" role="+member.Role)
		s.store.save()
		s.store.mu.Unlock()
		ok(w, member)
	default:
		bad(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

// findMemberLocked 按 ID 定位成员及下标（调用方需持有锁）。
func findMemberLocked(list []*TeamMember, id string) (int, *TeamMember) {
	for i, m := range list {
		if m != nil && m.ID == id {
			return i, m
		}
	}
	return -1, nil
}

// handleMeTeamItem 处理 PATCH/DELETE /api/me/team/{id}。
func (s *Server) handleMeTeamItem(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		bad(w, http.StatusBadRequest, "成员 ID 不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureConsoleFields()
	list := s.store.TeamMembers[acct.Username]
	if len(list) == 0 {
		list = []*TeamMember{ownerMember(acct)}
		s.store.TeamMembers[acct.Username] = list
	}
	idx, member := findMemberLocked(list, id)
	if member == nil {
		bad(w, http.StatusNotFound, "成员不存在")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		if member.Owner {
			bad(w, http.StatusBadRequest, "账号所有者角色不可修改")
			return
		}
		var req struct {
			Role   string `json:"role"`
			Status string `json:"status"`
		}
		if err := decodeJSON(r, &req); err != nil {
			bad(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		req.Role = strings.TrimSpace(req.Role)
		req.Status = strings.TrimSpace(req.Status)
		if req.Role != "" {
			if !teamRoles[req.Role] {
				bad(w, http.StatusBadRequest, "角色仅支持：管理员 / 开发者 / 运营 / 只读")
				return
			}
			member.Role = req.Role
		}
		if req.Status != "" {
			if req.Status != "正常" && req.Status != "已停用" {
				bad(w, http.StatusBadRequest, "状态仅支持：正常 / 已停用")
				return
			}
			member.Status = req.Status
		}
		s.store.audit("team.update", acct.Username, "member="+member.Email+" role="+member.Role+" status="+member.Status)
		s.store.save()
		cp := *member
		ok(w, &cp)
	case http.MethodDelete:
		if member.Owner {
			bad(w, http.StatusBadRequest, "不可移除账号所有者")
			return
		}
		removed := member.Email
		s.store.TeamMembers[acct.Username] = append(list[:idx], list[idx+1:]...)
		s.store.audit("team.remove", acct.Username, "member="+removed)
		s.store.save()
		ok(w, map[string]any{"removed": id})
	default:
		bad(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

// handleMeSettings 处理 GET/PUT /api/me/settings（个人接入设置）。
func (s *Server) handleMeSettings(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		cur := s.store.UserSettings[acct.Username]
		out := map[string]string{}
		for k, v := range userSettingDefaults {
			out[k] = v
		}
		for k, v := range cur {
			if _, allowed := userSettingDefaults[k]; allowed {
				out[k] = v
			}
		}
		s.store.mu.Unlock()
		ok(w, out)
	case http.MethodPut:
		var req map[string]string
		if err := decodeJSON(r, &req); err != nil {
			bad(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		clean := map[string]string{}
		for k, v := range req {
			if _, allowed := userSettingDefaults[k]; !allowed {
				bad(w, http.StatusBadRequest, "不支持的设置项："+k)
				return
			}
			v = strings.TrimSpace(v)
			switch k {
			case "api_base":
				if v != "" && !validHTTPURL(v) {
					bad(w, http.StatusBadRequest, "API 地址必须为 http(s) 地址")
					return
				}
				if len(v) > 256 {
					bad(w, http.StatusBadRequest, "API 地址过长")
					return
				}
			case "log_level":
				if v != "info" && v != "warn" && v != "error" && v != "debug" {
					bad(w, http.StatusBadRequest, "日志级别仅支持 info / warn / error / debug")
					return
				}
			case "timeout":
				n, err := strconv.Atoi(v)
				if err != nil || n < 5 || n > 600 {
					bad(w, http.StatusBadRequest, "请求超时需为 5~600 的整数（秒）")
					return
				}
			}
			clean[k] = v
		}
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		if s.store.UserSettings[acct.Username] == nil {
			s.store.UserSettings[acct.Username] = map[string]string{}
		}
		for k, v := range clean {
			s.store.UserSettings[acct.Username][k] = v
		}
		out := map[string]string{}
		for k, v := range userSettingDefaults {
			out[k] = v
		}
		for k, v := range s.store.UserSettings[acct.Username] {
			if _, allowed := userSettingDefaults[k]; allowed {
				out[k] = v
			}
		}
		s.store.audit("settings.user.update", acct.Username, "keys="+strings.Join(sortedKeys(clean), ","))
		s.store.save()
		s.store.mu.Unlock()
		ok(w, out)
	default:
		bad(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// handleAdminSettings 处理 GET/PUT /api/admin/settings（系统设置，需管理员 token）。
func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		out := map[string]string{}
		for k, v := range s.store.SystemSettings {
			if _, allowed := systemSettingDefaults[k]; allowed {
				out[k] = v
			}
		}
		s.store.mu.Unlock()
		ok(w, out)
	case http.MethodPut:
		var req map[string]string
		if err := decodeJSON(r, &req); err != nil {
			bad(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		clean := map[string]string{}
		for k, v := range req {
			if _, allowed := systemSettingDefaults[k]; !allowed {
				bad(w, http.StatusBadRequest, "不支持的系统设置项："+k)
				return
			}
			v = strings.TrimSpace(v)
			switch k {
			case "site_name":
				if v == "" || len(v) > 64 || !validText(v) {
					bad(w, http.StatusBadRequest, "站点名称不能为空且不超过 64 字符")
					return
				}
			case "support_email", "notify_email_target":
				if v != "" && !validEmail(v) {
					bad(w, http.StatusBadRequest, "邮箱地址格式不正确")
					return
				}
			case "notify_webhook_url", "notify_gotify_url":
				if v != "" && !validHTTPURL(v) {
					bad(w, http.StatusBadRequest, "URL 必须为 http(s) 地址")
					return
				}
			case "default_timeout":
				n, err := strconv.Atoi(v)
				if err != nil || n < 5 || n > 600 {
					bad(w, http.StatusBadRequest, "默认超时需为 5~600 的整数（秒）")
					return
				}
			case "maintenance_mode", "notify_email_enabled", "notify_gotify_enabled", "notify_webhook_enabled",
				"pay_alipay_enabled", "pay_wechat_enabled", "pay_bank_enabled":
				if v != "true" && v != "false" {
					bad(w, http.StatusBadRequest, k+" 仅支持 true / false")
					return
				}
			}
			clean[k] = v
		}
		s.store.mu.Lock()
		s.store.ensureConsoleFields()
		for k, v := range clean {
			s.store.SystemSettings[k] = v
		}
		out := map[string]string{}
		for k, v := range s.store.SystemSettings {
			if _, allowed := systemSettingDefaults[k]; allowed {
				out[k] = v
			}
		}
		s.store.audit("system.settings.update", "system", "by="+acct.Username+" keys="+strings.Join(sortedKeys(clean), ","))
		s.store.save()
		s.store.mu.Unlock()
		ok(w, out)
	default:
		bad(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}
