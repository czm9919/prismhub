// Package gatewaylicense 实现 PrismHub 网关侧的 License 验签与状态管理。
//
// 设计要点：授权中心持有 Ed25519 私钥负责签发；网关只内置公钥，本地验签，
// 断网也能继续运行。license.Payload 与验签逻辑复用自 github.com/prismhub/license。
package gatewaylicense

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/prismhub/license"
)

// Status 表示网关当前对 License 的判定结果。
type Status int

const (
	StatusUnknown Status = iota // 尚未加载任何 License
	StatusActive                // 有效期内
	StatusGrace                 // 已过有效期但仍在宽限期内
	StatusExpired               // 超过宽限期，视为过期
	StatusRevoked               // 已被授权中心撤销
)

// String 返回中文状态描述，便于日志与人机界面展示。
func (s Status) String() string {
	switch s {
	case StatusActive:
		return "有效"
	case StatusGrace:
		return "宽限期"
	case StatusExpired:
		return "已过期"
	case StatusRevoked:
		return "已撤销"
	default:
		return "未知"
	}
}

// Config 是 Manager 的构造配置。
// PublicKeys 为 kid -> Ed25519 公钥，网关仅需内置公钥，绝不持有私钥；
// MachineID 为本机机器码，用于绑定校验；
// Now 可注入以便于测试时间推进，为空时默认 time.Now；
// GraceFallback 为 true 时，验签仅因“超过宽限期”失败的 License 仍允许加载，
// 并降级为 StatusExpired（便于断网场景下继续跟踪状态），默认 false 严格拒绝。
type Config struct {
	PublicKeys    map[string]ed25519.PublicKey
	MachineID     string
	Now           func() time.Time
	GraceFallback bool
}

// Manager 在网关进程内管理单份 License 的验签、状态计算与快照持久化。
type Manager struct {
	mu           sync.RWMutex
	cfg          Config
	payload      *license.Payload // 当前已验签的 License 载荷
	sig          []byte           // 当前签名（用于快照持久化）
	revoked      map[string]bool  // 撤销列表：lic_id -> 是否撤销
	cachedStatus Status           // 最近一次状态缓存，供快照/观测使用
}

// NewManager 构造 Manager。至少需要一个公钥，否则返回中文错误。
func NewManager(cfg Config) (*Manager, error) {
	if len(cfg.PublicKeys) == 0 {
		return nil, errors.New("配置错误：至少需要内置一个公钥")
	}
	keys := make(map[string]ed25519.PublicKey, len(cfg.PublicKeys))
	for kid, pub := range cfg.PublicKeys {
		if kid == "" {
			return nil, errors.New("配置错误：公钥 kid 不能为空")
		}
		if len(pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("配置错误：公钥 %q 长度无效，应为 %d 字节", kid, ed25519.PublicKeySize)
		}
		keys[kid] = append(ed25519.PublicKey(nil), pub...)
	}
	cfg.PublicKeys = keys
	return &Manager{cfg: cfg, revoked: make(map[string]bool), cachedStatus: StatusUnknown}, nil
}

// now 返回当前时间，优先使用注入的时钟。
func (m *Manager) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now()
	}
	return time.Now()
}

// LoadLicense 反序列化并验签 License。验签通过后缓存载荷与签名，更新状态。
// payloadJSON 为 license.Payload 的 JSON 表示，sig 为授权中心签出的原始签名。
func (m *Manager) LoadLicense(payloadJSON []byte, sig []byte) error {
	var p license.Payload
	if err := json.Unmarshal(payloadJSON, &p); err != nil {
		return fmt.Errorf("License 解析失败：%w", err)
	}
	if len(sig) == 0 {
		return errors.New("License 验签失败：签名为空")
	}

	ring := license.KeyRing(m.cfg.PublicKeys)
	err := license.Verify(&p, sig, ring, m.cfg.MachineID, m.now())
	if err != nil {
		if !(errors.Is(err, license.ErrExpired) && m.cfg.GraceFallback) {
			return fmt.Errorf("License 验签失败：%w", err)
		}
		// GraceFallback 允许仅因过期而失败的 License 降级加载，状态由 computeStatusLocked 计算。
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.payload = &p
	m.sig = append([]byte(nil), sig...)
	m.cachedStatus = m.computeStatusLocked()
	return nil
}

// computeStatusLocked 依据载荷的有效期、宽限期、当前时间与撤销列表计算状态。
// 调用方必须持有 m.mu 的读锁或写锁。
func (m *Manager) computeStatusLocked() Status {
	if m.payload == nil {
		return StatusUnknown
	}
	if m.revoked[m.payload.LicID] {
		return StatusRevoked
	}
	nowUnix := m.now().Unix()
	deadline := m.payload.ExpiresAt + int64(time.Duration(m.payload.GraceDays)*24*time.Hour/time.Second)
	if nowUnix > deadline {
		return StatusExpired
	}
	if nowUnix > m.payload.ExpiresAt {
		return StatusGrace
	}
	return StatusActive
}

// Status 返回当前 License 状态，按当前时间动态计算。
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.computeStatusLocked()
}

// PluginAllowed 在状态为 Active 或 Grace 时校验插件是否被许可，否则一律拒绝。
func (m *Manager) PluginAllowed(plugin string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.payload == nil {
		return false
	}
	st := m.computeStatusLocked()
	if st != StatusActive && st != StatusGrace {
		return false
	}
	return license.PluginAllowed(m.payload, plugin)
}

// SyncRevocations 用最新撤销列表覆盖本地列表；若当前 License 命中则立即降级为 Revoked。
func (m *Manager) SyncRevocations(ids []string) error {
	next := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" {
			return errors.New("撤销列表校验失败：包含空的 License ID")
		}
		next[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revoked = next
	m.cachedStatus = m.computeStatusLocked()
	return nil
}

// snapshotData 是快照的 JSON 结构；签名以 []byte 形式由 encoding/json 自动 base64 编码。
type snapshotData struct {
	Payload   *license.Payload `json:"payload"`
	Signature []byte           `json:"signature"`
	Status    Status           `json:"status"`
}

// Snapshot 将当前载荷、签名与状态序列化为 JSON 快照，供断网时持久化。
func (m *Manager) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.payload == nil {
		return nil, errors.New("生成快照失败：当前没有已加载的 License")
	}
	snap := snapshotData{
		Payload:   m.payload,
		Signature: m.sig,
		Status:    m.computeStatusLocked(),
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("生成快照失败：%w", err)
	}
	return b, nil
}

// Restore 从快照恢复状态。快照是此前已验签通过的结果，因此断网时无需重新验签。
func (m *Manager) Restore(snapshot []byte) error {
	var snap snapshotData
	if err := json.Unmarshal(snapshot, &snap); err != nil {
		return fmt.Errorf("恢复快照失败：%w", err)
	}
	if snap.Payload == nil {
		return errors.New("恢复快照失败：快照缺少 License 数据")
	}
	if len(snap.Signature) == 0 {
		return errors.New("恢复快照失败：快照缺少 License 签名")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.payload = snap.Payload
	m.sig = append([]byte(nil), snap.Signature...)
	m.cachedStatus = snap.Status
	if m.cachedStatus == StatusUnknown {
		m.cachedStatus = m.computeStatusLocked()
	}
	return nil
}

// GenerateMachineID 生成稳定的单向机器码，直接复用 license.MachineID。
func GenerateMachineID(hwFingerprint, installID, salt string) string {
	return license.MachineID(hwFingerprint, installID, salt)
}
