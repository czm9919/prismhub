// console_api.go —— CLOUD-BRIDGE.md §7 中六条「用户自助 / 运营管理」接口的真实实现。
//
// 补齐清单（此前仅有 docs 定义、无对应 handler）：
//   - GET/POST /api/console/plugins  用户自助查看可装插件、安装/卸载
//   - GET/POST /api/console/config   用户自助查看/发布配置模板（密文信封）
//   - GET      /api/console/usage    用户查看本账号用量汇总
//   - GET/POST /api/console/alerts   用户告警规则查询/新增/更新/删除
//   - GET/POST /api/admin/skus       运营 SKU 查询/新增/更新
//   - POST     /api/admin/licenses/revoke  运营按 lic_id 撤销授权
//
// 设计约束：
//   - 用户侧接口一律受 username 约束：只能看到并操作 customer == 当前账号 username 的数据（admin 亦然）；
//   - 告警规则、插件安装记录按 username 隔离并落盘 authcenter.json；
//   - 配置模板为全局命名空间，用户发布时带 Owner 归属，禁止覆盖他人或系统级模板；
//   - 复用既有 {success,data,message} + 中文错误提示，不改变旧接口行为。

package main

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PluginInstall 为某账号对某插件的安装记录（用户自助安装/卸载）。
type PluginInstall struct {
	Username  string `json:"username"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Status    string `json:"status"` // installed / uninstalled
	UpdatedAt int64  `json:"updated_at"`
}

// AlertRule 为用户自定义告警规则。
type AlertRule struct {
	ID        string   `json:"id"`
	Username  string   `json:"username"`
	Name      string   `json:"name"`
	Metric    string   `json:"metric"` // error_rate / latency_p95 / cost_daily / channel_down / quota_usage
	Op        string   `json:"op"`     // > >= < <=
	Threshold float64  `json:"threshold"`
	Window    string   `json:"window"`   // 5m / 15m / 1h / 1d
	Channels  []string `json:"channels"` // email / webhook / qq
	Enabled   bool     `json:"enabled"`
	UpdatedAt int64    `json:"updated_at"`
}

// 告警规则字段白名单，避免任意值进入存储后无法被消费端解释。
var (
	alertMetrics  = map[string]bool{"error_rate": true, "latency_p95": true, "cost_daily": true, "channel_down": true, "quota_usage": true}
	alertOps      = map[string]bool{">": true, ">=": true, "<": true, "<=": true}
	alertWindows  = map[string]bool{"5m": true, "15m": true, "1h": true, "1d": true}
	alertChannels = map[string]bool{"email": true, "webhook": true, "qq": true}
)

const (
	maxAlertRules     = 50
	consolePluginPage = 200
)

// ensureConsoleAPIFields 惰性初始化本文件新增的存储字段（调用方需持有 Store 写锁或处于初始化阶段）。
func (s *Store) ensureConsoleAPIFields() {
	if s.PluginInstalls == nil {
		s.PluginInstalls = map[string]map[string]*PluginInstall{}
	}
	if s.AlertRules == nil {
		s.AlertRules = map[string][]*AlertRule{}
	}
}

func (s *Server) registerConsoleRoutes(mux *http.ServeMux, admin func(http.HandlerFunc) http.Handler) {
	auth := func(h http.HandlerFunc) http.Handler { return authenticate(h, s) }

	mux.Handle("GET /api/console/plugins", auth(s.handleConsolePlugins))
	mux.Handle("POST /api/console/plugins", auth(s.handleConsolePlugins))
	mux.Handle("GET /api/console/config", auth(s.handleConsoleConfig))
	mux.Handle("POST /api/console/config", auth(s.handleConsoleConfig))
	mux.Handle("GET /api/console/usage", auth(s.handleConsoleUsage))
	mux.Handle("GET /api/console/alerts", auth(s.handleConsoleAlerts))
	mux.Handle("POST /api/console/alerts", auth(s.handleConsoleAlerts))

	mux.Handle("GET /api/admin/skus", admin(s.handleAdminSKUs))
	mux.Handle("POST /api/admin/skus", admin(s.handleAdminSKUs))
	mux.Handle("POST /api/admin/licenses/revoke", admin(s.handleAdminRevokeLicense))
}

// grantedSKUsLocked 汇总某账号当前有效的 SKU 列表（未撤销、未冻结、未过期）。
// 调用方需持有 Store 读锁或写锁。授权 SKU 是插件可装与下发的前提。
func (s *Server) grantedSKUsLocked(username string, now int64) []string {
	seen := map[string]bool{}
	var out []string
	for _, rec := range s.store.Licenses {
		if rec == nil || rec.Customer != username {
			continue
		}
		if rec.Revoked || rec.Frozen || (rec.ExpiresAt > 0 && rec.ExpiresAt < now) {
			continue
		}
		if _, revokedInMap := s.store.Revoked[rec.LicID]; revokedInMap {
			continue
		}
		if rec.SKU == "" || seen[rec.SKU] {
			continue
		}
		seen[rec.SKU] = true
		out = append(out, rec.SKU)
	}
	sort.Strings(out)
	return out
}

// licIDsOfUserLocked 返回某账号名下全部授权编号（用于用量归属过滤）。
func (s *Server) licIDsOfUserLocked(username string) map[string]bool {
	out := map[string]bool{}
	for licID, rec := range s.store.Licenses {
		if rec != nil && rec.Customer == username {
			out[licID] = true
		}
	}
	return out
}

// handleConsolePlugins 处理 GET/POST /api/console/plugins（需有效 token）。
//
// GET 返回插件目录与该账号的可装/已装状态；POST 执行安装或卸载。
// 可装判定与频谱一致：PluginRelease.RequiredSKU 为空或落在账号有效 SKU 内。
func (s *Server) handleConsolePlugins(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	if r.Method == http.MethodGet {
		now := time.Now().Unix()
		s.store.mu.RLock()
		granted := s.grantedSKUsLocked(acct.Username, now)
		// 归一为产品编码后比较：骨架 SKU（pro_bundle）与插件 manifest 要求的
		// 产品编码（prismhub.pro）指向同一档套餐，见 sku_alias.go。
		grantedSet := map[string]bool{}
		for _, g := range granted {
			grantedSet[canonicalSKU(g)] = true
		}
		installs := s.store.PluginInstalls[acct.Username]
		names := make([]string, 0, len(s.store.PluginReleases))
		for name := range s.store.PluginReleases {
			names = append(names, name)
		}
		sort.Strings(names)
		items := make([]map[string]any, 0, len(names))
		for _, name := range names {
			var stable *PluginRelease
			for _, rel := range s.store.PluginReleases[name] {
				if rel != nil && !rel.Revoked && rel.Stable {
					stable = rel
				}
			}
			if stable == nil {
				continue
			}
			allowed := stable.RequiredSKU == "" || grantedSet[canonicalSKU(stable.RequiredSKU)]
			installed := false
			var installedAt int64
			if inst := installs[name]; inst != nil && inst.Status == "installed" {
				installed = true
				installedAt = inst.UpdatedAt
			}
			items = append(items, map[string]any{
				"name":         stable.Name,
				"version":      stable.Version,
				"display_name": stable.DisplayName,
				"description":  stable.Description,
				"required_sku": stable.RequiredSKU,
				"runtime":      stable.Runtime,
				"permissions":  stable.Permissions,
				"allowed":      allowed,
				"installed":    installed,
				"installed_at": installedAt,
			})
			if len(items) >= consolePluginPage {
				break
			}
		}
		s.store.mu.RUnlock()
		ok(w, map[string]any{"items": items, "total": len(items), "granted_skus": granted})
		return
	}

	// POST：安装 / 卸载
	var req struct {
		Name    string `json:"name"`
		Action  string `json:"action"` // install / uninstall
		Version string `json:"version"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Action = strings.TrimSpace(req.Action)
	if req.Name == "" {
		bad(w, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	if req.Action != "install" && req.Action != "uninstall" {
		bad(w, http.StatusBadRequest, "不支持的操作（仅支持 install / uninstall）")
		return
	}
	now := time.Now().Unix()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureConsoleAPIFields()

	var stable *PluginRelease
	for _, rel := range s.store.PluginReleases[req.Name] {
		if rel != nil && !rel.Revoked && rel.Stable {
			stable = rel
		}
	}
	if stable == nil {
		bad(w, http.StatusNotFound, "插件不存在或已下架")
		return
	}
	if req.Action == "install" {
		granted := s.grantedSKUsLocked(acct.Username, now)
		allowed := stable.RequiredSKU == ""
		for _, g := range granted {
			// 归一比较：pro_bundle 与 prismhub.pro 视为同一档套餐（sku_alias.go）。
			if skuGatesMatch(g, stable.RequiredSKU) {
				allowed = true
				break
			}
		}
		if !allowed {
			bad(w, http.StatusForbidden, "当前套餐不含该插件，请先购买或升级套餐")
			return
		}
		// 已装且版本一致时幂等返回，不重复写审计。
		if prev := s.store.PluginInstalls[acct.Username][req.Name]; prev != nil &&
			prev.Status == "installed" && prev.Version == stable.Version {
			ok(w, map[string]any{"plugin": prev, "changed": false})
			return
		}
	} else if prev := s.store.PluginInstalls[acct.Username][req.Name]; prev == nil || prev.Status != "installed" {
		// 未安装时卸载幂等成功。
		rec := &PluginInstall{Username: acct.Username, Name: req.Name, Version: stable.Version, Status: "uninstalled", UpdatedAt: now}
		if s.store.PluginInstalls[acct.Username] == nil {
			s.store.PluginInstalls[acct.Username] = map[string]*PluginInstall{}
		}
		s.store.PluginInstalls[acct.Username][req.Name] = rec
		s.store.save()
		ok(w, map[string]any{"plugin": rec, "changed": false})
		return
	}

	version := stable.Version
	if v := strings.TrimSpace(req.Version); v != "" {
		version = v
	}
	rec := &PluginInstall{Username: acct.Username, Name: req.Name, Version: version, Status: "installed", UpdatedAt: now}
	if req.Action == "uninstall" {
		rec.Status = "uninstalled"
	}
	if s.store.PluginInstalls[acct.Username] == nil {
		s.store.PluginInstalls[acct.Username] = map[string]*PluginInstall{}
	}
	s.store.PluginInstalls[acct.Username][req.Name] = rec
	s.store.audit("console.plugin."+req.Action, acct.Username, "plugin="+req.Name+" version="+version)
	s.store.save()
	ok(w, map[string]any{"plugin": rec, "changed": true})
}

// handleConsoleConfig 处理 GET/POST /api/console/config（需有效 token）。
//
// GET 只列出 Owner == 当前 username 的模板；POST 以密文信封发布/更新自己的模板。
// 配置模板为全局命名空间，用户不得覆盖他人或系统级模板。
func (s *Server) handleConsoleConfig(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	if r.Method == http.MethodGet {
		s.store.mu.RLock()
		items := make([]map[string]any, 0, len(s.store.ConfigTemplates))
		for _, t := range s.store.ConfigTemplates {
			if t == nil || t.Owner != acct.Username {
				continue
			}
			items = append(items, map[string]any{
				"id": t.ID, "name": t.Name, "version": t.Version,
				"fingerprint": t.Fingerprint, "updated_at": t.UpdatedAt,
				"enabled": t.Enabled, "encrypted": t.Envelope != nil,
			})
		}
		s.store.mu.RUnlock()
		sort.Slice(items, func(i, j int) bool {
			return items[i]["name"].(string) < items[j]["name"].(string)
		})
		ok(w, map[string]any{"items": items, "total": len(items)})
		return
	}

	var req cloudTemplateUpsertReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		bad(w, http.StatusBadRequest, "配置名称不能为空")
		return
	}
	// 用户自助发布强制密文模式：云端不接收明文配置（CONFIG-SYNC §2）。
	if req.Envelope == nil {
		bad(w, http.StatusBadRequest, "请使用密文信封上传配置（envelope 不能为空），云端不保存明文配置")
		return
	}
	if err := validateEnvelope(req.Envelope); err != nil {
		bad(w, http.StatusBadRequest, "信封校验失败："+err.Error())
		return
	}
	req.Envelope.PlaintextFP = strings.TrimSpace(req.PlaintextFingerprint)
	req.Envelope.Version = req.VersionNum
	if req.Version == "" {
		req.Version = "v1"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	fp := req.Envelope.PlaintextFP
	if fp == "" {
		fp = req.Envelope.CipherFingerprint
	}
	id := "tpl-" + acct.Username + "/" + req.Name

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	now := time.Now().Unix()
	// 同名模板若属他人或系统级，拒绝覆盖（避免跨账号串改）。
	for _, t := range s.store.ConfigTemplates {
		if t == nil || t.Name != req.Name || t.ID == id {
			continue
		}
		if t.Owner != acct.Username {
			bad(w, http.StatusConflict, "同名配置已存在且不属于当前账号，请更换名称")
			return
		}
	}
	tpl := &ConfigTemplate{
		ID: id, Name: req.Name, Version: req.Version, Owner: acct.Username,
		Fingerprint: fp, UpdatedAt: now, Enabled: enabled, Envelope: req.Envelope,
	}
	s.store.ConfigTemplates[id] = tpl
	s.store.audit("console.config.publish", acct.Username, "name="+req.Name+" version="+req.Version)
	s.store.save()
	ok(w, map[string]any{"id": id, "name": tpl.Name, "version": tpl.Version, "fingerprint": tpl.Fingerprint, "updated_at": tpl.UpdatedAt, "enabled": tpl.Enabled})
}

// handleConsoleUsage 处理 GET /api/console/usage（需有效 token）。
// 按 model/channel 汇总本账号名下全部授权的用量；支持 lic_id 过滤，但过滤值必须属于当前账号。
func (s *Server) handleConsoleUsage(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	q := r.URL.Query()
	wantLic := strings.TrimSpace(q.Get("lic_id"))
	s.store.mu.RLock()
	own := s.licIDsOfUserLocked(acct.Username)
	if wantLic != "" && !own[wantLic] {
		s.store.mu.RUnlock()
		bad(w, http.StatusForbidden, "该授权不属于当前账号")
		return
	}
	type groupKey struct{ model, channel string }
	groups := map[groupKey]*usageGroup{}
	var totals usageGroup
	since, _ := strconv.ParseInt(strings.TrimSpace(q.Get("since")), 10, 64)
	for _, rec := range s.store.UsageReports {
		if !own[rec.LicID] {
			continue
		}
		if wantLic != "" && rec.LicID != wantLic {
			continue
		}
		if since > 0 && rec.ReportedAt < since {
			continue
		}
		key := groupKey{rec.Model, rec.Channel}
		g := groups[key]
		if g == nil {
			g = &usageGroup{Model: rec.Model, Channel: rec.Channel}
			groups[key] = g
		}
		g.Tokens += rec.Tokens
		g.Cost += rec.Cost
		g.Requests += rec.Requests
		g.Reports++
		totals.Tokens += rec.Tokens
		totals.Cost += rec.Cost
		totals.Requests += rec.Requests
		totals.Reports++
	}
	s.store.mu.RUnlock()
	items := make([]usageGroup, 0, len(groups))
	for _, g := range groups {
		items = append(items, *g)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Model != items[j].Model {
			return items[i].Model < items[j].Model
		}
		return items[i].Channel < items[j].Channel
	})
	ok(w, map[string]any{"lic_id": wantLic, "items": items, "totals": totals, "count": len(items)})
}

// handleConsoleAlerts 处理 GET/POST /api/console/alerts（需有效 token）。
// GET 返回本账号全部告警规则；POST 支持 upsert / delete / toggle 三种动作。
func (s *Server) handleConsoleAlerts(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	if r.Method == http.MethodGet {
		s.store.mu.RLock()
		list := s.store.AlertRules[acct.Username]
		items := make([]*AlertRule, 0, len(list))
		for _, rule := range list {
			if rule != nil {
				cp := *rule
				items = append(items, &cp)
			}
		}
		s.store.mu.RUnlock()
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		ok(w, map[string]any{"items": items, "total": len(items)})
		return
	}

	var req struct {
		Action    string   `json:"action"` // upsert / delete / toggle
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Metric    string   `json:"metric"`
		Op        string   `json:"op"`
		Threshold float64  `json:"threshold"`
		Window    string   `json:"window"`
		Channels  []string `json:"channels"`
		Enabled   *bool    `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Action = strings.TrimSpace(req.Action)
	if req.Action == "" {
		req.Action = "upsert"
	}
	req.ID = strings.TrimSpace(req.ID)
	now := time.Now().Unix()

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureConsoleAPIFields()
	list := s.store.AlertRules[acct.Username]

	switch req.Action {
	case "delete":
		if req.ID == "" {
			bad(w, http.StatusBadRequest, "规则编号不能为空")
			return
		}
		idx := -1
		for i, rule := range list {
			if rule != nil && rule.ID == req.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			bad(w, http.StatusNotFound, "告警规则不存在")
			return
		}
		s.store.AlertRules[acct.Username] = append(list[:idx], list[idx+1:]...)
		s.store.audit("console.alert.delete", acct.Username, "id="+req.ID)
		s.store.save()
		ok(w, map[string]any{"deleted": req.ID})

	case "toggle":
		if req.ID == "" {
			bad(w, http.StatusBadRequest, "规则编号不能为空")
			return
		}
		var found *AlertRule
		for _, rule := range list {
			if rule != nil && rule.ID == req.ID {
				found = rule
				break
			}
		}
		if found == nil {
			bad(w, http.StatusNotFound, "告警规则不存在")
			return
		}
		if req.Enabled != nil {
			found.Enabled = *req.Enabled
		} else {
			found.Enabled = !found.Enabled
		}
		found.UpdatedAt = now
		s.store.audit("console.alert.toggle", acct.Username, "id="+req.ID+" enabled="+itoaBool(found.Enabled))
		s.store.save()
		ok(w, map[string]any{"rule": found})

	case "upsert":
		req.Name = strings.TrimSpace(req.Name)
		req.Metric = strings.TrimSpace(req.Metric)
		req.Op = strings.TrimSpace(req.Op)
		req.Window = strings.TrimSpace(req.Window)
		if req.Name == "" || !alertMetrics[req.Metric] || !alertOps[req.Op] || !alertWindows[req.Window] {
			bad(w, http.StatusBadRequest, "规则名称、监控指标、比较符或统计窗口不合法")
			return
		}
		channels := make([]string, 0, len(req.Channels))
		seen := map[string]bool{}
		for _, c := range req.Channels {
			c = strings.TrimSpace(c)
			if c == "" || seen[c] {
				continue
			}
			if !alertChannels[c] {
				bad(w, http.StatusBadRequest, "不支持的告警渠道："+c)
				return
			}
			seen[c] = true
			channels = append(channels, c)
		}
		if len(channels) == 0 {
			bad(w, http.StatusBadRequest, "至少选择一个告警渠道")
			return
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		if req.ID == "" {
			if len(list) >= maxAlertRules {
				bad(w, http.StatusBadRequest, "告警规则数量已达上限（"+itoa(maxAlertRules)+"）")
				return
			}
			req.ID = "alert-" + randomHex(8)
		}
		existing := false
		for _, rule := range list {
			if rule != nil && rule.ID == req.ID {
				rule.Name = req.Name
				rule.Metric = req.Metric
				rule.Op = req.Op
				rule.Threshold = req.Threshold
				rule.Window = req.Window
				rule.Channels = channels
				rule.Enabled = enabled
				rule.UpdatedAt = now
				existing = true
				s.store.audit("console.alert.update", acct.Username, "id="+rule.ID)
				s.store.save()
				ok(w, map[string]any{"rule": rule, "created": false})
				return
			}
		}
		if !existing {
			rule := &AlertRule{
				ID: req.ID, Username: acct.Username, Name: req.Name, Metric: req.Metric,
				Op: req.Op, Threshold: req.Threshold, Window: req.Window,
				Channels: channels, Enabled: enabled, UpdatedAt: now,
			}
			s.store.AlertRules[acct.Username] = append(list, rule)
			s.store.audit("console.alert.create", acct.Username, "id="+rule.ID)
			s.store.save()
			ok(w, map[string]any{"rule": rule, "created": true})
		}

	default:
		bad(w, http.StatusBadRequest, "不支持的操作（仅支持 upsert / delete / toggle）")
	}
}

// handleAdminSKUs 处理 GET/POST /api/admin/skus（需管理员 token）。
// GET 返回全量 SKU；POST 按 code 新增或更新，更新时保留未提交字段的既有值。
func (s *Server) handleAdminSKUs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.store.mu.RLock()
		list := make([]SKU, 0, len(s.store.SKUs))
		for _, sku := range s.store.SKUs {
			list = append(list, sku)
		}
		s.store.mu.RUnlock()
		sort.Slice(list, func(i, j int) bool { return list[i].Code < list[j].Code })
		ok(w, map[string]any{"skus": list, "total": len(list)})
		return
	}

	var req struct {
		Code      string   `json:"code"`
		Name      string   `json:"name"`
		NodeLimit int      `json:"node_limit"`
		Days      int      `json:"days"`
		Plugins   []string `json:"plugins"`
		Price     int      `json:"price"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.Name = strings.TrimSpace(req.Name)
	if req.Code == "" || req.Name == "" {
		bad(w, http.StatusBadRequest, "SKU 编码与名称均为必填")
		return
	}
	if len(req.Code) > 64 || len(req.Name) > 64 {
		bad(w, http.StatusBadRequest, "SKU 编码与名称长度不能超过 64 字符")
		return
	}
	if req.NodeLimit < 0 || req.Days < 0 || req.Price < 0 {
		bad(w, http.StatusBadRequest, "节点数、有效期与价格不能为负数")
		return
	}

	plugins := make([]string, 0, len(req.Plugins))
	seen := map[string]bool{}
	for _, p := range req.Plugins {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		plugins = append(plugins, p)
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	prev, existed := s.store.SKUs[req.Code]
	sku := SKU{Code: req.Code, Name: req.Name, NodeLimit: req.NodeLimit, Days: req.Days, Plugins: plugins, Price: req.Price}
	if existed {
		// 未提交的零值字段沿用旧值，避免一次局部更新把节点数/有效期清零。
		if req.NodeLimit == 0 {
			sku.NodeLimit = prev.NodeLimit
		}
		if req.Days == 0 {
			sku.Days = prev.Days
		}
		if req.Price == 0 {
			sku.Price = prev.Price
		}
		if len(plugins) == 0 && prev.Plugins != nil {
			sku.Plugins = prev.Plugins
		}
	}
	s.store.SKUs[req.Code] = sku
	action := "admin.sku.create"
	if existed {
		action = "admin.sku.update"
	}
	s.store.audit(action, req.Code, "name="+req.Name)
	s.store.save()
	ok(w, map[string]any{"sku": sku, "created": !existed})
}

// handleAdminRevokeLicense 处理 POST /api/admin/licenses/revoke {lic_id, reason}（需管理员 token）。
// 与 POST /api/license/{lic_id}/revoke 共用同一撤销核心逻辑，保持状态一致与幂等语义。
func (s *Server) handleAdminRevokeLicense(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LicID  string `json:"lic_id"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.LicID = strings.TrimSpace(req.LicID)
	if req.LicID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[req.LicID]
	if !exists || rec == nil {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	now := time.Now().Unix()
	s.applyRevokeLocked(rec, strings.TrimSpace(req.Reason), now)
	s.store.save()
	ok(w, s.licenseItemLocked(rec, now))
}
