package gatewaycloud

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"golang.org/x/crypto/argon2"
)

// TestDecryptConfigEnvelopeRoundTrip 验证网关侧信封解密闭环（与授权中心同算法）。
func TestDecryptConfigEnvelopeRoundTrip(t *testing.T) {
	// 与授权中心 cloud_crypto_test.go 相同的信封结构（CONFIG-SYNC §2）
	pass := "user-config-passphrase"
	plain := []byte(`{"base_url":"https://gw.local","strategy":"latency"}`)
	// 用授权中心同款参数在本测试内构造信封：直接引用导出的加解密对照测试见
	// authorization-center/cloud_crypto_test.go；此处自建密文验证解密路径。
	salt := make([]byte, 16)
	for i := range salt {
		salt[i] = byte(i)
	}
	key := argon2.IDKey([]byte(pass), salt, 3, 64*1024, 4, 32)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	iv := make([]byte, 12)
	for i := range iv {
		iv[i] = byte(9 - i)
	}
	ct := gcm.Seal(nil, iv, plain, nil)
	sum := sha256.Sum256(ct)
	envelope := map[string]any{
		"v":   float64(1),
		"alg": "AES-256-GCM",
		"kdf": map[string]any{
			"name": "Argon2id", "salt": base64.StdEncoding.EncodeToString(salt),
			"m": float64(64 * 1024), "t": float64(3), "p": float64(4),
		},
		"iv":                 base64.StdEncoding.EncodeToString(iv),
		"ciphertext":         base64.StdEncoding.EncodeToString(ct),
		"cipher_fingerprint": "sha256:" + hex.EncodeToString(sum[:]),
	}
	got, err := DecryptConfigEnvelope(pass, envelope)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("解密失败: %v / %s", err, got)
	}
	if _, err := DecryptConfigEnvelope("wrong", envelope); err == nil {
		t.Fatal("错误口令应失败")
	}
	envelope["ciphertext"] = base64.StdEncoding.EncodeToString(append(ct, 0x01))
	if _, err := DecryptConfigEnvelope(pass, envelope); err == nil {
		t.Fatal("篡改密文应失败")
	}
}
