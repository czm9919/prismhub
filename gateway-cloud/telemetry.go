package gatewaycloud

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// 敏感字段关键字：命中任意关键字的键一律剔除，大小写不敏感。
// 覆盖 TELEMETRY.md §2 与 REMOTE-SESSION.md §7 的字段级硬拦截要求。
var sensitiveKeys = []string{
	"key", "password", "passwd", "token", "secret", "credential",
}

// DefaultWhitelist 为协议允许上报的字段白名单（见 TELEMETRY.md §2）。
// 采用白名单而非黑名单：未列出字段一律丢弃。
func DefaultWhitelist() []string {
	return []string{
		"ts_bucket", "channel_id", "model", "request_count", "success_count",
		"latency_ms_p50", "latency_ms_p95", "error_types", "core_version", "region_hint",
	}
}

// TelemetryConfig 是可选遥测配置。Enabled 默认 false，不发送任何数据。
type TelemetryConfig struct {
	Enabled   bool     `json:"enabled"`
	Endpoint  string   `json:"endpoint,omitempty"`
	Whitelist []string `json:"whitelist"`
}

// NewTelemetryConfig 返回默认关闭的遥测配置与字段白名单。
func NewTelemetryConfig() TelemetryConfig {
	return TelemetryConfig{
		Enabled:   false,
		Whitelist: DefaultWhitelist(),
	}
}

// IsSensitiveKey 判断字段名是否疑似密钥类字段（大小写不敏感）。
func IsSensitiveKey(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range sensitiveKeys {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// Sanitize 按白名单过滤上报数据，并递归剔除任何含
// key / password / token / secret / api_key / credential 的键（大小写不敏感）。
// whitelist 为 nil 或空时不放行任何字段，避免误传。
func Sanitize(data map[string]any, whitelist []string) map[string]any {
	out := make(map[string]any)
	if len(data) == 0 || len(whitelist) == 0 {
		return out
	}
	allowed := make(map[string]bool, len(whitelist))
	for _, k := range whitelist {
		allowed[k] = true
	}
	for k, v := range data {
		if !allowed[k] || IsSensitiveKey(k) {
			continue
		}
		out[k] = sanitizeValue(v)
	}
	return out
}

// sanitizeValue 递归清洗嵌套对象与数组中的敏感键。
func sanitizeValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if IsSensitiveKey(k) {
				continue
			}
			out[k] = sanitizeValue(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = sanitizeValue(item)
		}
		return out
	default:
		return v
	}
}

// ChannelHealth 是单个渠道在统计窗口内的健康指标（遥测众包与本地选路共用）。
type ChannelHealth struct {
	Channel      string         `json:"channel"`
	SuccessRate  float64        `json:"success_rate"`   // 0~1
	AvgLatencyMS float64        `json:"avg_latency_ms"` // 毫秒
	ErrorTypes   map[string]int `json:"error_types"`
	SampleCount  int64          `json:"sample_count"`
	ReportedAt   int64          `json:"reported_at"` // Unix 秒
}

// HealthAggregator 并发安全地收集多个渠道健康样本，并按 sample_count 加权聚合。
// 注意：聚合结果只用于选路与质量展示，不属于逐请求明细。
type HealthAggregator struct {
	mu      sync.RWMutex
	samples []ChannelHealth
}

// NewHealthAggregator 创建空的健康聚合器。
func NewHealthAggregator() *HealthAggregator {
	return &HealthAggregator{}
}

// Add 追加一份渠道健康样本；空渠道、零样本或非法成功率会被拒绝。
func (a *HealthAggregator) Add(h ChannelHealth) error {
	if strings.TrimSpace(h.Channel) == "" {
		return errors.New("渠道健康样本无效：渠道标识不能为空")
	}
	if h.SampleCount <= 0 {
		return errors.New("渠道健康样本无效：样本数必须大于 0")
	}
	if h.SuccessRate < 0 || h.SuccessRate > 1 {
		return errors.New("渠道健康样本无效：成功率必须位于 0~1 之间")
	}
	if h.AvgLatencyMS < 0 {
		return errors.New("渠道健康样本无效：平均延迟不能为负")
	}
	cp := h
	if len(h.ErrorTypes) > 0 {
		cp.ErrorTypes = make(map[string]int, len(h.ErrorTypes))
		for k, v := range h.ErrorTypes {
			cp.ErrorTypes[k] = v
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.samples = append(a.samples, cp)
	return nil
}

// Count 返回已收集样本数。
func (a *HealthAggregator) Count() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.samples)
}

// Samples 返回样本的副本列表。
func (a *HealthAggregator) Samples() []ChannelHealth {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]ChannelHealth, len(a.samples))
	copy(out, a.samples)
	return out
}

// Reset 清空已收集样本（例如用户关闭遥测并清除历史后调用）。
func (a *HealthAggregator) Reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.samples = nil
}

// Average 按 sample_count 加权平均成功率与平均延迟，合并错误类型计数。
// 样本全为同一渠道时保留渠道名，跨渠道聚合时 Channel 为空字符串；
// 无样本时返回零值。
func (a *HealthAggregator) Average() ChannelHealth {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.samples) == 0 {
		return ChannelHealth{}
	}
	var total int64
	var rateSum, latencySum float64
	var reportedAt int64
	channel := a.samples[0].Channel
	sameChannel := true
	errTypes := make(map[string]int)
	for _, s := range a.samples {
		if s.Channel != channel {
			sameChannel = false
		}
		w := float64(s.SampleCount)
		total += s.SampleCount
		rateSum += s.SuccessRate * w
		latencySum += s.AvgLatencyMS * w
		if s.ReportedAt > reportedAt {
			reportedAt = s.ReportedAt
		}
		for k, v := range s.ErrorTypes {
			errTypes[k] += v
		}
	}
	if !sameChannel {
		channel = ""
	}
	if total == 0 {
		return ChannelHealth{}
	}
	return ChannelHealth{
		Channel:      channel,
		SuccessRate:  rateSum / float64(total),
		AvgLatencyMS: latencySum / float64(total),
		ErrorTypes:   errTypes,
		SampleCount:  total,
		ReportedAt:   reportedAt,
	}
}

// AverageByChannel 按渠道分组返回各自的加权平均结果。
func (a *HealthAggregator) AverageByChannel() map[string]ChannelHealth {
	a.mu.RLock()
	samples := append([]ChannelHealth(nil), a.samples...)
	a.mu.RUnlock()

	groups := make(map[string]*HealthAggregator)
	for _, s := range samples {
		g, ok := groups[s.Channel]
		if !ok {
			g = NewHealthAggregator()
			groups[s.Channel] = g
		}
		_ = g.Add(s)
	}
	out := make(map[string]ChannelHealth, len(groups))
	for ch, g := range groups {
		out[ch] = g.Average()
	}
	return out
}

// Merge 将另一聚合器的样本并入当前聚合器。
func (a *HealthAggregator) Merge(other *HealthAggregator) error {
	if other == nil {
		return fmt.Errorf("合并健康样本失败：聚合器为空")
	}
	for _, s := range other.Samples() {
		if err := a.Add(s); err != nil {
			return fmt.Errorf("合并健康样本失败：%w", err)
		}
	}
	return nil
}
