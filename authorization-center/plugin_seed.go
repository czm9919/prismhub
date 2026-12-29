// plugin_seed.go —— 启动期插件目录播种（首次开机即有可售插件，无需人工发布）
//
// 为什么需要它：
//   handleConsolePlugins / handleCloudPluginManifest 只遍历 Store.PluginReleases，
//   而 seed() 只写 SKU 与旧版 Plugins 兼容视图，从不写 PluginReleases。
//   结果是全新数据库启动后：用户控制台插件页恒为空、安装恒 404、
//   云端下行清单恒空 —— 随包发布的商业插件永远装不上。
//
// 做法：
//   启动时扫描一个只读的「随包目录」（镜像内 /opt/prismhub/dist-plugins），
//   对每个 *.zip 做与 POST /api/admin/plugins/publish 完全一致的校验：
//   根目录 manifest.json 必须是 zip 内真实字节，字段按 MANIFEST-v2 白名单校验；
//   通过后用服务端私钥就地签发，zip 与 .sig 落盘到 <数据目录>/packages/，
//   再写入 Store.PluginReleases（Stable=true）。
//
// 幂等与安全：
//   - 同名同版本已存在则直接跳过，重启不会重复入库、不会覆盖运营改过的灰度/下架状态；
//   - 已被人为撤销（Revoked）的版本不会被重新播种复活；
//   - 目录缺失或为空视为「无随包插件」，只记一条日志，不影响服务启动；
//   - 单个包失败只记警告并继续处理下一个，避免一个坏包拖垮整个服务启动。

package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// seedPluginsFromDir 从只读目录播种插件发行记录，返回新增条数与错误。
// 目录不存在或为空不视为错误（返回 0, nil）。
func (s *Server) seedPluginsFromDir(dir string) (int, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("读取插件目录失败：%w", err)
	}
	zips := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".zip") {
			continue
		}
		zips = append(zips, filepath.Join(dir, e.Name()))
	}
	// 排序保证同一批包的播种顺序稳定，便于日志比对与复现。
	sort.Strings(zips)
	added := 0
	for _, p := range zips {
		ok, err := s.seedOnePlugin(p)
		if err != nil {
			log.Printf("[WARN] 随包插件 %s 播种失败，已跳过：%v", filepath.Base(p), err)
			continue
		}
		if ok {
			added++
		}
	}
	return added, nil
}

// seedOnePlugin 处理单个 zip：校验 → 签发 → 落盘 → 入库。
// 返回 true 表示本次新增了一条发行记录；false 表示已存在同版本，跳过。
func (s *Server) seedOnePlugin(zipPath string) (bool, error) {
	fi, err := os.Stat(zipPath)
	if err != nil {
		return false, fmt.Errorf("读取插件包失败：%w", err)
	}
	if fi.Size() <= 0 || fi.Size() > maxPluginZipBytes {
		return false, fmt.Errorf("插件包大小非法（%d 字节，上限 %d）", fi.Size(), int64(maxPluginZipBytes))
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		return false, fmt.Errorf("读取插件包失败：%w", err)
	}
	// 包内根目录 manifest.json 的原始字节就是签名对象，不能重新序列化。
	rawManifest, err := readRootManifest(zipBytes)
	if err != nil {
		return false, err
	}
	rel, err := parsePluginManifest(rawManifest)
	if err != nil {
		return false, err
	}
	rel.RequiredSKU = canonicalSKU(rel.RequiredSKU)

	sum := sha256.Sum256(zipBytes)
	rel.SHA256 = hex.EncodeToString(sum[:])
	rel.Size = int64(len(zipBytes))

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.ensureCloudFields()
	// 幂等：同名同版本已入库（无论是否被撤销）都不再覆盖。
	for _, existing := range s.store.PluginReleases[rel.Name] {
		if existing != nil && existing.Version == rel.Version {
			return false, nil
		}
	}
	// 依赖环检测：把新版本并入临时视图再检查，避免随包批次内部自环。
	candidate := map[string][]*PluginRelease{}
	for k, v := range s.store.PluginReleases {
		candidate[k] = v
	}
	candidate[rel.Name] = append(append([]*PluginRelease(nil), s.store.PluginReleases[rel.Name]...), rel)
	if err := checkDependencyCycles(candidate); err != nil {
		return false, err
	}

	rel.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(s.signer.Priv, rawManifest))
	rel.Kid = s.kid
	rel.Stable = true
	rel.Rollout = PluginRollout{}
	rel.PublishedAt = time.Now().Unix()
	rel.URL = "/api/cloud/plugin/download?name=" + rel.Name + "&version=" + rel.Version

	if err := writePluginFile(s.pluginZipPath(rel.Name, rel.Version), zipBytes, 0600); err != nil {
		return false, fmt.Errorf("保存插件包失败：%w", err)
	}
	if err := writePluginFile(s.pluginSigPath(rel.Name, rel.Version), []byte(rel.Signature+"\n"), 0644); err != nil {
		return false, fmt.Errorf("保存插件签名失败：%w", err)
	}
	// 同一插件只保留一个 stable：新播种的成为 stable，其余版本降级为灰度候选。
	for _, existing := range s.store.PluginReleases[rel.Name] {
		if existing != nil {
			existing.Stable = false
		}
	}
	s.store.PluginReleases[rel.Name] = append(s.store.PluginReleases[rel.Name], rel)
	// 同步旧版兼容视图（GET /api/plugins/list）。
	s.store.Plugins[rel.Name] = &PluginPackage{
		Name: rel.Name, Version: rel.Version, SKU: rel.RequiredSKU,
		SHA256: rel.SHA256, URL: rel.URL,
	}
	s.store.audit("plugin.seed", rel.Name+"@"+rel.Version,
		fmt.Sprintf("启动期随包上架：sku=%s sha256=%s", rel.RequiredSKU, rel.SHA256))
	s.store.save()
	log.Printf("[OK] 随包插件已上架：%s@%s（sku=%s, %d 字节）", rel.Name, rel.Version, rel.RequiredSKU, rel.Size)
	return true, nil
}

// readRootManifest 取 zip 根目录 manifest.json 的原始字节（跳过 ./ 前缀与目录项）。
func readRootManifest(zipBytes []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("插件包不是合法 zip 文件：%w", err)
	}
	for _, f := range zr.File {
		if strings.TrimPrefix(f.Name, "./") != "manifest.json" || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("读取包内 manifest.json 失败：%w", err)
		}
		b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("读取包内 manifest.json 失败：%w", err)
		}
		return b, nil
	}
	return nil, fmt.Errorf("插件包缺少根目录 manifest.json")
}
