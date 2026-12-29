// cloud_api.go —— 云端服务 API（配置同步 / 价格表 / 用量 / 遥测 / 渠道健康 / 远程会话）
//
// 【调用方接线说明】本文件不修改 server.go 的既有路由注册逻辑。调用方需在 server.go 的
// Handler() 中、`return withCORS(mux)` 之前增加一行：
//
//	s.registerCloudRoutes(mux)
//
// 也可写成等价形式：`RegisterCloudRoutes(mux, s)`。两个函数签名如下：
//
//	func RegisterCloudRoutes(mux *http.ServeMux, s *Server)
//	func (s *Server) registerCloudRoutes(mux *http.ServeMux)
//
// 注册后本文件全部路由与既有路由一起被 withCORS 包裹。鉴权边界：网关侧拉取/上报类可匿名
// （以 machine_id / lic_id 自证），管理类复用既有 authenticate + requireAdmin（管理员 token），
// 与 server.go 现有边界保持一致。协议字段对齐 ../docs 下 CLOUD-BRIDGE/CONFIG-SYNC/
// TELEMETRY/REMOTE-SESSION 四份文档。

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 云端服务扩展数据结构。以下字段追加到 Store（store.go），JSON 缺字段时按零值兼容旧数据。

// ConfigTemplate 为配置模板（下发给网关的配置基线）。
// 生产环境 data 应只放非密信配置；端到端加密密文信封见 CONFIG-SYNC.md。
type ConfigTemplate struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Data        map[string]any  `json:"data,omitempty"` // 已废弃：旧版明文，仅为兼容历史数据保留读取
	Fingerprint string          `json:"fingerprint"`    // 明文指纹（漂移比对用）；密文模式下为上传的 plaintext_fingerprint
	UpdatedAt   int64           `json:"updated_at"`
	Enabled     bool            `json:"enabled"`
	Envelope    *ConfigEnvelope `json:"envelope,omitempty"` // CONFIG-SYNC §2 密文信封；云端只存密文
	// Owner 为用户自助发布（POST /api/console/config）时的归属账号；
	// 空串代表系统级模板（由运营通过 POST /api/cloud/config/template 下发），用户侧不可见亦不可覆盖。
	Owner string `json:"owner,omitempty"`
}

// PriceTable 为模型倍率表，GET /api/cloud/prices 公开下发，POST 仅管理员可更新。
type PriceTable struct {
	Models    map[string]float64 `json:"models"`
	UpdatedAt int64              `json:"updated_at"`
	Version   int64              `json:"version"`
}

// UsageRecord 为一条用量上报，channel 用于按 model/channel 汇总。
type UsageRecord struct {
	MachineID   string  `json:"machine_id"`
	LicID       string  `json:"lic_id"`
	Model       string  `json:"model"`
	Channel     string  `json:"channel"`
	Tokens      int64   `json:"tokens"`
	Cost        float64 `json:"cost"`
	Requests    int64   `json:"requests"`
	WindowStart int64   `json:"window_start"`
	WindowEnd   int64   `json:"window_end"`
	ReportedAt  int64   `json:"reported_at"`
}

// SessionAudit 为远程会话内的审计条目（区别于 Store.Audit 的全局审计）。
type SessionAudit struct {
	Action string `json:"action"`
	Actor  string `json:"actor"`
	Detail string `json:"detail"`
	Time   int64  `json:"time"`
}

// RemoteSession 为一次性授权码对应的远程会话。
// status 取值：pending（待用户确认）/ active / revoked / expired。
type RemoteSession struct {
	ID          string         `json:"id"`
	Code        string         `json:"code"`
	Scope       string         `json:"scope"`
	Status      string         `json:"status"`
	CreatedAt   int64          `json:"created_at"`
	ConfirmedAt int64          `json:"confirmed_at"`
	ExpiresAt   int64          `json:"expires_at"`
	Audit       []SessionAudit `json:"audit"`
	RequestedBy string         `json:"requested_by,omitempty"`
}

// ChannelHealthReport 为一条渠道健康上报（遥测开启的节点或网关侧主动上报）。
type ChannelHealthReport struct {
	MachineID    string         `json:"machine_id"`
	Channel      string         `json:"channel"`
	SuccessRate  float64        `json:"success_rate"`
	AvgLatencyMS float64        `json:"avg_latency_ms"`
	ErrorTypes   map[string]int `json:"error_types"`
	SampleCount  int64          `json:"sample_count"`
	ReportedAt   int64          `json:"reported_at"`
}

// TelemetryRecord 为一条通过白名单校验的脱敏遥测上报。
type TelemetryRecord struct {
	MachineID  string         `json:"machine_id"`
	Payload    map[string]any `json:"payload"`
	ReportedAt int64          `json:"reported_at"`
}

const (
	cloudSessionTTL  = 30 * 60 // 远程会话有效期 30 分钟（REMOTE-SESSION.md §6）
	remoteCodeLen    = 8       // 一次性授权码 8 位
	maxUsageReports  = 5000    // 用量记录保留上限（裁剪最旧）
	maxHealthReports = 5000    // 健康上报保留上限
	maxTelemetryRows = 2000    // 遥测记录保留上限
)

// ensureCloudFields 惰性初始化云端扩展字段，兼容缺少这些字段的旧版 JSON 数据文件。
// 调用方需持有写锁；读接口直接读 nil map/nil slice 是安全的，无需调用。
func (s *Store) ensureCloudFields() {
	if s.ConfigTemplates == nil {
		s.ConfigTemplates = map[string]*ConfigTemplate{}
	}
	if s.PriceTable.Models == nil {
		s.PriceTable.Models = map[string]float64{}
	}
	if s.UsageReports == nil {
		s.UsageReports = []UsageRecord{}
	}
	if s.RemoteSessions == nil {
		s.RemoteSessions = map[string]*RemoteSession{}
	}
	if s.TelemetryOptIn == nil {
		s.TelemetryOptIn = map[string]bool{}
	}
	if s.ChannelHealthReports == nil {
		s.ChannelHealthReports = []ChannelHealthReport{}
	}
	if s.TelemetryReports == nil {
		s.TelemetryReports = []TelemetryRecord{}
	}
	if s.PluginReleases == nil {
		s.PluginReleases = map[string][]*PluginRelease{}
	}
	if s.PluginActions == nil {
		s.PluginActions = []PluginActionResult{}
	}
	if s.DeviceTokens == nil {
		s.DeviceTokens = map[string]*DeviceTokenRecord{}
	}
	if s.DeviceActions == nil {
		s.DeviceActions = []*DeviceAction{}
	}
	if s.DeviceStates == nil {
		s.DeviceStates = map[string]*DeviceState{}
	}
	if s.UnbindRequests == nil {
		s.UnbindRequests = map[string]*UnbindRequest{}
	}
	if s.RevokedAt == nil {
		s.RevokedAt = map[string]int64{}
	}
	if s.RevokedMachines == nil {
		s.RevokedMachines = map[string]int64{}
	}
}

// okMsg 在成功响应中附带中文消息，保持 {success,data,message} 结构。
func okMsg(w http.ResponseWriter, message string, data any) {
	writeJSON(w, http.StatusOK, apiResponse{Success: true, Data: data, Message: message})
}

// appendTrim 追加一条记录并裁剪到最多 limit 条，避免 JSON 文件无限增长。
func appendTrim[T any](list []T, item T, limit int) []T {
	list = append(list, item)
	if len(list) > limit {
		list = list[len(list)-limit:]
	}
	return list
}

// randomRemoteCode 生成 n 位数字一次性授权码（crypto/rand，无外部依赖）。
func randomRemoteCode(n int) string {
	const digits = "0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%08d", time.Now().UnixNano()%100000000)
	}
	for i := range b {
		b[i] = digits[int(b[i])%len(digits)]
	}
	return string(b)
}

// remoteScopes 为远程会话允许的权限范围，口径必须与 docs/REMOTE-SESSION.md §4 表格一致。
// 这四个都是只读：读脱敏日志、跑只读诊断命令、看脱敏配置结构、读指标统计。
// 写配置 / 装插件 / 改策略、读取渠道密钥 / 模型 Key / License 私钥、任意 shell
// 与文件上传下载一律不在集合内 —— 不在白名单即拒绝。
//
// 历史坑：云端早期只认 read_log / diagnose，而网关侧按文档实现的是
// log_read / diagnostics_run（见 gateway-cloud/remote.go 的 AllowedScopes），
// 两端命名不一致会导致真实联调时合法 scope 被判非法、会话建不起来。
// 这里以协议文档为准，并保留旧名作为兼容别名，避免已发出的客户端请求 400。
var remoteScopes = map[string]bool{
	"log_read":        true, // 读脱敏日志
	"diagnostics_run": true, // 只读诊断命令（ping / config status / plugin list / health）
	"config_read":     true, // 查看脱敏配置结构
	"metrics_read":    true, // 读指标与用量统计
	// 兼容别名（旧版云端用词），归一化后与上表等价。
	"read_log": true,
	"diagnose": true,
}

// remoteScopeAlias 把旧名归一化为协议文档里的规范名，便于审计与展示统一。
var remoteScopeAlias = map[string]string{
	"read_log": "log_read",
	"diagnose": "diagnostics_run",
}

// normalizeRemoteScope 校验并归一化单个 scope；空串表示不附加约束，原样放行。
func normalizeRemoteScope(scope string) (string, bool) {
	v := strings.TrimSpace(scope)
	if v == "" {
		return "", true
	}
	if !remoteScopes[v] {
		return "", false
	}
	if canonical, ok := remoteScopeAlias[v]; ok {
		return canonical, true
	}
	return v, true
}

// remoteScopeHint 返回给用户的合法取值说明，避免提示与实际校验脱节。
const remoteScopeHint = "scope 仅支持 log_read / diagnostics_run / config_read / metrics_read"

// expireSessionIfNeeded 检查会话是否到期，到期则标记 expired 并写入会话审计（调用方持写锁）。
func expireSessionIfNeeded(sess *RemoteSession, now int64) bool {
	if sess == nil || (sess.Status != "pending" && sess.Status != "active") {
		return false
	}
	if now <= sess.ExpiresAt {
		return false
	}
	sess.Status = "expired"
	sess.Audit = append(sess.Audit, SessionAudit{
		Action: "session.terminate", Actor: "system", Detail: "会话到期自动终止", Time: now,
	})
	return true
}

// sensitiveFieldNames 递归检查 map/切片中的键名，返回包含 key/password/token/secret/credential
// 的字段路径。TELEMETRY.md 规定这类字段一律拒收，避免密钥类数据落入云端。
func sensitiveFieldNames(v any, path string) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			lower := strings.ToLower(k)
			for _, forbidden := range []string{"key", "password", "token", "secret", "credential"} {
				if strings.Contains(lower, forbidden) {
					out = append(out, p)
					break
				}
			}
			out = append(out, sensitiveFieldNames(val, p)...)
		}
	case []any:
		for i, val := range x {
			out = append(out, sensitiveFieldNames(val, fmt.Sprintf("%s[%d]", path, i))...)
		}
	case []map[string]any:
		for i, val := range x {
			out = append(out, sensitiveFieldNames(val, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	sort.Strings(out)
	return out
}

// asTrimString 从 JSON 解码值中安全取字符串。
func asTrimString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// RegisterCloudRoutes 向 mux 注册全部云端服务 API（详见文件顶部接线说明）。
// 管理类路由复用既有 authenticate + requireAdmin，匿名类保持与网关侧接口一致的边界。
func RegisterCloudRoutes(mux *http.ServeMux, s *Server) {
	admin := func(h http.HandlerFunc) http.Handler {
		return authenticate(requireAdmin(h), s)
	}

	// 配置同步：拉取模板与上报指纹（模板公开兼容；设备指纹必须绑定 device_token）。
	mux.HandleFunc("GET /api/cloud/config/template", s.handleCloudConfigTemplate)
	mux.Handle("POST /api/cloud/config/template", admin(s.handleCloudTemplateUpsert))
	mux.Handle("POST /api/cloud/config/fingerprint", s.requireDevice(s.handleCloudFingerprint))
	// 价格表：公开下发；更新需管理员。
	mux.HandleFunc("GET /api/cloud/prices", s.handleCloudPricesGet)
	mux.Handle("POST /api/cloud/prices", admin(s.handleCloudPricesUpdate))
	// 用量：上报可匿名/带 Bearer；查询汇总需管理员。
	mux.HandleFunc("POST /api/cloud/usage", s.handleCloudUsageReport)
	mux.Handle("GET /api/cloud/usage", admin(s.handleCloudUsageQuery))
	// 遥测：开关与上报匿名（按 machine_id），默认关闭。
	mux.HandleFunc("POST /api/cloud/telemetry/optin", s.handleCloudTelemetryOptIn)
	mux.HandleFunc("GET /api/cloud/telemetry/optin", s.handleCloudTelemetryOptInGet)
	mux.HandleFunc("POST /api/cloud/telemetry/report", s.handleCloudTelemetryReport)
	// 渠道健康：上报匿名，聚合查询需管理员。
	mux.HandleFunc("POST /api/cloud/health/report", s.handleCloudHealthReport)
	mux.Handle("GET /api/cloud/health/aggregate", admin(s.handleCloudHealthAggregate))
	// 远程会话：生成需管理员；确认/撤销/查状态凭一次性授权码，匿名或用户均可。
	mux.Handle("POST /api/cloud/remote/session", admin(s.handleCloudRemoteCreate))
	mux.HandleFunc("POST /api/cloud/remote/confirm", s.handleCloudRemoteConfirm)
	mux.HandleFunc("POST /api/cloud/remote/revoke", s.handleCloudRemoteRevoke)
	mux.HandleFunc("GET /api/cloud/remote/session/{code}", s.handleCloudRemoteStatus)
	// 插件分发（PLUGIN-DISTRIBUTION.md）：设备令牌鉴权清单/下载/签名/安装上报 + 运营发布/下架/列表。
	mux.Handle("GET /api/cloud/plugin/manifest", s.requireDevice(s.handleCloudPluginManifest))
	mux.Handle("GET /api/cloud/plugin/download", s.requireDevice(s.handleCloudPluginDownload))
	mux.Handle("GET /api/cloud/plugin/signature", s.requireDevice(s.handleCloudPluginSignature))
	mux.Handle("POST /api/cloud/plugin/action-result", s.requireDevice(s.handleCloudPluginActionResult))
	mux.Handle("POST /api/admin/plugins/publish", admin(s.handleAdminPluginPublish))
	mux.Handle("GET /api/admin/plugins", admin(s.handleAdminPluginList))
	mux.Handle("POST /api/admin/plugins/{name}/{version}/revoke", admin(s.handleAdminPluginRevoke))
	// 设备令牌与心跳下行（CLOUD-BRIDGE.md §2.2/§4，LICENSE-FLOW.md §9）。
	mux.HandleFunc("POST /api/cloud/device/token", s.handleCloudDeviceToken)
	mux.Handle("POST /api/cloud/heartbeat", s.requireDevice(s.handleCloudHeartbeat))
	mux.Handle("POST /api/cloud/action/result", s.requireDevice(s.handleCloudActionResult))
	mux.Handle("POST /api/cloud/license/unbind/apply", s.requireDevice(s.handleCloudUnbindApply))
	mux.Handle("POST /api/admin/actions", admin(s.handleAdminActionDispatch))
	mux.Handle("GET /api/admin/actions", admin(s.handleAdminActionList))
	mux.Handle("GET /api/admin/unbind/requests", admin(s.handleAdminUnbindList))
	mux.Handle("POST /api/admin/unbind/{id}/approve", admin(s.handleAdminUnbindDecide(true)))
	mux.Handle("POST /api/admin/unbind/{id}/reject", admin(s.handleAdminUnbindDecide(false)))
	// CLOUD-BRIDGE §7 六条次要通道（logs/diagnostics/policy/upgrade/remote-session commands）。
	s.registerChannelRoutes(mux, admin)
}

// registerCloudRoutes 为 RegisterCloudRoutes 的 Server 方法别名，便于 s.registerCloudRoutes(mux) 调用。
func (s *Server) registerCloudRoutes(mux *http.ServeMux) {
	RegisterCloudRoutes(mux, s)
}

// handleCloudConfigTemplate 处理 GET /api/cloud/config/template?name=，匿名，下发配置模板（含 fingerprint）。
func (s *Server) handleCloudConfigTemplate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		bad(w, http.StatusBadRequest, "配置模板名称不能为空")
		return
	}
	s.store.mu.RLock()
	var found *ConfigTemplate
	for _, t := range s.store.ConfigTemplates {
		if t != nil && (t.Name == name || t.ID == name) {
			cp := *t
			found = &cp
			break
		}
	}
	s.store.mu.RUnlock()
	if found == nil {
		bad(w, http.StatusNotFound, "配置模板不存在")
		return
	}
	resp := map[string]any{
		"id":          found.ID,
		"name":        found.Name,
		"version":     found.Version,
		"data":        found.Data, // 旧版明文兼容；密文模式下恒为 nil
		"fingerprint": found.Fingerprint,
		"updated_at":  found.UpdatedAt,
		"enabled":     found.Enabled,
	}
	if found.Envelope != nil {
		// CONFIG-SYNC §2：密文模式只回信封，云端不持明文，无法回 data。
		resp["envelope"] = found.Envelope
	}
	// CLOUD-BRIDGE §2.3 / §3.1：配置下行必须签名信封（P1-6），网关验签后才可使用。
	s.okEnvelope(w, r, resp)
}

type cloudFingerprintReq struct {
	Name              string `json:"name"`
	Fingerprint       string `json:"fingerprint"`
	ConfigFingerprint string `json:"config_fingerprint"` // CONFIG-SYNC.md 字段名别名
	MachineID         string `json:"machine_id"`
	ConfigVersion     string `json:"config_version"`
}

// handleCloudFingerprint 处理 POST /api/cloud/config/fingerprint：记录上报指纹并返回漂移状态
// （in_sync 一致 / drifted 漂移）。指纹算法见 CONFIG-SYNC.md，云端只比对不存明文。
func (s *Server) handleCloudFingerprint(w http.ResponseWriter, r *http.Request) {
	var req cloudFingerprintReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Fingerprint = strings.TrimSpace(req.Fingerprint)
	if req.ConfigFingerprint != "" && req.Fingerprint == "" {
		req.Fingerprint = strings.TrimSpace(req.ConfigFingerprint)
	}
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.Name == "" {
		bad(w, http.StatusBadRequest, "配置模板名称不能为空")
		return
	}
	if req.Fingerprint == "" {
		bad(w, http.StatusBadRequest, "配置指纹不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	expected := ""
	for _, t := range s.store.ConfigTemplates {
		if t != nil && (t.Name == req.Name || t.ID == req.Name) {
			expected = t.Fingerprint
			break
		}
	}
	status := "drifted"
	if expected != "" && expected == req.Fingerprint {
		status = "in_sync"
	}
	s.store.audit("cloud.config.fingerprint", req.Name, fmt.Sprintf(
		"reported=%s expected=%s status=%s machine=%s version=%s",
		req.Fingerprint, expected, status, req.MachineID, req.ConfigVersion))
	s.store.save()
	okMsg(w, "指纹上报已记录", map[string]any{
		"status":               status,
		"drift_state":          status,
		"in_sync":              status == "in_sync",
		"name":                 req.Name,
		"reported_fingerprint": req.Fingerprint,
		"expected_fingerprint": expected,
		"machine_id":           req.MachineID,
	})
}

// handleCloudPricesGet 处理 GET /api/cloud/prices，公开匿名下发价格表。
func (s *Server) handleCloudPricesGet(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	models := make(map[string]float64, len(s.store.PriceTable.Models))
	for name, rate := range s.store.PriceTable.Models {
		models[name] = rate
	}
	// CLOUD-BRIDGE §2.3 / §3.1：价格表下行必须签名信封（P1-6），验签失败按 40903 丢弃。
	s.okEnvelope(w, r, map[string]any{
		"models":     models,
		"updated_at": s.store.PriceTable.UpdatedAt,
		"version":    s.store.PriceTable.Version,
	})
}

type cloudPricesReq struct {
	Models  map[string]float64 `json:"models"`
	Version int64              `json:"version"`
}

// handleCloudPricesUpdate 处理 POST /api/cloud/prices，管理员更新模型倍率表。
// 倍率必须为正数（NaN/Inf 亦拒绝），版本号缺省时自增。
func (s *Server) handleCloudPricesUpdate(w http.ResponseWriter, r *http.Request) {
	var req cloudPricesReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	if len(req.Models) == 0 {
		bad(w, http.StatusBadRequest, "价格表模型不能为空")
		return
	}
	for name, rate := range req.Models {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
			bad(w, http.StatusBadRequest, "模型倍率必须为正数："+name)
			return
		}
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	models := make(map[string]float64, len(req.Models))
	for name, rate := range req.Models {
		models[name] = rate
	}
	version := req.Version
	if version <= 0 {
		version = s.store.PriceTable.Version + 1
	}
	s.store.PriceTable = PriceTable{Models: models, UpdatedAt: time.Now().Unix(), Version: version}
	s.store.audit("cloud.prices.update", fmt.Sprintf("v%d", version), fmt.Sprintf("更新 %d 个模型倍率", len(models)))
	s.store.save()
	okMsg(w, "价格表已更新", map[string]any{
		"models": models, "updated_at": s.store.PriceTable.UpdatedAt, "version": version,
	})
}

type cloudUsageReq struct {
	MachineID   string  `json:"machine_id"`
	LicID       string  `json:"lic_id"`
	Model       string  `json:"model"`
	Channel     string  `json:"channel"`
	Tokens      int64   `json:"tokens"`
	Cost        float64 `json:"cost"`
	Requests    int64   `json:"requests"`
	WindowStart int64   `json:"window_start"`
	WindowEnd   int64   `json:"window_end"`
}

// handleCloudUsageReport 处理 POST /api/cloud/usage：匿名或 Bearer 均可，以 machine_id / lic_id 自证，追加用量记录。
func (s *Server) handleCloudUsageReport(w http.ResponseWriter, r *http.Request) {
	var envelope struct {
		Reports []cloudUsageReq `json:"reports"`
		cloudUsageReq
	}
	if err := decodeJSON(r, &envelope); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	if len(envelope.Reports) > 0 {
		s.handleCloudUsageBatch(w, r, envelope.Reports)
		return
	}
	req := envelope.cloudUsageReq
	req.MachineID = strings.TrimSpace(req.MachineID)
	req.LicID = strings.TrimSpace(req.LicID)
	if claims := deviceClaimsFromCtx(r); claims != nil {
		if req.MachineID == "" {
			req.MachineID = claims.MachineID
		}
		if req.MachineID != claims.MachineID || (req.LicID != "" && req.LicID != claims.LicID) {
			bad(w, http.StatusForbidden, "用量上报身份与设备令牌不匹配")
			return
		}
		if req.LicID == "" {
			req.LicID = claims.LicID
		}
	}
	req.Model = strings.TrimSpace(req.Model)
	req.Channel = strings.TrimSpace(req.Channel)
	if req.MachineID == "" && req.LicID == "" {
		bad(w, http.StatusBadRequest, "machine_id 与 lic_id 至少提供一个")
		return
	}
	if req.Model == "" {
		bad(w, http.StatusBadRequest, "模型名不能为空")
		return
	}
	if req.Tokens < 0 || req.Requests < 0 || req.Cost < 0 || math.IsNaN(req.Cost) || math.IsInf(req.Cost, 0) {
		bad(w, http.StatusBadRequest, "用量数值不得为负或非法")
		return
	}
	now := time.Now().Unix()
	if req.WindowStart <= 0 {
		req.WindowStart = now - 300
	}
	if req.WindowEnd <= 0 {
		req.WindowEnd = now
	}
	if req.WindowEnd < req.WindowStart {
		bad(w, http.StatusBadRequest, "统计窗口结束时间不能早于开始时间")
		return
	}

	rec := UsageRecord{
		MachineID: req.MachineID, LicID: req.LicID, Model: req.Model, Channel: req.Channel,
		Tokens: req.Tokens, Cost: req.Cost, Requests: req.Requests,
		WindowStart: req.WindowStart, WindowEnd: req.WindowEnd, ReportedAt: now,
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	s.store.UsageReports = appendTrim(s.store.UsageReports, rec, maxUsageReports)
	s.store.audit("cloud.usage.report", req.LicID, fmt.Sprintf(
		"machine=%s model=%s channel=%s tokens=%d cost=%.4f requests=%d",
		req.MachineID, req.Model, req.Channel, req.Tokens, req.Cost, req.Requests))
	s.store.save()
	okMsg(w, "用量上报已记录", map[string]any{
		"reported_at": now, "count": len(s.store.UsageReports), "record": rec,
	})
}

// handleCloudUsageBatch 接受 /v1/usage 的批量 reports 载荷；先校验整批，再原子追加。
func (s *Server) handleCloudUsageBatch(w http.ResponseWriter, r *http.Request, reports []cloudUsageReq) {
	if len(reports) > 500 {
		bad(w, http.StatusBadRequest, "单批用量记录不能超过 500 条")
		return
	}
	claims := deviceClaimsFromCtx(r)
	now := time.Now().Unix()
	records := make([]UsageRecord, 0, len(reports))
	for i, req := range reports {
		req.MachineID = strings.TrimSpace(req.MachineID)
		req.LicID = strings.TrimSpace(req.LicID)
		if claims != nil {
			if req.MachineID == "" {
				req.MachineID = claims.MachineID
			}
			if req.MachineID != claims.MachineID || (req.LicID != "" && req.LicID != claims.LicID) {
				bad(w, http.StatusForbidden, fmt.Sprintf("第 %d 条用量上报身份与设备令牌不匹配", i+1))
				return
			}
			if req.LicID == "" {
				req.LicID = claims.LicID
			}
		}
		req.Model = strings.TrimSpace(req.Model)
		req.Channel = strings.TrimSpace(req.Channel)
		if req.MachineID == "" && req.LicID == "" {
			bad(w, http.StatusBadRequest, fmt.Sprintf("第 %d 条缺少 machine_id 或 lic_id", i+1))
			return
		}
		if req.Model == "" || req.Tokens < 0 || req.Requests < 0 || req.Cost < 0 || math.IsNaN(req.Cost) || math.IsInf(req.Cost, 0) {
			bad(w, http.StatusBadRequest, fmt.Sprintf("第 %d 条模型或用量数值无效", i+1))
			return
		}
		if req.WindowStart <= 0 {
			req.WindowStart = now - 300
		}
		if req.WindowEnd <= 0 {
			req.WindowEnd = now
		}
		if req.WindowEnd < req.WindowStart {
			bad(w, http.StatusBadRequest, fmt.Sprintf("第 %d 条统计窗口结束时间早于开始时间", i+1))
			return
		}
		records = append(records, UsageRecord{
			MachineID: req.MachineID, LicID: req.LicID, Model: req.Model, Channel: req.Channel,
			Tokens: req.Tokens, Cost: req.Cost, Requests: req.Requests,
			WindowStart: req.WindowStart, WindowEnd: req.WindowEnd, ReportedAt: now,
		})
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	for _, rec := range records {
		s.store.UsageReports = appendTrim(s.store.UsageReports, rec, maxUsageReports)
		s.store.audit("cloud.usage.report", rec.LicID, fmt.Sprintf(
			"machine=%s model=%s channel=%s tokens=%d cost=%.4f requests=%d",
			rec.MachineID, rec.Model, rec.Channel, rec.Tokens, rec.Cost, rec.Requests))
	}
	s.store.save()
	okMsg(w, "批量用量上报已记录", map[string]any{
		"reported_at": now, "accepted": len(records), "count": len(s.store.UsageReports), "records": records,
	})
}

// usageGroup 为按 model/channel 分组的用量汇总。
type usageGroup struct {
	Model    string  `json:"model"`
	Channel  string  `json:"channel"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
	Reports  int     `json:"reports"`
}

// handleCloudUsageQuery 处理 GET /api/cloud/usage?lic_id=（管理员），按 model/channel 分组汇总。
func (s *Server) handleCloudUsageQuery(w http.ResponseWriter, r *http.Request) {
	licID := strings.TrimSpace(r.URL.Query().Get("lic_id"))
	type groupKey struct{ model, channel string }
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	groups := make(map[groupKey]*usageGroup)
	var totals usageGroup
	for _, rec := range s.store.UsageReports {
		if licID != "" && rec.LicID != licID {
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
	ok(w, map[string]any{
		"lic_id": licID, "items": items, "totals": totals, "count": len(items),
	})
}

type cloudOptInReq struct {
	MachineID string `json:"machine_id"`
	Enabled   bool   `json:"enabled"`
}

// handleCloudTelemetryOptIn 处理 POST /api/cloud/telemetry/optin：按 machine_id 开启/关闭遥测。
func (s *Server) handleCloudTelemetryOptIn(w http.ResponseWriter, r *http.Request) {
	var req cloudOptInReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.MachineID == "" {
		bad(w, http.StatusBadRequest, "machine_id 不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	s.store.TelemetryOptIn[req.MachineID] = req.Enabled
	s.store.audit("cloud.telemetry.optin", req.MachineID, fmt.Sprintf("enabled=%t", req.Enabled))
	s.store.save()
	msg := "遥测已关闭"
	if req.Enabled {
		msg = "遥测已开启"
	}
	okMsg(w, msg, map[string]any{"machine_id": req.MachineID, "enabled": req.Enabled})
}

// handleCloudTelemetryOptInGet 处理 GET /api/cloud/telemetry/optin?machine_id=，默认返回 false。
func (s *Server) handleCloudTelemetryOptInGet(w http.ResponseWriter, r *http.Request) {
	machineID := strings.TrimSpace(r.URL.Query().Get("machine_id"))
	if machineID == "" {
		bad(w, http.StatusBadRequest, "machine_id 不能为空")
		return
	}
	s.store.mu.RLock()
	enabled := s.store.TelemetryOptIn[machineID] // nil map 读取安全，零值 false
	s.store.mu.RUnlock()
	ok(w, map[string]any{"machine_id": machineID, "enabled": enabled})
}

// handleCloudTelemetryReport 处理 POST /api/cloud/telemetry/report：仅 optin=true 才接受，
// 且字段级拦截 key/password/token/secret/credential，拒绝含密钥类字段的上报。
func (s *Server) handleCloudTelemetryReport(w http.ResponseWriter, r *http.Request) {
	var payload map[string]any
	if err := decodeJSON(r, &payload); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	machineID := asTrimString(payload["machine_id"])
	claims := deviceClaimsFromCtx(r)
	if claims != nil {
		if machineID == "" {
			machineID = claims.MachineID
			payload["machine_id"] = machineID
		}
		if machineID != claims.MachineID {
			bad(w, http.StatusForbidden, "遥测上报身份与设备令牌不匹配")
			return
		}
	}
	if machineID == "" {
		bad(w, http.StatusBadRequest, "machine_id 不能为空")
		return
	}
	if forbidden := sensitiveFieldNames(payload, ""); len(forbidden) > 0 {
		bad(w, http.StatusBadRequest, "遥测报告含禁止上报的密钥类字段："+strings.Join(forbidden, ", "))
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	if !s.store.TelemetryOptIn[machineID] {
		bad(w, http.StatusForbidden, "遥测未开启，拒绝上报")
		return
	}
	now := time.Now().Unix()
	rec := TelemetryRecord{MachineID: machineID, Payload: payload, ReportedAt: now}
	s.store.TelemetryReports = appendTrim(s.store.TelemetryReports, rec, maxTelemetryRows)
	s.store.audit("cloud.telemetry.report", machineID, fmt.Sprintf("接收 %d 个脱敏字段", len(payload)))
	s.store.save()
	okMsg(w, "遥测上报已接受", map[string]any{
		"accepted": true, "machine_id": machineID, "reported_at": now, "fields": len(payload),
	})
}

type cloudHealthReq struct {
	MachineID    string         `json:"machine_id"`
	Channel      string         `json:"channel"`
	SuccessRate  float64        `json:"success_rate"`
	AvgLatencyMS float64        `json:"avg_latency_ms"`
	ErrorTypes   map[string]int `json:"error_types"`
	SampleCount  int64          `json:"sample_count"`
}

// handleCloudHealthReport 处理 POST /api/cloud/health/report：匿名上报渠道健康数据。
func (s *Server) handleCloudHealthReport(w http.ResponseWriter, r *http.Request) {
	var req cloudHealthReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.MachineID = strings.TrimSpace(req.MachineID)
	if claims := deviceClaimsFromCtx(r); claims != nil {
		if req.MachineID == "" {
			req.MachineID = claims.MachineID
		}
		if req.MachineID != claims.MachineID {
			bad(w, http.StatusForbidden, "健康上报身份与设备令牌不匹配")
			return
		}
	}
	req.Channel = strings.TrimSpace(req.Channel)
	if req.Channel == "" {
		bad(w, http.StatusBadRequest, "渠道标识不能为空")
		return
	}
	if math.IsNaN(req.SuccessRate) || math.IsInf(req.SuccessRate, 0) ||
		req.SuccessRate < 0 || req.SuccessRate > 1 {
		bad(w, http.StatusBadRequest, "成功率必须在 0~1 之间")
		return
	}
	if math.IsNaN(req.AvgLatencyMS) || math.IsInf(req.AvgLatencyMS, 0) || req.AvgLatencyMS < 0 || req.SampleCount < 0 {
		bad(w, http.StatusBadRequest, "延迟与样本数不得为负或非法")
		return
	}
	rec := ChannelHealthReport{
		MachineID: req.MachineID, Channel: req.Channel, SuccessRate: req.SuccessRate,
		AvgLatencyMS: req.AvgLatencyMS, ErrorTypes: req.ErrorTypes,
		SampleCount: req.SampleCount, ReportedAt: time.Now().Unix(),
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	s.store.ChannelHealthReports = appendTrim(s.store.ChannelHealthReports, rec, maxHealthReports)
	s.store.audit("cloud.health.report", req.Channel, fmt.Sprintf(
		"machine=%s success_rate=%.4f latency=%.1f samples=%d",
		req.MachineID, req.SuccessRate, req.AvgLatencyMS, req.SampleCount))
	s.store.save()
	okMsg(w, "渠道健康上报已记录", map[string]any{
		"reported_at": rec.ReportedAt, "count": len(s.store.ChannelHealthReports),
	})
}

// healthAggregate 为按 channel 加权的聚合结果（成功率与延迟按 sample_count 加权）。
type healthAggregate struct {
	Channel      string         `json:"channel"`
	SuccessRate  float64        `json:"success_rate"`
	AvgLatencyMS float64        `json:"avg_latency_ms"`
	ErrorTypes   map[string]int `json:"error_types"`
	SampleCount  int64          `json:"sample_count"`
	Reports      int            `json:"reports"`
	Machines     int            `json:"machines"`
	weightSum    float64
	rateWeighted float64
	latWeighted  float64
	machineSet   map[string]bool
}

// handleCloudHealthAggregate 处理 GET /api/cloud/health/aggregate（管理员）：按 channel 加权平均。
func (s *Server) handleCloudHealthAggregate(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	aggs := make(map[string]*healthAggregate)
	for _, rec := range s.store.ChannelHealthReports {
		a := aggs[rec.Channel]
		if a == nil {
			a = &healthAggregate{
				Channel: rec.Channel, ErrorTypes: map[string]int{}, machineSet: map[string]bool{},
			}
			aggs[rec.Channel] = a
		}
		a.Reports++
		a.SampleCount += rec.SampleCount
		if rec.MachineID != "" {
			a.machineSet[rec.MachineID] = true
		}
		for kind, n := range rec.ErrorTypes {
			a.ErrorTypes[kind] += n
		}
		if rec.SampleCount > 0 {
			w := float64(rec.SampleCount)
			a.weightSum += w
			a.rateWeighted += rec.SuccessRate * w
			a.latWeighted += rec.AvgLatencyMS * w
		}
	}
	items := make([]healthAggregate, 0, len(aggs))
	for _, a := range aggs {
		if a.weightSum > 0 {
			a.SuccessRate = a.rateWeighted / a.weightSum
			a.AvgLatencyMS = a.latWeighted / a.weightSum
		}
		a.Machines = len(a.machineSet)
		items = append(items, *a)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Channel < items[j].Channel })
	ok(w, map[string]any{"items": items, "count": len(items)})
}

type cloudRemoteCreateReq struct {
	Scope       string `json:"scope"`
	RequestedBy string `json:"requested_by"`
	LicID       string `json:"lic_id,omitempty"`
}

// handleCloudRemoteCreate 处理 POST /api/cloud/remote/session（管理员）：生成 8 位一次性授权码。
// 权限范围按 docs/REMOTE-SESSION.md §4 收窄为四个只读 scope；会话默认 30 分钟有效，状态 pending。
func (s *Server) handleCloudRemoteCreate(w http.ResponseWriter, r *http.Request) {
	var req cloudRemoteCreateReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	scope, ok := normalizeRemoteScope(req.Scope)
	if !ok {
		bad(w, http.StatusBadRequest, remoteScopeHint)
		return
	}
	actor := "admin"
	if acct := currentAccount(r); acct != nil {
		actor = acct.Username
	}
	now := time.Now()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	code := randomRemoteCode(remoteCodeLen)
	for {
		if _, exists := s.store.RemoteSessions[code]; !exists {
			break
		}
		code = randomRemoteCode(remoteCodeLen)
	}
	sess := &RemoteSession{
		// 存的是归一化后的规范名，避免同一权限因别名不同而在审计里出现两种写法。
		ID: "sess_" + randomHex(8), Code: code, Scope: scope,
		Status: "pending", CreatedAt: now.Unix(),
		ExpiresAt:   now.Add(time.Duration(cloudSessionTTL) * time.Second).Unix(),
		RequestedBy: strings.TrimSpace(req.RequestedBy),
		Audit: []SessionAudit{{Action: "session.request", Actor: actor,
			Detail: "创建远程会话 scope=" + scope, Time: now.Unix()}},
	}
	s.store.RemoteSessions[code] = sess
	s.store.audit("cloud.remote.session_create", code, fmt.Sprintf(
		"scope=%s requested_by=%s expires_at=%d", sess.Scope, sess.RequestedBy, sess.ExpiresAt))
	s.store.save()
	okMsg(w, "远程会话授权码已生成，等待用户确认", map[string]any{
		"code": code, "session_id": sess.ID, "scope": sess.Scope, "status": sess.Status,
		"created_at": sess.CreatedAt, "expires_at": sess.ExpiresAt,
	})
}

type cloudRemoteActionReq struct {
	Code   string `json:"code"`
	Scope  string `json:"scope,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// confirmRemoteActor 取确认/撤销操作的留痕身份：有用户 token 用用户名，否则记为匿名确认。
func confirmRemoteActor(r *http.Request) string {
	if acct := currentAccount(r); acct != nil {
		return acct.Username
	}
	return "用户(匿名)"
}

// handleCloudRemoteConfirm 处理 POST /api/cloud/remote/confirm：用户凭授权码确认会话（匿名或用户均可）。
// 仅 pending 可确认，确认后变 active；scope 只允许 read_log / diagnose 且需与会话一致。
func (s *Server) handleCloudRemoteConfirm(w http.ResponseWriter, r *http.Request) {
	var req cloudRemoteActionReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if req.Code == "" {
		bad(w, http.StatusBadRequest, "授权码不能为空")
		return
	}
	// 确认时同样归一化：用户回传 read_log 这类旧名要能对上会话里存的 log_read。
	normScope, scopeOK := normalizeRemoteScope(req.Scope)
	if !scopeOK {
		bad(w, http.StatusBadRequest, remoteScopeHint)
		return
	}
	req.Scope = normScope

	now := time.Now().Unix()
	actor := confirmRemoteActor(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sess := s.store.RemoteSessions[req.Code]
	if sess == nil {
		bad(w, http.StatusNotFound, "远程会话不存在")
		return
	}
	expired := expireSessionIfNeeded(sess, now)
	if expired {
		s.store.audit("cloud.remote.expire", req.Code, "确认前会话已过期")
		s.store.save()
		bad(w, http.StatusConflict, "远程会话已过期")
		return
	}
	if req.Scope != "" && req.Scope != sess.Scope {
		bad(w, http.StatusBadRequest, "scope 与会话授权范围不一致")
		return
	}
	if sess.Status == "expired" {
		bad(w, http.StatusConflict, "远程会话已过期")
		return
	}
	if sess.Status != "pending" {
		bad(w, http.StatusConflict, "会话不是待确认状态，无法确认："+sess.Status)
		return
	}
	sess.Status = "active"
	sess.ConfirmedAt = now
	sess.Audit = append(sess.Audit, SessionAudit{Action: "session.verify", Actor: actor,
		Detail: "用户确认授权 scope=" + sess.Scope, Time: now})
	s.store.audit("cloud.remote.confirm", req.Code, "用户确认会话 scope="+sess.Scope+" actor="+actor)
	s.store.save()
	okMsg(w, "远程会话已确认", map[string]any{
		"code": sess.Code, "session_id": sess.ID, "scope": sess.Scope, "status": sess.Status,
		"confirmed_at": sess.ConfirmedAt, "expires_at": sess.ExpiresAt,
	})
}

// handleCloudRemoteRevoke 处理 POST /api/cloud/remote/revoke：用户随时中断会话（匿名或用户均可）。
func (s *Server) handleCloudRemoteRevoke(w http.ResponseWriter, r *http.Request) {
	var req cloudRemoteActionReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if req.Code == "" {
		bad(w, http.StatusBadRequest, "授权码不能为空")
		return
	}
	now := time.Now().Unix()
	actor := confirmRemoteActor(r)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sess := s.store.RemoteSessions[req.Code]
	if sess == nil {
		bad(w, http.StatusNotFound, "远程会话不存在")
		return
	}
	if expireSessionIfNeeded(sess, now) {
		s.store.audit("cloud.remote.expire", req.Code, "撤销前会话已过期")
		s.store.save()
	}
	// 幂等：已撤销/已过期直接返回当前状态。
	if sess.Status == "revoked" || sess.Status == "expired" {
		okMsg(w, "会话已中断", map[string]any{
			"code": sess.Code, "session_id": sess.ID, "status": sess.Status,
		})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "用户主动中断"
	}
	sess.Status = "revoked"
	sess.Audit = append(sess.Audit, SessionAudit{Action: "remote.terminate", Actor: actor,
		Detail: "中断原因：" + reason, Time: now})
	s.store.audit("cloud.remote.revoke", req.Code, "中断原因："+reason+" actor="+actor)
	s.store.save()
	okMsg(w, "远程会话已中断", map[string]any{
		"code": sess.Code, "session_id": sess.ID, "scope": sess.Scope,
		"status": sess.Status, "reason": reason,
	})
}

// handleCloudRemoteStatus 处理 GET /api/cloud/remote/session/{code}：查询会话状态，
// expires_at 到点时自动标记 expired 并落盘审计。
func (s *Server) handleCloudRemoteStatus(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.PathValue("code"))
	if code == "" {
		bad(w, http.StatusBadRequest, "授权码不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sess := s.store.RemoteSessions[code]
	if sess == nil {
		bad(w, http.StatusNotFound, "远程会话不存在")
		return
	}
	if expireSessionIfNeeded(sess, time.Now().Unix()) {
		s.store.audit("cloud.remote.expire", code, "查询时检测到会话过期，已自动终止")
		s.store.save()
	}
	cp := *sess
	cp.Audit = append([]SessionAudit(nil), sess.Audit...)
	ok(w, map[string]any{
		"code": cp.Code, "session_id": cp.ID, "scope": cp.Scope, "status": cp.Status,
		"created_at": cp.CreatedAt, "confirmed_at": cp.ConfirmedAt,
		"expires_at": cp.ExpiresAt, "expired": cp.Status == "expired",
		"audit": cp.Audit,
	})
}

// cloudTemplateUpsertReq 为管理端发布/更新配置模板的请求体。
type cloudTemplateUpsertReq struct {
	Name                 string          `json:"name"`
	Version              string          `json:"version"`
	Data                 map[string]any  `json:"data"`                  // 明文模式（兼容）
	Envelope             *ConfigEnvelope `json:"envelope"`              // 密文模式（CONFIG-SYNC §2）
	PlaintextFingerprint string          `json:"plaintext_fingerprint"` // 密文模式下上传的明文指纹
	VersionNum           int64           `json:"version_num"`           // 信封版本号
	Enabled              *bool           `json:"enabled"`
}

// validateEnvelope 校验密文信封的结构合法性与密文指纹一致性。
func validateEnvelope(env *ConfigEnvelope) error {
	if env.Alg != "AES-256-GCM" || env.KDF.Name != "Argon2id" || env.V != 1 {
		return fmt.Errorf("不支持的加密方案 v=%d alg=%s kdf=%s", env.V, env.Alg, env.KDF.Name)
	}
	if env.KDF.Salt == "" || env.IV == "" || env.Ciphertext == "" {
		return errors.New("信封缺少 kdf.salt / iv / ciphertext")
	}
	// KDF 参数必须显式给出，避免客户端省略后被宽松接受
	if env.KDF.M == 0 || env.KDF.T == 0 || env.KDF.P == 0 {
		return errors.New("信封 kdf 参数不完整（m/t/p）")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ct) == 0 {
		return errors.New("ciphertext 不是合法 base64")
	}
	if env.CipherFingerprint != "" && fingerprintBytes(ct) != env.CipherFingerprint {
		return errors.New("cipher_fingerprint 与密文不一致")
	}
	return nil
}

// templateFingerprint 与 ../gateway-cloud/config.go 的 Fingerprint 保持同一算法：
// 剔除易变字段（updated_at/nonce/runtime_status）后 json.Marshal（map key 字典序递归排序），
// 取 "sha256:" + hex(SHA256(规范化 JSON))。两端指纹不一致即漂移。
func templateFingerprint(data map[string]any) string {
	volatile := map[string]bool{"updated_at": true, "nonce": true, "runtime_status": true}
	var strip func(v any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, item := range x {
				if volatile[k] {
					continue
				}
				out[k] = strip(item)
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, item := range x {
				out[i] = strip(item)
			}
			return out
		default:
			return v
		}
	}
	b, err := json.Marshal(strip(data))
	if err != nil {
		b = []byte("{}")
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// handleCloudTemplateUpsert 处理 POST /api/cloud/config/template（管理员）。
// 两种模式：
//   - 密文模式（CONFIG-SYNC §2，推荐）：请求携带 envelope + plaintext_fingerprint，
//     云端只存密文信封，不接触明文；
//   - 明文模式（兼容/骨架联调）：请求携带 data，服务端计算指纹，仅限本地联调使用。
func (s *Server) handleCloudTemplateUpsert(w http.ResponseWriter, r *http.Request) {
	var req cloudTemplateUpsertReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		bad(w, http.StatusBadRequest, "配置模板名称不能为空")
		return
	}
	if req.Envelope == nil && req.Data == nil {
		bad(w, http.StatusBadRequest, "配置模板内容不能为空（envelope 或 data）")
		return
	}
	if req.Envelope != nil {
		if err := validateEnvelope(req.Envelope); err != nil {
			bad(w, http.StatusBadRequest, "信封校验失败："+err.Error())
			return
		}
		req.Envelope.PlaintextFP = strings.TrimSpace(req.PlaintextFingerprint)
		req.Envelope.Version = req.VersionNum
	}
	if req.Version == "" {
		req.Version = "v1"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var fp string
	if req.Envelope != nil {
		fp = req.Envelope.PlaintextFP
		if fp == "" {
			fp = req.Envelope.CipherFingerprint
		}
	} else {
		fp = templateFingerprint(req.Data)
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	id := "tpl-" + req.Name
	prevFP := ""
	if existing := s.store.ConfigTemplates[id]; existing != nil {
		prevFP = existing.Fingerprint
	}
	now := time.Now().Unix()
	tpl := &ConfigTemplate{
		ID: id, Name: req.Name, Version: req.Version,
		Fingerprint: fp, UpdatedAt: now, Enabled: enabled,
	}
	if req.Envelope != nil {
		tpl.Envelope = req.Envelope
	} else {
		tpl.Data = req.Data // 明文模式：仅本地联调
	}
	s.store.ConfigTemplates[id] = tpl
	mode := "plaintext"
	if req.Envelope != nil {
		mode = "envelope"
	}
	s.store.audit("cloud.config.template", id, fmt.Sprintf(
		"upsert mode=%s name=%s version=%s fingerprint=%s prev=%s enabled=%v",
		mode, req.Name, req.Version, fp, prevFP, enabled))
	s.store.save()
	ok(w, map[string]any{
		"id": id, "name": req.Name, "version": req.Version,
		"mode": mode, "fingerprint": fp, "enabled": enabled, "updated_at": now,
	})
}
