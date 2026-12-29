// Command prism-pack 是 PrismHub 的插件签名打包命令行工具。
//
// 法务边界：PrismHub 核心以 AGPL 开源免费提供，商业插件必须签名分发，
// 由网关验签通过后才加载。签名是插件能够收费、上架授权中心的前提。
// 本工具只依赖 Go 标准库与本地 plugin-sdk，不引入任何外部包。
package main

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	pluginsdk "github.com/prismhub/plugin-sdk"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		fail(fmt.Errorf("缺少子命令"))
	}
	switch os.Args[1] {
	case "keygen":
		runKeygen(os.Args[2:])
	case "pack":
		runPack(os.Args[2:])
	case "verify":
		runVerify(os.Args[2:])
	case "info":
		runInfo(os.Args[2:])
	case "help", "-h", "--help":
		usage()
	default:
		fail(fmt.Errorf("未知子命令 %q，可用：keygen、pack、verify、info", os.Args[1]))
	}
}

// usage 打印中文用法说明。
func usage() {
	fmt.Fprintln(os.Stderr, `prism-pack - PrismHub 插件签名打包工具

用法：
  prism-pack keygen -kid k1 -priv priv.key -pub pub.key
  prism-pack pack -dir ./my-plugin -manifest ./my-plugin/manifest.json -key priv.key -out ./dist/my-plugin.zip
  prism-pack verify -zip ./dist/my-plugin.zip -manifest ./my-plugin/manifest.json -sig ./dist/my-plugin.zip.sig -pub pub.key [-sha ./dist/my-plugin.zip.sha256]
  prism-pack info -zip ./dist/my-plugin.zip`)
}

// fail 以中文报错并以退出码 1 结束进程。
func fail(err error) {
	fmt.Fprintln(os.Stderr, "错误：", err)
	os.Exit(1)
}

// ---------------------------------------------------------------- keygen ---

func runKeygen(args []string) {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	kid := flags.String("kid", "k1", "密钥 ID，标识签名密钥版本")
	priv := flags.String("priv", "priv.key", "私钥输出路径（base64 文本，权限 0600）")
	pub := flags.String("pub", "pub.key", "公钥输出路径（base64 文本，权限 0644）")
	if err := flags.Parse(args); err != nil {
		fail(err)
	}
	if err := keygen(*kid, *priv, *pub); err != nil {
		fail(err)
	}
	fmt.Printf("密钥生成成功：kid=%s，私钥=%s（0600），公钥=%s（0644）\n", strings.TrimSpace(*kid), *priv, *pub)
}

// keygen 生成 Ed25519 密钥对。私钥以 base64 写入 0600 文件，公钥写入 0644 文件。
// 同时写出 <路径>.kid 旁路文件，便于 pack 回显签名 kid。
func keygen(kid, privPath, pubPath string) error {
	kid = strings.TrimSpace(kid)
	if kid == "" {
		return fmt.Errorf("kid 不能为空")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("生成 Ed25519 密钥对失败：%w", err)
	}
	if err := writeBase64File(privPath, priv, 0600); err != nil {
		return err
	}
	if err := writeBase64File(pubPath, pub, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(privPath+".kid", []byte(kid+"\n"), 0600); err != nil {
		return fmt.Errorf("写入私钥 kid 文件失败：%w", err)
	}
	if err := os.WriteFile(pubPath+".kid", []byte(kid+"\n"), 0644); err != nil {
		return fmt.Errorf("写入公钥 kid 文件失败：%w", err)
	}
	return nil
}

// writeBase64File 将原始字节以 base64 文本写入文件，并强制设置权限。
// os.WriteFile 不会修改已存在文件的权限，因此显式调用 Chmod。
func writeBase64File(path string, data []byte, perm os.FileMode) error {
	encoded := []byte(base64.StdEncoding.EncodeToString(data) + "\n")
	if err := os.WriteFile(path, encoded, perm); err != nil {
		return fmt.Errorf("写入文件 %s 失败：%w", path, err)
	}
	if err := os.Chmod(path, perm); err != nil {
		return fmt.Errorf("设置文件 %s 权限失败：%w", path, err)
	}
	return nil
}

// readBase64File 读取 base64 文本并解码；wantLen > 0 时校验解码后长度。
func readBase64File(path string, wantLen int) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件 %s 失败：%w", path, err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("文件 %s 不是合法的 base64 文本：%w", path, err)
	}
	if wantLen > 0 && len(raw) != wantLen {
		return nil, fmt.Errorf("文件 %s 解码后长度非法：期望 %d 字节，实际 %d 字节", path, wantLen, len(raw))
	}
	return raw, nil
}

// ------------------------------------------------------------------ pack ---

type packConfig struct {
	Dir      string // 插件源码目录
	Manifest string // manifest.json 路径
	Key      string // 私钥文件（base64）
	Out      string // 输出 zip 路径
	KID      string // 显式 kid，为空时读取 <Key>.kid
}

type packResult struct {
	Manifest *pluginsdk.Manifest
	ZipPath  string
	Size     int64
	SHA256   string
	KID      string
}

func runPack(args []string) {
	flags := flag.NewFlagSet("pack", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dir := flags.String("dir", "", "插件源码目录")
	manifest := flags.String("manifest", "", "manifest.json 路径（默认 <dir>/manifest.json）")
	key := flags.String("key", "priv.key", "私钥文件（base64 文本）")
	out := flags.String("out", "plugin.zip", "输出 zip 路径")
	kid := flags.String("kid", "", "签名 kid（可选，默认读取 <key>.kid）")
	if err := flags.Parse(args); err != nil {
		fail(err)
	}
	if strings.TrimSpace(*dir) == "" {
		fail(fmt.Errorf("请用 -dir 指定插件目录"))
	}
	mPath := strings.TrimSpace(*manifest)
	if mPath == "" {
		mPath = filepath.Join(*dir, "manifest.json")
	}
	if strings.TrimSpace(*key) == "" || strings.TrimSpace(*out) == "" {
		fail(fmt.Errorf("-key 与 -out 不能为空"))
	}
	res, err := pack(packConfig{Dir: *dir, Manifest: mPath, Key: *key, Out: *out, KID: *kid})
	if err != nil {
		fail(err)
	}
	sku := res.Manifest.RequiredSKU
	if sku == "" {
		sku = "免费插件（无 SKU 门控）"
	}
	fmt.Printf("打包完成：\n  插件名：%s\n  版本：%s\n  SKU：%s\n  签名 kid：%s\n  包大小：%d 字节\n  SHA256：%s\n  输出包：%s\n  签名文件：%s\n  校验文件：%s\n",
		res.Manifest.Name, res.Manifest.Version, sku, res.KID, res.Size, res.SHA256,
		res.ZipPath, res.ZipPath+".sig", res.ZipPath+".sha256")
}

// pack 校验 manifest、打包 zip、计算包 SHA256、签名 manifest 原始字节并写出旁路文件。
func pack(cfg packConfig) (*packResult, error) {
	// 1. 读取 manifest 原始字节，并用 SDK 做必填项/权限/版本/SKU 校验。
	rawManifest, err := os.ReadFile(cfg.Manifest)
	if err != nil {
		return nil, fmt.Errorf("读取 manifest 失败：%w", err)
	}
	m, err := pluginsdk.LoadManifest(cfg.Manifest)
	if err != nil {
		return nil, err
	}
	if err := pluginsdk.Validate(m); err != nil {
		return nil, fmt.Errorf("manifest 校验失败：%w", err)
	}

	// 2. 打包为 zip。
	if err := zipPluginDir(cfg.Dir, cfg.Out, cfg.Manifest, rawManifest); err != nil {
		return nil, err
	}

	// 3. 计算 zip 文件 SHA256。
	sum, size, err := sha256File(cfg.Out)
	if err != nil {
		return nil, err
	}

	// 4. 对 manifest 原始字节签名，签名写为 base64 文本。
	privRaw, err := readBase64File(cfg.Key, ed25519.PrivateKeySize)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(ed25519.PrivateKey(privRaw), rawManifest)
	if err := os.WriteFile(cfg.Out+".sig", []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0644); err != nil {
		return nil, fmt.Errorf("写入签名文件失败：%w", err)
	}

	// 5. 写出校验值文件：<sha256>  <文件名>。
	shaLine := sum + "  " + filepath.Base(cfg.Out) + "\n"
	if err := os.WriteFile(cfg.Out+".sha256", []byte(shaLine), 0644); err != nil {
		return nil, fmt.Errorf("写入校验值文件失败：%w", err)
	}

	return &packResult{
		Manifest: m,
		ZipPath:  cfg.Out,
		Size:     size,
		SHA256:   sum,
		KID:      resolveKID(cfg.Key, cfg.KID),
	}, nil
}

// resolveKID 优先使用显式 kid，否则读取 <key>.kid 旁路文件。
func resolveKID(keyPath, explicit string) string {
	if k := strings.TrimSpace(explicit); k != "" {
		return k
	}
	if b, err := os.ReadFile(keyPath + ".kid"); err == nil {
		if k := strings.TrimSpace(string(b)); k != "" {
			return k
		}
	}
	return "未指定"
}

// zipItem 表示一个待写入 zip 的文件条目。
type zipItem struct {
	Name string // zip 内正斜杠相对路径
	Src  string // 来源文件（Data 为空时使用）
	Data []byte // 直接写入的内容（如 manifest）
}

// zipPluginDir 将插件目录打成 zip：保持相对路径，排除 .git、*.sig 以及输出文件自身。
// 同时保证包根存在 manifest.json，且其字节与被签名的 manifest 完全一致。
func zipPluginDir(srcDir, outPath, manifestPath string, rawManifest []byte) error {
	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return fmt.Errorf("解析插件目录失败：%w", err)
	}
	fi, err := os.Stat(srcAbs)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("插件目录不存在或不是目录：%s", srcDir)
	}
	outAbs, err := filepath.Abs(outPath)
	if err != nil {
		return fmt.Errorf("解析输出路径失败：%w", err)
	}
	skipAbs := map[string]bool{
		filepath.Clean(outAbs):             true,
		filepath.Clean(outAbs + ".sig"):    true,
		filepath.Clean(outAbs + ".sha256"): true,
	}

	items := make([]zipItem, 0)
	err = filepath.WalkDir(srcAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if skipAbs[filepath.Clean(p)] {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".sig") {
			return nil
		}
		rel, err := filepath.Rel(srcAbs, p)
		if err != nil {
			return err
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil
		}
		items = append(items, zipItem{Name: filepath.ToSlash(rel), Src: p})
		return nil
	})
	if err != nil {
		return fmt.Errorf("遍历插件目录失败：%w", err)
	}

	// 强制包根 manifest.json 与签名对象逐字节一致。
	found := false
	for i := range items {
		if strings.EqualFold(items[i].Name, "manifest.json") {
			items[i].Data = rawManifest
			items[i].Src = ""
			found = true
		}
	}
	if !found {
		items = append(items, zipItem{Name: "manifest.json", Data: rawManifest})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	if err := os.MkdirAll(filepath.Dir(outAbs), 0755); err != nil {
		return fmt.Errorf("创建输出目录失败：%w", err)
	}
	f, err := os.Create(outAbs)
	if err != nil {
		return fmt.Errorf("创建插件包失败：%w", err)
	}
	zw := zip.NewWriter(f)
	for _, it := range items {
		h := &zip.FileHeader{Name: it.Name, Method: zip.Deflate}
		h.SetMode(0644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			f.Close()
			return fmt.Errorf("写入 zip 条目 %s 失败：%w", it.Name, err)
		}
		if it.Data != nil {
			if _, err := w.Write(it.Data); err != nil {
				f.Close()
				return fmt.Errorf("写入 zip 条目 %s 失败：%w", it.Name, err)
			}
			continue
		}
		src, err := os.Open(it.Src)
		if err != nil {
			f.Close()
			return fmt.Errorf("打开源文件 %s 失败：%w", it.Src, err)
		}
		_, copyErr := io.Copy(w, src)
		src.Close()
		if copyErr != nil {
			f.Close()
			return fmt.Errorf("压缩文件 %s 失败：%w", it.Src, copyErr)
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return fmt.Errorf("结束 zip 写入失败：%w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭插件包失败：%w", err)
	}
	return nil
}

// sha256File 计算文件 SHA256（十六进制）与字节数。
func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("打开文件 %s 计算校验值失败：%w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("读取文件 %s 计算校验值失败：%w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ---------------------------------------------------------------- verify ---

type verifyConfig struct {
	Zip      string
	Manifest string
	Sig      string
	Pub      string
	SHA      string // 为空则只验签名，不校验包哈希
}

func runVerify(args []string) {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	zipPath := flags.String("zip", "", "插件包 zip 路径")
	manifest := flags.String("manifest", "", "manifest.json 路径")
	sig := flags.String("sig", "", "签名文件路径（默认 <zip>.sig）")
	pub := flags.String("pub", "", "公钥文件路径（base64 文本）")
	sha := flags.String("sha", "", "校验值文件路径（可选，提供后校验 zip SHA256）")
	if err := flags.Parse(args); err != nil {
		fail(err)
	}
	if strings.TrimSpace(*zipPath) == "" || strings.TrimSpace(*manifest) == "" || strings.TrimSpace(*pub) == "" {
		fail(fmt.Errorf("-zip、-manifest、-pub 都不能为空"))
	}
	sigPath := strings.TrimSpace(*sig)
	if sigPath == "" {
		sigPath = *zipPath + ".sig"
	}
	m, err := verify(verifyConfig{Zip: *zipPath, Manifest: *manifest, Sig: sigPath, Pub: *pub, SHA: *sha})
	if err != nil {
		fail(err)
	}
	sku := m.RequiredSKU
	if sku == "" {
		sku = "免费插件"
	}
	fmt.Printf("验证通过：manifest 签名有效，插件=%s，版本=%s，SKU=%s", m.Name, m.Version, sku)
	if strings.TrimSpace(*sha) != "" {
		fmt.Print("，zip 校验值一致")
	}
	fmt.Println()
}

// verify 先用 SDK 验证 manifest 签名，再按需校验 zip 的 SHA256。
func verify(cfg verifyConfig) (*pluginsdk.Manifest, error) {
	if _, err := os.Stat(cfg.Zip); err != nil {
		return nil, fmt.Errorf("插件包不存在：%s", cfg.Zip)
	}
	pubRaw, err := readBase64File(cfg.Pub, ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	sigRaw, err := readBase64File(cfg.Sig, ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}

	// SDK 的 VerifySignature 读取原始签名字节；本工具签名文件为 base64 文本，
	// 因此解码后写入临时文件再调用 SDK，保持签名对象与验签对象一致。
	tmp, err := os.CreateTemp("", "prism-pack-sig-*.bin")
	if err != nil {
		return nil, fmt.Errorf("创建临时签名文件失败：%w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(sigRaw); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("写入临时签名文件失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("关闭临时签名文件失败：%w", err)
	}
	if err := pluginsdk.VerifySignature(cfg.Manifest, tmpName, ed25519.PublicKey(pubRaw)); err != nil {
		if strings.Contains(err.Error(), "签名不匹配") {
			return nil, err
		}
		return nil, fmt.Errorf("签名验证失败：%v", err)
	}

	if strings.TrimSpace(cfg.SHA) != "" {
		expected, err := expectedSHA(cfg.SHA, cfg.Zip)
		if err != nil {
			return nil, err
		}
		actual, _, err := sha256File(cfg.Zip)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(expected, actual) {
			return nil, fmt.Errorf("校验值不一致：插件包 %s 的 SHA256 为 %s，校验文件要求 %s",
				filepath.Base(cfg.Zip), actual, expected)
		}
	}

	m, err := pluginsdk.LoadManifest(cfg.Manifest)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// expectedSHA 从校验值文件读取期望的 SHA256，并核对记录的文件名。
func expectedSHA(shaPath, zipPath string) (string, error) {
	b, err := os.ReadFile(shaPath)
	if err != nil {
		return "", fmt.Errorf("读取校验值文件失败：%w", err)
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return "", fmt.Errorf("校验值不一致：校验文件 %s 为空", shaPath)
	}
	hash := strings.TrimPrefix(fields[0], "sha256:")
	if len(hash) != 64 {
		return "", fmt.Errorf("校验值不一致：校验文件 %s 中的 SHA256 格式非法", shaPath)
	}
	if len(fields) >= 2 && !strings.EqualFold(fields[1], filepath.Base(zipPath)) {
		return "", fmt.Errorf("校验值不一致：校验文件记录的文件名为 %s，实际为 %s", fields[1], filepath.Base(zipPath))
	}
	return strings.ToLower(hash), nil
}

// ------------------------------------------------------------------- info ---

type zipEntryInfo struct {
	Name string
	Size uint64
}

func runInfo(args []string) {
	flags := flag.NewFlagSet("info", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	zipPath := flags.String("zip", "", "插件包 zip 路径")
	if err := flags.Parse(args); err != nil {
		fail(err)
	}
	if strings.TrimSpace(*zipPath) == "" {
		fail(fmt.Errorf("请用 -zip 指定插件包"))
	}
	entries, err := listZipFiles(*zipPath)
	if err != nil {
		fail(err)
	}
	fmt.Printf("插件包：%s\n文件数量：%d\n", *zipPath, len(entries))
	for _, e := range entries {
		fmt.Printf("  %s\t%d 字节\n", e.Name, e.Size)
	}
}

// listZipFiles 列出 zip 内的文件清单与未压缩大小。
func listZipFiles(zipPath string) ([]zipEntryInfo, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打开插件包失败：%w", err)
	}
	defer r.Close()
	entries := make([]zipEntryInfo, 0, len(r.File))
	for _, f := range r.File {
		entries = append(entries, zipEntryInfo{Name: f.Name, Size: f.UncompressedSize64})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}
