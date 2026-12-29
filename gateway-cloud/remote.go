package gatewaycloud

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// 远程会话默认时限与授权码长度（见 REMOTE-SESSION.md §2、§6）。
const (
	DefaultCodeTTL      = 5 * time.Minute  // 一次性授权码有效期
	DefaultSessionTTL   = 30 * time.Minute // 用户确认后的会话有效期
	SessionCodeLength   = 8                // 随机授权码字符数
	sessionCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

// AllowedScopes 为可授予的最小权限集合，写操作、任意 shell 与密钥读取一律不在其中。
var AllowedScopes = map[string]bool{
	"log_read":        true, // 读取脱敏日志
	"diagnostics_run": true, // 执行只读诊断命令
	"config_read":     true, // 查看脱敏配置结构
	"metrics_read":    true, // 读取指标与用量统计
}

// AllowedCommands 为远程诊断命令白名单（见 REMOTE-SESSION.md §4）。
var AllowedCommands = map[string]bool{
	"ping":          true,
	"config status": true,
	"plugin list":   true,
	"health":        true,
}

// SessionRequest 描述一次远程支持请求与用户确认状态。
// 未经用户手动确认（Confirmed=false）时，云端不得下发任何诊断命令。
type SessionRequest struct {
	SessionID   string   `json:"session_id"`
	Code        string   `json:"code"`
	Confirmed   bool     `json:"confirmed"`
	Scope       []string `json:"scope"`
	ExpiresAt   int64    `json:"expires_at"` // Unix 秒：未确认时为授权码过期时间，确认后为会话过期时间
	RequestedBy string   `json:"requested_by,omitempty"`
	ConfirmedAt int64    `json:"confirmed_at,omitempty"`
}

// SessionAudit 是一条不可删除的审计记录（动作见 REMOTE-SESSION.md §7）。
type SessionAudit struct {
	Action    string         `json:"action"` // session.request / session.verify / session.command / session.terminate
	SessionID string         `json:"session_id"`
	Code      string         `json:"code,omitempty"` // 打码后的授权码
	Scope     []string       `json:"scope,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Detail    map[string]any `json:"detail,omitempty"`
	At        int64          `json:"at"` // Unix 秒
}

// SessionManager 在网关本地管理一次性授权码、用户确认、会话有效期与全量审计。
// 一次性授权码仅用于证明用户当场同意，不携带任何权限信息。
type SessionManager struct {
	mu         sync.Mutex
	sessions   map[string]*SessionRequest // code -> 会话请求
	audit      []SessionAudit             // 仅追加，不删除
	CodeTTL    time.Duration
	SessionTTL time.Duration
	Now        func() time.Time // 可注入时钟，便于测试过期
}

// NewSessionManager 创建会话管理器。
func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions:   make(map[string]*SessionRequest),
		CodeTTL:    DefaultCodeTTL,
		SessionTTL: DefaultSessionTTL,
		Now:        time.Now,
	}
}

func (m *SessionManager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// randomString 使用 crypto/rand 从无歧义字符集中生成 n 位随机字符串。
func randomString(n int, alphabet string) (string, error) {
	if n <= 0 || len(alphabet) == 0 {
		return "", errors.New("随机串生成失败：参数无效")
	}
	out := make([]byte, n)
	buf := make([]byte, n*2)
	for i := 0; i < n; i++ {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("随机串生成失败：%w", err)
		}
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out), nil
}

// MaskCode 对授权码做打码后再写入审计，避免审计日志泄露可用授权码。
func MaskCode(code string) string {
	if len(code) <= 4 {
		return "****"
	}
	return code[:2] + "****" + code[len(code)-2:]
}

// appendAuditLocked 追加一条审计记录，调用方须持有锁。
func (m *SessionManager) appendAuditLocked(action string, req *SessionRequest, reason string, detail map[string]any) {
	entry := SessionAudit{
		Action: action,
		Reason: reason,
		At:     m.now().Unix(),
		Detail: Sanitize(detail, []string{"command", "result_summary", "scope", "reason"}),
	}
	if req != nil {
		entry.SessionID = req.SessionID
		entry.Code = MaskCode(req.Code)
		entry.Scope = append([]string(nil), req.Scope...)
	}
	m.audit = append(m.audit, entry)
}

// sweepLocked 清理已过期授权码/会话，并为每个过期项补记终止审计。
// 调用方须持有锁。
func (m *SessionManager) sweepLocked() {
	now := m.now().Unix()
	for code, req := range m.sessions {
		if now < req.ExpiresAt {
			continue
		}
		reason := "授权码过期"
		if req.Confirmed {
			reason = "会话过期"
		}
		m.appendAuditLocked("session.terminate", req, reason, map[string]any{"reason": reason})
		delete(m.sessions, code)
	}
}

// IssueCode 生成 8 位随机一次性授权码并登记未确认的会话请求，有效期 5 分钟。
// 仅生成授权码不会激活会话，必须经过 Confirm 用户确认。
func (m *SessionManager) IssueCode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()

	var code string
	for attempts := 0; attempts < 32; attempts++ {
		c, err := randomString(SessionCodeLength, sessionCodeAlphabet)
		if err != nil {
			return ""
		}
		if _, exists := m.sessions[c]; !exists {
			code = c
			break
		}
	}
	if code == "" {
		return ""
	}
	rawID, err := randomString(12, "0123456789abcdef")
	if err != nil {
		return ""
	}
	now := m.now()
	req := &SessionRequest{
		SessionID: "sess_" + rawID,
		Code:      code,
		Confirmed: false,
		ExpiresAt: now.Add(m.CodeTTL).Unix(),
	}
	m.sessions[code] = req
	m.appendAuditLocked("session.request", req, "已生成一次性授权码，等待用户确认", nil)
	return code
}

// Confirm 由用户在网关本机/控制台手动确认一次性授权码并授予最小权限范围。
// scope 支持逗号、空格或分号分隔；为空时默认仅授予 log_read。
// 确认成功才激活会话；重复确认、过期授权码与越权范围一律拒绝。
func (m *SessionManager) Confirm(code string, scope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()

	req, ok := m.sessions[code]
	if !ok {
		return errors.New("远程会话确认失败：授权码不存在或已过期，请重新发起请求")
	}
	if req.Confirmed {
		return errors.New("远程会话确认失败：一次性授权码已使用，不能重复确认")
	}
	if m.now().Unix() >= req.ExpiresAt {
		return errors.New("远程会话确认失败：授权码已过期，请重新发起请求")
	}

	granted := parseScope(scope)
	for _, s := range granted {
		if !AllowedScopes[s] {
			return fmt.Errorf("该命令不在授权范围：不支持的权限 %q", s)
		}
	}
	now := m.now()
	req.Confirmed = true
	req.Scope = granted
	req.ConfirmedAt = now.Unix()
	req.ExpiresAt = now.Add(m.SessionTTL).Unix()
	m.appendAuditLocked("session.verify", req, "用户已确认，远程会话已建立", map[string]any{"scope": strings.Join(granted, ",")})
	return nil
}

func parseScope(scope string) []string {
	fields := strings.FieldsFunc(scope, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	if len(fields) == 0 {
		return []string{"log_read"}
	}
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// IsActive 判断授权码对应的会话是否已由用户确认且仍在有效期内。
// 过期会话会自动失效并补记终止审计。
func (m *SessionManager) IsActive(code string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	req, ok := m.sessions[code]
	return ok && req.Confirmed && m.now().Unix() < req.ExpiresAt
}

// Revoke 由用户随时中断会话（即时生效），同时作废授权码并记入审计。
func (m *SessionManager) Revoke(code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	req, ok := m.sessions[code]
	if !ok {
		return errors.New("中断会话失败：会话不存在或已过期")
	}
	m.appendAuditLocked("session.terminate", req, "用户中断", map[string]any{"reason": "terminated_by=user"})
	delete(m.sessions, code)
	return nil
}

// CommandAllowed 校验白名单诊断命令与会话权限范围，并把每次判定写入审计。
func (m *SessionManager) CommandAllowed(code string, command string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	req, ok := m.sessions[code]
	if !ok || !req.Confirmed || m.now().Unix() >= req.ExpiresAt {
		return false
	}
	allowed := AllowedCommands[strings.ToLower(strings.TrimSpace(command))]
	if allowed && !hasScope(req.Scope, "diagnostics_run") && !hasScope(req.Scope, "log_read") {
		allowed = false
	}
	if allowed {
		m.appendAuditLocked("session.command", req, "允许执行", map[string]any{"command": command})
	} else {
		m.appendAuditLocked("session.command", req, "该命令不在授权范围", map[string]any{"command": command, "reason": "该命令不在授权范围"})
	}
	return allowed
}

func hasScope(scopes []string, target string) bool {
	for _, s := range scopes {
		if s == target {
			return true
		}
	}
	return false
}

// Audit 返回全量审计记录的副本，并先执行过期清理保证记录完整。
func (m *SessionManager) Audit() []SessionAudit {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	out := make([]SessionAudit, len(m.audit))
	copy(out, m.audit)
	return out
}
