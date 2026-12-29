package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestConfigEnvelopeRoundTrip 验证信封加密/解密闭环与篡改拒绝（CONFIG-SYNC §2）。
func TestConfigEnvelopeRoundTrip(t *testing.T) {
	plain := []byte(`{"log_level":"info","rate_limit":{"qps":50}}`)
	fp := "sha256:deadbeef"
	env, err := encryptConfig("correct horse battery staple", plain, 12, fp)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	if env.Alg != "AES-256-GCM" || env.KDF.Name != "Argon2id" || env.V != 1 {
		t.Fatalf("信封方案字段错误: %+v", env)
	}
	if env.PlaintextFP != fp || env.Version != 12 {
		t.Fatalf("指纹/版本未写入信封: %v / %v", env.PlaintextFP, env.Version)
	}
	// 信封 JSON 里绝不能出现明文片段
	envJSON, _ := json.Marshal(env)
	if bytes.Contains(envJSON, []byte("log_level")) || bytes.Contains(envJSON, plain) {
		t.Fatal("信封 JSON 泄露明文")
	}
	// 正确口令解密
	got, err := decryptConfig("correct horse battery staple", env)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("解密失败: %v / %s", err, got)
	}
	// 错误口令
	if _, err := decryptConfig("wrong-password", env); err == nil {
		t.Fatal("错误口令应解密失败")
	}
	// 篡改密文一位：GCM 认证必须失败
	raw, _ := json.Marshal(env)
	var tampered ConfigEnvelope
	_ = json.Unmarshal(raw, &tampered)
	b := []byte(tampered.Ciphertext)
	if b[0] == 'A' {
		b[0] = 'B'
	} else {
		b[0] = 'A'
	}
	tampered.Ciphertext = string(b)
	if _, err := decryptConfig("correct horse battery staple", &tampered); err == nil {
		t.Fatal("篡改密文应解密失败")
	}
}

// TestCloudTemplateEnvelopeMode 端到端：管理员发布密文信封模板 → 匿名拉取只见密文 →
// 网关侧（同款算法）解密得到明文。
func TestCloudTemplateEnvelopeMode(t *testing.T) {
	e := newCloudEnv(t)
	adminTok := e.adminToken()
	pass := "user-config-passphrase"
	plain := []byte(`{"base_url":"https://gw.local","strategy":"latency"}`)
	env, err := encryptConfig(pass, plain, 3, "")
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	up := dataOf(t, e.doToken("POST", "/api/cloud/config/template", map[string]any{
		"name": "enc-baseline", "version": "v1",
		"envelope": env, "plaintext_fingerprint": "sha256:aa11",
	}, adminTok))
	if up["mode"] != "envelope" {
		t.Fatalf("应返回 envelope 模式: %v", up["mode"])
	}

	// 匿名拉取：返回信封；信封 JSON 中不得含明文
	got := dataOf(t, e.do("GET", "/api/cloud/config/template?name=enc-baseline", nil))
	envJSON, _ := json.Marshal(got)
	if strings.Contains(string(envJSON), "strategy") || strings.Contains(string(envJSON), "gw.local") {
		t.Fatal("下发接口泄露明文配置")
	}
	pulled := got["envelope"].(map[string]any)
	envBytes, _ := json.Marshal(pulled)
	var back ConfigEnvelope
	if err := json.Unmarshal(envBytes, &back); err != nil {
		t.Fatalf("信封反序列化失败: %v", err)
	}
	pt, err := decryptConfig(pass, &back)
	if err != nil || !bytes.Equal(pt, plain) {
		t.Fatalf("网关侧解密失败: %v / %s", err, pt)
	}
	if back.PlaintextFP != "sha256:aa11" {
		t.Fatalf("明文指纹未随信封下发: %v", back.PlaintextFP)
	}

	// 信封缺字段应 400
	if st, _ := e.doCodeToken("POST", "/api/cloud/config/template", map[string]any{
		"name": "bad", "envelope": map[string]any{"alg": "RSA"},
	}, adminTok); st != 400 {
		t.Fatalf("非法信封应 400, got %d", st)
	}
}
