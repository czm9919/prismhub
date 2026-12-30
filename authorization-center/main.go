// Command authcenter 是 PrismHub 授权中心服务的入口。
// 一个请求，多条路径：本服务只负责签发与授权状态，网关侧只持有公钥验签。
package main

import (
	"bufio"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/prismhub/license"
)

func main() {
	keyPath := flag.String("key", "priv.key", "Ed25519 私钥文件（base64），不存在时自动生成")
	kid := flag.String("kid", "k1", "密钥 ID，随授权 Payload 一同下发")
	addr := flag.String("addr", ":8080", "HTTP 监听地址")
	storePath := flag.String("store", "authcenter.json", "JSON 数据文件路径")
	seedPluginsDir := flag.String("seed-plugins", envOr("PRISMHUB_SEED_PLUGINS", ""), "随包插件目录（启动时幂等上架其中 *.zip；留空则不播种）")
	resetAdmin := flag.String("reset-admin", "", "离线重置指定管理员账号口令后退出（不启动 HTTP 服务）；执行前必须先停止使用同一数据文件的授权中心进程")
	corsOrigins := flag.String("cors-origins", envOr("PRISMHUB_CORS_ORIGINS", ""),
		"允许跨源的来源白名单（逗号分隔，如 https://console.example.com）。默认为空＝仅同源可用；\"*\" 会被忽略")
	strictSeed := flag.Bool("strict-seed", envOr("PRISMHUB_STRICT_SEED", "") == "1",
		"首次启动若未设置 PRISMHUB_ADMIN_PASSWORD 则拒绝启动（避免线上静默落下默认口令 admin123）")
	registerOpen := flag.Bool("register-open", envOr("PRISMHUB_REGISTER_OPEN", "1") != "0",
		"是否开放 /api/auth/register 自助注册；关掉后账号只能由管理员开通")
	maxAccounts := flag.Int("max-accounts", envInt("PRISMHUB_MAX_ACCOUNTS", defaultMaxAccounts),
		"账号总数上限（<=0 表示不限制）；账号表全量驻留内存，设上限可防止被脚本刷爆")
	flag.Parse()

	// 离线重置分支：只改数据文件并退出，不启动 HTTP 服务。
	// 新口令不通过命令行参数传递，优先读环境变量 PRISMHUB_RESET_PASSWORD，其次读标准输入首行，
	// 避免明文口令留在 shell 历史或进程列表中。
	if strings.TrimSpace(*resetAdmin) != "" {
		target := strings.TrimSpace(*resetAdmin)
		password := strings.TrimSpace(strings.TrimPrefix(os.Getenv("PRISMHUB_RESET_PASSWORD"), "\ufeff"))
		if password == "" {
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				log.Fatalf("离线重置失败：读取标准输入口令出错：%v", err)
			}
			password = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		}
		if password == "" {
			log.Fatalf("离线重置失败：未提供新口令，请设置环境变量 PRISMHUB_RESET_PASSWORD 或通过标准输入传入")
		}
		if err := resetAdminPassword(*storePath, target, password); err != nil {
			log.Fatalf("离线重置失败：%v", err)
		}
		log.Printf("已离线重置管理员 %q 的口令（数据文件 %s），该账号此前签发的 token 已全部失效；请重新启动授权中心", target, *storePath)
		return
	}

	signer, pub, err := loadOrCreateKey(*keyPath, *kid)
	if err != nil {
		log.Fatalf("密钥加载失败：%v", err)
	}
	st, err := NewStore(*storePath, WithStrictSeed(*strictSeed))
	if err != nil {
		log.Fatalf("数据加载失败：%v", err)
	}
	srv := NewServer(st, signer, pub)
	srv.SetCORSOrigins(*corsOrigins)
	srv.SetRegisterPolicy(*registerOpen, *maxAccounts)

	// 随包插件播种：只在启动时做一次，幂等（同名同版本已存在则跳过）。
	// 没有这一步，全新数据库的控制台插件页恒为空、安装恒 404。
	if dir := strings.TrimSpace(*seedPluginsDir); dir != "" {
		if n, err := srv.seedPluginsFromDir(dir); err != nil {
			log.Printf("[WARN] 随包插件播种失败（不影响启动）：%v", err)
		} else if n > 0 {
			log.Printf("随包插件播种完成：新增 %d 个发行版本（来源 %s）", n, dir)
		} else {
			log.Printf("随包插件目录 %s 无待上架版本（已全部存在）", dir)
		}
	}

	log.Printf("PrismHub 授权中心已就绪：一个请求，多条路径")
	log.Printf("监听地址 %s，密钥 ID %s，数据文件 %s", *addr, *kid, *storePath)
	log.Printf("公钥接口 GET /public-key，网关只需公钥即可离线验签")
	if err := http.ListenAndServe(*addr, srv.Handler()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("服务退出：%v", err)
	}
}

// envOr 返回环境变量值，未设置时用 fallback。
// 用于让容器只靠环境变量就能开启随包插件播种，无需改启动命令。
func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// envInt 读取整数环境变量，未设置或非法时用 fallback。
func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		log.Printf("[WARN] 环境变量 %s=%q 不是整数，改用默认值 %d", key, raw, fallback)
		return fallback
	}
	return n
}

// loadOrCreateKey 读取 base64 私钥；文件不存在时生成 Ed25519 密钥对并写入磁盘。
func loadOrCreateKey(path, kid string) (*license.Signer, ed25519.PublicKey, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, nil, fmt.Errorf("密钥 ID 不能为空")
	}
	if b, err := os.ReadFile(path); err == nil {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, nil, fmt.Errorf("私钥 base64 解码失败：%w", err)
		}
		if len(raw) != ed25519.PrivateKeySize {
			return nil, nil, fmt.Errorf("私钥长度无效：期望 %d 字节，实际 %d 字节", ed25519.PrivateKeySize, len(raw))
		}
		priv := ed25519.PrivateKey(raw)
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok {
			return nil, nil, fmt.Errorf("无法从私钥推导公钥")
		}
		return &license.Signer{KID: kid, Priv: priv}, pub, nil
	} else if !os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("读取私钥失败：%w", err)
	}

	signer, pub, err := license.GenerateKey(kid)
	if err != nil {
		return nil, nil, fmt.Errorf("生成密钥失败：%w", err)
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(signer.Priv)), 0600); err != nil {
		return nil, nil, fmt.Errorf("写入私钥失败：%w", err)
	}
	pubPath := filepath.Join(filepath.Dir(path), "pub.key")
	if err := os.WriteFile(pubPath, []byte(base64.StdEncoding.EncodeToString(pub)), 0644); err != nil {
		return nil, nil, fmt.Errorf("写入公钥失败：%w", err)
	}
	log.Printf("已生成新密钥：私钥 %s（仅授权中心可读），公钥 %s（可分发给网关）", path, pubPath)
	return signer, pub, nil
}
