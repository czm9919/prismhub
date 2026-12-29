package gatewaycloud

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeHeartbeatClient 按脚本依次返回心跳结果，并记录收到的状态与回执。
type fakeHeartbeatClient struct {
	mu       sync.Mutex
	results  []*HeartbeatResult
	errs     []error
	states   []HeartbeatState
	acks     []string
	ackErrs  []error
	ackCalls int
}

func (f *fakeHeartbeatClient) Heartbeat(_ context.Context, state HeartbeatState) (*HeartbeatResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states = append(f.states, state)
	i := len(f.states) - 1
	var res *HeartbeatResult
	var err error
	if i < len(f.results) {
		res = f.results[i]
	}
	if i < len(f.errs) {
		err = f.errs[i]
	}
	if res == nil && err == nil {
		res = &HeartbeatResult{NextIntervalSec: 60}
	}
	return res, err
}

func (f *fakeHeartbeatClient) AckAction(_ context.Context, actionID string, success bool, detail string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.ackCalls
	f.ackCalls++
	f.acks = append(f.acks, actionID+"|"+detail)
	if success {
		f.acks[len(f.acks)-1] += "|ok"
	} else {
		f.acks[len(f.acks)-1] += "|fail"
	}
	if i < len(f.ackErrs) {
		return f.ackErrs[i]
	}
	return nil
}

func TestHeartbeatRunnerLoopDispatchAndAck(t *testing.T) {
	fake := &fakeHeartbeatClient{results: []*HeartbeatResult{{
		NextIntervalSec: 45,
		Actions: []DownstreamAction{
			{ActionID: "act_1", Type: "plugin_update"},
			{ActionID: "act_2", Type: "config_apply"},
		},
		RevokedLicenses: []RevokedLicense{{LicID: "lic_1", RevokedAt: 1700000100}, {LicID: "lic_2", RevokedAt: 1700000200}},
	}}}
	var handled []string
	var revoked []RevokedLicense
	var waits []time.Duration
	var ticks int
	ctx, cancel := context.WithCancel(context.Background())
	r := NewHeartbeatRunner(fake)
	r.Jitter = -1 // 关闭抖动，便于断言间隔
	r.State = func(context.Context) HeartbeatState {
		return HeartbeatState{CoreVersion: "1.4.2", State: "online", Since: 10}
	}
	r.HandleAction = func(_ context.Context, act DownstreamAction) (bool, string) {
		handled = append(handled, act.ActionID)
		return act.ActionID == "act_1", "applied"
	}
	r.OnRevoked = func(_ context.Context, items []RevokedLicense) { revoked = append(revoked, items...) }
	r.OnTick = func(res *HeartbeatResult, err error) { ticks++ }
	r.Wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		cancel() // 第一轮结束后退出循环
		return context.Canceled
	}
	if err := r.Run(ctx); err != nil {
		t.Fatalf("Run 应优雅退出并返回 nil，实际：%v", err)
	}
	if len(handled) != 2 || handled[0] != "act_1" || handled[1] != "act_2" {
		t.Fatalf("动作应按顺序分派，实际：%v", handled)
	}
	if len(fake.acks) != 2 || fake.acks[0] != "act_1|applied|ok" || fake.acks[1] != "act_2|applied|fail" {
		t.Fatalf("回执结果不符：%v", fake.acks)
	}
	if len(revoked) != 2 || r.Since() != 1700000200 {
		t.Fatalf("撤销列表/游标不符：%v since=%d", revoked, r.Since())
	}
	if len(waits) != 1 || waits[0] != 45*time.Second {
		t.Fatalf("心跳间隔应遵循 next_interval_sec=45，实际：%v", waits)
	}
	if ticks != 1 {
		t.Fatalf("OnTick 应被调用 1 次，实际 %d", ticks)
	}
	if len(fake.states) != 1 || fake.states[0].CoreVersion != "1.4.2" {
		t.Fatalf("上报状态未透传：%+v", fake.states)
	}
}

func TestHeartbeatRunnerBackoffAndReset(t *testing.T) {
	fake := &fakeHeartbeatClient{
		results: []*HeartbeatResult{{NextIntervalSec: 60}, {NextIntervalSec: 60}, {NextIntervalSec: 60}},
		errs:    []error{errors.New("timeout"), errors.New("timeout"), nil},
	}
	var waits []time.Duration
	r := NewHeartbeatRunner(fake)
	r.Jitter = -1
	b := NewBackoff(time.Second, 5*time.Minute)
	b.Jitter = 0
	r.Backoff = b
	r.Wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) >= 3 {
			return context.Canceled
		}
		return nil
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run 返回错误：%v", err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 60 * time.Second}
	if len(waits) != len(want) {
		t.Fatalf("等待次数不符：%v", waits)
	}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("第 %d 次等待应为 %v，实际 %v（全部：%v）", i+1, want[i], waits[i], waits)
		}
	}
	if b.Failures() != 0 {
		t.Fatalf("成功后应重置失败计数，实际 %d", b.Failures())
	}
}

func TestHeartbeatRunnerSkipsCachedActions(t *testing.T) {
	fake := &fakeHeartbeatClient{results: []*HeartbeatResult{{
		FromCache: true,
		Actions:   []DownstreamAction{{ActionID: "stale_1", Type: "plugin_update"}},
		RevokedLicenses: []RevokedLicense{
			{LicID: "old", RevokedAt: 1700000999},
		},
	}}}
	handled, revoked := 0, 0
	r := NewHeartbeatRunner(fake)
	r.Jitter = -1
	r.HandleAction = func(context.Context, DownstreamAction) (bool, string) { handled++; return true, "" }
	r.OnRevoked = func(context.Context, []RevokedLicense) { revoked++ }
	r.Wait = func(context.Context, time.Duration) error { return context.Canceled }
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if handled != 0 || fake.ackCalls != 0 || revoked != 0 {
		t.Fatalf("缓存降级结果不应重复执行动作/回调撤销：handled=%d ack=%d revoked=%d", handled, fake.ackCalls, revoked)
	}
	if r.Since() != 0 {
		t.Fatalf("缓存结果不应推进撤销游标，实际 %d", r.Since())
	}
}

func TestHeartbeatRunnerAckFailureKeepsPending(t *testing.T) {
	fake := &fakeHeartbeatClient{
		results: []*HeartbeatResult{
			{NextIntervalSec: 60, Actions: []DownstreamAction{{ActionID: "act_9", Type: "policy_update"}}},
			{NextIntervalSec: 60},
		},
		ackErrs: []error{errors.New("网络中断"), nil},
	}
	r := NewHeartbeatRunner(fake)
	r.Jitter = -1
	r.HandleAction = func(context.Context, DownstreamAction) (bool, string) { return true, "done" }
	step := 0
	r.Wait = func(context.Context, time.Duration) error {
		step++
		if step >= 2 {
			return context.Canceled
		}
		return nil
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.states) != 2 {
		t.Fatalf("应发送 2 次心跳，实际 %d", len(fake.states))
	}
	if len(fake.states[1].PendingActions) != 1 || fake.states[1].PendingActions[0] != "act_9" {
		t.Fatalf("回执失败的动作应进入 pending_actions：%v", fake.states[1].PendingActions)
	}
	if len(r.PendingActions()) != 1 {
		t.Fatalf("PendingActions 应保留未确认动作：%v", r.PendingActions())
	}
}

func TestHeartbeatRunnerPendingClearedAfterAckSuccess(t *testing.T) {
	fake := &fakeHeartbeatClient{
		results: []*HeartbeatResult{
			{NextIntervalSec: 60, Actions: []DownstreamAction{{ActionID: "act_7", Type: "config_apply"}}},
			{NextIntervalSec: 60, Actions: []DownstreamAction{{ActionID: "act_7", Type: "config_apply"}}},
		},
		ackErrs: []error{errors.New("fail"), nil},
	}
	r := NewHeartbeatRunner(fake)
	r.Jitter = -1
	r.HandleAction = func(context.Context, DownstreamAction) (bool, string) { return true, "ok" }
	step := 0
	r.Wait = func(context.Context, time.Duration) error {
		step++
		if step >= 2 {
			return context.Canceled
		}
		return nil
	}
	_ = r.Run(context.Background())
	if len(r.PendingActions()) != 0 {
		t.Fatalf("补发回执成功后 pending 应清空：%v", r.PendingActions())
	}
	// 第二次心跳上报状态里应包含待确认动作（由待确认状态带入）
	if len(fake.states) < 2 || len(fake.states[1].PendingActions) != 1 {
		t.Fatalf("第二次心跳应携带 pending_actions：%+v", fake.states)
	}
}

func TestHeartbeatRunnerDynamicIntervalClamp(t *testing.T) {
	cases := []struct {
		server int64
		want   time.Duration
	}{
		{0, DefaultHeartbeatInterval},
		{10, MinHeartbeatInterval},
		{120, 120 * time.Second},
		{999, MaxHeartbeatInterval},
		{30, MinHeartbeatInterval},
		{300, MaxHeartbeatInterval},
	}
	for _, tc := range cases {
		r := NewHeartbeatRunner(nil)
		r.Jitter = -1
		got := r.nextDelay(&HeartbeatResult{NextIntervalSec: tc.server})
		if got != tc.want {
			t.Errorf("next_interval_sec=%d 应得 %v，实际 %v", tc.server, tc.want, got)
		}
	}
	// 默认抖动应落在 60s ±10% 范围内
	r := NewHeartbeatRunner(nil)
	for i := 0; i < 50; i++ {
		d := r.nextDelay(&HeartbeatResult{NextIntervalSec: 60})
		if d < 54*time.Second || d > 66*time.Second {
			t.Fatalf("默认抖动越界：%v", d)
		}
	}
}

func TestHeartbeatRunnerNilSafety(t *testing.T) {
	var nilRunner *HeartbeatRunner
	if err := nilRunner.Run(context.Background()); err == nil {
		t.Fatal("nil runner 应返回错误")
	}
	if _, err := nilRunner.RunOnce(context.Background()); err == nil {
		t.Fatal("nil runner RunOnce 应返回错误")
	}
	if err := (&HeartbeatRunner{}).Run(context.Background()); err == nil {
		t.Fatal("未配置客户端应返回错误")
	}
	fake := &fakeHeartbeatClient{results: []*HeartbeatResult{{NextIntervalSec: 60, Actions: []DownstreamAction{{ActionID: "a1", Type: "x"}}}}}
	r := NewHeartbeatRunner(fake)
	res, err := r.RunOnce(context.Background())
	if err != nil || res == nil {
		t.Fatalf("RunOnce 失败：%v", err)
	}
	if len(fake.acks) != 1 || fake.acks[0] != "a1|未注册动作处理器|fail" {
		t.Fatalf("未注册处理器应按失败回执：%v", fake.acks)
	}
}

func TestHeartbeatRunnerContextCancelWithDefaultWait(t *testing.T) {
	fake := &fakeHeartbeatClient{}
	r := NewHeartbeatRunner(fake)
	r.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后应返回 nil，实际 %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ctx 取消后心跳循环未及时退出")
	}
	if len(fake.states) != 1 {
		t.Fatalf("启动应立即发送一次心跳，实际 %d 次", len(fake.states))
	}
}
