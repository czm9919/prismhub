package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestListChannels(t *testing.T) {
	resp := handleRequest(Request{Op: "list_channels"})
	if resp.Error != "" {
		t.Fatalf("列渠道不应报错：%s", resp.Error)
	}
	if len(resp.Channels) != 3 {
		t.Fatalf("期望 3 个渠道，实际 %d", len(resp.Channels))
	}
	want := []string{"private-deploy", "rare-upstream", "custom-protocol"}
	for i, id := range want {
		if resp.Channels[i].ID != id {
			t.Errorf("第 %d 个渠道 ID 期望 %s，实际 %s", i, id, resp.Channels[i].ID)
		}
		if !resp.Channels[i].Enabled {
			t.Errorf("渠道 %s 应为启用状态", id)
		}
	}
}

func TestSelectChannel(t *testing.T) {
	cases := []struct{ model, wantID string }{
		{"private-llama-3", "private-deploy"},
		{"local-qwen", "private-deploy"},
		{"rare-tinyllama", "rare-upstream"},
		{"cold-model-x", "rare-upstream"},
		{"gpt-4o", "custom-protocol"},
	}
	for _, tc := range cases {
		resp := handleRequest(Request{Op: "invoke", Model: tc.model})
		if resp.Error != "" || resp.Channel == nil {
			t.Fatalf("invoke %s 失败：%s", tc.model, resp.Error)
		}
		if resp.Channel.ID != tc.wantID {
			t.Errorf("模型 %s 期望渠道 %s，实际 %s", tc.model, tc.wantID, resp.Channel.ID)
		}
		if !resp.Invoked {
			t.Errorf("模型 %s 应标记为已调用", tc.model)
		}
	}
}

func TestUnknownOp(t *testing.T) {
	resp := handleRequest(Request{Op: "not_exist"})
	if resp.Error == "" {
		t.Fatal("未知 op 应返回错误")
	}
	if !strings.Contains(resp.Error, "未知操作") {
		t.Errorf("错误信息应包含“未知操作”，实际：%s", resp.Error)
	}
	if resp.Channels != nil || resp.Channel != nil {
		t.Error("未知 op 不应返回渠道数据")
	}
}

func TestProcessLine(t *testing.T) {
	in := strings.NewReader("{\"op\":\"list_channels\"}\n\n{\"op\":\"invoke\",\"model\":\"rare-x\"}\n")
	var out strings.Builder
	process(in, &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("期望 2 行响应，实际 %d：%q", len(lines), out.String())
	}
	var r1, r2 Response
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatal(err)
	}
	if len(r1.Channels) != 3 {
		t.Error("第一行应含 3 个渠道")
	}
	if r2.Channel == nil || r2.Channel.ID != "rare-upstream" {
		t.Errorf("第二行渠道选择错误：%+v", r2.Channel)
	}
}
