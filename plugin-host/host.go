// plugin-host —— 网关侧插件运行时宿主（PLUGIN-DISTRIBUTION.md / plugin-sdk MANIFEST-v2）
//
// 补齐插件分发的最后一环：授权中心负责发布/签名/灰度，gateway-cloud 负责下载验签，
// 本模块负责在网关进程内完成「安装 → 校验 → SKU 门控 → 独立进程加载 → 动作调用 → 失败回滚」。
//
// 设计约束（与 PLUGIN-DISTRIBUTION.md 一致）：
//   - 插件必须是独立进程（runtime=process），只通过 stdio 逐行 JSON 通信，不链接核心；
//   - 验签对象是 zip 内 manifest.json 的原始字节，签名由授权中心下发；
//   - SKU 未授权/核心版本不兼容/依赖缺失时「禁用而非崩溃」，核心照常运行；
//   - 进程崩溃、超时或异常时自动回滚到上一已安装版本；回滚也失败则保持禁用并记录原因；
//   - 所有云端/插件调用超时默认 3s，不阻塞网关数据面。
package pluginhost

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	pluginsdk "github.com/prismhub/plugin-sdk"
)

// 宿主对外错误（调用方可用 errors.Is 判定）。
var (
	ErrNotFound          = errors.New("插件未安装")
	ErrInvalidPackage    = errors.New("插件包校验失败")
	ErrSignatureInvalid  = errors.New("插件签名校验失败")
	ErrSKUGated          = errors.New("SKU 未授权，插件已禁用")
	ErrIncompatible      = errors.New("核心版本不兼容")
	ErrDependencyMissing = errors.New("插件依赖缺失")
)

// Options 为宿主配置；除 Dir 外均可使用默认值。
type Options struct {
	// Dir 为插件数据根目录：插件解压在 <Dir>/plugins/<name>/<version>/，注册表在 <Dir>/registry.json。
	Dir string
	// CoreVersion 为当前网关核心版本（semver，可带 v 前缀），用于 min_core_version 校验。
	CoreVersion string
	// GrantedSKUs 为当前 License 授予的 SKU 列表，用于 required_sku 门控。
	GrantedSKUs []string
	// PublicKey 为授权中心 Ed25519 公钥（/public-key）。默认必须配置；本地开发可设 AllowUnsigned。
	PublicKey ed25519.PublicKey
	// Kid 为公钥版本标识（仅用于日志/审计呈现）。
	Kid string
	// AllowUnsigned 仅限本地开发：跳过验签。生产环境必须保持 false。
	AllowUnsigned bool
	// CallTimeout 为单次插件调用超时，默认 3s（CLOUD-BRIDGE §5.4）。
	CallTimeout time.Duration
	// Env 为附加给插件进程的环境变量（KEY=VALUE）。
	Env []string
	// Logf 为日志输出函数，默认丢弃。
	Logf func(format string, args ...any)
}

// PluginStatus 描述一个已安装插件的运行状态，供网关控制台/后台展示。
type PluginStatus struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"display_name,omitempty"`
	ActiveVersion string   `json:"active_version"`
	Versions      []string `json:"versions"`
	RequiredSKU   string   `json:"required_sku,omitempty"`
	Compatible    bool     `json:"compatible"`
	Gated         bool     `json:"gated"`
	Running       bool     `json:"running"`
	LastError     string   `json:"last_error,omitempty"`
}

// StartReport 汇总一次批量启动的结果：门控/不兼容/缺依赖的插件进入 Skipped，不算失败。
type StartReport struct {
	Started []string          `json:"started"`
	Skipped map[string]string `json:"skipped"`
	Failed  map[string]string `json:"failed"`
}

type registryPlugin struct {
	Active   string   `json:"active"`
	Versions []string `json:"versions"`
}

type registryFile struct {
	Plugins map[string]*registryPlugin `json:"plugins"`
}

type installedPlugin struct {
	Manifest *pluginsdk.Manifest
	Raw      []byte
	Dir      string
	Sig      string
}

// Host 管理本机已安装插件的版本、门控状态与独立进程生命周期。并发安全。
type Host struct {
	opts     Options
	mu       sync.Mutex
	reg      registryFile
	installs map[string]map[string]*installedPlugin
	running  map[string]*pluginProcess
	lastErr  map[string]string
}

// New 初始化宿主：创建目录、读取注册表并扫描已解压的插件版本（不自动启动进程）。
func New(opts Options) (*Host, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, errors.New("插件宿主初始化失败：未指定插件目录 Dir")
	}
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = 3 * time.Second
	}
	if strings.TrimSpace(opts.CoreVersion) == "" {
		opts.CoreVersion = "1.0.0"
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	h := &Host{
		opts:     opts,
		reg:      registryFile{Plugins: map[string]*registryPlugin{}},
		installs: map[string]map[string]*installedPlugin{},
		running:  map[string]*pluginProcess{},
		lastErr:  map[string]string{},
	}
	if err := os.MkdirAll(h.pluginsRoot(), 0o755); err != nil {
		return nil, fmt.Errorf("创建插件目录失败：%w", err)
	}
	if err := os.MkdirAll(h.tmpRoot(), 0o755); err != nil {
		return nil, fmt.Errorf("创建插件临时目录失败：%w", err)
	}
	h.loadRegistry()
	h.scanInstalled()
	return h, nil
}

func (h *Host) pluginsRoot() string { return filepath.Join(h.opts.Dir, "plugins") }
func (h *Host) tmpRoot() string     { return filepath.Join(h.opts.Dir, "tmp") }
func (h *Host) regPath() string     { return filepath.Join(h.opts.Dir, "registry.json") }

func (h *Host) loadRegistry() {
	data, err := os.ReadFile(h.regPath())
	if err != nil {
		return
	}
	var reg registryFile
	if err := json.Unmarshal(data, &reg); err != nil {
		h.opts.Logf("插件注册表解析失败，将按磁盘目录重建：%v", err)
		return
	}
	if reg.Plugins == nil {
		reg.Plugins = map[string]*registryPlugin{}
	}
	h.reg = reg
}

func (h *Host) saveRegistryLocked() error {
	data, err := json.MarshalIndent(h.reg, "", "  ")
	if err != nil {
		return err
	}
	tmp := h.regPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.regPath())
}

// scanInstalled 扫描 <Dir>/plugins/<name>/<version>/manifest.json，与注册表对齐。
func (h *Host) scanInstalled() {
	entries, err := os.ReadDir(h.pluginsRoot())
	if err != nil {
		return
	}
	changed := false
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	for _, name := range names {
		nameDir := filepath.Join(h.pluginsRoot(), name)
		vers, err := os.ReadDir(nameDir)
		if err != nil {
			continue
		}
		found := []string{}
		for _, ve := range vers {
			if !ve.IsDir() {
				continue
			}
			dir := filepath.Join(nameDir, ve.Name())
			raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
			if err != nil {
				continue
			}
			m := &pluginsdk.Manifest{}
			if err := json.Unmarshal(raw, m); err != nil {
				h.opts.Logf("跳过损坏的插件 %s@%s：%v", name, ve.Name(), err)
				continue
			}
			if err := pluginsdk.Validate(m); err != nil {
				h.opts.Logf("跳过非法插件清单 %s@%s：%v", name, ve.Name(), err)
				continue
			}
			if m.Name != name || m.Version != ve.Name() {
				h.opts.Logf("跳过目录与清单不一致的插件 %s/%s", name, ve.Name())
				continue
			}
			sig := ""
			if b, err := os.ReadFile(filepath.Join(dir, ".manifest.sig")); err == nil {
				sig = strings.TrimSpace(string(b))
			}
			if h.installs[name] == nil {
				h.installs[name] = map[string]*installedPlugin{}
			}
			h.installs[name][m.Version] = &installedPlugin{Manifest: m, Raw: raw, Dir: dir, Sig: sig}
			found = append(found, m.Version)
		}
		if len(found) == 0 {
			continue
		}
		sortVersions(found)
		rp := h.reg.Plugins[name]
		if rp == nil {
			rp = &registryPlugin{}
			h.reg.Plugins[name] = rp
			changed = true
		}
		if !sameStrings(rp.Versions, found) {
			rp.Versions = found
			changed = true
		}
		if rp.Active == "" || h.installs[name][rp.Active] == nil {
			rp.Active = found[len(found)-1]
			changed = true
		}
	}
	if changed {
		if err := h.saveRegistryLocked(); err != nil {
			h.opts.Logf("保存插件注册表失败：%v", err)
		}
	}
}

// SetGrantedSKUs 更新授权 SKU：立即停用不再授权的插件，并为新获授权的插件补启动。
func (h *Host) SetGrantedSKUs(skus []string) *StartReport {
	h.mu.Lock()
	h.opts.GrantedSKUs = append([]string{}, skus...)
	var toKill []*pluginProcess
	for name, p := range h.running {
		rp := h.reg.Plugins[name]
		if rp == nil {
			continue
		}
		ins := h.installs[name][rp.Active]
		if ins != nil && !pluginsdk.CheckSKU(ins.Manifest, h.opts.GrantedSKUs) {
			delete(h.running, name)
			h.lastErr[name] = "SKU 未授权，插件已禁用"
			toKill = append(toKill, p)
		}
	}
	h.mu.Unlock()
	for _, p := range toKill {
		p.kill()
	}
	return h.StartAll()
}

// StartAll 按注册表启动所有当前应启用的插件（已授权且兼容）；单个失败不影响其它插件与核心。
func (h *Host) StartAll() *StartReport {
	rep := &StartReport{Skipped: map[string]string{}, Failed: map[string]string{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make([]string, 0, len(h.reg.Plugins))
	for name := range h.reg.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if h.running[name] != nil {
			rep.Started = append(rep.Started, name)
			continue
		}
		rp := h.reg.Plugins[name]
		ins := h.installs[name][rp.Active]
		if ins == nil {
			rep.Failed[name] = "找不到已激活版本的插件文件"
			continue
		}
		m := ins.Manifest
		if err := h.verifyManifestSig(ins.Raw, ins.Sig); err != nil {
			rep.Skipped[name] = "插件签名无效：" + err.Error()
			h.lastErr[name] = rep.Skipped[name]
			continue
		}
		if !pluginsdk.CheckSKU(m, h.opts.GrantedSKUs) {
			rep.Skipped[name] = "SKU 未授权（需要 " + m.RequiredSKU + "）"
			h.lastErr[name] = rep.Skipped[name]
			continue
		}
		if err := pluginsdk.CheckCompat(m, h.opts.CoreVersion); err != nil {
			rep.Skipped[name] = "核心版本不兼容：" + err.Error()
			h.lastErr[name] = rep.Skipped[name]
			continue
		}
		if err := h.checkDepsLocked(m); err != nil {
			rep.Skipped[name] = err.Error()
			h.lastErr[name] = err.Error()
			continue
		}
		if _, err := h.startLocked(name); err != nil {
			rep.Failed[name] = err.Error()
		} else {
			rep.Started = append(rep.Started, name)
		}
	}
	return rep
}

// ensureProcess 返回正在运行的插件进程；未运行时按门控与依赖检查惰性启动。
func (h *Host) ensureProcess(name string) (*pluginProcess, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.running[name]; p != nil {
		return p, nil
	}
	return h.startLocked(name)
}

// startLocked 校验门控/兼容/依赖后启动独立进程；调用方必须持有 h.mu。
func (h *Host) startLocked(name string) (*pluginProcess, error) {
	rp := h.reg.Plugins[name]
	if rp == nil || rp.Active == "" {
		return nil, fmt.Errorf("启动插件 %s 失败：%w", name, ErrNotFound)
	}
	ins := h.installs[name][rp.Active]
	if ins == nil {
		return nil, fmt.Errorf("启动插件 %s 失败：版本文件缺失（%s）", name, rp.Active)
	}
	m := ins.Manifest
	if err := h.verifyManifestSig(ins.Raw, ins.Sig); err != nil {
		h.lastErr[name] = "插件签名无效：" + err.Error()
		return nil, fmt.Errorf("启动插件 %s 失败：%w", name, err)
	}
	if err := pluginsdk.CheckCompat(m, h.opts.CoreVersion); err != nil {
		h.lastErr[name] = "核心版本不兼容：" + err.Error()
		return nil, fmt.Errorf("启动插件 %s 失败：%w：%v", name, ErrIncompatible, err)
	}
	if !pluginsdk.CheckSKU(m, h.opts.GrantedSKUs) {
		h.lastErr[name] = "SKU 未授权（需要 " + m.RequiredSKU + "）"
		return nil, fmt.Errorf("启动插件 %s 失败：%w（需要 %s）", name, ErrSKUGated, m.RequiredSKU)
	}
	if err := h.checkDepsLocked(m); err != nil {
		h.lastErr[name] = err.Error()
		return nil, fmt.Errorf("启动插件 %s 失败：%w：%v", name, ErrDependencyMissing, err)
	}
	p, err := h.spawn(ins)
	if err != nil {
		h.lastErr[name] = err.Error()
		return nil, fmt.Errorf("启动插件 %s 失败：%w", name, err)
	}
	h.running[name] = p
	delete(h.lastErr, name)
	h.opts.Logf("插件已启动：%s@%s（PID %d）", m.Name, m.Version, p.pid())
	return p, nil
}

// checkDepsLocked 校验依赖插件已安装、已激活且版本不低于要求；调用方必须持有 h.mu。
func (h *Host) checkDepsLocked(m *pluginsdk.Manifest) error {
	for _, dep := range m.Dependencies {
		rp := h.reg.Plugins[dep.Name]
		if rp == nil || rp.Active == "" || h.installs[dep.Name][rp.Active] == nil {
			return fmt.Errorf("%w：缺少依赖插件 %s（需要 >= %s）", ErrDependencyMissing, dep.Name, dep.Version)
		}
		if dep.Version != "" {
			if cmp, err := cmpSemver(rp.Active, dep.Version); err != nil {
				return fmt.Errorf("%w：依赖 %s 版本 %q 格式非法", ErrDependencyMissing, dep.Name, dep.Version)
			} else if cmp < 0 {
				return fmt.Errorf("%w：依赖插件 %s 当前 %s 低于要求 %s", ErrDependencyMissing, dep.Name, rp.Active, dep.Version)
			}
		}
	}
	return nil
}

// Stop 停止指定插件的运行进程（不改变已激活版本）。
func (h *Host) Stop(name string) error {
	h.mu.Lock()
	p := h.running[name]
	delete(h.running, name)
	h.mu.Unlock()
	if p == nil {
		return nil
	}
	p.kill()
	return nil
}

// Close 停止全部插件进程（网关进程退出时调用）。
func (h *Host) Close() {
	h.mu.Lock()
	procs := make([]*pluginProcess, 0, len(h.running))
	for name, p := range h.running {
		procs = append(procs, p)
		delete(h.running, name)
	}
	h.mu.Unlock()
	for _, p := range procs {
		p.kill()
	}
}

// Status 返回已安装插件的状态快照（按名称排序）。
func (h *Host) Status() []PluginStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make([]string, 0, len(h.reg.Plugins))
	for name := range h.reg.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]PluginStatus, 0, len(names))
	for _, name := range names {
		rp := h.reg.Plugins[name]
		st := PluginStatus{Name: name, ActiveVersion: rp.Active, Versions: append([]string{}, rp.Versions...),
			Running: h.running[name] != nil, LastError: h.lastErr[name]}
		if ins := h.installs[name][rp.Active]; ins != nil {
			m := ins.Manifest
			st.DisplayName = m.DisplayName
			st.RequiredSKU = m.RequiredSKU
			st.Compatible = pluginsdk.CheckCompat(m, h.opts.CoreVersion) == nil
			st.Gated = !pluginsdk.CheckSKU(m, h.opts.GrantedSKUs)
		}
		out = append(out, st)
	}
	return out
}

// ActiveVersion 返回指定插件当前激活版本，未安装返回空串。
func (h *Host) ActiveVersion(name string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rp := h.reg.Plugins[name]; rp != nil {
		return rp.Active
	}
	return ""
}

// ActiveManifest 返回指定插件当前激活版本的 manifest 副本（只读）。
func (h *Host) ActiveManifest(name string) *pluginsdk.Manifest {
	h.mu.Lock()
	defer h.mu.Unlock()
	rp := h.reg.Plugins[name]
	if rp == nil {
		return nil
	}
	if ins := h.installs[name][rp.Active]; ins != nil {
		cp := *ins.Manifest
		return &cp
	}
	return nil
}

// previousVersion 返回版本列表中严格低于 current 的最高版本。
func previousVersion(versions []string, current string) string {
	best := ""
	for _, v := range versions {
		if v == current {
			continue
		}
		if cmp, err := cmpSemver(v, current); err == nil && cmp < 0 {
			if best == "" {
				best = v
			} else if cmp2, _ := cmpSemver(v, best); cmp2 > 0 {
				best = v
			}
		}
	}
	return best
}

func sortVersions(vs []string) {
	sort.SliceStable(vs, func(i, j int) bool {
		c, err := cmpSemver(vs[i], vs[j])
		if err != nil {
			return vs[i] < vs[j]
		}
		return c < 0
	})
}

var semverRx = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// cmpSemver 比较两个语义版本，返回 -1/0/1；格式非法返回错误。
func cmpSemver(a, b string) (int, error) {
	pa, err := parseSemver(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseSemver(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1, nil
		}
		if pa[i] > pb[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func parseSemver(v string) ([3]int, error) {
	var out [3]int
	m := semverRx.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return out, fmt.Errorf("语义版本格式非法：%q", v)
	}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, fmt.Errorf("语义版本格式非法：%q", v)
		}
		out[i] = n
	}
	return out, nil
}

func cloneRegistry(src registryFile) registryFile {
	dst := registryFile{Plugins: make(map[string]*registryPlugin, len(src.Plugins))}
	for name, p := range src.Plugins {
		if p == nil {
			dst.Plugins[name] = nil
			continue
		}
		dst.Plugins[name] = &registryPlugin{Active: p.Active, Versions: append([]string(nil), p.Versions...)}
	}
	return dst
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
