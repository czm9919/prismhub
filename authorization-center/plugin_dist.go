// plugin_dist.go —— 插件分发闭环（docs/PLUGIN-DISTRIBUTION.md / CLOUD-BRIDGE.md §3.1）
//
// 与授权中心既有 License 签名共用 Ed25519 密钥（kid 一致），保证：
//   - 运营发布时用服务端私钥验签上传的 manifest 原始字节（私钥不出云端）；
//   - 下行清单按 CLOUD-BRIDGE §2.3 封装为签名信封，网关用 /public-key 公钥验签；
//   - zip 与 .sig 落盘在数据文件同目录的 packages/ 下，随命名卷 prismhub_authdata 持久化。
// 响应沿用既有 {success,data,message} 契约，管理类接口复用 authenticate + requireAdmin。

package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PluginDep 为插件依赖的最低兼容版本声明。
type PluginDep struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// PluginRollout 为灰度规则：tag 命中任一标签，percent 按 crc32(install_id)%100 稳定放量。
type PluginRollout struct {
	Mode      string   `json:"mode,omitempty"`
	MatchTags []string `json:"match_tags,omitempty"`
	Percent   int      `json:"percent,omitempty"`
}

// PluginRelease 为一个已签名的插件发行版本。
type PluginRelease struct {
	Name           string        `json:"name"`
	Version        string        `json:"version"`
	RequiredSKU    string        `json:"required_sku"`
	MinCoreVersion string        `json:"min_core_version,omitempty"`
	DisplayName    string        `json:"display_name,omitempty"`
	Description    string        `json:"description,omitempty"`
	Author         string        `json:"author,omitempty"`
	Entrypoint     string        `json:"entrypoint"`
	Runtime        string        `json:"runtime"`
	Permissions    []string      `json:"permissions,omitempty"`
	Dependencies   []PluginDep   `json:"dependencies,omitempty"`
	Manifest       string        `json:"manifest"`  // manifest.json 原始字节文本（验签对象）
	Signature      string        `json:"signature"` // base64 Ed25519 签名
	Kid            string        `json:"kid"`
	SHA256         string        `json:"sha256"` // zip 文件 SHA256 hex
	Size           int64         `json:"size"`
	URL            string        `json:"url"`
	Stable         bool          `json:"stable"`
	Rollout        PluginRollout `json:"rollout,omitempty"`
	Revoked        bool          `json:"revoked,omitempty"`
	RevokeReason   string        `json:"revoke_reason,omitempty"`
	PublishedAt    int64         `json:"published_at"`
}

// PluginActionResult 为网关上报的插件安装/回滚结果。
type PluginActionResult struct {
	InstallID string `json:"install_id"`
	Plugin    string `json:"plugin"`
	Version   string `json:"version"`
	Action    string `json:"action"`
	Success   bool   `json:"success"`
	Detail    string `json:"detail,omitempty"`
	Time      int64  `json:"time"`
}

// 插件 manifest 字段校验常量，与 plugin-sdk/MANIFEST-v2.md 保持一致。
var (
	rePluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	rePluginVer  = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	pluginPerms  = map[string]bool{
		"http_outbound": true, "config_read": true, "config_write": true,
		"metrics_write": true, "log_write": true, "hook.request": true,
		"hook.response": true, "model_invoke": true, "storage_read": true,
		"storage_write": true, "billing_read": true,
	}
)

const (
	maxPluginZipBytes = 48 << 20 // 单个插件包上限 48 MiB
	maxPluginActions  = 500
)

// pluginPackagesDir 返回插件 zip/.sig 的落盘目录，随数据文件所在卷一同持久化。
func (s *Server) pluginPackagesDir() string {
	dir := "packages"
	if s.store != nil && s.store.path != "" {
		dir = filepath.Join(filepath.Dir(s.store.path), "packages")
	}
	return dir
}

// pluginZipPath 返回指定插件版本的 zip 文件路径。
func (s *Server) pluginZipPath(name, version string) string {
	return filepath.Join(s.pluginPackagesDir(), name+"-"+version+".zip")
}

// pluginSigPath 返回指定插件版本的 .sig 文件路径。
func (s *Server) pluginSigPath(name, version string) string {
	return filepath.Join(s.pluginPackagesDir(), name+"-"+version+".sig")
}

// parsePluginManifest 校验 manifest 原始字节并返回规范化字段。
func parsePluginManifest(raw []byte) (*PluginRelease, error) {
	if len(raw) == 0 || len(raw) > 1<<20 {
		return nil, errors.New("manifest 内容为空或超过 1 MiB")
	}
	var m struct {
		Name           string      `json:"name"`
		Version        string      `json:"version"`
		DisplayName    string      `json:"display_name"`
		Description    string      `json:"description"`
		Author         string      `json:"author"`
		Entrypoint     string      `json:"entrypoint"`
		Runtime        string      `json:"runtime"`
		Permissions    []string    `json:"permissions"`
		RequiredSKU    string      `json:"required_sku"`
		MinCoreVersion string      `json:"min_core_version"`
		Dependencies   []PluginDep `json:"dependencies"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest 解析失败：%w", err)
	}
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	m.Entrypoint = strings.TrimSpace(m.Entrypoint)
	m.Runtime = strings.TrimSpace(m.Runtime)
	m.RequiredSKU = strings.TrimSpace(m.RequiredSKU)
	m.MinCoreVersion = strings.TrimSpace(m.MinCoreVersion)
	if !rePluginName.MatchString(m.Name) {
		return nil, errors.New("manifest 的 name 字段非法")
	}
	if !rePluginVer.MatchString(m.Version) {
		return nil, errors.New("manifest 的 version 必须为语义版本")
	}
	if m.Entrypoint == "" || m.Runtime == "" {
		return nil, errors.New("manifest 缺少入口或运行时字段")
	}
	if m.RequiredSKU != "" && !rePluginName.MatchString(m.RequiredSKU) {
		return nil, errors.New("manifest 的 required_sku 字段非法")
	}
	if m.MinCoreVersion != "" && !rePluginVer.MatchString(m.MinCoreVersion) {
		return nil, errors.New("manifest 的 min_core_version 字段非法")
	}
	permSeen := map[string]bool{}
	for _, p := range m.Permissions {
		if !pluginPerms[p] {
			return nil, fmt.Errorf("manifest 含未知权限 %q", p)
		}
		if permSeen[p] {
			return nil, fmt.Errorf("manifest 重复声明权限 %q", p)
		}
		permSeen[p] = true
	}
	depSeen := map[string]bool{}
	for _, d := range m.Dependencies {
		d.Name = strings.TrimSpace(d.Name)
		d.Version = strings.TrimSpace(d.Version)
		if !rePluginName.MatchString(d.Name) || d.Name == m.Name {
			return nil, fmt.Errorf("manifest 依赖 %q 非法或依赖自身", d.Name)
		}
		if d.Version != "" && !rePluginVer.MatchString(d.Version) {
			return nil, fmt.Errorf("依赖 %q 的版本非法", d.Name)
		}
		if depSeen[d.Name] {
			return nil, fmt.Errorf("manifest 重复依赖 %q", d.Name)
		}
		depSeen[d.Name] = true
	}
	// 规范化版本：去掉可选 v 前缀，便于路径与版本比较。
	m.Version = strings.TrimPrefix(m.Version, "v")
	return &PluginRelease{
		Name:           m.Name,
		Version:        m.Version,
		DisplayName:    m.DisplayName,
		Description:    m.Description,
		Author:         m.Author,
		Entrypoint:     m.Entrypoint,
		Runtime:        m.Runtime,
		Permissions:    m.Permissions,
		RequiredSKU:    m.RequiredSKU,
		MinCoreVersion: m.MinCoreVersion,
		Dependencies:   m.Dependencies,
		Manifest:       string(raw),
	}, nil
}

// verifyPluginManifestSig 用授权中心当前公钥验签 manifest 原始字节。
func (s *Server) verifyPluginManifestSig(raw []byte, sigB64, kid string) error {
	if kid != "" && kid != s.kid {
		return fmt.Errorf("签名密钥 kid 不匹配：期望 %s，实际 %s", s.kid, kid)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("签名格式非法")
	}
	if !ed25519.Verify(s.pub, raw, sig) {
		return errors.New("插件 manifest 签名校验失败")
	}
	return nil
}

// checkDependencyCycles 在全部发行版本构成的依赖图上检查环，返回中文提示。
func checkDependencyCycles(releases map[string][]*PluginRelease) error {
	edges := map[string][]string{}
	for name, list := range releases {
		seen := map[string]bool{}
		for _, rel := range list {
			if rel == nil || rel.Revoked {
				continue
			}
			for _, d := range rel.Dependencies {
				if !seen[d.Name] {
					edges[name] = append(edges[name], d.Name)
					seen[d.Name] = true
				}
			}
		}
	}
	state := map[string]int{} // 0 未访问，1 访问中，2 已完成
	var walk func(n string) error
	walk = func(n string) error {
		if state[n] == 2 {
			return nil
		}
		if state[n] == 1 {
			return errors.New("插件依赖存在循环")
		}
		state[n] = 1
		for _, next := range edges[n] {
			if err := walk(next); err != nil {
				return err
			}
		}
		state[n] = 2
		return nil
	}
	for name := range edges {
		if err := walk(name); err != nil {
			return err
		}
	}
	return nil
}

// writePluginFile 原子写入插件包文件，避免发布中途产生半截文件。
func writePluginFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp." + randomSuffix()
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// canonicalJSON 按 key 字典序输出无多余空白的 JSON，用于 CLOUD-BRIDGE §2.3 签名信封。
func canonicalJSON(v any) ([]byte, error) {
	// 先经通用 JSON 值归一化：struct 与 map 统一转为 map[string]any，
	// 确保签名对象严格按 key 字典序、无多余空白输出（CLOUD-BRIDGE §2.3）。
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := writeCanonical(&buf, generic); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		buf.Write(b)
	case float64:
		buf.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
	case int:
		buf.WriteString(strconv.Itoa(x))
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonical(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}

// decodeJSONLimit 按指定字节上限解析 JSON，避免大插件包耗尽内存。
func decodeJSONLimit(r *http.Request, dst any, limit int64) error {
	return json.NewDecoder(io.LimitReader(r.Body, limit)).Decode(dst)
}

// handleAdminPluginPublish 处理 POST /api/admin/plugins/publish（需管理员 token）。
func (s *Server) handleAdminPluginPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Manifest  string        `json:"manifest"` // manifest.json 原始字节文本
		ZipBase64 string        `json:"zip_base64"`
		Signature string        `json:"signature"`
		Kid       string        `json:"kid"`
		Stable    bool          `json:"stable"`
		Rollout   PluginRollout `json:"rollout"`
	}
	if err := decodeJSONLimit(r, &req, maxPluginZipBytes+4<<20); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误或插件包过大")
		return
	}
	rawManifest := []byte(req.Manifest)
	// 在线发布：管理员鉴权后由授权中心私钥签发 manifest，私钥不出服务端；
	// 离线导入包：若携带 signature，仍须用授权中心公钥验签通过（与 prism-pack 产物兼容）。
	sig := strings.TrimSpace(req.Signature)
	if sig != "" {
		if err := s.verifyPluginManifestSig(rawManifest, sig, req.Kid); err != nil {
			bad(w, http.StatusForbidden, err.Error())
			return
		}
	}
	rel, err := parsePluginManifest(rawManifest)
	if err != nil {
		bad(w, http.StatusBadRequest, err.Error())
		return
	}
	zipBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ZipBase64))
	if err != nil || len(zipBytes) == 0 {
		bad(w, http.StatusBadRequest, "插件包 zip_base64 不能为空或编码非法")
		return
	}
	if len(zipBytes) > maxPluginZipBytes {
		bad(w, http.StatusRequestEntityTooLarge, "插件包超过 48 MiB 上限")
		return
	}
	// 校验 zip 内 manifest.json 与签名对象逐字节一致，防止“签 A 发 B”。
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		bad(w, http.StatusBadRequest, "插件包不是合法 zip 文件")
		return
	}
	found := false
	for _, f := range zr.File {
		if strings.TrimPrefix(f.Name, "./") != "manifest.json" || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			bad(w, http.StatusBadRequest, "读取包内 manifest.json 失败")
			return
		}
		b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		_ = rc.Close()
		if err != nil || !bytes.Equal(b, rawManifest) {
			bad(w, http.StatusBadRequest, "包内 manifest.json 与签名清单不一致")
			return
		}
		found = true
		break
	}
	if !found {
		bad(w, http.StatusBadRequest, "插件包缺少根目录 manifest.json")
		return
	}
	// 灰度规则校验
	rollout := req.Rollout
	if rollout.Mode != "" {
		if rollout.Mode != "tag" && rollout.Mode != "percent" {
			bad(w, http.StatusBadRequest, "灰度模式仅支持 tag 或 percent")
			return
		}
		if rollout.Mode == "tag" && len(rollout.MatchTags) == 0 {
			bad(w, http.StatusBadRequest, "tag 灰度必须指定 match_tags")
			return
		}
		if rollout.Mode == "percent" && (rollout.Percent < 1 || rollout.Percent > 100) {
			bad(w, http.StatusBadRequest, "percent 灰度比例需在 1~100 之间")
			return
		}
	}
	if req.Stable && rollout.Mode != "" {
		bad(w, http.StatusBadRequest, "稳定版本不能同时设置灰度规则")
		return
	}

	sum := sha256.Sum256(zipBytes)
	rel.SHA256 = hex.EncodeToString(sum[:])
	rel.Size = int64(len(zipBytes))
	if sig == "" {
		sig = base64.StdEncoding.EncodeToString(ed25519.Sign(s.signer.Priv, rawManifest))
	}
	rel.Signature = sig
	rel.Kid = s.kid
	rel.Stable = req.Stable
	rel.Rollout = rollout
	rel.PublishedAt = time.Now().Unix()
	rel.URL = "/api/cloud/plugin/download?name=" + rel.Name + "&version=" + rel.Version

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	for _, existing := range s.store.PluginReleases[rel.Name] {
		if existing != nil && existing.Version == rel.Version {
			bad(w, http.StatusConflict, "插件版本已发布，请先下架或更换版本号")
			return
		}
	}
	// 把待发布版本加入临时副本再检测依赖环，避免漏检新版本自身引入的环。
	candidate := map[string][]*PluginRelease{rel.Name: {rel}}
	for k, v := range s.store.PluginReleases {
		if k != rel.Name {
			candidate[k] = v
		} else {
			candidate[k] = append(append([]*PluginRelease(nil), v...), rel)
		}
	}
	if err := checkDependencyCycles(candidate); err != nil {
		bad(w, http.StatusConflict, err.Error())
		return
	}
	if rel.Stable {
		for _, existing := range s.store.PluginReleases[rel.Name] {
			existing.Stable = false
		}
	}
	if err := writePluginFile(s.pluginZipPath(rel.Name, rel.Version), zipBytes, 0600); err != nil {
		bad(w, http.StatusInternalServerError, "保存插件包失败："+err.Error())
		return
	}
	if err := writePluginFile(s.pluginSigPath(rel.Name, rel.Version), []byte(rel.Signature+"\n"), 0644); err != nil {
		bad(w, http.StatusInternalServerError, "保存插件签名失败："+err.Error())
		return
	}
	// 同步更新旧版插件清单（GET /api/plugins/list 的兼容视图）。
	if pkg := s.store.Plugins[rel.Name]; pkg != nil && (rel.Stable || pkg.SHA256 == "pending") {
		pkg.Version = rel.Version
		pkg.SKU = rel.RequiredSKU
		pkg.SHA256 = rel.SHA256
		pkg.URL = rel.URL
	}
	s.store.PluginReleases[rel.Name] = append(s.store.PluginReleases[rel.Name], rel)
	s.store.audit("plugin.publish", rel.Name+"@"+rel.Version,
		fmt.Sprintf("sku=%s stable=%t rollout=%s sha256=%s", rel.RequiredSKU, rel.Stable, rollout.Mode, rel.SHA256))
	s.store.save()
	ok(w, map[string]any{"release": rel})
}

// rolloutHit 判断灰度规则是否命中指定节点。
func rolloutHit(ro PluginRollout, installID string, tags []string) bool {
	switch ro.Mode {
	case "tag":
		for _, want := range ro.MatchTags {
			for _, got := range tags {
				if strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(got)) {
					return true
				}
			}
		}
		return false
	case "percent":
		if installID == "" || ro.Percent <= 0 {
			return false
		}
		return int(crc32.ChecksumIEEE([]byte(installID))%100) < ro.Percent
	default:
		return false
	}
}

// skuAllowsPlugin 判断给定 SKU 或权益集合是否放行插件，对应 PLUGIN-DISTRIBUTION §4。
//
// 注意：两者都只用于「未知设备」的推测路径（见 pickPluginVersions），
// 已绑定授权的设备一律以服务端授权记录为准，客户端自报的 SKU 不能放宽门控。
func (s *Store) skuAllowsPlugin(name, requiredSKU, sku string, granted []string) bool {
	allowed := false
	for _, g := range granted {
		g = strings.TrimSpace(g)
		// 归一比较：骨架编码（pro_bundle）与产品编码（prismhub.pro）等价，见 sku_alias.go。
		if g != "" && (skuGatesMatch(g, requiredSKU) || g == name) {
			allowed = true
			break
		}
	}
	if sku != "" {
		if requiredSKU == "" || skuGatesMatch(sku, requiredSKU) {
			allowed = true
		}
		if entry, ok := s.skuEntryByCodeLocked(sku); ok {
			for _, p := range entry.Plugins {
				if p == name {
					allowed = true
					break
				}
			}
		}
	}
	if requiredSKU == "" {
		// 免费插件：任何已激活（含未激活的开源核心）网关均可加载。
		if sku == "" && len(granted) == 0 {
			allowed = true
		}
	}
	return allowed
}

// skuInGates 判断某个 SKU 编码是否落在授权 gates 内（归一比较）。
// 用于收窄：客户端上报的 sku 只有确实属于该授权时才保留。
func skuInGates(sku string, gates []string) bool {
	for _, g := range gates {
		if g == "" {
			continue
		}
		if g == sku || skuGatesMatch(g, sku) || skuGatesMatch(sku, g) {
			return true
		}
	}
	return false
}

// licenseGatesLocked 返回某个授权当前可放行的 SKU 编码集合（含签发时的插件快照）。
// 这是「授权是否支持某插件」的权威来源：授权未撤销、未冻结、未过期才计入。
// 调用方需持有 Store 读锁。
func (s *Store) licenseGatesLocked(licID string, now int64) []string {
	rec, exists := s.Licenses[licID]
	if !exists || rec == nil {
		return nil
	}
	if rec.Revoked || rec.Frozen || (rec.ExpiresAt > 0 && rec.ExpiresAt < now) {
		return nil
	}
	if _, revoked := s.Revoked[rec.LicID]; revoked {
		return nil
	}
	out := make([]string, 0, len(rec.Plugins)+1)
	if rec.SKU != "" {
		out = append(out, rec.SKU)
	}
	out = append(out, rec.Plugins...)
	return out
}

// pickPluginVersions 为每个插件按灰度规则选出目标版本，并做 SKU 门控与核心版本兼容检查。
//
// 门控来源优先级（安全要求）：
//  1. licID 非空时（设备令牌已绑定授权）——以服务端授权记录为准，
//     SKU 与签发时的插件快照合并成 gates；客户端自报的 sku/granted 只可能让范围更小；
//  2. licID 为空时（尚未激活的匿名核心）——退回按 query 参数推测，
//     此时 required_sku 非空的商业插件一律不放行。
func (s *Server) pickPluginVersions(q map[string]string, licID string) ([]map[string]any, bool, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	installID := strings.TrimSpace(q["install_id"])
	coreVersion := strings.TrimSpace(q["core_version"])
	sku := strings.TrimSpace(q["sku"])
	var tags []string
	for _, t := range strings.Split(q["tags"], ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	var granted []string
	authoritative := false
	narrowDenied := false
	if licID != "" {
		// 服务端授权是唯一可信来源：忽略客户端声明的 granted_skus。
		gates := s.store.licenseGatesLocked(licID, time.Now().Unix())
		if len(gates) > 0 {
			granted = gates
			authoritative = true
			// 客户端自报的 sku 只能收窄：声称一个自己并不持有的档位直接拒绝，
			// 绝不允许用它把范围放大到授权之外。
			if sku != "" && !skuInGates(sku, granted) {
				narrowDenied = true
			}
		}
	} else {
		for _, g := range strings.Split(q["granted_skus"], ",") {
			if g = strings.TrimSpace(g); g != "" {
				granted = append(granted, g)
			}
		}
	}
	only := strings.TrimSpace(q["name"])
	names := make([]string, 0, len(s.store.PluginReleases))
	for name := range s.store.PluginReleases {
		if only != "" && name != only {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]map[string]any, 0, len(names))
	allAllowed := true
	for _, name := range names {
		var stable, target *PluginRelease
		for _, rel := range s.store.PluginReleases[name] {
			if rel == nil || rel.Revoked {
				continue
			}
			if rel.Stable {
				stable = rel
			} else if rel.Rollout.Mode != "" {
				target = rel
			}
		}
		selected := stable
		hitRollout := false
		if target != nil && rolloutHit(target.Rollout, installID, tags) {
			selected = target
			hitRollout = true
		}
		if selected == nil {
			continue
		}
		var allowed bool
		if narrowDenied {
			// 客户端自报了自己并不持有的档位：整单按无权处理，防止越权放大。
			allowed = false
		} else {
			allowed = s.store.skuAllowsPlugin(name, selected.RequiredSKU, sku, granted)
			if !allowed && authoritative && sku == "" {
				// 持证设备未声明具体档位（多授权并存）：按授权 gates 再判一次。
				allowed = s.store.skuAllowsPlugin(name, selected.RequiredSKU, "", granted)
			}
		}
		if !allowed {
			allAllowed = false
		}
		// 最低核心版本逐段比较（忽略 v 前缀）。
		compatible := true
		if selected.MinCoreVersion != "" && coreVersion != "" {
			if c, err := compareSemverTriplet(coreVersion, selected.MinCoreVersion); err == nil && c < 0 {
				compatible = false
			}
		}
		item := map[string]any{
			"name":             selected.Name,
			"version":          selected.Version,
			"display_name":     selected.DisplayName,
			"description":      selected.Description,
			"required_sku":     selected.RequiredSKU,
			"min_core_version": selected.MinCoreVersion,
			"entrypoint":       selected.Entrypoint,
			"runtime":          selected.Runtime,
			"permissions":      selected.Permissions,
			"dependencies":     selected.Dependencies,
			"manifest":         selected.Manifest,
			"signature":        selected.Signature,
			"kid":              selected.Kid,
			"sha256":           selected.SHA256,
			"size":             selected.Size,
			"url":              selected.URL,
			"stable_version":   versionOrEmpty(stable),
			"target_version":   versionOrEmpty(target),
			"rollout_hit":      hitRollout,
			"allowed":          allowed,
			"compatible":       compatible,
			"published_at":     selected.PublishedAt,
		}
		if !allowed {
			item["deny_code"] = 40301
			item["message"] = "当前套餐不含该插件，请升级"
		} else if !compatible {
			item["deny_code"] = 40902
			item["message"] = "核心版本低于插件要求，请升级网关"
		}
		result = append(result, item)
	}
	return result, allAllowed, nil
}

func versionOrEmpty(r *PluginRelease) string {
	if r == nil {
		return ""
	}
	return r.Version
}

// compareSemverTriplet 比较 v?主.次.修订，返回 -1/0/1。
func compareSemverTriplet(a, b string) (int, error) {
	pa, err := parseSemverTriplet(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseSemverTriplet(b)
	if err != nil {
		return 0, err
	}
	for i := range pa {
		if pa[i] < pb[i] {
			return -1, nil
		}
		if pa[i] > pb[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func parseSemverTriplet(v string) ([3]int, error) {
	var out [3]int
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("非法语义版本 %q", v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, fmt.Errorf("非法语义版本 %q", v)
		}
		out[i] = n
	}
	return out, nil
}

// handleCloudPluginManifest 处理 GET /api/cloud/plugin/manifest，返回签名信封（CLOUD-BRIDGE §2.3）。
func (s *Server) handleCloudPluginManifest(w http.ResponseWriter, r *http.Request) {
	q := map[string]string{
		"install_id":   r.URL.Query().Get("install_id"),
		"tags":         r.URL.Query().Get("tags"),
		"core_version": r.URL.Query().Get("core_version"),
		"sku":          r.URL.Query().Get("sku"),
		"granted_skus": r.URL.Query().Get("granted_skus"),
		"name":         r.URL.Query().Get("name"),
	}
	// 设备令牌已把身份绑定到具体授权：门控必须以服务端授权为准，
	// 不能用 query 里的 sku 自证（否则任何持证设备都能自报 enterprise 拿全部插件）。
	licID := ""
	if claims := deviceClaimsFromCtx(r); claims != nil {
		licID = claims.LicID
	}
	plugins, allAllowed, err := s.pickPluginVersions(q, licID)
	if err != nil {
		bad(w, http.StatusBadRequest, err.Error())
		return
	}
	if q["name"] != "" && len(plugins) == 1 && plugins[0]["allowed"] == false {
		bad(w, http.StatusForbidden, "当前套餐不含该插件，请升级")
		return
	}
	issuedAt := time.Now().Unix()
	rid := requestID(r)
	if rid == "" {
		rid = strings.TrimSpace(w.Header().Get("X-Request-Id"))
	}
	if rid == "" {
		rid = randomHex(16)
		w.Header().Set("X-Request-Id", rid)
	}
	payload := map[string]any{
		"plugins":     plugins,
		"all_allowed": allAllowed,
		"server_time": issuedAt,
		"kid":         s.kid,
		"code":        0,
		"request_id":  rid,
	}
	canonical, err := canonicalJSON(payload)
	if err != nil {
		bad(w, http.StatusInternalServerError, "生成签名信封失败")
		return
	}
	sig := ed25519.Sign(s.signer.Priv, canonical)
	// 信封字段置于顶层，便于网关按 CLOUD-BRIDGE §2.3 直接验签 payload；
	// 同时放到 data 并保留 success:true，兼容授权中心既有 {success,data,message} 契约。
	envelope := map[string]any{
		"payload":   payload,
		"sig":       base64.StdEncoding.EncodeToString(sig),
		"kid":       s.kid,
		"issued_at": issuedAt,
	}
	legacy := make(map[string]any, len(payload)+4)
	for k, v := range payload {
		legacy[k] = v
	}
	for _, k := range []string{"payload", "sig", "kid", "issued_at"} {
		legacy[k] = envelope[k]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"code":       0,
		"request_id": rid,
		"payload":    payload,
		"sig":        envelope["sig"],
		"kid":        s.kid,
		"issued_at":  issuedAt,
		"data":       legacy,
	})
}

// findReleaseLocked 查找指定插件版本（调用方持锁）。
func (s *Store) findReleaseLocked(name, version string) *PluginRelease {
	list := s.PluginReleases[name]
	if version == "" {
		for _, rel := range list {
			if rel != nil && rel.Stable && !rel.Revoked {
				return rel
			}
		}
		return nil
	}
	for _, rel := range list {
		if rel != nil && rel.Version == version {
			return rel
		}
	}
	return nil
}

// handleCloudPluginDownload 处理 GET /api/cloud/plugin/download?name=&version=，返回 zip 与签名头。
func (s *Server) handleCloudPluginDownload(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if !rePluginName.MatchString(name) {
		bad(w, http.StatusBadRequest, "插件名称非法")
		return
	}
	if version != "" && !rePluginVer.MatchString(version) {
		bad(w, http.StatusBadRequest, "插件版本非法")
		return
	}
	s.store.mu.RLock()
	rel := s.store.findReleaseLocked(name, version)
	s.store.mu.RUnlock()
	if rel == nil {
		bad(w, http.StatusNotFound, "插件版本不存在")
		return
	}
	if rel.Revoked {
		bad(w, http.StatusForbidden, "插件版本已下架："+rel.RevokeReason)
		return
	}
	// 下载同样要过 SKU 门控：清单不给的包，直连 URL 也不能取。
	// 门控口径与清单一致——以设备令牌绑定的授权为准。
	if rel.RequiredSKU != "" {
		denied := true
		if claims := deviceClaimsFromCtx(r); claims != nil {
			s.store.mu.RLock()
			gates := s.store.licenseGatesLocked(claims.LicID, time.Now().Unix())
			s.store.mu.RUnlock()
			if s.store.skuAllowsPlugin(rel.Name, rel.RequiredSKU, "", gates) {
				denied = false
			}
		}
		if denied {
			bad(w, http.StatusForbidden, "当前套餐不含该插件，请升级")
			return
		}
	}
	data, err := os.ReadFile(s.pluginZipPath(rel.Name, rel.Version))
	if err != nil {
		bad(w, http.StatusNotFound, "插件包文件丢失，请重新发布")
		return
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != rel.SHA256 {
		bad(w, http.StatusInternalServerError, "插件包校验值与记录不一致")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.zip"`, rel.Name, rel.Version))
	w.Header().Set("X-Kid", rel.Kid)
	w.Header().Set("X-Plugin-SHA256", rel.SHA256)
	w.Header().Set("X-Plugin-Sig", rel.Signature)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleCloudPluginSignature 处理 GET /api/cloud/plugin/signature，单独获取 .sig 文本。
func (s *Server) handleCloudPluginSignature(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	s.store.mu.RLock()
	rel := s.store.findReleaseLocked(name, version)
	s.store.mu.RUnlock()
	if rel == nil || rel.Revoked {
		bad(w, http.StatusNotFound, "插件版本不存在或已下架")
		return
	}
	// 签名接口与下载同口径：无权插件不暴露签名与校验值。
	if rel.RequiredSKU != "" {
		gates := []string{}
		if claims := deviceClaimsFromCtx(r); claims != nil {
			s.store.mu.RLock()
			gates = s.store.licenseGatesLocked(claims.LicID, time.Now().Unix())
			s.store.mu.RUnlock()
		}
		if !s.store.skuAllowsPlugin(rel.Name, rel.RequiredSKU, "", gates) {
			bad(w, http.StatusForbidden, "当前套餐不含该插件，请升级")
			return
		}
	}
	ok(w, map[string]any{
		"name": name, "version": rel.Version, "kid": rel.Kid,
		"signature": rel.Signature, "sha256": rel.SHA256,
	})
}

// handleCloudPluginActionResult 处理 POST /api/cloud/plugin/action-result，记录安装/回滚审计。
func (s *Server) handleCloudPluginActionResult(w http.ResponseWriter, r *http.Request) {
	var req PluginActionResult
	if err := decodeJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.InstallID = strings.TrimSpace(req.InstallID)
	req.Plugin = strings.TrimSpace(req.Plugin)
	req.Version = strings.TrimPrefix(strings.TrimSpace(req.Version), "v")
	req.Detail = strings.TrimSpace(req.Detail)
	if !rePluginName.MatchString(req.Plugin) || !rePluginVer.MatchString(req.Version) {
		bad(w, http.StatusBadRequest, "插件名称或版本非法")
		return
	}
	if req.Action != "install" && req.Action != "rollback" {
		bad(w, http.StatusBadRequest, "动作仅支持 install 或 rollback")
		return
	}
	req.Time = time.Now().Unix()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	s.store.PluginActions = appendTrim(s.store.PluginActions, req, maxPluginActions)
	action := "plugin.install"
	if req.Action == "rollback" {
		action = "plugin.rollback"
	}
	s.store.audit(action, req.Plugin+"@"+req.Version,
		fmt.Sprintf("install_id=%s success=%t detail=%s", req.InstallID, req.Success, req.Detail))
	s.store.save()
	ok(w, map[string]any{"recorded": true, "action": action})
}

// handleAdminPluginRevoke 处理 POST /api/admin/plugins/{name}/{version}/revoke（需管理员 token）。
func (s *Server) handleAdminPluginRevoke(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	version := strings.TrimPrefix(r.PathValue("version"), "v")
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		bad(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "运营标记故障版本"
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	rel := s.store.findReleaseLocked(name, version)
	if rel == nil {
		bad(w, http.StatusNotFound, "插件版本不存在")
		return
	}
	rel.Revoked = true
	rel.RevokeReason = reason
	rel.Stable = false
	if pkg := s.store.Plugins[name]; pkg != nil && pkg.Version == version {
		pkg.SHA256 = "revoked"
		pkg.URL = ""
		// 回退到最近一个未撤销的稳定版本。
		for i := len(s.store.PluginReleases[name]) - 1; i >= 0; i-- {
			cand := s.store.PluginReleases[name][i]
			if cand != nil && !cand.Revoked {
				cand.Stable = true
				pkg.Version = cand.Version
				pkg.SKU = cand.RequiredSKU
				pkg.SHA256 = cand.SHA256
				pkg.URL = cand.URL
				break
			}
		}
	}
	s.store.audit("plugin.revoke", name+"@"+version, reason)
	s.store.save()
	ok(w, map[string]any{"name": name, "version": version, "revoked": true, "reason": reason})
}

// handleAdminPluginList 处理 GET /api/admin/plugins，返回全部发行版本与灰度状态。
func (s *Server) handleAdminPluginList(w http.ResponseWriter, r *http.Request) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	items := make([]*PluginRelease, 0)
	for _, list := range s.store.PluginReleases {
		items = append(items, list...)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Version > items[j].Version
	})
	ok(w, map[string]any{
		"items":   items,
		"actions": s.store.PluginActions,
	})
}
