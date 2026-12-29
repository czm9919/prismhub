// Package gatewaycloud 实现 PrismHub 网关侧可选云端联动的核心数据结构与本地策略。
//
// 设计底线（见 docs/CLOUD-BRIDGE.md）：
//   - 云端只下发策略与指纹，执行、验签与本地缓存全部在网关完成；
//   - 遥测默认关闭，绝不上传渠道密钥与模型 API Key；
//   - 断网时沿用本地已生效快照，核心转发不中断；
//   - 所有下行内容（配置指纹、签名信封）校验通过后才可生效。
package gatewaycloud

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// 配置来源：cloud 表示来自云端下发，local 表示用户在网关本地手工修改。
const (
	SourceCloud = "cloud"
	SourceLocal = "local"

	// maxHistory 为本地与云端共同保留的历史版本窗口（见 CONFIG-SYNC.md §6）。
	maxHistory = 3
)

// volatileFields 为不参与指纹计算的易变字段（见 CONFIG-SYNC.md §1）。
var volatileFields = map[string]bool{
	"updated_at":     true,
	"nonce":          true,
	"runtime_status": true,
}

// ConfigSnapshot 是一份已生效（或待生效）的配置快照。
// Data 仅包含策略类明文，不应包含任何渠道密钥或模型 API Key。
type ConfigSnapshot struct {
	Version     int64          `json:"version"`
	Data        map[string]any `json:"data"`
	Fingerprint string         `json:"fingerprint"`
	UpdatedAt   int64          `json:"updated_at"` // Unix 秒
	Source      string         `json:"source"`     // cloud / local
}

// DriftStatus 表示本地配置指纹与云端记录指纹的比对结果。
type DriftStatus string

const (
	// InSync 本地与云端指纹一致。
	InSync DriftStatus = "in_sync"
	// Drifted 本地被手工修改，与云端指纹不一致（对应 local_drift）。
	Drifted DriftStatus = "local_drift"
	// LocalAhead 本地仍是旧云端版本、云端已有新版本待拉取（对应 remote_ahead）。
	LocalAhead DriftStatus = "remote_ahead"
	// Unknown 缺少本地生效配置或云端指纹，无法判定。
	Unknown DriftStatus = "unknown"
)

// String 返回协议使用的 snake_case 状态名。
func (d DriftStatus) String() string { return string(d) }

// Message 返回面向用户的中文处置提示（见 CONFIG-SYNC.md §4）。
func (d DriftStatus) Message() string {
	switch d {
	case InSync:
		return "配置与云端一致，无需操作"
	case Drifted:
		return "检测到本地改动：恢复云端版本 / 采纳本地变更"
	case LocalAhead:
		return "云端有更新，正在同步"
	default:
		return "无法判定配置漂移状态，请检查本地缓存与云端指纹"
	}
}

// Fingerprint 计算配置明文指纹："sha256:" + hex(SHA256(规范化 JSON))。
// encoding/json 对 map 的 key 天然按字典序递归排序且不留多余空白，
// 数组保持原有顺序；易变字段在哈希前剔除，保证指纹稳定且与键写入顺序无关。
func Fingerprint(data map[string]any) string {
	b, err := json.Marshal(stripVolatile(data))
	if err != nil {
		// 极端情况下 data 含不可序列化值，退化为空对象指纹，避免 panic。
		b = []byte("{}")
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// stripVolatile 递归复制配置并剔除易变字段，同时避免改动调用方传入的 map。
func stripVolatile(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if volatileFields[k] {
			continue
		}
		out[k] = stripVolatileValue(v)
	}
	return out
}

func stripVolatileValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return stripVolatile(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = stripVolatileValue(item)
		}
		return out
	default:
		return v
	}
}

// cloneData 通过 JSON 往返深拷贝配置数据，确保快照与调用方互不共享可变引用。
func cloneData(data map[string]any) (map[string]any, error) {
	if data == nil {
		return nil, errors.New("配置数据不能为空")
	}
	b, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("配置数据序列化失败：%w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("配置数据反序列化失败：%w", err)
	}
	if len(out) == 0 {
		return nil, errors.New("配置数据不能为空")
	}
	return out, nil
}

// ConfigManager 管理本地生效配置、最近 3 个历史版本与漂移检测。
// 断网时直接依赖 current/history 持久化快照继续运行，不发起任何网络请求。
type ConfigManager struct {
	mu          sync.RWMutex
	current     *ConfigSnapshot
	history     []*ConfigSnapshot // 最近 3 个版本，索引 0 为最近一次
	telemetryOn bool              // 遥测默认关闭，仅用户显式开启才置 true
	now         func() time.Time  // 可注入时钟，便于测试
}

// NewConfigManager 创建配置管理器，遥测默认关闭。
func NewConfigManager() *ConfigManager {
	return &ConfigManager{now: time.Now}
}

func (m *ConfigManager) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// pushHistoryLocked 保留最近 maxHistory 个历史快照，调用方须持有写锁。
func (m *ConfigManager) pushHistoryLocked(snap *ConfigSnapshot) {
	cp := cloneSnapshot(snap)
	m.history = append([]*ConfigSnapshot{cp}, m.history...)
	if len(m.history) > maxHistory {
		m.history = m.history[:maxHistory]
	}
}

func cloneSnapshot(snap *ConfigSnapshot) *ConfigSnapshot {
	if snap == nil {
		return nil
	}
	data, _ := cloneData(snap.Data)
	return &ConfigSnapshot{
		Version:     snap.Version,
		Data:        data,
		Fingerprint: snap.Fingerprint,
		UpdatedAt:   snap.UpdatedAt,
		Source:      snap.Source,
	}
}

// ApplyCloud 应用云端下发的配置。configJSON 可为签名信封内的明文配置对象，
// 也可为 {"version":..,"fingerprint":..,"data":{..}} 结构。
// 必须先通过指纹校验（防篡改）才原子替换当前配置，旧快照进入 history。
func (m *ConfigManager) ApplyCloud(configJSON []byte, expectedFingerprint string) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(configJSON, &raw); err != nil {
		return fmt.Errorf("云端配置解析失败：%w", err)
	}
	var data map[string]any
	var version int64
	var embeddedFP string
	if _, hasData := raw["data"]; hasData && (raw["fingerprint"] != nil || raw["version"] != nil) {
		if err := json.Unmarshal(raw["data"], &data); err != nil {
			return fmt.Errorf("云端配置解析失败：data 字段必须是对象：%w", err)
		}
		if v, ok := raw["version"]; ok {
			_ = json.Unmarshal(v, &version)
		}
		if fp, ok := raw["fingerprint"]; ok {
			_ = json.Unmarshal(fp, &embeddedFP)
		}
	} else if err := json.Unmarshal(configJSON, &data); err != nil {
		return fmt.Errorf("云端配置解析失败：配置必须是 JSON 对象：%w", err)
	}
	data, err := cloneData(data)
	if err != nil {
		return fmt.Errorf("云端配置解析失败：%w", err)
	}

	fp := Fingerprint(data)
	want := expectedFingerprint
	if want == "" {
		want = embeddedFP
	}
	if want == "" {
		return errors.New("配置指纹校验失败：缺少期望指纹，拒绝应用可疑配置")
	}
	if want != fp {
		return fmt.Errorf("配置指纹校验失败：期望 %s，实际 %s，疑似配置被篡改，已拒绝应用", want, fp)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if version <= 0 {
		version = 1
		if m.current != nil {
			version = m.current.Version + 1
		}
	}
	if m.current != nil {
		m.pushHistoryLocked(m.current)
	}
	m.current = &ConfigSnapshot{
		Version:     version,
		Data:        data,
		Fingerprint: fp,
		UpdatedAt:   m.nowTime().Unix(),
		Source:      SourceCloud,
	}
	return nil
}

// LocalEdit 应用用户在网关本地的配置修改：标记 source=local 并重算指纹。
// 本地修改不自动上传云端，交由用户决定「采纳本地变更」或「恢复云端版本」。
func (m *ConfigManager) LocalEdit(data map[string]any) error {
	cp, err := cloneData(data)
	if err != nil {
		return fmt.Errorf("本地配置修改失败：%w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	version := int64(1)
	if m.current != nil {
		version = m.current.Version
		m.pushHistoryLocked(m.current)
	}
	m.current = &ConfigSnapshot{
		Version:     version,
		Data:        cp,
		Fingerprint: Fingerprint(cp),
		UpdatedAt:   m.nowTime().Unix(),
		Source:      SourceLocal,
	}
	return nil
}

// DetectDrift 将当前生效配置指纹与云端记录指纹比对，返回漂移状态。
func (m *ConfigManager) DetectDrift(cloudFingerprint string) (DriftStatus, error) {
	if cloudFingerprint == "" {
		return Unknown, errors.New("漂移检测失败：云端指纹为空")
	}
	m.mu.RLock()
	cur := m.current
	m.mu.RUnlock()
	if cur == nil {
		return Unknown, errors.New("漂移检测失败：本地尚无生效配置")
	}
	if cur.Fingerprint == cloudFingerprint {
		return InSync, nil
	}
	if cur.Source == SourceLocal {
		return Drifted, nil
	}
	return LocalAhead, nil
}

// Rollback 回滚到 history 中最近一个历史版本。
// 回滚等价于一次新的云端发布：版本号递增、历史窗口滚动（见 CONFIG-SYNC.md §6）。
func (m *ConfigManager) Rollback() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.history) == 0 {
		return errors.New("回滚失败：没有可回滚的历史版本")
	}
	prev := cloneSnapshot(m.history[0])
	m.history = m.history[1:]

	version := prev.Version
	if m.current != nil && m.current.Version >= version {
		version = m.current.Version + 1
	}
	restored := &ConfigSnapshot{
		Version:     version,
		Data:        prev.Data,
		Fingerprint: Fingerprint(prev.Data),
		UpdatedAt:   m.nowTime().Unix(),
		Source:      prev.Source,
	}
	if m.current != nil {
		m.pushHistoryLocked(m.current)
	}
	m.current = restored
	return nil
}

// Current 返回当前生效配置的副本，避免调用方修改内部状态。
func (m *ConfigManager) Current() *ConfigSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneSnapshot(m.current)
}

// History 返回历史快照副本列表（由近到远，最多 3 个）。
func (m *ConfigManager) History() []*ConfigSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ConfigSnapshot, 0, len(m.history))
	for _, snap := range m.history {
		out = append(out, cloneSnapshot(snap))
	}
	return out
}

// SetTelemetryEnabled 由用户显式开启或关闭遥测；默认始终为 false。
func (m *ConfigManager) SetTelemetryEnabled(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.telemetryOn = on
}

// TelemetryEnabled 返回当前遥测开关状态。
func (m *ConfigManager) TelemetryEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.telemetryOn
}

// configSnapshotFile 是断网持久化文件的 JSON 结构。
type configSnapshotFile struct {
	Current     *ConfigSnapshot   `json:"current"`
	History     []*ConfigSnapshot `json:"history"`
	TelemetryOn bool              `json:"telemetry_on"`
}

// Snapshot 序列化当前配置、历史窗口与遥测开关，供断网重启后恢复。
func (m *ConfigManager) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return nil, errors.New("生成配置快照失败：当前没有生效配置")
	}
	hist := make([]*ConfigSnapshot, 0, len(m.history))
	for _, snap := range m.history {
		hist = append(hist, cloneSnapshot(snap))
	}
	return json.Marshal(configSnapshotFile{
		Current:     cloneSnapshot(m.current),
		History:     hist,
		TelemetryOn: m.telemetryOn,
	})
}

// Restore 从持久化快照恢复配置。恢复前逐份校验指纹，防止磁盘快照被篡改；
// 校验失败时保持现有状态不变。
func (m *ConfigManager) Restore(snapshot []byte) error {
	var file configSnapshotFile
	if err := json.Unmarshal(snapshot, &file); err != nil {
		return fmt.Errorf("恢复配置快照失败：%w", err)
	}
	cur, err := validateSnapshot(file.Current)
	if err != nil {
		return fmt.Errorf("恢复配置快照失败：当前配置 %w", err)
	}
	hist := make([]*ConfigSnapshot, 0, len(file.History))
	for i, snap := range file.History {
		valid, err := validateSnapshot(snap)
		if err != nil {
			return fmt.Errorf("恢复配置快照失败：历史版本 %d %w", i+1, err)
		}
		hist = append(hist, valid)
	}
	if len(hist) > maxHistory {
		hist = hist[:maxHistory]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = cur
	m.history = hist
	m.telemetryOn = file.TelemetryOn
	return nil
}

func validateSnapshot(snap *ConfigSnapshot) (*ConfigSnapshot, error) {
	cp := cloneSnapshot(snap)
	if cp == nil {
		return nil, errors.New("缺少配置数据")
	}
	if cp.Source != SourceCloud && cp.Source != SourceLocal {
		return nil, fmt.Errorf("来源 %q 无效", cp.Source)
	}
	if cp.Fingerprint != Fingerprint(cp.Data) {
		return nil, errors.New("指纹校验不通过，疑似被篡改")
	}
	return cp, nil
}
