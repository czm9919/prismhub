package gatewaycloud

import (
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"sync"
	"time"
)

// 心跳与退避的默认参数（见 CLOUD-BRIDGE.md §4.1、§4.4）。
const (
	DefaultBackoffBase = time.Second
	DefaultBackoffMax  = 5 * time.Minute
	DefaultJitter      = 0.20 // ±20% 抖动
)

// HeartbeatRequest 是网关上行心跳的请求体，字段名遵循 snake_case。
// 心跳只携带指纹与状态，不携带任何配置明文或密钥。
type HeartbeatRequest struct {
	MachineID         string   `json:"machine_id"`
	Version           string   `json:"version"`
	Status            string   `json:"status"` // online / offline / grace / degraded
	ConfigFingerprint string   `json:"config_fingerprint"`
	Timestamp         int64    `json:"timestamp"` // Unix 秒
	Nonce             string   `json:"nonce"`     // 每次请求随机串，防重放
	InstallID         string   `json:"install_id,omitempty"`
	PendingActions    []string `json:"pending_actions,omitempty"`
}

// UsageReport 是每 5 分钟批量上报的聚合用量，不含请求内容与用户标识。
type UsageReport struct {
	MachineID   string  `json:"machine_id"`
	Model       string  `json:"model"`
	Channel     string  `json:"channel"`
	Tokens      int64   `json:"tokens"`
	Cost        float64 `json:"cost"`
	Requests    int64   `json:"requests"`
	WindowStart int64   `json:"window_start"` // Unix 秒
	WindowEnd   int64   `json:"window_end"`   // Unix 秒
}

// Sender 为心跳发送函数类型，由调用方注入（实际 HTTP 实现在网关主程序，
// 本包只负责数据结构、nonce 与退避算法，不发起任何网络请求）。
type Sender func(req HeartbeatRequest) error

// UsageSender 为用量上报函数类型，同样由外部注入。
type UsageSender func(report UsageReport) error

// NewNonce 生成 128 位密码学随机串，用于上行写操作防重放。
func NewNonce() string {
	var b [16]byte
	if _, err := crand.Read(b[:]); err != nil {
		return fmt.Sprintf("nonce-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Backoff 计算指数退避：首次为 base，每次失败翻倍，上限为 max，并叠加 ±20% 抖动。
// 成功时调用 Reset 归零；Jitter 可按需调整（设为 0 可得到确定性退避，便于测试）。
type Backoff struct {
	mu       sync.Mutex
	base     time.Duration
	max      time.Duration
	Jitter   float64 // 抖动幅度，NewBackoff 默认 0.2（±20%）
	failures int
	rng      *mrand.Rand
}

// NewBackoff 构造退避计算器。base/max 非正时回退到默认值；max < base 时取 base。
func NewBackoff(base, max time.Duration) *Backoff {
	if base <= 0 {
		base = DefaultBackoffBase
	}
	if max <= 0 {
		max = DefaultBackoffMax
	}
	if max < base {
		max = base
	}
	return &Backoff{
		base:   base,
		max:    max,
		Jitter: DefaultJitter,
		rng:    mrand.New(mrand.NewPCG(uint64(time.Now().UnixNano()), uint64(time.Now().UnixNano())^0x9e3779b97f4a7c15)),
	}
}

// Next 返回下一次失败后的等待时长，并累加连续失败次数。结果永不超过 max。
func (b *Backoff) Next() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	d := b.base
	for i := 1; i < b.failures; i++ {
		if d >= b.max/2 {
			d = b.max
			break
		}
		d *= 2
	}
	if d > b.max {
		d = b.max
	}
	j := b.Jitter
	if j > 0 {
		if j > 1 {
			j = 1
		}
		factor := 1 + (b.rng.Float64()*2-1)*j
		d = time.Duration(float64(d) * factor)
		if d < b.base {
			d = b.base
		}
		if d > b.max {
			d = b.max
		}
	}
	return d
}

// Reset 在成功时重置连续失败计数。
func (b *Backoff) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
}

// Failures 返回当前连续失败次数。
func (b *Backoff) Failures() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failures
}

// Base 与 Max 返回退避的下限与上限。
func (b *Backoff) Base() time.Duration { return b.base }
func (b *Backoff) Max() time.Duration  { return b.max }

// PrepareHeartbeat 补齐心跳请求的时间戳与 nonce，并携带当前配置指纹来源信息。
func PrepareHeartbeat(req HeartbeatRequest, now time.Time, fingerprint string) HeartbeatRequest {
	if now.IsZero() {
		now = time.Now()
	}
	req.Timestamp = now.Unix()
	req.Nonce = NewNonce()
	if fingerprint != "" {
		req.ConfigFingerprint = fingerprint
	}
	return req
}

// SendHeartbeat 通过注入的 sender 发送一次心跳：成功重置退避，失败推进一步退避。
// 退避期间主程序应照常处理本地请求。
func SendHeartbeat(sender Sender, b *Backoff, req HeartbeatRequest) error {
	if sender == nil {
		return errors.New("心跳发送失败：未注入发送函数")
	}
	if req.Nonce == "" || req.Timestamp == 0 {
		req = PrepareHeartbeat(req, time.Now(), "")
	}
	if err := sender(req); err != nil {
		if b != nil {
			b.Next()
		}
		return fmt.Errorf("心跳发送失败：%w", err)
	}
	if b != nil {
		b.Reset()
	}
	return nil
}

// SendUsage 通过注入的 sender 上报用量，校验时间窗口合法性。
func SendUsage(sender UsageSender, report UsageReport) error {
	if sender == nil {
		return errors.New("用量上报失败：未注入发送函数")
	}
	if report.Requests < 0 || report.Tokens < 0 || report.Cost < 0 || math.IsNaN(report.Cost) {
		return errors.New("用量上报失败：数值不能为负或 NaN")
	}
	if report.WindowEnd < report.WindowStart {
		return errors.New("用量上报失败：窗口结束时间早于开始时间")
	}
	if err := sender(report); err != nil {
		return fmt.Errorf("用量上报失败：%w", err)
	}
	return nil
}
