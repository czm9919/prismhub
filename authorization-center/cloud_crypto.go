package main

// cloud_crypto.go —— 配置密文信封（CONFIG-SYNC.md §2 加密方案）
//
// 云端只存密文信封：口令与派生密钥只存在于用户设备/网关内存。
//   KDF:   Argon2id（m=64MiB, t=3, p=4, salt 16 字节随机）
//   AEAD:  AES-256-GCM，每次加密随机 12 字节 IV
// 信封字段与 CONFIG-SYNC.md §2 的 JSON 结构一一对应：
//   {v, alg, kdf:{name,salt,m,t,p}, iv, ciphertext, cipher_fingerprint, version}
// 明文指纹（ciphertext 对应的明文配置指纹）由调用方随信封上传，用于漂移比对；
// 云端不接触明文，无法自行计算。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// ConfigKDF 为信封内的 KDF 参数对象。CONFIG-SYNC.md §2 要求嵌套结构
// {"kdf":{"name","salt","m","t","p"}}，不能用点号扁平化 key。
type ConfigKDF struct {
	Name string `json:"name"`
	Salt string `json:"salt"` // base64
	M    uint32 `json:"m"`    // KiB
	T    uint32 `json:"t"`
	P    uint8  `json:"p"`
}

// ConfigEnvelope 为云端持久化的密文信封。字段与 CONFIG-SYNC.md §2 一致。
type ConfigEnvelope struct {
	V                 int       `json:"v"`
	Alg               string    `json:"alg"`
	KDF               ConfigKDF `json:"kdf"`
	IV                string    `json:"iv"` // base64，12 字节
	Ciphertext        string    `json:"ciphertext"`
	CipherFingerprint string    `json:"cipher_fingerprint"`
	PlaintextFP       string    `json:"plaintext_fingerprint"` // 明文指纹，可上传用于漂移比对
	Version           int64     `json:"version"`
}

// kdfParams 与文档约定的默认参数；kdf.salt 每次发布随机。
const (
	argon2M      = 64 * 1024 // 64MiB，单位 KiB
	argon2T      = 3
	argon2P      = 4
	kdfSaltLen   = 16
	aeadNonceLen = 12
)

// encryptConfig 用口令加密明文配置 JSON，返回信封。
// plaintextFingerprint 为明文配置指纹（"sha256:..."，由调用方用 gateway-cloud
// 同款算法计算）；云端原样保存用于漂移比对，不接触明文。
func encryptConfig(passphrase string, plaintext []byte, version int64, plaintextFingerprint string) (*ConfigEnvelope, error) {
	if passphrase == "" {
		return nil, errors.New("配置口令不能为空")
	}
	salt := make([]byte, kdfSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("生成 KDF 盐失败: %w", err)
	}
	key := argon2.IDKey([]byte(passphrase), salt, argon2T, argon2M, argon2P, 32)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	iv := make([]byte, aeadNonceLen)
	if _, err := rand.Read(iv); err != nil {
		return nil, fmt.Errorf("生成 IV 失败: %w", err)
	}
	ct := gcm.Seal(nil, iv, plaintext, nil)

	return &ConfigEnvelope{
		V:   1,
		Alg: "AES-256-GCM",
		KDF: ConfigKDF{
			Name: "Argon2id",
			Salt: base64.StdEncoding.EncodeToString(salt),
			M:    argon2M,
			T:    argon2T,
			P:    argon2P,
		},
		IV:                base64.StdEncoding.EncodeToString(iv),
		Ciphertext:        base64.StdEncoding.EncodeToString(ct),
		PlaintextFP:       plaintextFingerprint,
		Version:           version,
		CipherFingerprint: fingerprintBytes(ct),
	}, nil
}

// decryptConfig 用口令解密信封，返回明文配置 JSON。
// 与 CONFIG-SYNC.md §3 的网关侧验签解密流程对应；任何字段被篡改（GCM 认证失败）即报错。
func decryptConfig(passphrase string, env *ConfigEnvelope) ([]byte, error) {
	if env == nil {
		return nil, errors.New("信封为空")
	}
	if env.Alg != "AES-256-GCM" || env.KDF.Name != "Argon2id" || env.V != 1 {
		return nil, fmt.Errorf("不支持的加密方案: v=%d alg=%s kdf=%s", env.V, env.Alg, env.KDF.Name)
	}
	salt, err := base64.StdEncoding.DecodeString(env.KDF.Salt)
	if err != nil || len(salt) < 8 {
		return nil, errors.New("KDF 盐非法")
	}
	iv, err := base64.StdEncoding.DecodeString(env.IV)
	if err != nil || len(iv) != aeadNonceLen {
		return nil, errors.New("IV 非法")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ct) == 0 {
		return nil, errors.New("密文非法")
	}
	key := argon2.IDKey([]byte(passphrase), salt, env.KDF.T, env.KDF.M, env.KDF.P, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	// 完整性双检：密文字节与保存的 cipher_fingerprint 一致。
	if env.CipherFingerprint != "" && fingerprintBytes(ct) != env.CipherFingerprint {
		return nil, errors.New("密文指纹不一致，信封可能被篡改")
	}
	pt, err := gcm.Open(nil, iv, ct, nil)
	if err != nil {
		return nil, errors.New("解密失败：口令错误或密文被篡改")
	}
	return pt, nil
}

// fingerprintBytes 计算 "sha256:" + hex(SHA256(b))，与 gateway-cloud.Fingerprint
// 风格一致（此处输入为密文字节，直接哈希）。
func fingerprintBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
