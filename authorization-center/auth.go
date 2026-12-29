package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Account 表示授权中心账号，角色仅支持 admin（运营）与 customer（客户）。
// Salt 单独存储：password_hash 为 PBKDF2-HMAC-SHA256 派生值，不含盐。
type Account struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	Salt         string `json:"salt"`
	PasswordHash string `json:"password_hash"`
	Role         string `json:"role"`   // admin / customer
	Status       string `json:"status"` // active / disabled
	CreatedAt    int64  `json:"created_at"`
	// TokenVersion 为会话版本号：修改密码时自增，使改密前签发的 token 立即失效。
	TokenVersion int `json:"token_version,omitempty"`
}

// claims 为会话 token 的载荷。token 格式：base64url(payload).base64url(HMAC-SHA256)。
type claims struct {
	AccountID string `json:"account_id"`
	Role      string `json:"role"`
	Exp       int64  `json:"exp"`
	// Ver 对应账号的 TokenVersion；旧版数据与旧 token 缺省为 0，保持兼容。
	Ver int `json:"ver,omitempty"`
}

const (
	pbkdf2Iterations = 100000 // PBKDF2 迭代次数，骨架阶段取 10 万次
	derivedKeyBytes  = 32     // 派生密钥长度（字节）
	saltBytes        = 16     // 随机盐长度（字节）
	sessionTTL       = 24 * time.Hour
)

// randomHex 生成 n 字节随机数据的十六进制表示，用于盐、账号 ID 与会话密钥。
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// 理论上不会发生；回退方案避免服务无法启动。
		return hex.EncodeToString([]byte(fmt.Sprintf("fallback-%d-%d", time.Now().UnixNano(), n)))
	}
	return hex.EncodeToString(b)
}

// pbkdf2Key 以 HMAC-SHA256 为伪随机函数手写 PBKDF2（RFC 8018）。
// 标准库 crypto/pbkdf2 要求 go1.24+，本项目 go.mod 为 1.22，故在此等价实现，零外部依赖。
func pbkdf2Key(password, salt string, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, []byte(password))
	hLen := prf.Size()
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	var counter [4]byte
	for block := 1; block <= blocks; block++ {
		counter[0] = byte(block >> 24)
		counter[1] = byte(block >> 16)
		counter[2] = byte(block >> 8)
		counter[3] = byte(block)
		prf.Reset()
		_, _ = prf.Write([]byte(salt))
		_, _ = prf.Write(counter[:])
		u := prf.Sum(nil) // U1 = PRF(P, S || INT(i))
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			_, _ = prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// hashPassword 用 PBKDF2-HMAC-SHA256 由密码与盐派生口令哈希。
func hashPassword(password, salt string) string {
	return hex.EncodeToString(pbkdf2Key(password, salt, pbkdf2Iterations, derivedKeyBytes))
}

// verifyPassword 校验明文密码与账号存储的哈希是否一致，禁用账号一律拒绝。
func verifyPassword(account *Account, password string) bool {
	if account == nil || account.Status != "active" {
		return false
	}
	got := hashPassword(password, account.Salt)
	return hmac.Equal([]byte(got), []byte(account.PasswordHash))
}

// signTokenPayload 对 base64url(payload) 计算 HMAC-SHA256 签名。
func signTokenPayload(payloadB64, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payloadB64))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// newToken 为账号签发会话 token，有效期 sessionTTL。
func newToken(account *Account, secret string) string {
	c := claims{
		AccountID: account.ID,
		Role:      account.Role,
		Exp:       time.Now().Add(sessionTTL).Unix(),
		Ver:       account.TokenVersion,
	}
	payload, _ := json.Marshal(c)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	return payloadB64 + "." + signTokenPayload(payloadB64, secret)
}

// parseToken 校验签名、载荷与过期时间，返回会话声明。
func parseToken(token, secret string) (*claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("token 格式无效")
	}
	want := signTokenPayload(parts[0], secret)
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return nil, errors.New("token 签名无效")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("token 载荷解码失败")
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errors.New("token 载荷解析失败")
	}
	if c.Exp <= time.Now().Unix() {
		return nil, errors.New("token 已过期")
	}
	return &c, nil
}

// ctxAccountKey 为存放当前账号快照的 context key，避免与第三方 key 冲突。
type ctxAccountKey struct{}

// tokenFromRequest 优先从 Authorization: Bearer 读取，其次兼容 ?token= 查询参数。
func tokenFromRequest(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

// authenticate 校验会话 token，并把仍处于 active 状态的账号快照写入 context。
func authenticate(next http.Handler, s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := tokenFromRequest(r)
		if token == "" {
			bad(w, http.StatusUnauthorized, "缺少访问令牌")
			return
		}
		c, err := parseToken(token, s.sessionSecret())
		if err != nil {
			bad(w, http.StatusUnauthorized, "访问令牌无效："+err.Error())
			return
		}
		s.store.mu.RLock()
		acct, exists := s.store.Accounts[c.AccountID]
		var snapshot *Account
		// TokenVersion 不一致说明账号改过密码，改密前签发的会话一律失效。
		if exists && acct != nil && acct.Status == "active" && acct.Role == c.Role && acct.TokenVersion == c.Ver {
			cp := *acct
			snapshot = &cp
		}
		s.store.mu.RUnlock()
		if snapshot == nil {
			bad(w, http.StatusUnauthorized, "账号不存在或已禁用")
			return
		}
		ctx := context.WithValue(r.Context(), ctxAccountKey{}, snapshot)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireAdmin 要求当前账号角色为 admin；需置于 authenticate 内层使用。
func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acct, _ := r.Context().Value(ctxAccountKey{}).(*Account)
		if acct == nil {
			bad(w, http.StatusUnauthorized, "未认证")
			return
		}
		if acct.Role != "admin" {
			bad(w, http.StatusForbidden, "需要管理员权限")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleLogin 校验用户名密码并返回会话 token。
// 响应：{success:true,data:{token,role,username}}。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		bad(w, http.StatusBadRequest, "用户名与密码不能为空")
		return
	}
	s.store.mu.RLock()
	var found *Account
	for _, a := range s.store.Accounts {
		if a != nil && a.Username == req.Username {
			cp := *a
			found = &cp
			break
		}
	}
	s.store.mu.RUnlock()
	key := loginKey(r, req.Username)
	if remain, locked := s.login.Locked(key, time.Now()); locked {
		// 锁定期间一律拒绝（即使密码正确），避免被用于探测账号是否有效。
		secs := int(remain.Seconds() + 0.999)
		if secs < 1 {
			secs = 1
		}
		bad(w, http.StatusTooManyRequests, fmt.Sprintf("登录尝试过于频繁，请 %d 秒后重试", secs))
		return
	}
	if !verifyPassword(found, req.Password) {
		s.login.Fail(key, time.Now())
		bad(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	s.login.Reset(key)
	s.store.mu.Lock()
	s.store.audit("account.login", found.ID, "username="+found.Username)
	s.store.save()
	s.store.mu.Unlock()
	ok(w, map[string]any{
		"token":    newToken(found, s.sessionSecret()),
		"role":     found.Role,
		"username": found.Username,
	})
}

type registerReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role,omitempty"` // 仅作兼容：始终强制创建 customer
}

// handleRegister 开放注册，只允许创建 customer 账号，忽略请求中的 role 字段。
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if len(req.Username) < 3 {
		bad(w, http.StatusBadRequest, "用户名至少 3 个字符")
		return
	}
	if len(req.Password) < 6 {
		bad(w, http.StatusBadRequest, "密码至少 6 个字符")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, a := range s.store.Accounts {
		if a != nil && strings.EqualFold(a.Username, req.Username) {
			bad(w, http.StatusConflict, "用户名已存在")
			return
		}
	}
	salt := randomHex(saltBytes)
	acct := &Account{
		ID:           "acc-" + randomHex(8),
		Username:     req.Username,
		Salt:         salt,
		PasswordHash: hashPassword(req.Password, salt),
		Role:         "customer",
		Status:       "active",
		CreatedAt:    time.Now().Unix(),
	}
	s.store.Accounts[acct.ID] = acct
	s.store.audit("account.register", acct.ID, "username="+acct.Username+" role=customer")
	s.store.save()
	ok(w, map[string]any{
		"id":       acct.ID,
		"username": acct.Username,
		"role":     acct.Role,
	})
}

// handleMe 返回当前 token 对应的账号信息（由 authenticate 注入 context）。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	acct, _ := r.Context().Value(ctxAccountKey{}).(*Account)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	ok(w, map[string]any{
		"id":         acct.ID,
		"username":   acct.Username,
		"role":       acct.Role,
		"status":     acct.Status,
		"created_at": acct.CreatedAt,
	})
}

// handleAdminAccounts 管理员列出全部账号（不返回口令哈希与盐）。
func (s *Server) handleAdminAccounts(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	list := make([]map[string]any, 0, len(s.store.Accounts))
	for _, a := range s.store.Accounts {
		if a == nil {
			continue
		}
		list = append(list, map[string]any{
			"id":         a.ID,
			"username":   a.Username,
			"role":       a.Role,
			"status":     a.Status,
			"created_at": a.CreatedAt,
		})
	}
	s.store.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool {
		return list[i]["username"].(string) < list[j]["username"].(string)
	})
	ok(w, map[string]any{"accounts": list, "count": len(list)})
}

// handleAdminDisableAccount 管理员禁用指定账号；禁止禁用自己。
func (s *Server) handleAdminDisableAccount(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		bad(w, http.StatusBadRequest, "账号 ID 不能为空")
		return
	}
	if me, _ := r.Context().Value(ctxAccountKey{}).(*Account); me != nil && me.ID == id {
		bad(w, http.StatusBadRequest, "不能禁用当前登录账号")
		return
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	acct, exists := s.store.Accounts[id]
	if !exists || acct == nil {
		bad(w, http.StatusNotFound, "账号不存在")
		return
	}
	acct.Status = "disabled"
	s.store.audit("account.disable", id, "管理员禁用账号 "+acct.Username)
	s.store.save()
	ok(w, map[string]any{"id": id, "username": acct.Username, "status": acct.Status})
}
