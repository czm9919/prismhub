// install.go —— 插件包安装与校验（PLUGIN-DISTRIBUTION.md §2/§3）
package pluginhost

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
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	pluginsdk "github.com/prismhub/plugin-sdk"
)

const (
	maxZipBytes     = 48 << 20 // 与 gateway-cloud 下载上限一致
	maxZipEntrySize = 64 << 20
	maxManifestSize = 1 << 20
)

// InstallZip 校验并安装一个插件包：
//  1. 校验 zip 完整性（expectSHA256 非空时）；
//  2. 安全解压（拒绝绝对路径/.. 穿越/超限文件）；
//  3. 对 zip 内 manifest.json 原始字节做 Ed25519 验签（sig 支持 Base64 或十六进制）；
//  4. 清单语义校验（权限白名单、版本、SKU 格式、依赖环）；
//  5. 校验 runtime=process、入口文件存在且位于插件目录内；
//  6. 写入 <Dir>/plugins/<name>/<version>/ 并更新注册表；
//  7. 若为首次安装（无激活版本）则激活；后续版本需调用 Activate 切换，便于灰度与回滚。
func (h *Host) InstallZip(zipPath, sig, expectSHA256 string) (*pluginsdk.Manifest, error) {
	data, err := os.ReadFile(zipPath)
	if err != nil {
		return nil, fmt.Errorf("%w：读取插件包失败：%v", ErrInvalidPackage, err)
	}
	if len(data) > maxZipBytes {
		return nil, fmt.Errorf("%w：插件包超过 %d 字节上限", ErrInvalidPackage, maxZipBytes)
	}
	if expectSHA256 != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expectSHA256)) {
			return nil, fmt.Errorf("%w：zip 校验值与期望不一致", ErrInvalidPackage)
		}
	}

	tmpDir, rawManifest, err := extractZipSafe(data, h.tmpRoot())
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if err := h.verifyManifestSig(rawManifest, sig); err != nil {
		return nil, err
	}
	m := &pluginsdk.Manifest{}
	if err := json.Unmarshal(rawManifest, m); err != nil {
		return nil, fmt.Errorf("%w：manifest.json 解析失败：%v", ErrInvalidPackage, err)
	}
	if err := pluginsdk.Validate(m); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrInvalidPackage, err)
	}
	if m.Runtime != "process" {
		return nil, fmt.Errorf("%w：不支持的运行时 %q（仅支持 process）", ErrInvalidPackage, m.Runtime)
	}
	entryPath, err := resolveEntrypoint(tmpDir, m.Entrypoint)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrInvalidPackage, err)
	}
	_ = os.Chmod(entryPath, 0o755)

	targetDir := filepath.Join(h.pluginsRoot(), m.Name, m.Version)
	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		return nil, fmt.Errorf("创建插件目录失败：%w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.checkDepsLocked(m); err != nil {
		return nil, fmt.Errorf("安装插件 %s@%s 失败：%w", m.Name, m.Version, err)
	}
	// Keep enough state to restore the in-memory registry and files if its durable
	// write fails. This avoids reporting a failed install while leaving a version
	// visible to this process but absent after restart.
	oldReg := cloneRegistry(h.reg)
	oldInstall := h.installs[m.Name][m.Version]
	oldProc := h.running[m.Name]
	if oldProc != nil {
		// 覆盖同版本时需先停止旧进程，避免 Windows 文件占用。
		delete(h.running, m.Name)
		oldProc.kill()
	}
	backupDir := ""
	if _, statErr := os.Stat(targetDir); statErr == nil {
		backupDir, statErr = os.MkdirTemp(h.tmpRoot(), "rollback-")
		if statErr != nil {
			return nil, fmt.Errorf("备份旧版本目录失败：%w", statErr)
		}
		_ = os.RemoveAll(backupDir)
		if statErr = os.Rename(targetDir, backupDir); statErr != nil {
			_ = os.RemoveAll(backupDir)
			return nil, fmt.Errorf("备份旧版本目录失败：%w", statErr)
		}
	}
	if err := os.RemoveAll(targetDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		return nil, fmt.Errorf("清理旧版本目录失败：%w", err)
	}
	if err := os.Rename(tmpDir, targetDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		return nil, fmt.Errorf("写入插件目录失败：%w", err)
	}
	cleanup = false
	if sig != "" {
		_ = os.WriteFile(filepath.Join(targetDir, ".manifest.sig"), []byte(strings.TrimSpace(sig)+"\n"), 0o644)
	}

	h.installs[m.Name] = ensureMap(h.installs, m.Name)
	h.installs[m.Name][m.Version] = &installedPlugin{Manifest: m, Raw: rawManifest, Dir: targetDir, Sig: sig}

	rp := h.reg.Plugins[m.Name]
	first := false
	if rp == nil {
		rp = &registryPlugin{}
		h.reg.Plugins[m.Name] = rp
		first = true
	}
	versions := append([]string{}, rp.Versions...)
	exists := false
	for _, v := range versions {
		if v == m.Version {
			exists = true
			break
		}
	}
	if !exists {
		versions = append(versions, m.Version)
	}
	sortVersions(versions)
	rp.Versions = versions
	if rp.Active == "" {
		rp.Active = m.Version
		first = true
	}
	if err := h.saveRegistryLocked(); err != nil {
		_ = os.RemoveAll(targetDir)
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		h.reg = oldReg
		if oldInstall == nil {
			delete(h.installs[m.Name], m.Version)
		} else {
			h.installs[m.Name][m.Version] = oldInstall
		}
		if oldProc != nil {
			if restored, startErr := h.startLocked(m.Name); startErr != nil {
				h.lastErr[m.Name] = "注册表保存失败且旧进程恢复失败：" + startErr.Error()
			} else {
				_ = restored
			}
		}
		if backupDir != "" {
			_ = os.RemoveAll(backupDir)
		}
		return nil, fmt.Errorf("保存插件注册表失败：%w", err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	h.opts.Logf("插件已安装：%s@%s（%d 个已装版本）", m.Name, m.Version, len(versions))
	if first {
		// 首次安装自动尝试启动；被门控/不兼容时静默禁用，不影响安装结果。
		if _, err := h.startLocked(m.Name); err != nil {
			h.opts.Logf("插件 %s@%s 已安装但暂未启用：%v", m.Name, m.Version, err)
		}
	}
	return m, nil
}

// Activate 切换已安装插件的激活版本：先停旧进程，再启动新版本；启动失败自动回滚到旧版本。
func (h *Host) Activate(name, version string) error {
	h.mu.Lock()
	rp := h.reg.Plugins[name]
	ins := h.installs[name][version]
	if rp == nil || ins == nil {
		h.mu.Unlock()
		return fmt.Errorf("激活插件 %s@%s 失败：%w", name, version, ErrNotFound)
	}
	prev := rp.Active
	if prev == version && h.running[name] != nil {
		h.mu.Unlock()
		return nil
	}
	oldProc := h.running[name]
	delete(h.running, name)
	rp.Active = version
	if err := h.saveRegistryLocked(); err != nil {
		// Persisting the activation is part of the state transition. Restore both
		// the registry view and the running process when the durable write fails.
		rp.Active = prev
		if oldProc != nil {
			h.running[name] = oldProc
		}
		h.mu.Unlock()
		return fmt.Errorf("保存插件注册表失败：%w", err)
	}
	if _, err := h.startLocked(name); err != nil {
		rollbackMsg := ""
		if prev != "" && prev != version {
			rp.Active = prev
			_ = h.saveRegistryLocked()
			if _, rerr := h.startLocked(name); rerr == nil {
				rollbackMsg = "，已自动回滚并恢复 " + prev
			} else {
				rollbackMsg = "，回滚到 " + prev + " 也失败：" + rerr.Error()
			}
		}
		h.lastErr[name] = "激活版本 " + version + " 失败：" + err.Error() + rollbackMsg
		h.mu.Unlock()
		if oldProc != nil {
			oldProc.kill()
		}
		return fmt.Errorf("激活插件 %s@%s 失败：%w%s", name, version, err, rollbackMsg)
	}
	h.mu.Unlock()
	if oldProc != nil {
		oldProc.kill()
	}
	return nil
}

// verifyManifestSig 校验 manifest.json 原始字节的 Ed25519 签名。
func (h *Host) verifyManifestSig(raw []byte, sig string) error {
	if len(h.opts.PublicKey) != ed25519.PublicKeySize {
		if h.opts.AllowUnsigned {
			h.opts.Logf("警告：未配置公钥且启用 AllowUnsigned，已跳过插件验签")
			return nil
		}
		return fmt.Errorf("%w：未配置授权中心公钥", ErrSignatureInvalid)
	}
	sig = strings.TrimSpace(sig)
	if sig == "" {
		if h.opts.AllowUnsigned {
			return nil
		}
		return fmt.Errorf("%w：缺少 manifest 签名", ErrSignatureInvalid)
	}
	sigBytes, err := decodeSig(sig)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrSignatureInvalid, err)
	}
	if !ed25519.Verify(h.opts.PublicKey, raw, sigBytes) {
		return fmt.Errorf("%w：manifest 内容被篡改或签名不匹配（kid=%s）", ErrSignatureInvalid, h.opts.Kid)
	}
	return nil
}

func decodeSig(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	return nil, errors.New("签名需为 64 字节的 Base64 或十六进制文本")
}

// extractZipSafe 安全解压到 <tmpRoot>/<nonce>，返回临时目录与根目录 manifest.json 原始字节。
func extractZipSafe(data []byte, tmpRoot string) (string, []byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", nil, fmt.Errorf("%w：不是有效的 zip 包：%v", ErrInvalidPackage, err)
	}
	tmpDir, err := os.MkdirTemp(tmpRoot, "install-*")
	if err != nil {
		return "", nil, fmt.Errorf("创建解压目录失败：%w", err)
	}
	var rawManifest []byte
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		clean := path.Clean(strings.TrimPrefix(name, "./"))
		if clean == "." || clean == "" {
			continue
		}
		if strings.HasPrefix(name, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：压缩包含越界路径 %q", ErrInvalidPackage, f.Name)
		}
		dest, err := safeJoin(tmpDir, clean)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：%v", ErrInvalidPackage, err)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				_ = os.RemoveAll(tmpDir)
				return "", nil, err
			}
			continue
		}
		if f.UncompressedSize64 > maxZipEntrySize {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：压缩包内文件 %q 超过大小上限", ErrInvalidPackage, f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：打开压缩条目失败：%v", ErrInvalidPackage, err)
		}
		limit := int64(maxZipEntrySize)
		if clean == "manifest.json" {
			limit = maxManifestSize
		}
		content, rerr := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if rerr != nil || int64(len(content)) > limit {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：读取压缩条目 %q 失败或超限", ErrInvalidPackage, f.Name)
		}
		total += int64(len(content))
		if total > maxZipBytes {
			_ = os.RemoveAll(tmpDir)
			return "", nil, fmt.Errorf("%w：解压后总大小超过上限", ErrInvalidPackage)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", nil, err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(dest, content, mode|0o600); err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", nil, err
		}
		if clean == "manifest.json" {
			rawManifest = append([]byte{}, content...)
		}
	}
	if rawManifest == nil {
		_ = os.RemoveAll(tmpDir)
		return "", nil, fmt.Errorf("%w：压缩包根目录缺少 manifest.json", ErrInvalidPackage)
	}
	return tmpDir, rawManifest, nil
}

// safeJoin 将相对路径安全拼接在 base 内，拒绝绝对路径与越界路径。
func safeJoin(base, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("路径为空")
	}
	cleaned := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(rel, "\\", "/")))
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("不允许绝对路径：%q", rel)
	}
	full := filepath.Join(base, cleaned)
	r, err := filepath.Rel(base, full)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越界：%q", rel)
	}
	return full, nil
}

func ensureMap(m map[string]map[string]*installedPlugin, key string) map[string]*installedPlugin {
	if m[key] == nil {
		m[key] = map[string]*installedPlugin{}
	}
	return m[key]
}

// resolveEntrypoint 解析插件入口文件：manifest 中的 entrypoint 为跨平台通用名
// （如 "guard-audit"），Windows 打包产物带 .exe 后缀，这里按当前平台自动补齐并确认存在。
func resolveEntrypoint(dir, entrypoint string) (string, error) {
	full, err := safeJoin(dir, entrypoint)
	if err != nil {
		return "", fmt.Errorf("入口路径非法：%v", err)
	}
	if st, err := os.Stat(full); err == nil && !st.IsDir() {
		return full, nil
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(entrypoint), ".exe") {
		cand, cerr := safeJoin(dir, entrypoint+".exe")
		if cerr == nil {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	return "", fmt.Errorf("入口文件不存在：%s", entrypoint)
}
