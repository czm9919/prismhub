package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 授权状态常量：由后端按记录字段与当前时间实时计算，不落盘。
// 优先级：frozen（冻结）> revoked（撤销）> active / grace / expired（按到期时间计算）。
const (
	statusActive  = "active"  // 未冻结、未撤销，且 now <= expires_at
	statusGrace   = "grace"   // 已过期但在宽限期内：expires_at < now <= expires_at + grace_days*86400
	statusExpired = "expired" // 超过宽限期：now > expires_at + grace_days*86400
	statusRevoked = "revoked" // 已撤销（记录 revoked 为 true，或 Revoked 表命中该 lic_id）
	statusFrozen  = "frozen"  // 已冻结（最高优先级，覆盖撤销与时间状态）
)

// licenseItem 为 GET /api/licenses 与 GET /api/me/licenses 共用的授权视图。
type licenseItem struct {
	LicID           string   `json:"lic_id"`
	Customer        string   `json:"customer"`
	SKU             string   `json:"sku"`
	NodeLimit       int      `json:"node_limit"`
	MachineID       string   `json:"machine_id"`
	IssuedAt        int64    `json:"issued_at"`
	ExpiresAt       int64    `json:"expires_at"`
	GraceDays       int      `json:"grace_days"`
	Plugins         []string `json:"plugins"`
	Active          bool     `json:"active"`
	Frozen          bool     `json:"frozen"`
	Revoked         bool     `json:"revoked"`
	RevokeReason    string   `json:"revoke_reason,omitempty"`
	LastHeartbeatAt int64    `json:"last_heartbeat_at"`
	Status          string   `json:"status"`
}

// deviceItem 为设备列表视图（GET /api/devices 与 GET /api/me/devices 共用）。
// 记录未单独保存“首次绑定时刻”，activated_at 用 IssuedAt 近似；
// 离线激活不改变服务端绑定状态，因此不会产生新设备。
type deviceItem struct {
	MachineID       string `json:"machine_id"`
	LicID           string `json:"lic_id"`
	Customer        string `json:"customer"`
	SKU             string `json:"sku"`
	ActivatedAt     int64  `json:"activated_at"`
	LastHeartbeatAt int64  `json:"last_heartbeat_at"`
	Status          string `json:"status"`
}

// isBoundMachine 判断记录是否已绑定到具体机器：空串与通配 "*" 均视为尚未绑定，不计入设备。
func isBoundMachine(machineID string) bool {
	return machineID != "" && machineID != "*"
}

// licenseStatusLocked 计算授权当前状态（调用方需持有 Store.mu 读锁或写锁）。
func (s *Server) licenseStatusLocked(rec *LicenseRecord, now int64) string {
	if rec.Frozen {
		return statusFrozen
	}
	if rec.Revoked {
		return statusRevoked
	}
	if _, revoked := s.store.Revoked[rec.LicID]; revoked {
		return statusRevoked
	}
	if now <= rec.ExpiresAt {
		return statusActive
	}
	if now <= rec.ExpiresAt+int64(graceDays)*86400 {
		return statusGrace
	}
	return statusExpired
}

// licenseItemLocked 构造授权视图（调用方需持有 Store.mu 读锁或写锁）。
// node_limit 取 SKU 当前值（SKU 缺失时回退 1），plugins 取记录中的签发快照。
func (s *Server) licenseItemLocked(rec *LicenseRecord, now int64) licenseItem {
	nodeLimit := 1
	if sku, exists := s.store.SKUs[rec.SKU]; exists {
		nodeLimit = sku.NodeLimit
	}
	plugins := make([]string, len(rec.Plugins))
	copy(plugins, rec.Plugins)
	revoked := rec.Revoked
	if _, inMap := s.store.Revoked[rec.LicID]; inMap {
		revoked = true
	}
	reason := rec.RevokeReason
	if reason == "" {
		reason = s.store.Revoked[rec.LicID]
	}
	return licenseItem{
		LicID:           rec.LicID,
		Customer:        rec.Customer,
		SKU:             rec.SKU,
		NodeLimit:       nodeLimit,
		MachineID:       rec.MachineID,
		IssuedAt:        rec.IssuedAt,
		ExpiresAt:       rec.ExpiresAt,
		GraceDays:       graceDays,
		Plugins:         plugins,
		Active:          rec.Active,
		Frozen:          rec.Frozen,
		Revoked:         revoked,
		RevokeReason:    reason,
		LastHeartbeatAt: rec.LastHeartbeatAt,
		Status:          s.licenseStatusLocked(rec, now),
	}
}

// licenseFilter 为授权列表过滤条件：
// Customer 为精确匹配（客户侧自助接口固定填入当前账号 username，管理端不使用）；
// SKU、Status 为精确匹配；Q 对 lic_id 或 customer 做不区分大小写的子串匹配。
type licenseFilter struct {
	Customer string
	SKU      string
	Status   string
	Q        string
}

// listLicensesLocked 按条件过滤授权，按 issued_at 倒序、lic_id 升序返回（调用方需持有读锁）。
func (s *Server) listLicensesLocked(f licenseFilter, now int64) []licenseItem {
	sku := strings.TrimSpace(f.SKU)
	status := strings.ToLower(strings.TrimSpace(f.Status))
	kw := strings.ToLower(strings.TrimSpace(f.Q))
	items := make([]licenseItem, 0, len(s.store.Licenses))
	for _, rec := range s.store.Licenses {
		if rec == nil {
			continue
		}
		if f.Customer != "" && rec.Customer != f.Customer {
			continue
		}
		if sku != "" && rec.SKU != sku {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(rec.LicID), kw) && !strings.Contains(strings.ToLower(rec.Customer), kw) {
			continue
		}
		item := s.licenseItemLocked(rec, now)
		if status != "" && item.Status != status {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IssuedAt != items[j].IssuedAt {
			return items[i].IssuedAt > items[j].IssuedAt
		}
		return items[i].LicID < items[j].LicID
	})
	return items
}

// handleLicenses 处理 GET /api/licenses?sku=&status=&q=，需管理员 token。
// 返回 data:{items:[...], total}；status 由后端实时计算并写入每一项。
func (s *Server) handleLicenses(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now().Unix()
	s.store.mu.RLock()
	items := s.listLicensesLocked(licenseFilter{SKU: q.Get("sku"), Status: q.Get("status"), Q: q.Get("q")}, now)
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// listDevicesLocked 返回已绑定具体机器码的授权设备视图，按 activated_at 倒序、lic_id 升序（调用方需持有读锁）。
// customer 非空时仅保留 customer 精确匹配的记录（客户侧自助接口使用）。
func (s *Server) listDevicesLocked(customer string, now int64) []deviceItem {
	items := make([]deviceItem, 0)
	for _, rec := range s.store.Licenses {
		if rec == nil || !isBoundMachine(rec.MachineID) {
			continue
		}
		if customer != "" && rec.Customer != customer {
			continue
		}
		items = append(items, deviceItem{
			MachineID:       rec.MachineID,
			LicID:           rec.LicID,
			Customer:        rec.Customer,
			SKU:             rec.SKU,
			ActivatedAt:     rec.IssuedAt,
			LastHeartbeatAt: rec.LastHeartbeatAt,
			Status:          s.licenseStatusLocked(rec, now),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ActivatedAt != items[j].ActivatedAt {
			return items[i].ActivatedAt > items[j].ActivatedAt
		}
		return items[i].LicID < items[j].LicID
	})
	return items
}

// handleDevices 处理 GET /api/devices，需管理员 token。
func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	s.store.mu.RLock()
	items := s.listDevicesLocked("", now)
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// listOrdersLocked 返回订单列表，按 created_at 倒序、order_id 升序（调用方需持有读锁）。
// customer 非空时仅保留 customer 完全匹配的订单（客户侧自助接口使用）。
func (s *Server) listOrdersLocked(customer string) []Order {
	items := make([]Order, 0, len(s.store.Orders))
	for _, o := range s.store.Orders {
		if o == nil {
			continue
		}
		if customer != "" && o.Customer != customer {
			continue
		}
		items = append(items, *o)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].OrderID < items[j].OrderID
	})
	return items
}

// handleOrders 处理 GET /api/orders，需管理员 token，返回全部订单（created_at 倒序）。
func (s *Server) handleOrders(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	items := s.listOrdersLocked("")
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// auditListLimit 为 GET /api/audit 单次返回的最大条数（最新在前）。
const auditListLimit = 200

// handleAudit 处理 GET /api/audit，需管理员 token。
// 返回 data:{items:[按 time 倒序，最多 200 条], total}；total 为存储中的审计总条数（上限 1000），
// 同一秒内的多条记录按写入先后倒序（后写入者在前）。
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	all := make([]AuditEntry, 0, len(s.store.Audit))
	// 先逆序拷贝，再用稳定排序按 time 倒序：同一秒内保持“后写入在前”。
	for i := len(s.store.Audit) - 1; i >= 0; i-- {
		all = append(all, s.store.Audit[i])
	}
	s.store.mu.RUnlock()
	sort.SliceStable(all, func(i, j int) bool { return all[i].Time > all[j].Time })
	total := len(all)
	items := all
	if len(items) > auditListLimit {
		items = items[:auditListLimit]
	}
	ok(w, map[string]any{"items": items, "total": total})
}

// handleAdminStats 处理 GET /api/admin/stats，需管理员 token。
// 状态桶按 licenseStatusLocked 互斥划分（frozen 最高优先级，其次 revoked），
// active+grace+expired+revoked+frozen == licenses_total。
// orders_today / issued_today 以服务器本地时区“今日 0 点”为界；
// devices_total 统计已绑定具体机器码（非空且非 "*"）的授权数。
func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	nowUnix := now.Unix()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	stats := map[string]int{
		"licenses_total": len(s.store.Licenses),
		"active":         0,
		"grace":          0,
		"expired":        0,
		"revoked":        0,
		"frozen":         0,
		"orders_today":   0,
		"issued_today":   0,
		"devices_total":  0,
	}
	for _, rec := range s.store.Licenses {
		if rec == nil {
			continue
		}
		stats[s.licenseStatusLocked(rec, nowUnix)]++
		if rec.IssuedAt >= dayStart {
			stats["issued_today"]++
		}
		if isBoundMachine(rec.MachineID) {
			stats["devices_total"]++
		}
	}
	for _, o := range s.store.Orders {
		if o != nil && o.CreatedAt >= dayStart {
			stats["orders_today"]++
		}
	}
	ok(w, stats)
}

// currentAccount 取出 authenticate 注入的当前账号快照（未认证时为 nil）。
// extractSensitiveValues 收集 map/slice 中的敏感字段值（用于日志脱敏拒绝）。
func extractSensitiveValues(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			lower := strings.ToLower(k)
			for _, forbidden := range []string{"key", "password", "token", "secret", "credential"} {
				if strings.Contains(lower, forbidden) {
					if str, ok := val.(string); ok && str != "" {
						*out = append(*out, str)
					}
				}
			}
			extractSensitiveValues(val, out)
		}
	case []any:
		for _, item := range x {
			extractSensitiveValues(item, out)
		}
	}
}

func currentAccount(r *http.Request) *Account {
	acct, _ := r.Context().Value(ctxAccountKey{}).(*Account)
	return acct
}

// handleMeLicenses 处理 GET /api/me/licenses（需有效 token）。
// 设计选择：一律只返回 customer 与当前账号 username 完全一致（区分大小写）的授权，admin 也不例外；
// admin 需要全量视图请使用管理端 GET /api/licenses。支持可选的 sku/status/q 过滤，但始终受 username 约束。
func (s *Server) handleMeLicenses(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	q := r.URL.Query()
	now := time.Now().Unix()
	s.store.mu.RLock()
	items := s.listLicensesLocked(licenseFilter{Customer: acct.Username, SKU: q.Get("sku"), Status: q.Get("status"), Q: q.Get("q")}, now)
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// handleMeOrders 处理 GET /api/me/orders（需有效 token），仅返回 customer == 当前 username 的订单。
func (s *Server) handleMeOrders(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	s.store.mu.RLock()
	items := s.listOrdersLocked(acct.Username)
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// handleMeDevices 处理 GET /api/me/devices（需有效 token），仅返回 customer == 当前 username 且已绑定具体机器码的授权。
func (s *Server) handleMeDevices(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	now := time.Now().Unix()
	s.store.mu.RLock()
	items := s.listDevicesLocked(acct.Username, now)
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// meEvent 为经过业务记录归属验证后的用户事件，不直接暴露全量审计文本。
type meEvent struct {
	Time   int64  `json:"time"`
	Action string `json:"action"`
	Target string `json:"target"`
}

// isCustomerVisibleEventAction 限定可展示给客户的事件动作。
// 避免未来新增 license.* 管理审计动作时被默认暴露。
func isCustomerVisibleEventAction(action string) bool {
	switch action {
	case "license.issue", "license.activate", "license.offline_activate", "license.heartbeat",
		"license.heartbeat_v1", "license.revoke", "license.revoke_idempotent",
		"license.freeze", "license.freeze_idempotent", "license.unfreeze", "license.unfreeze_idempotent",
		"license.renew", "order.create", "pay.callback_idempotent":
		return true
	default:
		return false
	}
}

// handleMeEvents 仅返回可明确关联到当前账号授权/订单的安全事件。
// 不使用自由文本 customer=... 作为归属依据，也不向客户暴露自由文本 Detail。
func (s *Server) handleMeEvents(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	s.store.mu.RLock()
	ownedLicenses := make(map[string]struct{})
	ownedOrders := make(map[string]struct{})
	for id, rec := range s.store.Licenses {
		if rec != nil && rec.Customer == acct.Username {
			ownedLicenses[id] = struct{}{}
		}
	}
	for id, order := range s.store.Orders {
		if order != nil && order.Customer == acct.Username {
			ownedOrders[id] = struct{}{}
		}
	}
	items := make([]meEvent, 0)
	for i := len(s.store.Audit) - 1; i >= 0; i-- {
		a := s.store.Audit[i]
		owned := false
		if !isCustomerVisibleEventAction(a.Action) {
			continue
		}
		switch {
		case strings.HasPrefix(a.Action, "license."):
			_, owned = ownedLicenses[a.Target]
		case a.Action == "order.create" || a.Action == "pay.callback_idempotent":
			_, owned = ownedOrders[a.Target]
		}
		if !owned {
			continue
		}
		items = append(items, meEvent{Time: a.Time, Action: a.Action, Target: a.Target})
		if len(items) == auditListLimit {
			break
		}
	}
	s.store.mu.RUnlock()
	ok(w, map[string]any{"items": items, "total": len(items)})
}

// handleMeSummary 处理 GET /api/me/summary（需有效 token），供控制台仪表盘展示：
// {licenses, devices, orders} 均为 customer == 当前 username 的计数（devices 只计已绑定具体机器码的授权）。
func (s *Server) handleMeSummary(w http.ResponseWriter, r *http.Request) {
	acct := currentAccount(r)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	licenses, devices, orders := 0, 0, 0
	s.store.mu.RLock()
	for _, rec := range s.store.Licenses {
		if rec == nil || rec.Customer != acct.Username {
			continue
		}
		licenses++
		if isBoundMachine(rec.MachineID) {
			devices++
		}
	}
	for _, o := range s.store.Orders {
		if o != nil && o.Customer == acct.Username {
			orders++
		}
	}
	s.store.mu.RUnlock()
	ok(w, map[string]any{"licenses": licenses, "devices": devices, "orders": orders})
}

// decodeOptionalJSON 解析可选请求体：空体（io.EOF）视为未提供，返回 nil；其它错误（格式错误）原样返回。
func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := decodeJSON(r, dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type revokeReq struct {
	Reason string `json:"reason"`
}

// handleRevokeLicense 处理 POST /api/license/{lic_id}/revoke {reason}，需管理员 token。
// 同时置位记录 revoked/revoke_reason 并写入 Revoked 表（撤销列表与网关校验依赖该表），返回更新后的授权视图。
// 幂等：重复撤销仍返回成功，保留首次撤销原因（不覆盖）。
func (s *Server) handleRevokeLicense(w http.ResponseWriter, r *http.Request) {
	licID := strings.TrimSpace(r.PathValue("lic_id"))
	if licID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	var req revokeReq
	if err := decodeOptionalJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	reason := strings.TrimSpace(req.Reason)

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[licID]
	if !exists || rec == nil {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	now := time.Now().Unix()
	s.applyRevokeLocked(rec, reason, now)
	s.store.save()
	ok(w, s.licenseItemLocked(rec, now))
}

// applyRevokeLocked 是授权撤销的唯一实现，供
// POST /api/license/{lic_id}/revoke 与 POST /api/admin/licenses/revoke 共用，
// 保证两处入口的状态位、撤销表、设备令牌失效与审计动作完全一致（调用方需持有 Store 写锁）。
// 幂等：重复撤销仍成功，保留首次撤销原因（不覆盖）。
func (s *Server) applyRevokeLocked(rec *LicenseRecord, reason string, now int64) {
	licID := rec.LicID
	_, inMap := s.store.Revoked[licID]
	if !rec.Revoked && !inMap {
		if reason == "" {
			reason = "管理员撤销"
		}
		rec.Revoked = true
		rec.RevokeReason = reason
		s.store.Revoked[licID] = reason
		s.store.ensureCloudFields()
		s.store.RevokedAt[licID] = now
		// 授权撤销后，该授权名下全部设备令牌立即失效。
		for _, dt := range s.store.DeviceTokens {
			if dt != nil && dt.LicID == licID && !dt.Revoked {
				dt.Revoked = true
			}
		}
		s.store.audit("license.revoke", licID, "reason="+reason)
		return
	}
	// 幂等：补齐两处状态与原因，但不覆盖已有撤销原因。
	if !rec.Revoked {
		rec.Revoked = true
	}
	if rec.RevokeReason == "" {
		rec.RevokeReason = s.store.Revoked[licID]
	}
	if s.store.Revoked[licID] == "" {
		s.store.Revoked[licID] = rec.RevokeReason
	}
	s.store.audit("license.revoke_idempotent", licID, "reason="+rec.RevokeReason)
}

// handleFreezeLicense 处理 POST /api/license/{lic_id}/freeze，需管理员 token。
// 冻结后状态为 frozen，且激活/离线激活会被拒绝（“授权已冻结”）；重复冻结幂等成功。
func (s *Server) handleFreezeLicense(w http.ResponseWriter, r *http.Request) {
	licID := strings.TrimSpace(r.PathValue("lic_id"))
	if licID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[licID]
	if !exists || rec == nil {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	now := time.Now().Unix()
	if rec.Frozen {
		s.store.audit("license.freeze_idempotent", licID, "授权已处于冻结状态")
	} else {
		rec.Frozen = true
		s.store.audit("license.freeze", licID, "管理员冻结授权")
	}
	s.store.save()
	ok(w, s.licenseItemLocked(rec, now))
}

// handleUnfreezeLicense 处理 POST /api/license/{lic_id}/unfreeze，需管理员 token。
// 解除冻结后状态恢复为撤销/时间状态；对未冻结授权调用幂等成功。
func (s *Server) handleUnfreezeLicense(w http.ResponseWriter, r *http.Request) {
	licID := strings.TrimSpace(r.PathValue("lic_id"))
	if licID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[licID]
	if !exists || rec == nil {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	now := time.Now().Unix()
	if rec.Frozen {
		rec.Frozen = false
		s.store.audit("license.unfreeze", licID, "管理员解冻授权")
	} else {
		s.store.audit("license.unfreeze_idempotent", licID, "授权未处于冻结状态")
	}
	s.store.save()
	ok(w, s.licenseItemLocked(rec, now))
}

type renewReq struct {
	Days int `json:"days"`
}

// maxRenewDays 为单次续期天数上限（约 10 年），防止误操作或溢出。
const maxRenewDays = 3650

// handleRenewLicense 处理 POST /api/license/{lic_id}/renew {days}，需管理员 token。
// 校验 days > 0 且不超过 maxRenewDays；在现有 expires_at 上顺延 days*86400 秒，
// 复用签发时的 payload 构造（payloadFromRecord：node_limit 取 SKU 当前值、plugins 取记录快照、grace_days=7）重新签名，
// 返回 {lic_id, payload, signature, expires_at}；未找到返回 404。撤销/冻结状态不阻止续期（解冻/撤销由管理员另行决定）。
func (s *Server) handleRenewLicense(w http.ResponseWriter, r *http.Request) {
	licID := strings.TrimSpace(r.PathValue("lic_id"))
	if licID == "" {
		bad(w, http.StatusBadRequest, "授权编号不能为空")
		return
	}
	var req renewReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	if req.Days <= 0 {
		bad(w, http.StatusBadRequest, "续期天数必须大于 0")
		return
	}
	if req.Days > maxRenewDays {
		bad(w, http.StatusBadRequest, fmt.Sprintf("续期天数不能超过 %d 天", maxRenewDays))
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rec, exists := s.store.Licenses[licID]
	if !exists || rec == nil {
		bad(w, http.StatusNotFound, "授权不存在")
		return
	}
	rec.ExpiresAt += int64(req.Days) * 86400
	data, err := s.signRecord(rec)
	if err != nil {
		bad(w, http.StatusInternalServerError, "续期签名失败："+err.Error())
		return
	}
	s.store.audit("license.renew", licID, fmt.Sprintf("days=%d expires_at=%d", req.Days, rec.ExpiresAt))
	s.store.save()
	data["expires_at"] = rec.ExpiresAt
	ok(w, data)
}
