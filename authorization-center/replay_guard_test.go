package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReplayGuardBasics 验证 nonce+ts 防重放核心语义（CLOUD-BRIDGE §2.1）。
func TestReplayGuardBasics(t *testing.T) {
	g := NewReplayGuard()
	now := time.Unix(1797850000, 0)

	// 通过：合法请求登记
	if err := g.Check("inst-1", "n1", now.Unix(), now); err != nil {
		t.Fatalf("首次请求应放行: %v", err)
	}
	// 重放：同 (install_id, nonce) 再来 → 拒绝
	if err := g.Check("inst-1", "n1", now.Unix(), now); err == nil || !strings.Contains(err.Error(), "40901") {
		t.Fatalf("重放应 40901: %v", err)
	}
	// 不同 install_id 用同一 nonce：不冲突（去重 key 含 install_id）
	if err := g.Check("inst-2", "n1", now.Unix(), now); err != nil {
		t.Fatalf("不同 install_id 应放行: %v", err)
	}
	// 缺 nonce / 缺 ts
	if err := g.Check("inst-1", "", now.Unix(), now); err == nil {
		t.Fatal("缺 nonce 应拒绝")
	}
	if err := g.Check("inst-1", "n2", 0, now); err == nil {
		t.Fatal("缺 ts 应拒绝")
	}
	// 时钟偏差 ±300s 内放行，超过拒绝
	if err := g.Check("inst-1", "n3", now.Unix()-299, now); err != nil {
		t.Fatalf("±300s 内应放行: %v", err)
	}
	if err := g.Check("inst-1", "n4", now.Unix()-301, now); err == nil {
		t.Fatal("偏差 >300s 应拒绝")
	}
	if err := g.Check("inst-1", "n5", now.Unix()+301, now); err == nil {
		t.Fatal("未来时间偏差过大应拒绝")
	}
}

// TestActivateReplayRejected 端到端：激活请求重放返回 40901；heartbeat 同理。
func TestActivateReplayRejected(t *testing.T) {
	e := newTestEnv(t)
	adminTok := e.adminToken()
	lic := dataOf(t, e.doToken("POST", "/api/license/issue", map[string]any{
		"customer": "czm9919", "sku": "pro_bundle",
		"plugins": []string{"advanced-channel"}, "days": 365,
	}, adminTok))
	licID, _ := lic["lic_id"].(string)
	if licID == "" {
		licID, _ = lic["id"].(string)
	}
	body := func(nonce string) map[string]any {
		return map[string]any{
			"lic_id": licID, "machine_id": "sha256:m-1",
			"install_id": "inst-9", "nonce": nonce, "ts": time.Now().Unix(),
		}
	}
	first := dataOf(t, e.doToken("POST", "/api/license/activate", body("one-shot-nonce"), ""))
	if first["active"] != true {
		t.Fatalf("首次激活应成功: %v", first)
	}
	// 同 nonce 重放 → 409 + 40901
	st, resp := e.doCodeToken("POST", "/api/license/activate", body("one-shot-nonce"), "")
	if st != 409 || !strings.Contains(resp["message"].(string), "40901") {
		t.Fatalf("重放应 409/40901: %d %v", st, resp["message"])
	}
	// 换新 nonce 可继续（如换机器码绑定）
	dataOf(t, e.doToken("POST", "/api/license/heartbeat", body("hb-nonce-1"), ""))
	st2, resp2 := e.doCodeToken("POST", "/api/license/heartbeat", body("hb-nonce-1"), "")
	if st2 != 409 || !strings.Contains(resp2["message"].(string), "40901") {
		t.Fatalf("心跳重放应 409/40901: %d %v", st2, resp2["message"])
	}
	// 时间偏差过大
	st3, resp3 := e.doCodeToken("POST", "/api/license/heartbeat", map[string]any{
		"lic_id": licID, "machine_id": "sha256:m-1",
		"install_id": "inst-9", "nonce": "hb-nonce-2", "ts": time.Now().Unix() - 9999,
	}, "")
	if st3 != 409 || !strings.Contains(resp3["message"].(string), "40901") {
		t.Fatalf("时间偏差应 409/40901: %d %v", st3, resp3["message"])
	}
}

// TestReplayGuardPersistsAcrossRestart 验证 P0-3：重启进程后窗口内 nonce 仍被去重。
func TestReplayGuardPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay_nonces.json")
	now := time.Now()
	g1 := NewPersistentReplayGuard(path)
	if err := g1.Check("inst-r", "nonce-r", now.Unix(), now); err != nil {
		t.Fatalf("首次登记失败: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("去重表未落盘: %v", err)
	}
	// 模拟进程重启：重新加载同一路径
	g2 := NewPersistentReplayGuard(path)
	if err := g2.Check("inst-r", "nonce-r", now.Unix(), now); err == nil || !strings.Contains(err.Error(), "40901") {
		t.Fatalf("重启后重放应拒绝 40901: %v", err)
	}
	if err := g2.Check("inst-r", "nonce-r-new", now.Unix(), now); err != nil {
		t.Fatalf("新 nonce 应放行: %v", err)
	}
}
