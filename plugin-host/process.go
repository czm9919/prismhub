// process.go —— 独立进程生命周期与 stdio JSON 调用（PLUGIN-DISTRIBUTION.md §1/§3）
package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	pluginsdk "github.com/prismhub/plugin-sdk"
)

// pluginProcess 封装一个独立插件进程：stdin 写请求、stdout 逐行读响应。
type pluginProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	respCh chan []byte
	exited chan struct{}
	callMu sync.Mutex // 同进程调用串行：协议按行顺序响应
	stderr *limitedBuffer
}

func (p *pluginProcess) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// spawn 启动插件进程并开始读取 stdout（调用方持有 h.mu）。
func (h *Host) spawn(ins *installedPlugin) (*pluginProcess, error) {
	m := ins.Manifest
	if m.Runtime != "process" {
		return nil, fmt.Errorf("不支持的运行时 %q（仅支持 process）", m.Runtime)
	}
	entry, err := resolveEntrypoint(ins.Dir, m.Entrypoint)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(entry)
	cmd.Dir = ins.Dir
	cmd.Env = append(os.Environ(), "PRISM_PLUGIN_NAME="+m.Name, "PRISM_PLUGIN_VERSION="+m.Version)
	cmd.Env = append(cmd.Env, h.opts.Env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 stdin 管道失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 stdout 管道失败：%w", err)
	}
	lb := &limitedBuffer{max: 4096}
	cmd.Stderr = lb
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动插件进程失败：%w", err)
	}
	p := &pluginProcess{
		cmd: cmd, stdin: stdin, respCh: make(chan []byte, 8), exited: make(chan struct{}), stderr: lb,
	}
	go p.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

func (p *pluginProcess) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := append([]byte{}, sc.Bytes()...)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		p.respCh <- trimmed
	}
	close(p.respCh)
}

func (p *pluginProcess) kill() {
	if p == nil {
		return
	}
	_ = p.stdin.Close()
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
	}
}

// Call 向指定插件发送一条 JSON 请求并等待单行 JSON 响应；失败（超时/崩溃）会触发自动回滚。
func (h *Host) Call(ctx context.Context, name string, req map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	p, err := h.ensureProcess(name)
	if err != nil {
		return nil, err
	}
	out, err := h.callProcess(ctx, name, p, req)
	if err != nil {
		h.handleFailure(name, p, err)
		return nil, err
	}
	return out, nil
}

func (h *Host) callProcess(ctx context.Context, name string, p *pluginProcess, req map[string]any) (map[string]any, error) {
	p.callMu.Lock()
	defer p.callMu.Unlock()
	if req == nil {
		req = map[string]any{}
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("请求序列化失败：%w", err)
	}
	data = append(data, '\n')
	// 大请求写入可能受阻，放到子协程等待，统一由超时/取消保护。
	writeErr := make(chan error, 1)
	go func() {
		_, werr := p.stdin.Write(data)
		writeErr <- werr
	}()
	timeout := h.opts.CallTimeout
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case werr := <-writeErr:
		if werr != nil {
			return nil, fmt.Errorf("写入插件 %s 失败：%w", name, werr)
		}
	case <-ctx.Done():
		return nil, fmt.Errorf("调用插件 %s 已取消：%w", name, ctx.Err())
	case <-timer.C:
		return nil, fmt.Errorf("调用插件 %s 写入超时（%v）", name, timeout)
	}
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("调用插件 %s 已取消：%w", name, ctx.Err())
	case <-timer.C:
		return nil, fmt.Errorf("调用插件 %s 超时（%v）", name, timeout)
	case raw, ok := <-p.respCh:
		if !ok {
			msg := ""
			if s := strings.TrimSpace(p.stderr.String()); s != "" {
				msg = "：" + s
			}
			return nil, fmt.Errorf("插件 %s 进程已退出%s", name, msg)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("插件 %s 响应解析失败：%w", name, err)
		}
		return out, nil
	}
}

// handleFailure 处理插件进程异常：摘除进程、尝试回滚到上一版本并重启；
// 无旧版本或回滚也失败时保持禁用并记录原因，核心继续运行。
func (h *Host) handleFailure(name string, p *pluginProcess, cause error) {
	h.mu.Lock()
	if h.running[name] != p {
		h.mu.Unlock()
		p.kill()
		return
	}
	delete(h.running, name)
	rp := h.reg.Plugins[name]
	active := ""
	prev := ""
	if rp != nil {
		active = rp.Active
		prev = previousVersion(rp.Versions, active)
	}
	base := fmt.Sprintf("%s@%s 运行异常：%v", name, active, cause)
	h.opts.Logf("%s", base)
	if prev != "" {
		rp.Active = prev
		_ = h.saveRegistryLocked()
		if _, err := h.startLocked(name); err == nil {
			h.opts.Logf("插件 %s 已自动回滚到版本 %s", name, prev)
			h.lastErr[name] = base + "；已自动回滚到 " + prev
		} else {
			h.lastErr[name] = base + "；回滚到 " + prev + " 失败：" + err.Error()
		}
	} else {
		h.lastErr[name] = base
	}
	h.mu.Unlock()
	p.kill()
}

// HookResult 为单个插件的钩子判定结果。
type HookResult struct {
	Plugin     string   `json:"plugin"`
	Pass       bool     `json:"pass"`
	Hits       []string `json:"hits,omitempty"`
	RiskLevel  string   `json:"risk_level,omitempty"`
	Suggestion string   `json:"suggestion,omitempty"`
}

// HookDecision 为一次钩子调用的聚合结果：任一插件判定不通过即 Blocked=true。
type HookDecision struct {
	Blocked bool              `json:"blocked"`
	Results []HookResult      `json:"results"`
	Errors  map[string]string `json:"errors,omitempty"`
}

// DispatchHook 将请求/响应内容分发给所有声明了对应 hook 权限且已启用的插件。
// 单个插件调用失败只记入 Errors（fail-open），不阻塞核心数据面；调用方可在需要时改为 fail-close。
func (h *Host) DispatchHook(ctx context.Context, hook, content string) HookDecision {
	dec := HookDecision{Results: []HookResult{}, Errors: map[string]string{}}
	if hook != "hook.request" && hook != "hook.response" {
		dec.Errors["hook"] = "不支持的钩子类型：" + hook
		return dec
	}
	type candidate struct {
		name string
		m    *pluginsdk.Manifest
	}
	h.mu.Lock()
	names := make([]string, 0, len(h.reg.Plugins))
	for name := range h.reg.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	var cands []candidate
	for _, name := range names {
		rp := h.reg.Plugins[name]
		ins := h.installs[name][rp.Active]
		if ins == nil {
			continue
		}
		m := ins.Manifest
		if !hasPermission(m, hook) {
			continue
		}
		if !pluginsdk.CheckSKU(m, h.opts.GrantedSKUs) {
			continue
		}
		if err := pluginsdk.CheckCompat(m, h.opts.CoreVersion); err != nil {
			continue
		}
		cands = append(cands, candidate{name: name, m: m})
	}
	h.mu.Unlock()

	for _, c := range cands {
		out, err := h.Call(ctx, c.name, map[string]any{"op": hook, "content": content})
		if err != nil {
			dec.Errors[c.name] = err.Error()
			continue
		}
		if msg, _ := out["error"].(string); msg != "" {
			dec.Errors[c.name] = msg
			continue
		}
		res := HookResult{Plugin: c.name}
		if v, ok := out["pass"].(bool); ok {
			res.Pass = v
		} else {
			res.Pass = true
		}
		if arr, ok := out["hits"].([]any); ok {
			for _, it := range arr {
				if s, ok := it.(string); ok {
					res.Hits = append(res.Hits, s)
				}
			}
		}
		if s, ok := out["risk_level"].(string); ok {
			res.RiskLevel = s
		}
		if s, ok := out["suggestion"].(string); ok {
			res.Suggestion = s
		}
		if !res.Pass {
			dec.Blocked = true
		}
		dec.Results = append(dec.Results, res)
	}
	return dec
}

func hasPermission(m *pluginsdk.Manifest, perm string) bool {
	for _, p := range m.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

// limitedBuffer 保存插件 stderr 的尾部内容用于故障诊断。
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.max {
		remain := b.max - b.buf.Len()
		if len(p) > remain {
			p = p[:remain]
		}
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
