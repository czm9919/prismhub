// advanced-channel 是 PrismHub 的高级渠道适配器商业插件示例。
// 本插件以独立进程运行，仅通过 stdio（或 PRISM_SOCKET 指向的 socket）与网关核心
// 逐行交换 JSON 消息，不 import 任何核心内部包，满足商业插件的法务隔离边界。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
)

// Channel 描述一个高级渠道。
type Channel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Protocol    string `json:"protocol"`
	Description string `json:"description"`
	LatencyMS   int    `json:"latency_ms"`
	Enabled     bool   `json:"enabled"`
}

// Request 是核心发来的单行 JSON 请求。
type Request struct {
	Op    string `json:"op"`
	Model string `json:"model,omitempty"`
}

// Response 是插件返回给核心的单行 JSON 响应。
type Response struct {
	Op       string    `json:"op"`
	Model    string    `json:"model,omitempty"`
	Channels []Channel `json:"channels,omitempty"`
	Channel  *Channel  `json:"channel,omitempty"`
	Invoked  bool      `json:"invoked,omitempty"`
	Message  string    `json:"message,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// allChannels 返回模拟的三类高级渠道：私有部署、冷门上游、自定义协议。
func allChannels() []Channel {
	return []Channel{
		{ID: "private-deploy", Name: "私有部署", Protocol: "OpenAI兼容/内网", Description: "客户自建 GPU 集群，数据不出内网。", LatencyMS: 120, Enabled: true},
		{ID: "rare-upstream", Name: "冷门上游", Protocol: "自定义 HTTP", Description: "小众模型供应商，按量计费。", LatencyMS: 340, Enabled: true},
		{ID: "custom-protocol", Name: "自定义协议", Protocol: "gRPC/私有帧", Description: "经插件内适配层转译的私有协议渠道。", LatencyMS: 210, Enabled: true},
	}
}

// selectChannel 根据模型名前缀选择渠道：私有部署优先，冷门上游次之，其余走自定义协议。
func selectChannel(model string) Channel {
	m := strings.ToLower(strings.TrimSpace(model))
	channels := allChannels()
	switch {
	case strings.HasPrefix(m, "private-"), strings.HasPrefix(m, "local-"), strings.HasPrefix(m, "self-"):
		return channels[0]
	case strings.HasPrefix(m, "rare-"), strings.HasPrefix(m, "cold-"), strings.HasPrefix(m, "niche-"):
		return channels[1]
	default:
		return channels[2]
	}
}

// handleRequest 处理单条请求。纯函数，便于单元测试。
func handleRequest(req Request) Response {
	switch req.Op {
	case "list_channels":
		return Response{Op: req.Op, Channels: allChannels()}
	case "invoke":
		ch := selectChannel(req.Model)
		return Response{
			Op:      req.Op,
			Model:   req.Model,
			Channel: &ch,
			Invoked: true,
			Message: fmt.Sprintf("已通过渠道「%s」调用模型 %s", ch.Name, req.Model),
		}
	default:
		return Response{Op: req.Op, Error: fmt.Sprintf("未知操作：%q，仅支持 list_channels / invoke", req.Op)}
	}
}

// process 逐行读取 JSON 请求并输出 JSON 响应。
func process(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req Request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(Response{Error: "请求 JSON 解析失败：" + err.Error()})
			continue
		}
		if err := enc.Encode(handleRequest(req)); err != nil {
			log.Printf("写响应失败：%v", err)
			return
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("读取输入失败：%v", err)
	}
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[高级渠道适配器] ")
	log.Println("插件启动，版本 1.2.1，SKU 门控 prismhub.pro")

	sock := strings.TrimSpace(os.Getenv("PRISM_SOCKET"))
	if sock == "" {
		log.Println("未设置 PRISM_SOCKET，使用 stdio 与核心通信")
		process(os.Stdin, os.Stdout)
		return
	}
	log.Printf("连接核心 socket：%s", sock)
	conn, err := net.Dial("unix", sock)
	if err != nil {
		log.Printf("连接 socket 失败：%v，回退 stdio", err)
		process(os.Stdin, os.Stdout)
		return
	}
	defer conn.Close()
	process(conn, conn)
}
