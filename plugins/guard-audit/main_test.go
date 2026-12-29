package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAuditHit(t *testing.T) {
	resp := handleRequest(Request{Op: "audit", Content: "教你如何赌博稳赚"})
	if resp.Pass {
		t.Fatal("命中敏感词应拦截")
	}
	if resp.RiskLevel != "high" {
		t.Errorf("赌博为高危词，期望 high，实际 %s", resp.RiskLevel)
	}
	found := false
	for _, h := range resp.Hits {
		if h == "赌博" {
			found = true
		}
	}
	if !found {
		t.Errorf("hits 应包含 赌博，实际 %v", resp.Hits)
	}
}

func TestAuditNoHit(t *testing.T) {
	resp := handleRequest(Request{Op: "audit", Content: "今天天气很好，适合出门散步"})
	if !resp.Pass {
		t.Fatal("无敏感词应放行")
	}
	if resp.RiskLevel != "low" {
		t.Errorf("期望 low，实际 %s", resp.RiskLevel)
	}
	if len(resp.Hits) != 0 {
		t.Errorf("不应命中任何词，实际 %v", resp.Hits)
	}
}

func TestAuditEmpty(t *testing.T) {
	resp := handleRequest(Request{Op: "audit", Content: ""})
	if !resp.Pass || resp.RiskLevel != "low" || len(resp.Hits) != 0 {
		t.Errorf("空内容应放行且无命中：%+v", resp)
	}
}

func TestAuditMultipleHits(t *testing.T) {
	resp := handleRequest(Request{Op: "audit", Content: "赌博、诈骗、毒品都涉及"})
	if resp.Pass {
		t.Fatal("多关键词命中应拦截")
	}
	if resp.RiskLevel != "high" {
		t.Errorf("多词命中期望 high，实际 %s", resp.RiskLevel)
	}
	if len(resp.Hits) < 2 {
		t.Errorf("期望至少 2 个命中，实际 %v", resp.Hits)
	}
}

func TestAuditResponseHook(t *testing.T) {
	a := handleRequest(Request{Op: "audit", Content: "这里有暴力内容"})
	b := handleRequest(Request{Op: "hook.response", Content: "这里有暴力内容"})
	if a.Pass != b.Pass || a.RiskLevel != b.RiskLevel || len(a.Hits) != len(b.Hits) {
		t.Errorf("hook.response 应与 audit 检测结果一致：%+v vs %+v", a, b)
	}
}

func TestConfigurableWords(t *testing.T) {
	t.Setenv("PRISM_GUARD_WORDS", "暗号,黑话")
	resp := handleRequest(Request{Op: "audit", Content: "请使用暗号联络"})
	if resp.Pass {
		t.Fatal("自定义词应命中")
	}
	found := false
	for _, h := range resp.Hits {
		if h == "暗号" {
			found = true
		}
	}
	if !found {
		t.Errorf("hits 应包含自定义词 暗号，实际 %v", resp.Hits)
	}
}

func TestProcessLine(t *testing.T) {
	in := strings.NewReader("{\"op\":\"audit\",\"content\":\"今天很好\"}\n")
	var out strings.Builder
	process(in, &out)
	var resp Response
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Pass || resp.RiskLevel != "low" {
		t.Errorf("审计响应异常：%+v", resp)
	}
}
