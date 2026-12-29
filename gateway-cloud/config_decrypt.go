package gatewaycloud

// config_decrypt.go —— 网关侧配置密文信封解密（CONFIG-SYNC.md §2/§3）
//
// 口令与派生密钥只存在于网关内存；云端只存密文信封。信封结构与授权中心
// cloud_crypto.go 保持同一算法：Argon2id(m=64MiB,t=3,p=4) + AES-256-GCM。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// DecryptConfigEnvelope 用配置口令解密云端下发的密文信封，返回明文配置 JSON。
// envelope 为 CONFIG-SYNC.md §2 结构（key 为 snake_case）。
func DecryptConfigEnvelope(passphrase string, envelope map[string]any) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("配置口令不能为空")
	}
	if v, _ := envelope["v"].(float64); v != 1 {
		return nil, fmt.Errorf("不支持的信封版本: %v", envelope["v"])
	}
	if alg, _ := envelope["alg"].(string); alg != "AES-256-GCM" {
		return nil, fmt.Errorf("不支持的加密方案: %v", envelope["alg"])
	}
	kdf, ok := envelope["kdf"].(map[string]any)
	if !ok {
		return nil, errors.New("信封缺少 kdf 参数")
	}
	name, _ := kdf["name"].(string)
	if name != "Argon2id" {
		return nil, fmt.Errorf("不支持的 KDF: %v", name)
	}
	saltB64, _ := kdf["salt"].(string)
	m := uint32(numField(kdf, "m", 64*1024))
	t := uint32(numField(kdf, "t", 3))
	p := uint8(numField(kdf, "p", 4))
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil || len(salt) < 8 {
		return nil, errors.New("KDF 盐非法")
	}
	ivB64, _ := envelope["iv"].(string)
	iv, err := base64.StdEncoding.DecodeString(ivB64)
	if err != nil || len(iv) != 12 {
		return nil, errors.New("IV 非法")
	}
	ctB64, _ := envelope["ciphertext"].(string)
	ct, err := base64.StdEncoding.DecodeString(ctB64)
	if err != nil || len(ct) == 0 {
		return nil, errors.New("密文非法")
	}
	key := argon2IDKey([]byte(passphrase), salt, t, m, p)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	// 密文指纹双检（可选字段）
	if fp, _ := envelope["cipher_fingerprint"].(string); fp != "" {
		if fingerprintOfBytes(ct) != fp {
			return nil, errors.New("密文指纹不一致，信封可能被篡改")
		}
	}
	pt, err := gcm.Open(nil, iv, ct, nil)
	if err != nil {
		return nil, errors.New("解密失败：口令错误或密文被篡改")
	}
	return pt, nil
}

func numField(m map[string]any, key string, def float64) float64 {
	if v, ok := m[key].(float64); ok && v > 0 {
		return v
	}
	return def
}

// argon2IDKey 与 fingerprintOfBytes 为小包装：argon2/fingerprintBytes 的本地别名，
// 避免直接暴露 x/crypto 到包外。
func argon2IDKey(password, salt []byte, t, m uint32, p uint8) []byte {
	return argon2.IDKey(password, salt, t, m, p, 32)
}

func fingerprintOfBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
