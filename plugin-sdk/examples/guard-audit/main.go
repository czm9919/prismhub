// Command guard-audit 是一个最小商业插件示例（独立进程）。
//
// 它不 import PrismHub 核心的任何内部包，仅通过标准输入输出与网关通信：
//   - 从环境变量 MANIFEST_PATH 读取自身 manifest 路径；
//   - 从环境变量 PLUGIN_SOCKET 读取网关提供的通信端点（此处仅打印，不实际连接）；
//   - 逐行读取 stdin 上的 JSON（模拟 hook.request 事件），处理后写回 stdout。
//
// 真实插件应改为连接 PLUGIN_SOCKET 并按公开 API 协议通信，且必须独立编译为单独二进制。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func main() {
	manifestPath := os.Getenv("MANIFEST_PATH")
	socket := os.Getenv("PLUGIN_SOCKET")

	fmt.Println("[guard-audit] 守卫审计插件启动（独立进程）")
	fmt.Printf("[guard-audit] MANIFEST_PATH=%s\n", manifestPath)
	fmt.Printf("[guard-audit] PLUGIN_SOCKET=%s\n", socket)
	fmt.Println("[guard-audit] 已进入 hook.request 处理循环，等待 stdin 输入 JSON（每行一条）...")

	scanner := bufio.NewScanner(os.Stdin)
	// 放宽单行上限，便于处理较大的请求体。
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		out, err := handleRequest(line)
		if err != nil {
			fmt.Printf("[guard-audit] 处理失败: %v\n", err)
			continue
		}
		fmt.Println(out)
	}
	if err := scanner.Err(); err != nil {
		fmt.Printf("[guard-audit] 读取输入出错: %v\n", err)
	}
	fmt.Println("[guard-audit] 输入结束，退出")
}

// handleRequest 模拟 hook.request 处理：解析一行 JSON，附加审计标记后返回。
func handleRequest(line string) (string, error) {
	var req map[string]interface{}
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return "", fmt.Errorf("输入不是合法 JSON: %w", err)
	}
	req["audited_by"] = "guard-audit"
	req["audit_result"] = "pass"
	data, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("序列化结果失败: %w", err)
	}
	return string(data), nil
}
