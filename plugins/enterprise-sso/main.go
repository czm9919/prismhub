// enterprise-sso 是 PrismHub 的企业 SSO 商业插件示例。
// 本插件以独立进程运行，仅通过 stdio（或 PRISM_SOCKET 指向的 socket）与网关核心
// 逐行交换 JSON 消息，不 import 任何核心内部包。
package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

// User 是校验通过后的用户信息。
type User struct {
	ID     string   `json:"id"`
	Role   string   `json:"role"`
	Groups []string `json:"groups"`
}

// Claims 是令牌负载（简化版 OIDC/SAML 声明）。
type Claims struct {
	UserID string   `json:"uid"`
	Role   string   `json:"role"`
	Groups []string `json:"groups,omitempty"`
	Exp    int64    `json:"exp"` // Unix 秒
}

// Request 是单行 JSON 请求。
type Request struct {
	Op    string `json:"op"`
	Token string `json:"token,omitempty"`
}

// Response 是统一响应。verify 填 Valid/User/Reason，groups 填 Groups/Reason。
type Response struct {
	Op     string              `json:"op,omitempty"`
	Valid  *bool               `json:"valid,omitempty"`
	User   *User               `json:"user,omitempty"`
	Groups map[string][]string `json:"groups,omitempty"`
	Reason string              `json:"reason,omitempty"`
}

// roleGroups 是角色到用户组的映射（简化存储），可通过 groups op 查询。
var roleGroups = map[string][]string{
	"admin":   {"super-admin", "all-models", "billing", "audit"},
	"analyst": {"read-only", "reports", "basic-models"},
	"member":  {"basic-models", "playground"},
	"guest":   {"public-models"},
}

// secret 返回 HMAC 密钥；默认演示密钥可用环境变量 PRISM_SSO_SECRET 覆盖。
func secret() string {
	if s := strings.TrimSpace(os.Getenv("PRISM_SSO_SECRET")); s != "" {
		return s
	}
	return "prismhub-demo-sso-secret"
}

func boolPtr(b bool) *bool { return &b }

// makeToken 生成 payload.sig 形式的 HMAC 签名令牌，供测试与演示使用。
func makeToken(c Claims, key string) string {
	payload, _ := json.Marshal(c)
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig
}

// verifyToken 校验令牌签名与过期时间，返回声明或中文错误原因。
func verifyToken(token, key string, now int64) (Claims, error) {
	var c Claims
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return c, fmt.Errorf("令牌格式错误：应为 payload.sig 两段")
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(parts[0]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return c, fmt.Errorf("签名校验失败：令牌被篡改或密钥不匹配")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return c, fmt.Errorf("负载解码失败：%v", err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("负载解析失败：%v", err)
	}
	if c.Exp <= now {
		return c, fmt.Errorf("令牌已过期")
	}
	return c, nil
}

// mergedGroups 合并令牌自带组与角色映射组，去重且保持顺序。
func mergedGroups(c Claims) []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, g := range c.Groups {
		if g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	for _, g := range roleGroups[c.Role] {
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

// handleRequest 处理单条请求，纯函数便于单元测试。
func handleRequest(req Request) Response {
	switch req.Op {
	case "verify":
		c, err := verifyToken(req.Token, secret(), time.Now().Unix())
		if err != nil {
			return Response{Op: req.Op, Valid: boolPtr(false), Reason: err.Error()}
		}
		u := &User{ID: c.UserID, Role: c.Role, Groups: mergedGroups(c)}
		return Response{Op: req.Op, Valid: boolPtr(true), User: u, Reason: "校验通过"}
	case "groups":
		return Response{Op: req.Op, Groups: roleGroups, Reason: "角色组映射查询成功"}
	default:
		return Response{Op: req.Op, Valid: boolPtr(false), Reason: fmt.Sprintf("未知操作：%q，仅支持 verify / groups", req.Op)}
	}
}

// process 逐行读取 JSON 请求并输出 JSON 响应。
func process(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req Request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(Response{Reason: "请求 JSON 解析失败：" + err.Error()})
			continue
		}
		if err := enc.Encode(handleRequest(req)); err != nil {
			log.Printf("写响应失败：%v", err)
			return
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("读取输入失败：%v", err)
	}
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[企业 SSO] ")
	log.Println("插件启动，版本 1.0.3，SKU 门控 prismhub.enterprise")

	sock := strings.TrimSpace(os.Getenv("PRISM_SOCKET"))
	if sock == "" {
		log.Println("未设置 PRISM_SOCKET，使用 stdio 与核心通信")
		process(os.Stdin, os.Stdout)
		return
	}
	log.Printf("连接核心 socket：%s", sock)
	conn, err := net.Dial("unix", sock)
	if err != nil {
		log.Printf("连接 socket 失败：%v，回退 stdio", err)
		process(os.Stdin, os.Stdout)
		return
	}
	defer conn.Close()
	process(conn, conn)
}
