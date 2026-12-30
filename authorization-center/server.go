// Package main 实现 PrismHub 授权中心最小可运行骨架。
// 负责 License v1 签发、激活、心跳、撤销列表与支付回调，私钥只留在本服务内。
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prismhub/license"
)

// graceDays 为授权过期后的宽限天数，与网关侧验签保持一致。
const graceDays = 7

// Server 持有 JSON 存储、Ed25519 签名器与公钥信息。
type Server struct {
	store  *Store
	signer *license.Signer
	pub    ed25519.PublicKey
	kid    string
	secret string       // 会话 token 的 HMAC 密钥，来自 Store.SessionSecret，重启后仍有效
	replay *ReplayGuard // 设备上行写操作防重放（CLOUD-BRIDGE §2.1）
	login  *LoginGuard  // 登录失败节流（防在线暴力破解）
	// register 是开放注册的来源限流器：该接口无需鉴权、且每次调用都要跑一遍 PBKDF2
	// （10 万次迭代）并整体重写 JSON 数据文件，不限流即可被脚本用作自我 DoS。
	register *RateGuard
	// registerOpen=false 时关闭自助注册，账号只能由管理员开通。
	registerOpen bool
	// maxAccounts>0 时限制账号总数，防止账号表被刷到失控（0 表示不限制）。
	maxAccounts int
	// corsOrigins 为允许跨源的来源白名单；默认为空＝仅同源可用。
	// 由 SetCORSOrigins 注入（见 main.go 的 -cors-origins）。
	// 用读写锁保护：Handler() 构建后仍可安全注入，且请求路径为只读。
	corsMu      sync.RWMutex
	corsOrigins map[string]bool
}

// NewServer 构造授权中心服务实例。
func NewServer(store *Store, signer *license.Signer, pub ed25519.PublicKey) *Server {
	secret := store.SessionSecret
	if secret == "" {
		// 兜底：理论上 NewStore 已生成；这里再确保一次，兼容手工构造的 Store。
		store.mu.Lock()
		if store.SessionSecret == "" {
			store.SessionSecret = randomHex(32)
			store.save()
		}
		secret = store.SessionSecret
		store.mu.Unlock()
	}
	return &Server{
		store:  store,
		signer: signer,
		pub:    pub,
		kid:    signer.KID,
		secret: secret,
		replay: NewPersistentReplayGuard(replayGuardPath(store.Path())),
		login:  NewLoginGuard(),
		// 默认开放自助注册，但带来源限流与账号总数上限；运营可用 -register-open=false
		// 彻底关闭注册，或调高 -max-accounts。
		register:     newRegisterGuard(),
		registerOpen: true,
		maxAccounts:  defaultMaxAccounts,
		// 默认不开放任何跨源：未显式配置白名单时只允许同源访问。
		corsOrigins: parseCORSOrigins(""),
	}
}

// SetRegisterPolicy 注入注册策略：open=false 关闭自助注册；maxAccounts<=0 表示不限制账号总数。
func (s *Server) SetRegisterPolicy(open bool, maxAccounts int) {
	s.registerOpen = open
	s.maxAccounts = maxAccounts
}

// SetCORSOrigins 注入跨源白名单（逗号分隔）。空串或不含有效来源时保持「仅同源」。
func (s *Server) SetCORSOrigins(raw string) {
	s.corsMu.Lock()
	s.corsOrigins = parseCORSOrigins(raw)
	s.corsMu.Unlock()
}

// corsAllows 判断某来源是否在白名单内（请求时读取，支持运行期注入）。
func (s *Server) corsAllows(origin string) bool {
	s.corsMu.RLock()
	defer s.corsMu.RUnlock()
	return s.corsOrigins[origin]
}

// replayGuardPath 返回防重放去重表路径：与数据文件同目录，随 prismhub_authdata 卷持久化。
func replayGuardPath(storePath string) string {
	if strings.TrimSpace(storePath) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(storePath), "replay_nonces.json")
}

// sessionSecret 返回会话签名密钥。
func (s *Server) sessionSecret() string {
	if s.secret != "" {
		return s.secret
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	return s.store.SessionSecret
}

// apiResponse 统一 API 响应结构：{success, data/message}。
type apiResponse struct {
	Success bool   `json:"success"`
	Data    any    `json:"data,omitempty"`
	Message string `json:"message,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, apiResponse{Success: true, Data: data})
}

func bad(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiResponse{Success: false, Message: msg})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(dst)
}

// randomSuffix 生成随机后缀，避免同一纳秒内签发编号冲突。
func randomSuffix() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Handler 注册并返回授权中心全部 HTTP 路由，最外层统一包裹 CORS 中间件。
// 鉴权边界（原 16 条 API 的路径与响应结构保持不变）：
//   - 网关侧调用（激活/离线激活/心跳/撤销列表/插件）与公开元数据保持匿名；
//   - 运营/系统动作（签发/订单/支付回调/账号管理，以及新增的授权列表/撤销/冻结/解冻/续期/设备/订单列表/审计/统计）需管理员 token；
//   - /api/auth/me 与客户自助 /api/me/* 需有效 token：me 接口一律只返回 username 与当前账号完全匹配的数据（admin 也不例外）。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// 公开接口：网关侧与客户端匿名可调用，以 License 本身鉴权。
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /public-key", s.handlePublicKey)
	mux.HandleFunc("GET /api/skus", s.handleSKUs)
	mux.HandleFunc("POST /api/license/activate", s.handleActivate)
	mux.HandleFunc("POST /api/license/offline-activate", s.handleOfflineActivate)
	mux.HandleFunc("POST /api/license/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("GET /api/license/revoke-list", s.handleRevokeList)
	mux.HandleFunc("GET /api/plugins/list", s.handlePlugins)

	// 账号鉴权：登录/注册匿名，查询当前账号需有效 token。
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	mux.Handle("GET /api/auth/me", authenticate(http.HandlerFunc(s.handleMe), s))
	mux.Handle("POST /api/auth/change-password", authenticate(http.HandlerFunc(s.handleChangePassword), s))

	// 管理员接口：先认证再校验角色。
	admin := func(h http.HandlerFunc) http.Handler {
		return authenticate(requireAdmin(h), s)
	}
	mux.Handle("POST /api/license/issue", admin(s.handleIssue))
	mux.Handle("POST /api/orders", admin(s.handleCreateOrder))
	mux.Handle("POST /api/pay/callback", admin(s.handlePayCallback))
	mux.Handle("GET /api/admin/accounts", admin(s.handleAdminAccounts))
	// POST /api/admin/accounts 是关闭自助注册（PRISMHUB_REGISTER_OPEN=0）后开通账号的唯一入口。
	mux.Handle("POST /api/admin/accounts", admin(s.handleAdminCreateAccount))
	mux.Handle("POST /api/admin/accounts/{id}/disable", admin(s.handleAdminDisableAccount))
	mux.Handle("POST /api/admin/accounts/{id}/enable", admin(s.handleAdminEnableAccount))

	// 管理端：授权列表与状态操作、设备、订单列表、审计、统计（均需管理员 token）。
	mux.Handle("GET /api/licenses", admin(s.handleLicenses))
	mux.Handle("POST /api/license/{lic_id}/revoke", admin(s.handleRevokeLicense))
	mux.Handle("POST /api/license/{lic_id}/freeze", admin(s.handleFreezeLicense))
	mux.Handle("POST /api/license/{lic_id}/unfreeze", admin(s.handleUnfreezeLicense))
	mux.Handle("POST /api/license/{lic_id}/renew", admin(s.handleRenewLicense))
	mux.Handle("GET /api/devices", admin(s.handleDevices))
	mux.Handle("GET /api/orders", admin(s.handleOrders))
	mux.Handle("GET /api/audit", admin(s.handleAudit))
	mux.Handle("GET /api/admin/stats", admin(s.handleAdminStats))

	// 客户自助：需有效 token（任意角色）；只返回 customer == 当前账号 username 的记录，
	// admin 调用也只看到自身 username 名下的数据，全量视图请走上面的管理端接口。
	mux.Handle("GET /api/me/licenses", authenticate(http.HandlerFunc(s.handleMeLicenses), s))
	mux.Handle("GET /api/me/orders", authenticate(http.HandlerFunc(s.handleMeOrders), s))
	mux.Handle("GET /api/me/devices", authenticate(http.HandlerFunc(s.handleMeDevices), s))
	mux.Handle("GET /api/me/summary", authenticate(http.HandlerFunc(s.handleMeSummary), s))
	mux.Handle("GET /api/me/events", authenticate(http.HandlerFunc(s.handleMeEvents), s))
	// 用户控制台自助接口（user_console.go）：团队 / 通知偏好 / 个人设置 / 系统设置。
	mux.Handle("GET /api/me/team", authenticate(http.HandlerFunc(s.handleMeTeam), s))
	mux.Handle("POST /api/me/team", authenticate(http.HandlerFunc(s.handleMeTeam), s))
	mux.Handle("PATCH /api/me/team/{id}", authenticate(http.HandlerFunc(s.handleMeTeamItem), s))
	mux.Handle("DELETE /api/me/team/{id}", authenticate(http.HandlerFunc(s.handleMeTeamItem), s))
	mux.Handle("GET /api/me/settings", authenticate(http.HandlerFunc(s.handleMeSettings), s))
	mux.Handle("PUT /api/me/settings", authenticate(http.HandlerFunc(s.handleMeSettings), s))
	mux.Handle("GET /api/me/notifications", authenticate(http.HandlerFunc(s.handleMeNotifications), s))
	mux.Handle("PUT /api/me/notifications", authenticate(http.HandlerFunc(s.handleMeNotifications), s))
	mux.Handle("POST /api/me/notifications/test", authenticate(http.HandlerFunc(s.handleMeNotificationsTest), s))
	mux.Handle("GET /api/admin/settings", admin(s.handleAdminSettings))
	mux.Handle("PUT /api/admin/settings", admin(s.handleAdminSettings))
	// 云端 API：配置模板/价格表/用量上报/远程会话/遥测（见 cloud_api.go）
	s.registerCloudRoutes(mux)
	// CLOUD-BRIDGE §7 控制台与运营接口：/api/console/* 与 /api/admin/skus、/api/admin/licenses/revoke
	s.registerConsoleRoutes(mux, admin)

	// /v1 协议路径非破坏性映射到既有 /api 处理器（v1_alias.go），旧路径完全保留。
	return s.withRequestID(s.withCORS(s.withV1Alias(mux)))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ok(w, map[string]any{
		"status":  "ok",
		"service": "prismhub-authcenter",
		"kid":     s.kid,
		"time":    time.Now().Unix(),
	})
}

func (s *Server) handlePublicKey(w http.ResponseWriter, r *http.Request) {
	ok(w, map[string]any{
		"kid":        s.kid,
		"algorithm":  "Ed25519",
		"version":    license.Version,
		"public_key": base64.StdEncoding.EncodeToString(s.pub),
	})
}

func (s *Server) handleSKUs(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	list := make([]SKU, 0, len(s.store.SKUs))
	for _, sku := range s.store.SKUs {
		list = append(list, sku)
	}
	s.store.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Code < list[j].Code })
	ok(w, map[string]any{"skus": list})
}

// payloadFromRecord 由存储记录构造可签名的 License v1 Payload（调用方需持有锁）。
// Nonce 由记录字段派生，保证同一授权的签名结果可复现，便于离线校验与审计。
func (s *Server) payloadFromRecord(rec *LicenseRecord) *license.Payload {
	nodeLimit := 1
	if sku, exists := s.store.SKUs[rec.SKU]; exists {
		nodeLimit = sku.NodeLimit
	}
	seed := sha256.Sum256([]byte(rec.LicID + "|" + rec.MachineID + "|" + rec.Customer))
	return &license.Payload{
		V:         license.Version,
		LicID:     rec.LicID,
		Customer:  rec.Customer,
		SKU:       rec.SKU,
		NodeLimit: nodeLimit,
		MachineID: rec.MachineID,
		Plugins:   append([]string(nil), rec.Plugins...),
		IssuedAt:  rec.IssuedAt,
		ExpiresAt: rec.ExpiresAt,
		GraceDays: graceDays,
		KID:       s.kid,
		Nonce:     hex.EncodeToString(seed[:12]),
	}
}

// signRecord 对授权记录签名并返回 lic_id/payload/signature（调用方需持有锁）。
func (s *Server) signRecord(rec *LicenseRecord) (map[string]any, error) {
	p := s.payloadFromRecord(rec)
	sig, err := s.signer.Sign(p)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"lic_id":    rec.LicID,
		"payload":   p,
		"signature": base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// checkUsable 校验授权是否可激活/离线激活（调用方需持有锁）。
// 冻结优先于撤销；撤销状态同时检查记录标记与 Revoked 表（兼容仅在表中记录的旧数据）。
func (s *Server) checkUsable(rec *LicenseRecord, machineID string) string {
	if rec.Frozen {
		return "授权已冻结"
	}
	if rec.Revoked {
		return "授权已撤销"
	}
	if _, revoked := s.store.Revoked[rec.LicID]; revoked {
		return "授权已撤销"
	}
	if rec.MachineID != "*" && rec.MachineID != machineID {
		return "机器码与授权绑定不匹配"
	}
	if time.Now().Unix() > rec.ExpiresAt+graceDays*86400 {
		return "授权已过期"
	}
	return ""
}

// issueLicenseLocked 签发并写入授权记录（调用方需持有写锁，调用后负责 save）。
func (s *Server) issueLicenseLocked(customer, skuCode, machineID, action string) (string, map[string]any, error) {
	sku, exists := s.store.SKUs[skuCode]
	if !exists {
		return "", nil, fmt.Errorf("SKU 不存在")
	}
	now := time.Now()
	licID := license.LicenseKey(skuCode, fmt.Sprintf("%d-%s", now.UnixNano(), randomSuffix()))
	rec := &LicenseRecord{
		LicID:     licID,
		Customer:  customer,
		SKU:       skuCode,
		MachineID: machineID,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(time.Duration(sku.Days) * 24 * time.Hour).Unix(),
		Plugins:   append([]string(nil), sku.Plugins...),
		Active:    false,
	}
	data, err := s.signRecord(rec)
	if err != nil {
		return "", nil, err
	}
	s.store.Licenses[licID] = rec
	s.store.audit(action, licID, fmt.Sprintf("customer=%s sku=%s machine=%s", customer, skuCode, machineID))
	return licID, data, nil
}

type issueReq struct {
	Customer  string `json:"customer"`
	SKU       string `json:"sku"`
	MachineID string `json:"machine_id"`
}

func (s *Server) handleIssue(w http.ResponseWriter, r *http.Request) {
	var req issueReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Customer = strings.TrimSpace(req.Customer)
	req.SKU = strings.TrimSpace(req.SKU)
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.Customer == "" {
		bad(w, http.StatusBadRequest, "客户标识不能为空")
		return
	}
	if req.SKU == "" {
		bad(w, http.StatusBadRequest, "SKU 不能为空")
		return
	}
	if req.MachineID == "" {
		req.MachineID = "*"
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if _, exists := s.store.SKUs[req.SKU]; !exists {
		bad(w, http.StatusBadRequest, "SKU 不存在")
		return
	}
	_, data, err := s.issueLicenseLocked(req.Customer, req.SKU, req.MachineID, "license.issue")
	if err != nil {
		bad(w, http.StatusInternalServerError, "签发失败："+err.Error())
		return
	}
	s.store.save()
	data["active"] = false
	ok(w, data)
}

type activateReq struct {
	LicID     string `json:"lic_id"`
	MachineID string `json:"machine_id"`
	InstallID string `json:"install_id"` // CLOUD-BRIDGE §2.1：设备标识，防重放 key 之一
	Nonce     string `json:"nonce"`      // 一次性随机串
	TS        int64  `json:"ts"`         // Unix 秒
}

// checkReplay 对设备上行写操作做 nonce+ts 防重放校验（CLOUD-BRIDGE §2.1）。
// 校验通过即登记 nonce；失败返回中文提示（含业务码），调用方直接 409 返回。
func (s *Server) checkReplay(req activateReq) error {
	return s.replay.Check(strings.TrimSpace(req.InstallID), strings.TrimSpace(req.Nonce), req.TS, time.Now())
}

func (s *Server) handleActivate(w http.ResponseWriter, r *http.Request) {
	var req activateReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.LicID = strings.TrimSpace(req.LicID)
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.LicID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	if req.MachineID == "" {
		bad(w, http.StatusBadRequest, "机器码不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[req.LicID]
	if !exists {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	if err := s.checkReplay(req); err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	if msg := s.checkUsable(rec, req.MachineID); msg != "" {
		bad(w, http.StatusConflict, msg)
		return
	}
	rec.MachineID = req.MachineID
	rec.Active = true
	data, err := s.signRecord(rec)
	if err != nil {
		bad(w, http.StatusInternalServerError, "激活失败："+err.Error())
		return
	}
	s.store.ensureCloudFields()
	installID := strings.TrimSpace(req.InstallID)
	if installID == "" {
		installID = "install-" + req.MachineID
	}
	if _, tok, err := s.issueDeviceTokenLocked(rec.LicID, installID, req.MachineID); err == nil {
		data["device_token"] = tok
		data["install_id"] = installID
	}
	s.store.audit("license.activate", rec.LicID, "machine="+req.MachineID)
	s.store.save()
	data["active"] = true
	ok(w, data)
}

func (s *Server) handleOfflineActivate(w http.ResponseWriter, r *http.Request) {
	var req activateReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.LicID = strings.TrimSpace(req.LicID)
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.LicID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	if req.MachineID == "" {
		bad(w, http.StatusBadRequest, "机器码不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[req.LicID]
	if !exists {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	if err := s.checkReplay(req); err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	if msg := s.checkUsable(rec, req.MachineID); msg != "" {
		bad(w, http.StatusConflict, msg)
		return
	}
	// 离线激活不改变服务端绑定状态，仅按请求机器码生成可离线导入的签名授权。
	clone := *rec
	clone.MachineID = req.MachineID
	data, err := s.signRecord(&clone)
	if err != nil {
		bad(w, http.StatusInternalServerError, "离线激活失败："+err.Error())
		return
	}
	s.store.audit("license.offline_activate", rec.LicID, "machine="+req.MachineID)
	s.store.save()
	ok(w, data)
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req activateReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.LicID = strings.TrimSpace(req.LicID)
	req.MachineID = strings.TrimSpace(req.MachineID)
	if req.LicID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[req.LicID]
	if !exists {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	if rec.MachineID != "*" && req.MachineID != "" && rec.MachineID != req.MachineID {
		bad(w, http.StatusConflict, "机器码与授权绑定不匹配")
		return
	}
	if err := s.checkReplay(req); err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	_, revoked := s.store.Revoked[rec.LicID]
	now := time.Now().Unix()
	if !revoked {
		rec.LastHeartbeatAt = now
	}
	s.store.audit("license.heartbeat", rec.LicID, fmt.Sprintf("revoked=%t", revoked))
	s.store.save()
	result := map[string]any{
		"lic_id":       rec.LicID,
		"revoked":      revoked,
		"active":       rec.Active,
		"heartbeat_at": rec.LastHeartbeatAt,
		"renewal": map[string]any{
			"sku":            rec.SKU,
			"expires_at":     rec.ExpiresAt,
			"days_remaining": (rec.ExpiresAt - now) / 86400,
			"grace_days":     graceDays,
			"renew_url":      "/api/orders",
		},
	}
	if revoked {
		result["message"] = "授权已撤销"
	}
	ok(w, result)
}

func (s *Server) handleRevokeList(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	list := make([]string, 0, len(s.store.Revoked))
	for licID := range s.store.Revoked {
		list = append(list, licID)
	}
	s.store.mu.RUnlock()
	sort.Strings(list)
	ok(w, map[string]any{"revoked": list, "count": len(list)})
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	skuCode := strings.TrimSpace(r.URL.Query().Get("sku"))
	s.store.mu.RLock()
	var allowed map[string]bool
	if skuCode != "" {
		sku, exists := s.store.SKUs[skuCode]
		if !exists {
			s.store.mu.RUnlock()
			bad(w, http.StatusBadRequest, "SKU 不存在")
			return
		}
		allowed = make(map[string]bool, len(sku.Plugins))
		for _, name := range sku.Plugins {
			allowed[name] = true
		}
	}
	list := make([]PluginPackage, 0, len(s.store.Plugins))
	for _, p := range s.store.Plugins {
		if skuCode == "" || p.SKU == skuCode || allowed[p.Name] {
			list = append(list, *p)
		}
	}
	s.store.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	ok(w, map[string]any{"sku": skuCode, "plugins": list})
}

type orderReq struct {
	Customer string `json:"customer"`
	SKU      string `json:"sku"`
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	var req orderReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Customer = strings.TrimSpace(req.Customer)
	req.SKU = strings.TrimSpace(req.SKU)
	if req.Customer == "" {
		bad(w, http.StatusBadRequest, "客户标识不能为空")
		return
	}
	if req.SKU == "" {
		bad(w, http.StatusBadRequest, "SKU 不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sku, exists := s.store.SKUs[req.SKU]
	if !exists {
		bad(w, http.StatusBadRequest, "SKU 不存在")
		return
	}
	order := &Order{
		OrderID:   "ORD-" + time.Now().Format("20060102") + "-" + strings.ToUpper(randomSuffix()[:8]),
		Customer:  req.Customer,
		SKU:       req.SKU,
		Amount:    sku.Price,
		Paid:      false,
		CreatedAt: time.Now().Unix(),
	}
	s.store.Orders[order.OrderID] = order
	s.store.audit("order.create", order.OrderID, fmt.Sprintf("customer=%s sku=%s amount=%d", order.Customer, order.SKU, order.Amount))
	s.store.save()
	ok(w, order)
}

type payCallbackReq struct {
	OrderID  string `json:"order_id"`
	SKU      string `json:"sku"`
	Customer string `json:"customer"`
}

func (s *Server) handlePayCallback(w http.ResponseWriter, r *http.Request) {
	var req payCallbackReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.OrderID = strings.TrimSpace(req.OrderID)
	req.SKU = strings.TrimSpace(req.SKU)
	req.Customer = strings.TrimSpace(req.Customer)
	if req.OrderID == "" {
		bad(w, http.StatusBadRequest, "订单号不能为空")
		return
	}
	if req.SKU == "" {
		bad(w, http.StatusBadRequest, "SKU 不能为空")
		return
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	sku, exists := s.store.SKUs[req.SKU]
	if !exists {
		bad(w, http.StatusBadRequest, "SKU 不存在")
		return
	}
	order, exists := s.store.Orders[req.OrderID]
	if exists {
		if order.SKU != req.SKU {
			bad(w, http.StatusBadRequest, "SKU 与订单不一致")
			return
		}
		if req.Customer != "" && order.Customer != req.Customer {
			bad(w, http.StatusBadRequest, "客户与订单不一致")
			return
		}
		if order.Paid {
			// 幂等：已支付订单重复回调不再重复签发授权。
			s.store.audit("pay.callback_idempotent", order.OrderID, "lic_id="+order.LicID)
			s.store.save()
			ok(w, map[string]any{
				"order_id":   order.OrderID,
				"paid":       true,
				"lic_id":     order.LicID,
				"idempotent": true,
			})
			return
		}
	} else {
		if req.Customer == "" {
			bad(w, http.StatusBadRequest, "客户标识不能为空")
			return
		}
		order = &Order{
			OrderID:   req.OrderID,
			Customer:  req.Customer,
			SKU:       req.SKU,
			Amount:    sku.Price,
			Paid:      false,
			CreatedAt: time.Now().Unix(),
		}
		s.store.Orders[order.OrderID] = order
	}

	licID, data, err := s.issueLicenseLocked(order.Customer, order.SKU, "*", "pay.callback")
	if err != nil {
		bad(w, http.StatusInternalServerError, "自动签发失败："+err.Error())
		return
	}
	order.Paid = true
	order.LicID = licID
	s.store.save()
	data["order_id"] = order.OrderID
	data["paid"] = true
	data["idempotent"] = false
	ok(w, data)
}
