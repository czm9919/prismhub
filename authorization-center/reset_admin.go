package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// resetAdminPassword 离线重置指定管理员账号密码：
//   - 仅操作已存在且可读的数据文件，避免 NewStore 在异常时按空库处理并覆盖原数据；
//   - 新密码至少 8 位；成功后自增 TokenVersion，使该账号此前签发的 token 全部失效；
//   - 写入审计 account.reset_password 并持久化。
//
// 注意：调用前必须停止正在使用同一数据文件的授权中心进程，
// 否则运行中的服务可能用内存态覆盖本次写入。
func resetAdminPassword(path, username, password string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("管理员用户名不能为空")
	}
	if len(password) < 8 {
		return errors.New("新密码至少 8 个字符")
	}
	if _, err := os.ReadFile(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("数据文件不存在：%s", path)
		}
		return fmt.Errorf("读取数据文件失败：%w", err)
	}
	s, err := NewStore(path)
	if err != nil {
		return fmt.Errorf("加载数据失败：%w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var target *Account
	for _, a := range s.Accounts {
		if a != nil && a.Role == "admin" && strings.EqualFold(a.Username, username) {
			target = a
			break
		}
	}
	if target == nil {
		return fmt.Errorf("管理员账号 %q 不存在", username)
	}
	salt := randomHex(saltBytes)
	target.Salt = salt
	target.PasswordHash = hashPassword(password, salt)
	target.TokenVersion++
	s.audit("account.reset_password", target.ID, "username="+target.Username+"（离线重置）")
	s.save()
	return nil
}
