// Package pluginsdk 定义 PrismHub 插件 manifest v2 的数据结构与校验工具。
//
// 法务边界：商业插件必须以独立进程运行，仅通过公开 API 与网关核心通信，
// 不得 import 核心内部包，也不得与核心编译为一体。本 SDK 只提供数据契约
// 与校验能力，不包含任何核心内部实现，可被商业插件安全引用。
package pluginsdk

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Dependency 描述插件对另一个插件的依赖。
// Version 表示最低兼容版本（语义版本，如 "1.2.0"）。
type Dependency struct {
	Name    string `json:"name"`    // 被依赖插件的 name
	Version string `json:"version"` // 最低兼容版本，可为空
}

// Manifest 对应 manifest.json（v2）。字段定义详见 MANIFEST-v2.md。
type Manifest struct {
	Name           string       `json:"name"`             // 插件唯一标识，小写字母/数字/点/连字符
	Version        string       `json:"version"`          // 插件自身语义版本
	DisplayName    string       `json:"display_name"`     // 展示名称
	Description    string       `json:"description"`      // 简介
	Author         string       `json:"author"`           // 作者或厂商
	Entrypoint     string       `json:"entrypoint"`       // 可执行入口（相对插件目录）
	Runtime        string       `json:"runtime"`          // 运行时类型，如 "process"/"wasm"
	Permissions    []string     `json:"permissions"`      // 权限清单
	RequiredSKU    string       `json:"required_sku"`     // 门控 SKU，空表示免费
	MinCoreVersion string       `json:"min_core_version"` // 最低核心版本
	Dependencies   []Dependency `json:"dependencies"`     // 插件依赖
	Signature      string       `json:"signature"`        // 签名（十六进制，非清单原始字节的一部分）
}

// knownPermissions 是网关当前认可的权限白名单。
// 不在白名单中的权限将在 Validate 阶段被拒绝。
var knownPermissions = map[string]bool{
	"http_outbound": true, // 允许发起对外 HTTP 请求
	"config_read":   true, // 读取自己的配置
	"config_write":  true, // 写入自己的配置
	"metrics_write": true, // 写入指标
	"log_write":     true, // 写日志
	"hook.request":  true, // 挂载请求钩子
	"hook.response": true, // 挂载响应钩子
	"model_invoke":  true, // 调用模型推理
	"storage_read":  true, // 读取插件私有存储
	"storage_write": true, // 写入插件私有存储
	"billing_read":  true, // 读取用量/计费信息（只读）
}

var (
	semverRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	skuRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// LoadManifest 读取并解析 manifest 文件，随后执行必填字段校验。
// 必填字段：name、version、entrypoint、runtime。
func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 manifest 文件失败: %w", err)
	}
	m := &Manifest{}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, fmt.Errorf("解析 manifest JSON 失败: %w", err)
	}
	if err := requireFields(m); err != nil {
		return nil, err
	}
	return m, nil
}

// requireFields 校验 manifest 的必填字段是否为空。
func requireFields(m *Manifest) error {
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("manifest 缺少必填字段 name")
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("manifest 缺少必填字段 version")
	}
	if strings.TrimSpace(m.Entrypoint) == "" {
		return fmt.Errorf("manifest 缺少必填字段 entrypoint")
	}
	if strings.TrimSpace(m.Runtime) == "" {
		return fmt.Errorf("manifest 缺少必填字段 runtime")
	}
	return nil
}

// Validate 对 manifest 做语义校验：版本、权限、SKU 格式、依赖环。
func Validate(m *Manifest) error {
	if m == nil {
		return fmt.Errorf("manifest 为空，无法校验")
	}
	if err := requireFields(m); err != nil {
		return err
	}
	if !semverRe.MatchString(m.Version) {
		return fmt.Errorf("插件 version 格式非法: %q，应为 v1.2.3 形式", m.Version)
	}
	if !nameRe.MatchString(m.Name) {
		return fmt.Errorf("插件 name 格式非法: %q，应使用小写字母、数字、点或连字符", m.Name)
	}
	seen := make(map[string]bool)
	for _, p := range m.Permissions {
		if !knownPermissions[p] {
			return fmt.Errorf("未知权限: %q，不在允许的权限清单中", p)
		}
		if seen[p] {
			return fmt.Errorf("权限重复声明: %q", p)
		}
		seen[p] = true
	}
	if err := validateSKU(m.RequiredSKU); err != nil {
		return err
	}
	if err := validateDependencies(m); err != nil {
		return err
	}
	return nil
}

// validateSKU 校验 required_sku 格式；空值表示免费插件，合法。
func validateSKU(sku string) error {
	if sku == "" {
		return nil
	}
	if !skuRe.MatchString(sku) {
		return fmt.Errorf("required_sku 格式非法: %q，应使用小写字母、数字、点、下划线或连字符", sku)
	}
	return nil
}

// validateDependencies 做依赖的简单检查：禁止自依赖（直接环）与重复依赖。
func validateDependencies(m *Manifest) error {
	seen := make(map[string]bool)
	for _, d := range m.Dependencies {
		if strings.TrimSpace(d.Name) == "" {
			return fmt.Errorf("依赖项缺少 name")
		}
		if d.Name == m.Name {
			return fmt.Errorf("插件 %q 不能依赖自身（形成依赖环）", m.Name)
		}
		if seen[d.Name] {
			return fmt.Errorf("依赖项重复: %q", d.Name)
		}
		seen[d.Name] = true
	}
	return nil
}

// parseSemver 将 v1.2.3 形式解析为逐段数字；不足 3 段按 0 补齐。
func parseSemver(s string) ([]int, error) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "v"))
	if s == "" {
		return nil, fmt.Errorf("版本号为空")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return nil, fmt.Errorf("版本号 %q 段数超过 3", s)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("版本号 %q 含空段", s)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("版本号 %q 含非法段 %q", s, p)
		}
		nums[i] = n
	}
	return nums, nil
}

// compareSemver 比较两个语义版本：a>b 返回 1，a<b 返回 -1，相等返回 0。
func compareSemver(a, b string) (int, error) {
	na, err := parseSemver(a)
	if err != nil {
		return 0, fmt.Errorf("版本 %q 解析失败: %w", a, err)
	}
	nb, err := parseSemver(b)
	if err != nil {
		return 0, fmt.Errorf("版本 %q 解析失败: %w", b, err)
	}
	for i := 0; i < 3; i++ {
		if na[i] > nb[i] {
			return 1, nil
		}
		if na[i] < nb[i] {
			return -1, nil
		}
	}
	return 0, nil
}

// CheckCompat 校验核心版本是否满足插件的 min_core_version 要求。
// min_core_version 为空表示对核心版本无要求，直接放行。
func CheckCompat(m *Manifest, coreVersion string) error {
	if m == nil {
		return fmt.Errorf("manifest 为空，无法校验兼容性")
	}
	if strings.TrimSpace(m.MinCoreVersion) == "" {
		return nil
	}
	cmp, err := compareSemver(coreVersion, m.MinCoreVersion)
	if err != nil {
		return fmt.Errorf("核心版本兼容性检查失败: %w", err)
	}
	if cmp < 0 {
		return fmt.Errorf("核心版本 %q 低于插件要求的最低版本 %q", coreVersion, m.MinCoreVersion)
	}
	return nil
}

// CheckSKU 校验授权：required_sku 为空表示免费插件，直接放行；
// 否则要求 grantedSKUs 中包含该 SKU。
func CheckSKU(m *Manifest, grantedSKUs []string) bool {
	if m == nil || strings.TrimSpace(m.RequiredSKU) == "" {
		return true
	}
	for _, s := range grantedSKUs {
		if s == m.RequiredSKU {
			return true
		}
	}
	return false
}

// SignManifest 用私钥对 manifest 文件的原始字节签名，结果写入 sigPath。
// 签名对象与 VerifySignature 保持一致：manifest 文件的全部原始字节。
func SignManifest(manifestPath, sigPath string, priv ed25519.PrivateKey) error {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("读取 manifest 失败: %w", err)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("私钥长度非法")
	}
	sig := ed25519.Sign(priv, data)
	if err := os.WriteFile(sigPath, sig, 0600); err != nil {
		return fmt.Errorf("写入签名文件失败: %w", err)
	}
	return nil
}

// VerifySignature 验证 manifest 文件签名。签名对象为 manifest 文件原始字节。
func VerifySignature(manifestPath, sigPath string, pub ed25519.PublicKey) error {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("读取 manifest 失败: %w", err)
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("读取签名文件失败: %w", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("公钥长度非法")
	}
	if !ed25519.Verify(pub, data, sig) {
		return fmt.Errorf("签名验证失败：manifest 内容被篡改或签名不匹配")
	}
	return nil
}
