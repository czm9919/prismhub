// device_bridge.go —— 云-端设备令牌与心跳下行闭环（CLOUD-BRIDGE.md §2.2/§2.3/§4，LICENSE-FLOW.md §9）
//
// 补齐三鉴权中的 device_token 分支，与既有匿名网关接口保持兼容：
//   - 激活成功后签发 device_token，也可通过 /api/cloud/device/token 换取或轮换；
//   - /api/cloud/heartbeat 要求 Bearer <device_token> + X-Install-Id + X-Machine-Id + X-Nonce + X-Timestamp；
//   - 下行动作 data.actions[] 的 payload 按 §2.3 封装为 Ed25519 签名信封，网关验签后使用；
//   - 解绑必须运营审批，不允许自助即时解绑；批准后旧机器码进入撤销列表，旧设备令牌即刻失效。

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// DeviceTokenRecord 为设备令牌的服务端记录，支持轮换与即时撤销。
type DeviceTokenRecord struct {
	TokenID   string `json:"token_id"`
	InstallID string `json:"install_id"`
	LicID     string `json:"lic_id"`
	MachineID string `json:"machine_id"`
	IssuedAt  int64  `json:"issued_at"`
	ExpiresAt int64  `json:"expires_at"`
	Revoked   bool   `json:"revoked,omitempty"`
}

// DeviceAction 为一条云端下发给网关的动作（心跳捎带）。
type DeviceAction struct {
	ActionID  string         `json:"action_id"`
	InstallID string         `json:"install_id"` // 空表示广播给全部节点
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload"`
	CreatedAt int64          `json:"created_at"`
	ExpiresAt int64          `json:"expires_at"`
	Acked     bool           `json:"acked,omitempty"`
	AckedAt   int64          `json:"acked_at,omitempty"`
	AckOK     bool           `json:"ack_ok,omitempty"`
	AckDetail string         `json:"ack_detail,omitempty"`
}

// UnbindRequest 为设备解绑审批单（LICENSE-FLOW.md §9）。
type UnbindRequest struct {
	ID        string `json:"id"`
	LicID     string `json:"lic_id"`
	InstallID string `json:"install_id"`
	MachineID string `json:"machine_id"`
	Reason    string `json:"reason"`
	Status    string `json:"status"` // pending / approved / rejected
	CreatedAt int64  `json:"created_at"`
	DecidedAt int64  `json:"decided_at,omitempty"`
	DecidedBy string `json:"decided_by,omitempty"`
	Decision  string `json:"decision,omitempty"`
}

// DeviceState 为网关最近一次心跳上报的状态快照。
type DeviceState struct {
	InstallID         string            `json:"install_id"`
	LicID             string            `json:"lic_id"`
	MachineID         string            `json:"machine_id"`
	CoreVersion       string            `json:"core_version"`
	State             string            `json:"state"`
	LicenseVersion    string            `json:"license_version"`
	ConfigFingerprint string            `json:"config_fingerprint"`
	PluginVersions    map[string]string `json:"plugin_versions"`
	UptimeSec         int64             `json:"uptime_sec"`
	LastSeenAt        int64             `json:"last_seen_at"`
}

const (
	deviceTokenTTL = 7 * 24 * time.Hour // 设备令牌默认 7 天，可轮换
	deviceTSWindow = 300                // 时间戳允许偏差 ±300 秒（CLOUD-BRIDGE §2.1）
	defaultNextInt = 60                 // 默认心跳间隔 60 秒
	maxActions     = 500
)

// deviceClaims 为 device_token 的载荷，格式沿用 base64url(payload).base64url(HMAC-SHA256)，
// 但通过 typ="device" 与运营/客户会话 token 明确隔离，不可混用。
type deviceClaims struct {
	Typ       string `json:"typ"`
	TokenID   string `json:"tid"`
	InstallID string `json:"install_id"`
	LicID     string `json:"lic_id"`
	MachineID string `json:"machine_id"`
	Exp       int64  `json:"exp"`
}

func newDeviceToken(rec *DeviceTokenRecord, secret string) string {
	c := deviceClaims{
		Typ: "device", TokenID: rec.TokenID, InstallID: rec.InstallID,
		LicID: rec.LicID, MachineID: rec.MachineID, Exp: rec.ExpiresAt,
	}
	payload, _ := json.Marshal(c)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	return payloadB64 + "." + signTokenPayload(payloadB64, secret)
}

func parseDeviceToken(tok, secret string) (*deviceClaims, error) {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) != 2 {
		return nil, errors.New("设备令牌格式非法")
	}
	want := signTokenPayload(parts[0], secret)
	if !hmac.Equal([]byte(parts[1]), []byte(want)) {
		return nil, errors.New("设备令牌签名校验失败")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("设备令牌载荷非法")
	}
	var c deviceClaims
	if err := json.Unmarshal(raw, &c); err != nil || c.Typ != "device" {
		return nil, errors.New("设备令牌类型不匹配，请使用 device_token")
	}
	if c.Exp < time.Now().Unix() {
		return nil, errors.New("设备令牌已过期，请重新激活或换取令牌")
	}
	return &c, nil
}

// issueDeviceTokenLocked 为指定授权与设备签发新 device_token，并撤销同 install_id 的旧令牌（调用方持写锁）。
func (s *Server) issueDeviceTokenLocked(licID, installID, machineID string) (*DeviceTokenRecord, string, error) {
	rec, exists := s.store.Licenses[licID]
	if !exists {
		return nil, "", errors.New("授权不存在")
	}
	if rec.MachineID != "*" && rec.MachineID != machineID {
		return nil, "", errors.New("机器码与授权绑定不匹配")
	}
	if installID == "" {
		return nil, "", errors.New("设备标识 install_id 不能为空")
	}
	now := time.Now().Unix()
	for _, old := range s.store.DeviceTokens {
		if old != nil && old.InstallID == installID && !old.Revoked {
			old.Revoked = true
		}
	}
	dt := &DeviceTokenRecord{
		TokenID:   "dt-" + randomSuffix(),
		InstallID: installID,
		LicID:     licID,
		MachineID: machineID,
		IssuedAt:  now,
		ExpiresAt: now + int64(deviceTokenTTL/time.Second),
	}
	s.store.DeviceTokens[dt.TokenID] = dt
	return dt, newDeviceToken(dt, s.sessionSecret()), nil
}

// requireDevice 校验 device_token、设备标识绑定、时间戳窗口与 nonce 防重放。
func (s *Server) requireDevice(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if tok == "" {
			tok = strings.TrimSpace(r.Header.Get("X-Device-Token"))
		}
		if tok == "" {
			bad(w, http.StatusUnauthorized, "缺少 device_token")
			return
		}
		claims, err := parseDeviceToken(tok, s.sessionSecret())
		if err != nil {
			bad(w, http.StatusUnauthorized, err.Error())
			return
		}
		s.store.mu.RLock()
		rec := s.store.DeviceTokens[claims.TokenID]
		secretOK := rec != nil && !rec.Revoked && rec.InstallID == claims.InstallID &&
			rec.LicID == claims.LicID && rec.MachineID == claims.MachineID && rec.ExpiresAt == claims.Exp
		s.store.mu.RUnlock()
		if !secretOK {
			bad(w, http.StatusUnauthorized, "设备令牌已失效，请重新换取")
			return
		}
		installHeader := strings.TrimSpace(r.Header.Get("X-Install-Id"))
		if installHeader == "" {
			bad(w, http.StatusBadRequest, "缺少 X-Install-Id")
			return
		}
		if installHeader != claims.InstallID {
			bad(w, http.StatusForbidden, "设备标识与令牌不匹配")
			return
		}
		machineHeader := strings.TrimSpace(r.Header.Get("X-Machine-Id"))
		if machineHeader == "" {
			bad(w, http.StatusBadRequest, "缺少 X-Machine-Id")
			return
		}
		if machineHeader != claims.MachineID {
			bad(w, http.StatusForbidden, "机器码与令牌不匹配")
			return
		}
		ts := r.Header.Get("X-Timestamp")
		if ts == "" {
			ts = r.URL.Query().Get("ts")
		}
		var tsSec int64
		if ts != "" {
			_, _ = fmt.Sscanf(ts, "%d", &tsSec)
		}
		if tsSec <= 0 || abs64(time.Now().Unix()-tsSec) > deviceTSWindow {
			bad(w, http.StatusConflict, "请求时间戳缺失或超出 ±300 秒窗口，请检查设备时钟")
			return
		}
		nonce := strings.TrimSpace(r.Header.Get("X-Nonce"))
		if nonce == "" {
			bad(w, http.StatusConflict, "缺少 nonce（40901 REPLAY_DETECTED）")
			return
		}
		if err := s.replay.Check(claims.InstallID, nonce, tsSec, time.Now()); err != nil {
			bad(w, http.StatusConflict, err.Error())
			return
		}
		// 注入已校验的设备身份，供下游 handler 核对 install_id / machine_id 绑定。
		r = r.WithContext(context.WithValue(r.Context(), deviceClaimsKey{}, claims))
		next(w, r)
	})
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// envelopeForPayload 按 CLOUD-BRIDGE §2.3 对下行业务字段生成签名信封。
func (s *Server) envelopeForPayload(payload map[string]any) (map[string]any, error) {
	canonical, err := canonicalJSON(payload)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(s.signer.Priv, canonical)
	return map[string]any{
		"payload":   payload,
		"sig":       base64.StdEncoding.EncodeToString(sig),
		"kid":       s.kid,
		"issued_at": time.Now().Unix(),
	}, nil
}

// okEnvelope 按 CLOUD-BRIDGE §2.3 输出顶层签名信封：
// 签发前先把 code=0 与 request_id 注入 payload 一起签名，保证中间件不破坏签名；
// data 同时合并业务字段与信封字段，兼容既有 {success,data,message} 客户端。
func (s *Server) okEnvelope(w http.ResponseWriter, r *http.Request, payload map[string]any) {
	body := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		body[k] = v
	}
	body["code"] = 0
	rid := requestID(r)
	if rid == "" {
		rid = strings.TrimSpace(w.Header().Get("X-Request-Id"))
	}
	if rid == "" {
		rid = randomHex(16)
		w.Header().Set("X-Request-Id", rid)
	}
	body["request_id"] = rid
	env, err := s.envelopeForPayload(body)
	if err != nil {
		bad(w, http.StatusInternalServerError, "生成签名信封失败")
		return
	}
	legacy := make(map[string]any, len(body)+4)
	for k, v := range body {
		legacy[k] = v
	}
	for _, k := range []string{"payload", "sig", "kid", "issued_at"} {
		legacy[k] = env[k]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"code":       0,
		"request_id": body["request_id"],
		"payload":    body,
		"sig":        env["sig"],
		"kid":        env["kid"],
		"issued_at":  env["issued_at"],
		"data":       legacy,
	})
}

// handleCloudDeviceToken 处理 POST /api/cloud/device/token，凭授权与机器码换取或轮换 device_token。
func (s *Server) handleCloudDeviceToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LicID     string `json:"lic_id"`
		MachineID string `json:"machine_id"`
		InstallID string `json:"install_id"`
		Nonce     string `json:"nonce"`
		TS        int64  `json:"ts"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.LicID = strings.TrimSpace(req.LicID)
	req.MachineID = strings.TrimSpace(req.MachineID)
	req.InstallID = strings.TrimSpace(req.InstallID)
	if req.LicID == "" || req.MachineID == "" || req.InstallID == "" {
		bad(w, http.StatusBadRequest, "授权编号、机器码与设备标识均为必填")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if err := s.checkReplay(activateReq{InstallID: req.InstallID, Nonce: req.Nonce, TS: req.TS}); err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	rec, exists := s.store.Licenses[req.LicID]
	if !exists {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	if _, revoked := s.store.Revoked[req.LicID]; revoked {
		bad(w, http.StatusForbidden, "授权已撤销")
		return
	}
	if _, banned := s.store.RevokedMachines[req.MachineID]; banned {
		bad(w, http.StatusForbidden, "该机器已解绑或列入黑名单，请重新激活")
		return
	}
	if msg := s.checkUsable(rec, req.MachineID); msg != "" {
		bad(w, http.StatusConflict, msg)
		return
	}
	dt, tok, err := s.issueDeviceTokenLocked(req.LicID, req.InstallID, req.MachineID)
	if err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	s.store.audit("device.token_issue", req.LicID, fmt.Sprintf("install_id=%s token_id=%s", req.InstallID, dt.TokenID))
	s.store.save()
	ok(w, map[string]any{
		"device_token": tok,
		"token_id":     dt.TokenID,
		"expires_at":   dt.ExpiresAt,
		"install_id":   req.InstallID,
		"lic_id":       req.LicID,
	})
}

// handleCloudHeartbeat 处理 POST /api/cloud/heartbeat（CLOUD-BRIDGE §4），返回 actions[] 与 revoked_licenses。
func (s *Server) handleCloudHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstallID         string            `json:"install_id"`
		MachineID         string            `json:"machine_id"`
		CoreVersion       string            `json:"core_version"`
		State             string            `json:"state"`
		LicenseVersion    string            `json:"license_version"`
		ConfigFingerprint string            `json:"config_fingerprint"`
		PluginVersions    map[string]string `json:"plugin_versions"`
		UptimeSec         int64             `json:"uptime_sec"`
		PendingActions    []string          `json:"pending_actions"`
		TS                int64             `json:"ts"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	claims := deviceClaimsFromCtx(r)
	if claims == nil {
		bad(w, http.StatusUnauthorized, "缺少设备身份")
		return
	}
	if req.InstallID == "" {
		req.InstallID = claims.InstallID
	}
	if req.InstallID != claims.InstallID {
		bad(w, http.StatusForbidden, "设备标识与令牌不匹配")
		return
	}
	if req.MachineID == "" {
		req.MachineID = claims.MachineID
	}
	if req.MachineID != claims.MachineID {
		bad(w, http.StatusForbidden, "机器码与令牌不匹配")
		return
	}
	now := time.Now().Unix()
	pending := map[string]bool{}
	for _, id := range req.PendingActions {
		pending[strings.TrimSpace(id)] = true
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[claims.LicID]
	if !exists {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	if _, banned := s.store.RevokedMachines[req.MachineID]; banned {
		bad(w, http.StatusForbidden, "设备已解绑，原授权不再有效")
		return
	}
	if _, revoked := s.store.Revoked[claims.LicID]; revoked {
		bad(w, http.StatusForbidden, "授权已被撤销")
		return
	}
	rec.LastHeartbeatAt = now
	s.store.ensureCloudFields()
	s.store.DeviceStates[req.InstallID] = &DeviceState{
		InstallID: req.InstallID, LicID: claims.LicID, MachineID: req.MachineID,
		CoreVersion: req.CoreVersion, State: req.State, LicenseVersion: req.LicenseVersion,
		ConfigFingerprint: req.ConfigFingerprint, PluginVersions: req.PluginVersions,
		UptimeSec: req.UptimeSec, LastSeenAt: now,
	}
	// 收集待下发动作并逐个封装签名信封（已确认或已过期的不重复下发）。
	actions := make([]map[string]any, 0)
	for _, act := range s.store.DeviceActions {
		if act == nil || act.Acked || act.ExpiresAt < now || pending[act.ActionID] {
			continue
		}
		if act.InstallID != "" && act.InstallID != req.InstallID {
			continue
		}
		env, err := s.envelopeForPayload(act.Payload)
		if err != nil {
			continue
		}
		actions = append(actions, map[string]any{
			"action_id": act.ActionID,
			"type":      act.Type,
			"payload":   env,
		})
	}
	// 增量撤销列表：撤销时间晚于 since 的授权或机器码。
	var since int64
	if v := strings.TrimSpace(r.URL.Query().Get("since")); v != "" {
		_, _ = fmt.Sscanf(v, "%d", &since)
	}
	revoked := make([]map[string]any, 0)
	for licID, at := range s.store.RevokedAt {
		if at > since {
			revoked = append(revoked, map[string]any{
				"lic_id": licID, "reason": s.store.Revoked[licID], "revoked_at": at,
			})
		}
	}
	for machine, at := range s.store.RevokedMachines {
		if at > since {
			revoked = append(revoked, map[string]any{
				"machine_id": machine, "reason": "设备已解绑", "revoked_at": at,
			})
		}
	}
	sort.Slice(revoked, func(i, j int) bool {
		return revoked[i]["revoked_at"].(int64) < revoked[j]["revoked_at"].(int64)
	})
	s.store.audit("license.heartbeat_v1", claims.LicID, fmt.Sprintf("install_id=%s state=%s actions=%d", req.InstallID, req.State, len(actions)))
	s.store.save()
	ok(w, map[string]any{
		"server_time":       now,
		"next_interval_sec": defaultNextInt,
		"actions":           actions,
		"revoked_licenses":  revoked,
	})
}

// deviceClaimsFromCtx 从请求上下文读取已校验的设备身份。
func deviceClaimsFromCtx(r *http.Request) *deviceClaims {
	v, _ := r.Context().Value(deviceClaimsKey{}).(*deviceClaims)
	return v
}

type deviceClaimsKey struct{}

// handleCloudActionResult 处理 POST /api/cloud/action/result，确认心跳下行动作执行结果。
func (s *Server) handleCloudActionResult(w http.ResponseWriter, r *http.Request) {
	c := deviceClaimsFromCtx(r)
	var req struct {
		ActionID string `json:"action_id"`
		Success  bool   `json:"success"`
		Detail   string `json:"detail"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.ActionID = strings.TrimSpace(req.ActionID)
	if req.ActionID == "" {
		bad(w, http.StatusBadRequest, "动作编号不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	var found *DeviceAction
	for _, act := range s.store.DeviceActions {
		if act != nil && act.ActionID == req.ActionID && (act.InstallID == "" || act.InstallID == c.InstallID) {
			found = act
			break
		}
	}
	if found == nil {
		bad(w, http.StatusNotFound, "动作不存在或不属于该设备")
		return
	}
	found.Acked = true
	found.AckedAt = time.Now().Unix()
	found.AckOK = req.Success
	found.AckDetail = strings.TrimSpace(req.Detail)
	s.store.audit("action.result", found.ActionID, fmt.Sprintf("install_id=%s success=%t detail=%s", c.InstallID, req.Success, found.AckDetail))
	s.store.save()
	ok(w, map[string]any{"action_id": found.ActionID, "recorded": true})
}

// handleCloudUnbindApply 处理 POST /api/cloud/license/unbind/apply（LICENSE-FLOW.md §9：必须运营审批）。
func (s *Server) handleCloudUnbindApply(w http.ResponseWriter, r *http.Request) {
	c := deviceClaimsFromCtx(r)
	var req struct {
		LicID     string `json:"lic_id"`
		InstallID string `json:"install_id"`
		MachineID string `json:"machine_id"`
		Reason    string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.LicID == "" {
		req.LicID = c.LicID
	}
	if req.InstallID == "" {
		req.InstallID = c.InstallID
	}
	if req.MachineID == "" {
		req.MachineID = c.MachineID
	}
	if req.LicID != c.LicID || req.InstallID != c.InstallID || req.MachineID != c.MachineID {
		bad(w, http.StatusForbidden, "解绑申请与当前设备身份不一致")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		bad(w, http.StatusBadRequest, "请填写解绑原因")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	// 同设备已有待审批申请时幂等返回，不重复建单。
	for _, u := range s.store.UnbindRequests {
		if u != nil && u.Status == "pending" && u.LicID == req.LicID && u.InstallID == req.InstallID {
			ok(w, map[string]any{"request": u, "duplicate": true})
			return
		}
	}
	u := &UnbindRequest{
		ID: "UB-" + randomSuffix(), LicID: req.LicID, InstallID: req.InstallID,
		MachineID: req.MachineID, Reason: reason, Status: "pending", CreatedAt: time.Now().Unix(),
	}
	s.store.UnbindRequests[u.ID] = u
	s.store.audit("license.unbind.apply", u.ID, fmt.Sprintf("lic_id=%s install_id=%s reason=%s", u.LicID, u.InstallID, reason))
	s.store.save()
	ok(w, map[string]any{"request": u, "message": "解绑申请已提交，等待运营审批"})
}

// handleAdminActionDispatch 处理 POST /api/admin/actions，运营下发下行动作到目标节点或全部节点。
func (s *Server) handleAdminActionDispatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstallID string         `json:"install_id"`
		Type      string         `json:"type"`
		Payload   map[string]any `json:"payload"`
		TTLSec    int64          `json:"ttl_sec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.InstallID = strings.TrimSpace(req.InstallID)
	req.Type = strings.TrimSpace(req.Type)
	if req.Type == "" || req.Payload == nil {
		bad(w, http.StatusBadRequest, "动作类型与载荷均为必填")
		return
	}
	allowed := map[string]bool{"config_apply": true, "plugin_update": true, "policy_apply": true,
		"price_update": true, "upgrade": true, "license_sync": true}
	if !allowed[req.Type] {
		bad(w, http.StatusBadRequest, "不支持的下行动作类型")
		return
	}
	now := time.Now().Unix()
	ttl := req.TTLSec
	if ttl <= 0 {
		ttl = 86400
	}
	act := &DeviceAction{
		ActionID: "act_" + randomSuffix(), InstallID: req.InstallID,
		Type: req.Type, Payload: req.Payload, CreatedAt: now, ExpiresAt: now + ttl,
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	s.store.DeviceActions = appendTrim(s.store.DeviceActions, act, maxActions)
	s.store.audit("action.dispatch", act.ActionID, fmt.Sprintf("type=%s install_id=%s", act.Type, act.InstallID))
	s.store.save()
	ok(w, map[string]any{"action": act})
}

// handleAdminActionList 处理 GET /api/admin/actions，查询下行动作及回执状态。
func (s *Server) handleAdminActionList(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	items := make([]*DeviceAction, 0, len(s.store.DeviceActions))
	for _, a := range s.store.DeviceActions {
		if a != nil {
			items = append(items, a)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	ok(w, map[string]any{"items": items})
}

// handleAdminUnbindList 处理 GET /api/admin/unbind/requests，列出解绑审批单。
func (s *Server) handleAdminUnbindList(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	items := make([]*UnbindRequest, 0, len(s.store.UnbindRequests))
	for _, u := range s.store.UnbindRequests {
		if u != nil {
			items = append(items, u)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	ok(w, map[string]any{"items": items})
}

// handleAdminUnbindDecide 处理 POST /api/admin/unbind/{id}/approve 与 .../reject。
func (s *Server) handleAdminUnbindDecide(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Decision string `json:"decision"`
		}
		_ = decodeOptionalJSON(r, &req)
		decision := strings.TrimSpace(req.Decision)
		s.store.mu.Lock()
		defer s.store.mu.Unlock()
		s.store.ensureCloudFields()
		item := s.store.UnbindRequests[id]
		if item == nil {
			bad(w, http.StatusNotFound, "解绑申请不存在")
			return
		}
		if item.Status != "pending" {
			bad(w, http.StatusConflict, "该申请已审批，不能重复处理")
			return
		}
		now := time.Now().Unix()
		actor := currentAccount(r)
		actorName := "admin"
		if actor != nil {
			actorName = actor.Username
		}
		item.DecidedAt = now
		item.DecidedBy = actorName
		if !approve {
			item.Status = "rejected"
			item.Decision = decision
			if item.Decision == "" {
				item.Decision = "解绑申请未通过"
			}
			s.store.audit("license.unbind.reject", item.ID, item.Decision)
			s.store.save()
			ok(w, map[string]any{"request": item, "message": "解绑申请未通过"})
			return
		}
		item.Status = "approved"
		item.Decision = decision
		if item.Decision == "" {
			item.Decision = "运营审批通过"
		}
		// 撤销该设备的全部令牌，解除授权机器绑定，并把旧机器码列入撤销列表。
		revokedTokens := 0
		for _, dt := range s.store.DeviceTokens {
			if dt != nil && dt.InstallID == item.InstallID && !dt.Revoked {
				dt.Revoked = true
				revokedTokens++
			}
		}
		if rec, exists := s.store.Licenses[item.LicID]; exists {
			if rec.MachineID == item.MachineID {
				rec.MachineID = "*"
				rec.Active = false
			}
		}
		s.store.RevokedMachines[item.MachineID] = now
		s.store.audit("license.unbind.approve", item.ID,
			fmt.Sprintf("lic_id=%s machine=%s revoked_tokens=%d", item.LicID, item.MachineID, revokedTokens))
		s.store.save()
		ok(w, map[string]any{"request": item, "revoked_tokens": revokedTokens, "message": "解绑审批通过，旧设备令牌已失效"})
	}
}
