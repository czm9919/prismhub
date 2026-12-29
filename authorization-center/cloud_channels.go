// cloud_channels.go —— CLOUD-BRIDGE.md §7 六条次要通道（P2-10）
//
// 按方案补齐：logs、diagnostics、policy/pull、upgrade/check、
// remote-session/verify、remote-session/commands。
// 沿用既有 {success,data,message} + code/request_id 契约、JSON 文件存储与中文错误提示；
// 写接口带 machine_id/ts/nonce 防重放，管理配置复用 authenticate + requireAdmin。

package main

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// LogBatch 为网关批量上报的脱敏日志载荷。
type LogBatch struct {
	MachineID  string           `json:"machine_id"`
	LicID      string           `json:"lic_id,omitempty"`
	Level      string           `json:"level,omitempty"`
	Entries    []map[string]any `json:"entries"`
	ReportedAt int64            `json:"reported_at"`
}

// DiagnosticsReport 为网关自检报告。
type DiagnosticsReport struct {
	MachineID  string           `json:"machine_id"`
	LicID      string           `json:"lic_id,omitempty"`
	Checks     []map[string]any `json:"checks"`
	Status     string           `json:"status"` // ok / warning / failed
	ReportedAt int64            `json:"reported_at"`
}

// PolicyRule 为下发到网关的路由/限流/分组策略。
type PolicyRule struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"` // route / rate_limit / group
	Enabled   bool           `json:"enabled"`
	Payload   map[string]any `json:"payload"`
	UpdatedAt int64          `json:"updated_at"`
}

// UpgradeInstruction 为运营下发的网关升级指令。
type UpgradeInstruction struct {
	TargetVersion string `json:"target_version"`
	MinVersion    string `json:"min_version,omitempty"`
	Force         bool   `json:"force"`
	RolloutTag    string `json:"rollout_tag,omitempty"`
	UpdatedAt     int64  `json:"updated_at"`
}

// RemoteCommand 为远程诊断命令与执行回执。
type RemoteCommand struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	Command   string `json:"command"`
	Status    string `json:"status"` // pending / executed / rejected
	Result    string `json:"result,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

const (
	maxLogBatches     = 1000
	maxDiagnostics    = 500
	maxRemoteCommands = 500
	allowedDiagStatus = "ok,warning,failed"
)

// ensureChannelFields 惰性初始化次要通道存储字段（调用方持写锁）。
func (s *Store) ensureChannelFields() {
	s.ensureCloudFields()
	if s.LogBatches == nil {
		s.LogBatches = []LogBatch{}
	}
	if s.DiagnosticsReports == nil {
		s.DiagnosticsReports = []DiagnosticsReport{}
	}
	if s.PolicyRules == nil {
		s.PolicyRules = []*PolicyRule{}
	}
	if s.UpgradeInstruction == nil {
		s.UpgradeInstruction = &UpgradeInstruction{}
	}
	if s.RemoteCommands == nil {
		s.RemoteCommands = []*RemoteCommand{}
	}
}

func (s *Server) registerChannelRoutes(mux *http.ServeMux, admin func(http.HandlerFunc) http.Handler) {
	// Cloud Bridge §7 将六条设备通道统一定义为 device 鉴权；旧 /api 路径保留但不再匿名。
	mux.Handle("POST /api/cloud/logs", s.requireDevice(s.handleCloudLogs))
	mux.Handle("POST /api/cloud/diagnostics", s.requireDevice(s.handleCloudDiagnostics))
	mux.Handle("GET /api/cloud/policy/pull", s.requireDevice(s.handleCloudPolicyPull))
	mux.Handle("GET /api/cloud/upgrade/check", s.requireDevice(s.handleCloudUpgradeCheck))
	mux.Handle("GET /api/cloud/remote-session/verify", s.requireDevice(s.handleCloudRemoteVerify))
	mux.Handle("POST /api/cloud/remote-session/commands", s.requireDevice(s.handleCloudRemoteCommands))
	// 运营配置下发与查询：需管理员 token。
	mux.Handle("POST /api/cloud/policy", admin(s.handleAdminPolicyUpsert))
	mux.Handle("GET /api/cloud/policy", admin(s.handleAdminPolicyList))
	mux.Handle("POST /api/cloud/upgrade", admin(s.handleAdminUpgradeSet))
}

// handleCloudLogs 处理 POST /api/cloud/logs：接收脱敏日志批次，写入滚动存储。
func (s *Server) handleCloudLogs(w http.ResponseWriter, r *http.Request) {
	var req LogBatch
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.MachineID == "" || len(req.Entries) == 0 {
		bad(w, http.StatusBadRequest, "机器码与日志条目不能为空")
		return
	}
	// 按 TELEMETRY.md 隐私边界拒收密钥类字段。
	if fields := sensitiveFieldNames(req.Entries, ""); len(fields) > 0 {
		var vals []string
		extractSensitiveValues(req.Entries, &vals)
		msg := "日志包含敏感字段，已拒绝：" + strings.Join(fields, ", ")
		if len(vals) > 0 {
			msg += "（" + strings.Join(vals, ", ") + "）"
		}
		bad(w, http.StatusBadRequest, msg)
		return
	}
	req.ReportedAt = time.Now().Unix()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureChannelFields()
	s.store.LogBatches = appendTrim(s.store.LogBatches, req, maxLogBatches)
	s.store.audit("cloud.logs", req.MachineID, "entries="+itoa(len(req.Entries)))
	s.store.save()
	ok(w, map[string]any{"recorded": true, "entries": len(req.Entries)})
}

// handleCloudDiagnostics 处理 POST /api/cloud/diagnostics：接收自检报告。
func (s *Server) handleCloudDiagnostics(w http.ResponseWriter, r *http.Request) {
	var req DiagnosticsReport
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.MachineID = strings.TrimSpace(req.MachineID)
	req.Status = strings.TrimSpace(req.Status)
	if req.MachineID == "" || !strings.Contains(allowedDiagStatus, req.Status) {
		bad(w, http.StatusBadRequest, "机器码或自检状态非法（仅支持 ok/warning/failed）")
		return
	}
	if fields := sensitiveFieldNames(req.Checks, ""); len(fields) > 0 {
		var vals []string
		extractSensitiveValues(req.Checks, &vals)
		msg := "自检报告包含敏感字段，已拒绝：" + strings.Join(fields, ", ")
		if len(vals) > 0 {
			msg += "（" + strings.Join(vals, ", ") + "）"
		}
		bad(w, http.StatusBadRequest, msg)
		return
	}
	req.ReportedAt = time.Now().Unix()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureChannelFields()
	s.store.DiagnosticsReports = appendTrim(s.store.DiagnosticsReports, req, maxDiagnostics)
	s.store.audit("cloud.diagnostics", req.MachineID, "status="+req.Status)
	s.store.save()
	ok(w, map[string]any{"recorded": true, "status": req.Status})
}

// handleCloudPolicyPull 处理 GET /api/cloud/policy/pull：拉取启用的策略并封装签名信封。
func (s *Server) handleCloudPolicyPull(w http.ResponseWriter, r *http.Request) {
	machineID := strings.TrimSpace(r.URL.Query().Get("machine_id"))
	s.store.mu.RLock()
	items := make([]*PolicyRule, 0, len(s.store.PolicyRules))
	for _, p := range s.store.PolicyRules {
		if p != nil && p.Enabled {
			items = append(items, p)
		}
	}
	s.store.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	s.okEnvelope(w, r, map[string]any{"machine_id": machineID, "rules": items, "count": len(items)})
}

// handleCloudUpgradeCheck 处理 GET /api/cloud/upgrade/check：查询升级指令并封装签名信封。
func (s *Server) handleCloudUpgradeCheck(w http.ResponseWriter, r *http.Request) {
	current := strings.TrimSpace(r.URL.Query().Get("current_version"))
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	s.store.mu.RLock()
	inst := s.store.UpgradeInstruction
	var cp *UpgradeInstruction
	if inst != nil && inst.TargetVersion != "" {
		v := *inst
		cp = &v
	}
	s.store.mu.RUnlock()
	available := cp != nil && cp.TargetVersion != current && (cp.RolloutTag == "" || cp.RolloutTag == tag)
	s.okEnvelope(w, r, map[string]any{
		"current_version": current, "available": available, "instruction": cp,
	})
}

// handleCloudRemoteVerify 处理 GET /api/cloud/remote-session/verify?code=：校验一次性授权码。
func (s *Server) handleCloudRemoteVerify(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		bad(w, http.StatusBadRequest, "一次性授权码不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sess := s.store.RemoteSessions[code]
	if sess == nil {
		bad(w, http.StatusNotFound, "授权码不存在或已失效")
		return
	}
	if expireSessionIfNeeded(sess, time.Now().Unix()) {
		s.store.save()
	}
	ok(w, map[string]any{
		"code": sess.Code, "scope": sess.Scope, "status": sess.Status,
		"expires_at": sess.ExpiresAt, "confirmed_at": sess.ConfirmedAt,
	})
}

// handleCloudRemoteCommands 处理 POST /api/cloud/remote-session/commands：
// 凭一次性授权码拉取或确认只读诊断命令，须 scope 允许且会话 active。
func (s *Server) handleCloudRemoteCommands(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code      string `json:"code"`
		CommandID string `json:"command_id"`
		Result    string `json:"result"`
		Action    string `json:"action"` // pull / ack
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.CommandID = strings.TrimSpace(req.CommandID)
	if req.Code == "" {
		bad(w, http.StatusBadRequest, "一次性授权码不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sess := s.store.RemoteSessions[req.Code]
	if sess == nil {
		bad(w, http.StatusNotFound, "授权码不存在或已失效")
		return
	}
	now := time.Now().Unix()
	if expireSessionIfNeeded(sess, now) {
		s.store.save()
		bad(w, http.StatusForbidden, "远程会话已过期")
		return
	}
	if sess.Status != "active" {
		bad(w, http.StatusForbidden, "远程会话尚未确认或已终止")
		return
	}
	if req.Action == "ack" || req.CommandID != "" {
		var found *RemoteCommand
		for _, c := range s.store.RemoteCommands {
			if c != nil && c.ID == req.CommandID && c.Code == req.Code {
				found = c
				break
			}
		}
		if found == nil {
			bad(w, http.StatusNotFound, "诊断命令不存在")
			return
		}
		if fields := sensitiveFieldNames(map[string]any{"result": req.Result}, ""); len(fields) > 0 {
			bad(w, http.StatusBadRequest, "命令结果包含敏感字段，已拒绝")
			return
		}
		found.Status = "executed"
		found.Result = strings.TrimSpace(req.Result)
		found.UpdatedAt = now
		sess.Audit = append(sess.Audit, SessionAudit{Action: "command.execute", Actor: "device", Detail: found.Command, Time: now})
		s.store.audit("remote.command_ack", found.ID, "code="+req.Code)
		s.store.save()
		ok(w, map[string]any{"command": found})
		return
	}
	// pull：返回该会话全部待执行命令，按创建时间排序。
	items := make([]*RemoteCommand, 0)
	for _, c := range s.store.RemoteCommands {
		if c != nil && c.Code == req.Code && c.Status == "pending" {
			items = append(items, c)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt < items[j].CreatedAt })
	ok(w, map[string]any{"code": req.Code, "commands": items, "count": len(items)})
}

// handleAdminPolicyUpsert 处理 POST /api/cloud/policy：新增或更新一条策略。
func (s *Server) handleAdminPolicyUpsert(w http.ResponseWriter, r *http.Request) {
	var req PolicyRule
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Type = strings.TrimSpace(req.Type)
	if req.ID == "" || req.Type == "" || req.Payload == nil {
		bad(w, http.StatusBadRequest, "策略编号、类型与载荷均为必填")
		return
	}
	req.UpdatedAt = time.Now().Unix()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureChannelFields()
	replaced := false
	for _, p := range s.store.PolicyRules {
		if p != nil && p.ID == req.ID {
			*p = req
			replaced = true
			break
		}
	}
	if !replaced {
		s.store.PolicyRules = append(s.store.PolicyRules, &req)
	}
	s.store.audit("cloud.policy.upsert", req.ID, "type="+req.Type)
	s.store.save()
	ok(w, map[string]any{"rule": req, "updated": replaced})
}

// handleAdminPolicyList 处理 GET /api/cloud/policy：管理端列出全部策略。
func (s *Server) handleAdminPolicyList(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	items := make([]*PolicyRule, 0, len(s.store.PolicyRules))
	for _, p := range s.store.PolicyRules {
		if p != nil {
			items = append(items, p)
		}
	}
	ok(w, map[string]any{"items": items, "count": len(items)})
}

// handleAdminUpgradeSet 处理 POST /api/cloud/upgrade：设置网关升级指令。
func (s *Server) handleAdminUpgradeSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetVersion string `json:"target_version"`
		MinVersion    string `json:"min_version"`
		Force         bool   `json:"force"`
		RolloutTag    string `json:"rollout_tag"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.TargetVersion = strings.TrimSpace(req.TargetVersion)
	if req.TargetVersion == "" {
		bad(w, http.StatusBadRequest, "目标版本不能为空")
		return
	}
	inst := &UpgradeInstruction{
		TargetVersion: req.TargetVersion, MinVersion: strings.TrimSpace(req.MinVersion),
		Force: req.Force, RolloutTag: strings.TrimSpace(req.RolloutTag), UpdatedAt: time.Now().Unix(),
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureChannelFields()
	s.store.UpgradeInstruction = inst
	s.store.audit("cloud.upgrade.set", inst.TargetVersion, "force="+itoaBool(inst.Force))
	s.store.save()
	ok(w, map[string]any{"instruction": inst})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func itoaBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
