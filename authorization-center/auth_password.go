package main

import (
	"net/http"
	"strings"
)

type changePasswordReq struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// handleChangePassword 修改当前登录账号密码（P0-1 遗留缺口）。
// 规则：需有效会话；校验旧密码；新密码至少 8 位且不能与旧密码相同；成功后写入审计。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	acct, _ := r.Context().Value(ctxAccountKey{}).(*Account)
	if acct == nil {
		bad(w, http.StatusUnauthorized, "未认证")
		return
	}
	var req changePasswordReq
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	if strings.TrimSpace(req.OldPassword) == "" || req.NewPassword == "" {
		bad(w, http.StatusBadRequest, "旧密码与新密码不能为空")
		return
	}
	if len(req.NewPassword) < 8 {
		bad(w, http.StatusBadRequest, "新密码至少 8 个字符")
		return
	}
	if req.OldPassword == req.NewPassword {
		bad(w, http.StatusBadRequest, "新密码不能与旧密码相同")
		return
	}
	if !verifyPassword(acct, req.OldPassword) {
		bad(w, http.StatusUnauthorized, "旧密码不正确")
		return
	}
	// 先取会话密钥，避免在持有写锁时再次获取 store 读锁。
	secret := s.sessionSecret()
	salt := randomHex(saltBytes)
	hash := hashPassword(req.NewPassword, salt)

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	stored, exists := s.store.Accounts[acct.ID]
	if !exists || stored == nil || stored.Status != "active" {
		bad(w, http.StatusUnauthorized, "账号不存在或已禁用")
		return
	}
	// 持有写锁后基于最新记录再次校验旧密码，避免并发改密用过期快照覆盖。
	if !verifyPassword(stored, req.OldPassword) {
		bad(w, http.StatusUnauthorized, "旧密码不正确")
		return
	}
	stored.Salt = salt
	stored.PasswordHash = hash
	// 自增会话版本号：改密前签发的 token 全部失效，再为当前客户端签发新 token。
	stored.TokenVersion++
	s.store.audit("account.change_password", stored.ID, "username="+stored.Username)
	s.store.save()
	ok(w, map[string]any{
		"id":       stored.ID,
		"username": stored.Username,
		"role":     stored.Role,
		"changed":  true,
		"token":    newToken(stored, secret),
	})
}
