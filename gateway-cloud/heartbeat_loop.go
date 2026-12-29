// heartbeat_loop.go —— 网关主进程定时心跳循环（CLOUD-BRIDGE.md §4.1/§4.3/§4.4/§5）
//
// 把 heartbeat.go 的退避算法与 bridge_client.go 的 HTTP 心跳串成可直接嵌入网关主进程的循环：
//   - 启动立即发送一次，随后按 60s ±10% 抖动周期发送；
//   - 云端下发 next_interval_sec 时在 30~300s 范围内动态调整间隔；
//   - 失败按指数退避（1s 起步、5min 封顶）继续重试，退避期间不阻塞数据面；
//   - 逐条分派动作 → 上报 action_result；acks 失败的动作保留到 pending_actions 下次补发；
//   - 断网返回缓存结果（FromCache=true）时不重复执行缓存里的旧动作；
//   - 收到增量撤销列表后推进游标并通知调用方。
package gatewaycloud

import (
	"context"
	"errors"
	mrand "math/rand/v2"
	"sync"
	"time"
)

const (
	// DefaultHeartbeatInterval 为协议规定的心跳基础间隔（CLOUD-BRIDGE §4.1）。
	DefaultHeartbeatInterval = 60 * time.Second
	// MinHeartbeatInterval / MaxHeartbeatInterval 为云端 next_interval_sec 允许范围（§4.3）。
	MinHeartbeatInterval = 30 * time.Second
	MaxHeartbeatInterval = 300 * time.Second
	// DefaultIntervalJitter 为心跳间隔抖动幅度（§4.1 的 ±10%）。
	DefaultIntervalJitter = 0.10
)

// HeartbeatClient 抽象心跳循环所需的云端能力，*Client 天然实现。
// 抽成接口便于单元测试注入假实现，也便于宿主替换传输层。
type HeartbeatClient interface {
	Heartbeat(ctx context.Context, state HeartbeatState) (*HeartbeatResult, error)
	AckAction(ctx context.Context, actionID string, success bool, detail string) error
}

// HeartbeatRunner 为可嵌入网关主进程的定时心跳循环。
// 除 Client 外所有字段均可选，零值即按协议默认参数运行。
type HeartbeatRunner struct {
	Client HeartbeatClient

	// State 返回本次心跳要上报的当前状态；为空时上报零值状态。
	State func(ctx context.Context) HeartbeatState

	// HandleAction 执行一条已验签的下行动作；返回 (成功与否, 结果说明)。
	// 为空时动作按失败上报，避免云端无限重发。
	HandleAction func(ctx context.Context, act DownstreamAction) (ok bool, detail string)

	// OnRevoked 在收到非空增量撤销列表时回调，调用方据此更新本地授权状态。
	OnRevoked func(ctx context.Context, items []RevokedLicense)

	// OnTick 每次心跳后回调（err != nil 表示本次失败，res 可能为本地缓存结果），
	// 可用于日志、状态面板或指标；回调在心跳协程内同步执行，不应长时间阻塞。
	OnTick func(res *HeartbeatResult, err error)

	// Interval 覆盖基础心跳间隔（默认 60s）；Jitter 覆盖间隔抖动（设为负值可关闭抖动）。
	Interval time.Duration
	Jitter   float64
	// Backoff 覆盖失败退避器（默认 1s 起步、5min 封顶、±20% 抖动）。
	Backoff *Backoff

	// Wait 覆盖等待实现，仅用于测试注入；默认使用 time.Timer + ctx。
	Wait func(ctx context.Context, d time.Duration) error

	mu      sync.Mutex
	since   int64
	pending []string
	rng     *loopRand
}

// NewHeartbeatRunner 使用默认协议参数构造心跳循环。
func NewHeartbeatRunner(client HeartbeatClient) *HeartbeatRunner {
	return &HeartbeatRunner{Client: client, Backoff: NewBackoff(DefaultBackoffBase, DefaultBackoffMax)}
}

// Run 启动循环并阻塞，直到 ctx 被取消（返回 nil）或客户端未配置（返回错误）。
// 首次心跳立即发送，不等待一个完整周期（CLOUD-BRIDGE §4.1）。
func (r *HeartbeatRunner) Run(ctx context.Context) error {
	if r == nil || r.Client == nil {
		return errors.New("心跳循环启动失败：未配置云端客户端")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil
	}
	r.mu.Lock()
	if r.Backoff == nil {
		r.Backoff = NewBackoff(DefaultBackoffBase, DefaultBackoffMax)
	}
	if r.rng == nil {
		r.rng = newLoopRand()
	}
	r.mu.Unlock()

	for {
		res, err := r.beat(ctx)
		var delay time.Duration
		if err != nil {
			delay = r.backoff().Next()
		} else {
			r.backoff().Reset()
			delay = r.nextDelay(res)
		}
		if r.OnTick != nil {
			r.OnTick(res, err)
		}
		if werr := r.wait(ctx, delay); werr != nil {
			return nil // ctx 取消，优雅退出
		}
	}
}

// RunOnce 立即执行一次心跳并返回结果，供控制台「立即同步」或测试使用。
func (r *HeartbeatRunner) RunOnce(ctx context.Context) (*HeartbeatResult, error) {
	if r == nil || r.Client == nil {
		return nil, errors.New("心跳发送失败：未配置云端客户端")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return r.beat(ctx)
}

// beat 完成一次「构造状态 → 发送 → 分派撤销 → 执行动作并回执」。
func (r *HeartbeatRunner) beat(ctx context.Context) (*HeartbeatResult, error) {
	var state HeartbeatState
	if r.State != nil {
		state = r.State(ctx)
	}
	r.mu.Lock()
	if r.since > state.Since {
		state.Since = r.since
	}
	if len(r.pending) > 0 {
		state.PendingActions = mergePending(state.PendingActions, r.pending)
	}
	r.mu.Unlock()

	res, err := r.Client.Heartbeat(ctx, state)
	if err != nil || res == nil {
		if res == nil && err == nil {
			err = errors.New("心跳发送失败：云端响应为空")
		}
		return res, err
	}
	// 缓存降级结果来自上次成功心跳，其中动作已处理过，绝不重复执行。
	if res.FromCache {
		return res, nil
	}

	if len(res.RevokedLicenses) > 0 {
		var maxAt int64
		for _, item := range res.RevokedLicenses {
			if item.RevokedAt > maxAt {
				maxAt = item.RevokedAt
			}
		}
		if maxAt > 0 {
			r.mu.Lock()
			if maxAt > r.since {
				r.since = maxAt
			}
			r.mu.Unlock()
		}
		if r.OnRevoked != nil {
			r.OnRevoked(ctx, res.RevokedLicenses)
		}
	}

	for _, act := range res.Actions {
		ok, detail := false, "未注册动作处理器"
		if r.HandleAction != nil {
			ok, detail = r.HandleAction(ctx, act)
		}
		if aerr := r.Client.AckAction(ctx, act.ActionID, ok, detail); aerr != nil {
			// 回执失败：记录到 pending_actions，下次心跳由云端补发/去重。
			r.mu.Lock()
			r.pending = mergePending(r.pending, []string{act.ActionID})
			r.mu.Unlock()
		} else {
			r.mu.Lock()
			r.pending = removePending(r.pending, act.ActionID)
			r.mu.Unlock()
		}
	}
	return res, nil
}

// nextDelay 计算下次成功心跳的间隔：优先云端 next_interval_sec（限制 30~300s），
// 叠加 ±Jitter 抖动，避免大量网关同步请求云端。
func (r *HeartbeatRunner) nextDelay(res *HeartbeatResult) time.Duration {
	base := r.Interval
	if base <= 0 {
		base = DefaultHeartbeatInterval
	}
	if res != nil && res.NextIntervalSec > 0 {
		base = time.Duration(res.NextIntervalSec) * time.Second
		if base < MinHeartbeatInterval {
			base = MinHeartbeatInterval
		}
		if base > MaxHeartbeatInterval {
			base = MaxHeartbeatInterval
		}
	}
	j := r.Jitter
	if j == 0 {
		j = DefaultIntervalJitter
	}
	if j < 0 {
		j = 0
	}
	if j > 0 {
		r.mu.Lock()
		if r.rng == nil {
			r.rng = newLoopRand()
		}
		f := r.rng.Float64()
		r.mu.Unlock()
		factor := 1 + (f*2-1)*j
		base = time.Duration(float64(base) * factor)
	}
	if base < time.Second {
		base = time.Second
	}
	return base
}

func (r *HeartbeatRunner) backoff() *Backoff {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Backoff == nil {
		r.Backoff = NewBackoff(DefaultBackoffBase, DefaultBackoffMax)
	}
	return r.Backoff
}

func (r *HeartbeatRunner) wait(ctx context.Context, d time.Duration) error {
	if r.Wait != nil {
		return r.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// PendingActions 返回当前因回执失败待确认的动作 ID 副本（供状态面板展示）。
func (r *HeartbeatRunner) PendingActions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.pending))
	copy(out, r.pending)
	return out
}

// Since 返回已同步的增量撤销游标（Unix 秒）。
func (r *HeartbeatRunner) Since() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.since
}

func mergePending(base, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, id := range append(append([]string{}, base...), extra...) {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func removePending(list []string, id string) []string {
	out := list[:0]
	for _, v := range list {
		if v != id {
			out = append(out, v)
		}
	}
	return out
}

// loopRand 为心跳间隔抖动使用的伪随机源（调用方已持有 Runner.mu）。
type loopRand struct{ r *mrand.Rand }

func newLoopRand() *loopRand {
	seed := uint64(time.Now().UnixNano())
	return &loopRand{r: mrand.New(mrand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

func (l *loopRand) Float64() float64 { return l.r.Float64() }
