// guard-audit 是 PrismHub 的风控与内容审计商业插件示例。
// 本插件以独立进程运行，仅通过 stdio（或 PRISM_SOCKET 指向的 socket）与网关核心
// 逐行交换 JSON 消息，不 import 任何核心内部包。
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

// Word 描述一个敏感词及其风险等级（low / medium / high）。
type Word struct {
	Term     string `json:"term"`
	Category string `json:"category"`
	Severity string `json:"severity"`
}

// Request 是单行 JSON 请求。
type Request struct {
	Op      string `json:"op"`
	Content string `json:"content,omitempty"`
}

// AuditResult 是审计结果，字段直接平铺在响应顶层。
type AuditResult struct {
	Pass       bool     `json:"pass"`
	Hits       []string `json:"hits"`
	RiskLevel  string   `json:"risk_level"`
	Suggestion string   `json:"suggestion"`
}

// Response 是统一响应：审计类 op 填充 Pass/Hits/RiskLevel/Suggestion，错误填充 Error。
type Response struct {
	Op         string   `json:"op"`
	Pass       bool     `json:"pass"`
	Hits       []string `json:"hits"`
	RiskLevel  string   `json:"risk_level,omitempty"`
	Suggestion string   `json:"suggestion,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// defaultWords 是内置小词表；可通过环境变量 PRISM_GUARD_WORDS 追加自定义词。
var defaultWords = []Word{
	{Term: "赌博", Category: "违禁行为", Severity: "high"},
	{Term: "诈骗", Category: "违法犯罪", Severity: "high"},
	{Term: "暴力", Category: "违规内容", Severity: "medium"},
	{Term: "色情", Category: "违规内容", Severity: "medium"},
	{Term: "毒品", Category: "违禁行为", Severity: "high"},
	{Term: "洗钱", Category: "违法犯罪", Severity: "high"},
	{Term: "走私", Category: "违法犯罪", Severity: "high"},
	{Term: "钓鱼", Category: "网络攻击", Severity: "medium"},
	{Term: "木马", Category: "网络攻击", Severity: "medium"},
	{Term: "黑客", Category: "网络攻击", Severity: "low"},
}

// configuredWords 返回内置词表 + 环境变量追加的自定义词（逗号分隔）。
func configuredWords() []Word {
	words := append([]Word{}, defaultWords...)
	if extra := os.Getenv("PRISM_GUARD_WORDS"); extra != "" {
		for _, term := range strings.Split(extra, ",") {
			term = strings.TrimSpace(term)
			if term != "" {
				words = append(words, Word{Term: term, Category: "自定义", Severity: "medium"})
			}
		}
	}
	return words
}

// auditContent 对内容做敏感词检测并给出风险分级，纯函数便于测试。
func auditContent(content string, words []Word) AuditResult {
	hits := make([]string, 0)
	hasHigh := false
	for _, w := range words {
		if strings.Contains(content, w.Term) {
			hits = append(hits, w.Term)
			if w.Severity == "high" {
				hasHigh = true
			}
		}
	}
	result := AuditResult{Pass: true, Hits: hits, RiskLevel: "low", Suggestion: "内容安全，未发现敏感词，可正常放行。"}
	if len(hits) == 0 {
		return result
	}
	result.Pass = false
	switch {
	case hasHigh || len(hits) >= 2:
		result.RiskLevel = "high"
		result.Suggestion = "发现高风险敏感内容，建议拦截并记录审计日志。"
	default:
		result.RiskLevel = "medium"
		result.Suggestion = "发现敏感内容，建议人工复核后再放行。"
	}
	return result
}

// normalizeOp 把钩子类 op 归一到审计动作；hook.response 与 audit_response 等价。
func normalizeOp(op string) string {
	switch op {
	case "hook.request":
		return "audit"
	case "hook.response":
		return "audit_response"
	default:
		return op
	}
}

// handleRequest 处理单条请求，纯函数便于单元测试。
func handleRequest(req Request) Response {
	op := normalizeOp(req.Op)
	switch op {
	case "audit", "audit_response":
		r := auditContent(req.Content, configuredWords())
		return Response{Op: req.Op, Pass: r.Pass, Hits: r.Hits, RiskLevel: r.RiskLevel, Suggestion: r.Suggestion}
	default:
		return Response{Op: req.Op, Error: fmt.Sprintf("未知操作：%q，仅支持 audit / audit_response（hook.request / hook.response）", req.Op)}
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
	log.SetPrefix("[风控与内容审计] ")
	log.Println("插件启动，版本 1.1.4，SKU 门控 prismhub.pro")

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
