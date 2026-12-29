package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// Store is a minimal JSON-backed store for the authorization center skeleton.
type Store struct {
	mu            sync.RWMutex
	path          string
	// strictSeed 开启后，空管理员口令不再回退到仓库默认 admin123 而是直接报错。
	// 由 main 依据 PRISMHUB_STRICT_SEED / -strict-seed 注入，默认 false 以兼容本地骨架。
	strictSeed    bool
	SKUs          map[string]SKU            `json:"skus"`
	Licenses      map[string]*LicenseRecord `json:"licenses"`
	Orders        map[string]*Order         `json:"orders"`
	Plugins       map[string]*PluginPackage `json:"plugins"`
	Audit         []AuditEntry              `json:"audit"`
	Revoked       map[string]string         `json:"revoked"`
	Accounts      map[string]*Account       `json:"accounts"`
	SessionSecret string                    `json:"session_secret"`

	// 云端服务 API 扩展字段（cloud_api.go）：旧版 JSON 缺字段时按零值兼容，写接口按需惰性初始化。
	ConfigTemplates      map[string]*ConfigTemplate `json:"config_templates"`
	PriceTable           PriceTable                 `json:"price_table"`
	UsageReports         []UsageRecord              `json:"usage_reports"`
	RemoteSessions       map[string]*RemoteSession  `json:"remote_sessions"`
	TelemetryOptIn       map[string]bool            `json:"telemetry_optin"`
	ChannelHealthReports []ChannelHealthReport      `json:"channel_health_reports"`
	TelemetryReports     []TelemetryRecord          `json:"telemetry_reports"`

	// 插件分发扩展字段（plugin_dist.go）：旧版 JSON 缺字段时按零值兼容。
	PluginReleases map[string][]*PluginRelease `json:"plugin_releases"`
	PluginActions  []PluginActionResult        `json:"plugin_actions"`

	// 云-端设备联动扩展字段（device_bridge.go）：旧版 JSON 缺字段时按零值兼容。
	DeviceTokens    map[string]*DeviceTokenRecord `json:"device_tokens"`
	DeviceActions   []*DeviceAction               `json:"device_actions"`
	DeviceStates    map[string]*DeviceState       `json:"device_states"`
	UnbindRequests  map[string]*UnbindRequest     `json:"unbind_requests"`
	RevokedAt       map[string]int64              `json:"revoked_at"`
	RevokedMachines map[string]int64              `json:"revoked_machines"`

	// CLOUD-BRIDGE §7 六条次要通道扩展字段（cloud_channels.go）。
	LogBatches         []LogBatch          `json:"log_batches"`
	DiagnosticsReports []DiagnosticsReport `json:"diagnostics_reports"`
	PolicyRules        []*PolicyRule       `json:"policy_rules"`
	UpgradeInstruction *UpgradeInstruction `json:"upgrade_instruction"`
	RemoteCommands     []*RemoteCommand    `json:"remote_commands"`

	// 用户控制台扩展字段（user_console.go）：通知偏好 / 团队成员 / 个人设置 / 系统设置。
	NotifyPrefs    map[string]*NotifyPref       `json:"notify_prefs"`
	TeamMembers    map[string][]*TeamMember     `json:"team_members"`
	UserSettings   map[string]map[string]string `json:"user_settings"`
	SystemSettings map[string]string            `json:"system_settings"`

	// CLOUD-BRIDGE §7 控制台接口扩展字段（console_api.go）：按账号隔离的插件安装与告警规则。
	PluginInstalls map[string]map[string]*PluginInstall `json:"plugin_installs"`
	AlertRules     map[string][]*AlertRule              `json:"alert_rules"`
}

type SKU struct {
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	NodeLimit int      `json:"node_limit"`
	Days      int      `json:"days"`
	Plugins   []string `json:"plugins"`
	Price     int      `json:"price"`
}

// LicenseRecord 为一条授权记录。
// Active 保持原语义：是否已通过 /api/license/activate 激活并绑定机器码。
// Frozen/Revoked/RevokeReason 为增量管理字段；旧版数据缺少这些字段时按零值（false/""）加载。
type LicenseRecord struct {
	LicID           string   `json:"lic_id"`
	Customer        string   `json:"customer"`
	SKU             string   `json:"sku"`
	MachineID       string   `json:"machine_id"`
	IssuedAt        int64    `json:"issued_at"`
	ExpiresAt       int64    `json:"expires_at"`
	Plugins         []string `json:"plugins"`
	Active          bool     `json:"active"`
	LastHeartbeatAt int64    `json:"last_heartbeat_at"`
	Frozen          bool     `json:"frozen"`
	Revoked         bool     `json:"revoked"`
	RevokeReason    string   `json:"revoke_reason,omitempty"`
}

type Order struct {
	OrderID   string `json:"order_id"`
	Customer  string `json:"customer"`
	SKU       string `json:"sku"`
	Amount    int    `json:"amount"`
	Paid      bool   `json:"paid"`
	CreatedAt int64  `json:"created_at"`
	LicID     string `json:"lic_id,omitempty"`
}

type PluginPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SKU     string `json:"sku"`
	SHA256  string `json:"sha256"`
	URL     string `json:"url"`
}

type AuditEntry struct {
	Time   int64  `json:"time"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail"`
}

// defaultAdminPassword 是仓库内置的骨架默认口令，仅用于本地联调。
const defaultAdminPassword = "admin123"

// StoreOption 用于在构造 Store 时注入行为开关（不改既有调用签名）。
type StoreOption func(*Store)

// WithStrictSeed 开启严格播种：首次启动若未设置 PRISMHUB_ADMIN_PASSWORD 则构造失败，
// 而不是静默落成 admin123。默认关闭，只影响「首次创建管理员」这一次行为。
func WithStrictSeed(on bool) StoreOption {
	return func(s *Store) { s.strictSeed = on }
}

func NewStore(path string, opts ...StoreOption) (*Store, error) {
	s := &Store{
		path:     path,
		SKUs:     map[string]SKU{},
		Licenses: map[string]*LicenseRecord{},
		Orders:   map[string]*Order{},
		Plugins:  map[string]*PluginPackage{},
		Revoked:  map[string]string{},
		Accounts: map[string]*Account{},
	}
	for _, opt := range opts {
		opt(s)
	}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			return nil, err
		}
	}
	// 兼容旧版数据文件：缺失的 map 补空，避免写入时 panic。
	if s.SKUs == nil {
		s.SKUs = map[string]SKU{}
	}
	if s.Licenses == nil {
		s.Licenses = map[string]*LicenseRecord{}
	}
	if s.Orders == nil {
		s.Orders = map[string]*Order{}
	}
	if s.Plugins == nil {
		s.Plugins = map[string]*PluginPackage{}
	}
	if s.Revoked == nil {
		s.Revoked = map[string]string{}
	}
	if s.Accounts == nil {
		s.Accounts = map[string]*Account{}
	}
	dirty := false
	// 控制台扩展字段（通知偏好/团队/设置）惰性补齐，兼容旧数据文件。
	s.ensureConsoleFields()
	// 控制台接口字段（插件安装/告警规则）惰性补齐。
	s.ensureConsoleAPIFields()
	// 兼容旧版授权记录：撤销状态以 Revoked map 为权威。
	// 1) 旧数据可能只在 map 里记录了撤销、记录本身缺少 revoked/revoke_reason（反序列化为 false/""），
	//    这里把 map 中的撤销回填到记录，避免列表/统计漏判。
	// 2) 反之若记录已标记 revoked 但 map 缺失，则补写 map，保证两处一致（验签校验与撤销列表都依赖 map）。
	for licID, rec := range s.Licenses {
		if rec == nil {
			continue
		}
		if rec.LicID == "" {
			rec.LicID = licID
			dirty = true
		}
		if reason, inMap := s.Revoked[licID]; inMap {
			if !rec.Revoked {
				rec.Revoked = true
				dirty = true
			}
			if rec.RevokeReason == "" && reason != "" {
				rec.RevokeReason = reason
				dirty = true
			}
		} else if rec.Revoked {
			reason := rec.RevokeReason
			if reason == "" {
				reason = "管理员撤销"
				rec.RevokeReason = reason
				dirty = true
			}
			s.Revoked[licID] = reason
			dirty = true
		}
	}
	if len(s.SKUs) == 0 {
		s.seed()
		dirty = true
	}
	// 会话密钥在服务首次启动时生成并持久化，重启后已签发的 token 仍有效。
	if strings.TrimSpace(s.SessionSecret) == "" {
		s.SessionSecret = randomHex(32)
		dirty = true
	}
	if !s.hasAdmin() {
		if err := s.seedAdmin(); err != nil {
			return nil, err
		}
		dirty = true
	}
	if dirty {
		s.save()
	}
	return s, nil
}

// hasAdmin 判断是否至少存在一个管理员账号。
func (s *Store) hasAdmin() bool {
	for _, a := range s.Accounts {
		if a != nil && a.Role == "admin" {
			return true
		}
	}
	return false
}

// seedAdmin 创建初始管理员并写审计：用户名/密码可通过环境变量覆盖，
// 生产环境设置 PRISMHUB_ADMIN_PASSWORD 即可避免沿用仓库内置默认口令；
// 未设置时保持 admin/admin123，兼容本地骨架与既有测试。
//
// 开启 strictSeed（PRISMHUB_STRICT_SEED=1 或 -strict-seed）后，未设置口令直接报错退出，
// 而不是静默落下 admin123 —— 这是线上最容易踩的坑：docker compose 里口令变量留空是
// 常态（.env.example 就是空的），一忘配就等于把管理员口令公开写在仓库里。
func (s *Store) seedAdmin() error {
	username := strings.TrimSpace(os.Getenv("PRISMHUB_ADMIN_USERNAME"))
	if username == "" {
		username = "admin"
	}
	password := strings.TrimSpace(os.Getenv("PRISMHUB_ADMIN_PASSWORD"))
	fromEnv := password != ""
	if !fromEnv {
		if s.strictSeed {
			return errors.New("已开启严格播种（PRISMHUB_STRICT_SEED），但未设置 PRISMHUB_ADMIN_PASSWORD；" +
				"拒绝以仓库默认口令 admin123 创建管理员")
		}
		password = defaultAdminPassword
	}
	salt := randomHex(saltBytes)
	acct := &Account{
		ID:           "acc-default-admin",
		Username:     username,
		Salt:         salt,
		PasswordHash: hashPassword(password, salt),
		Role:         "admin",
		Status:       "active",
		CreatedAt:    time.Now().Unix(),
	}
	s.Accounts[acct.ID] = acct
	if fromEnv {
		s.audit("account.seed_admin", acct.ID, "首次启动按环境变量创建管理员账号 "+username+"")
	} else {
		s.audit("account.seed_admin", acct.ID, "首次启动创建默认管理员 admin/admin123；仅骨架默认，生产必须立即修改密码")
	}
	return nil
}

func (s *Store) seed() {
	s.SKUs["pro_bundle"] = SKU{
		Code: "pro_bundle", Name: "Pro 插件包", NodeLimit: 3, Days: 30, Price: 39,
		Plugins: []string{"advanced-channel", "guard-audit", "alert-plus", "price-sync"},
	}
	s.SKUs["enterprise"] = SKU{
		Code: "enterprise", Name: "企业版", NodeLimit: 100, Days: 365, Price: 99900,
		Plugins: []string{"advanced-channel", "guard-audit", "enterprise-sso", "alert-plus"},
	}
	s.Plugins["advanced-channel"] = &PluginPackage{Name: "advanced-channel", Version: "1.2.0", SKU: "pro_bundle", SHA256: "pending", URL: "/packages/advanced-channel-1.2.0.zip"}
	s.Plugins["guard-audit"] = &PluginPackage{Name: "guard-audit", Version: "1.1.3", SKU: "pro_bundle", SHA256: "pending", URL: "/packages/guard-audit-1.1.3.zip"}
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	_ = os.WriteFile(s.path, b, 0600)
}

func (s *Store) save() {
	s.saveLocked()
}

// Path 返回数据文件路径，供持久化防重放表等附属文件定位同目录。
func (s *Store) Path() string { return s.path }

func (s *Store) audit(action, target, detail string) {
	s.Audit = append(s.Audit, AuditEntry{Time: time.Now().Unix(), Action: action, Target: target, Detail: detail})
	if len(s.Audit) > 1000 {
		s.Audit = s.Audit[len(s.Audit)-1000:]
	}
}
