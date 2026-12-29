// bridge_client.go —— 网关侧云-端联动客户端（CLOUD-BRIDGE.md §2.2/§2.3/§4/§5，PLUGIN-DISTRIBUTION.md §2/§3）
//
// 与心跳算法包（heartbeat.go）互补：本文件负责实际 HTTP 通信、上行防重放头、
// 下行签名信封验签、插件包 SHA256 + manifest 签名双校验以及断网缓存降级。
// 所有云端调用超时 3s；任何失败都不得阻塞网关本地数据面（§5.4）。
package gatewaycloud

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 网关侧错误码约定（CLOUD-BRIDGE.md §8），message 面向用户为中文。
var (
	ErrUnauthorized     = errors.New("40101 UNAUTHORIZED：设备令牌无效或已失效，请重新激活")
	ErrSignatureInvalid = errors.New("40903 SIGNATURE_INVALID：下行签名校验失败")
	ErrSKUForbidden     = errors.New("40301 SKU_FORBIDDEN：当前套餐不含该插件，请升级")
	ErrReplayDetected   = errors.New("40901 REPLAY_DETECTED：请求重复或已过期")
	ErrPluginIntegrity  = errors.New("40903 SIGNATURE_INVALID：插件包校验值或签名不一致")
)

const (
	// CloudCallTimeout 为单次云端调用超时上限，断网时不得阻塞数据面。
	CloudCallTimeout = 3 * time.Second
)

// Envelope 为 CLOUD-BRIDGE §2.3 定义的下行签名信封。
type Envelope struct {
	Payload  map[string]any `json:"payload"`
	Sig      string         `json:"sig"`
	Kid      string         `json:"kid"`
	IssuedAt int64          `json:"issued_at"`
}

// DownstreamAction 为心跳 data.actions[] 中的一条下行动作。
type DownstreamAction struct {
	ActionID string   `json:"action_id"`
	Type     string   `json:"type"`
	Payload  Envelope `json:"payload"`
}

// RevokedLicense 为心跳 data.revoked_licenses[] 中的一条增量撤销记录。
type RevokedLicense struct {
	LicID     string `json:"lic_id,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	RevokedAt int64  `json:"revoked_at"`
}

// HeartbeatState 为网关上报的当前状态（CLOUD-BRIDGE §4.2）。
type HeartbeatState struct {
	CoreVersion       string            `json:"core_version"`
	State             string            `json:"state"`
	LicenseVersion    string            `json:"license_version"`
	ConfigFingerprint string            `json:"config_fingerprint"`
	PluginVersions    map[string]string `json:"plugin_versions"`
	UptimeSec         int64             `json:"uptime_sec"`
	PendingActions    []string          `json:"pending_actions"`
	Since             int64             `json:"-"` // 增量撤销列表游标
}

// HeartbeatResult 为心跳处理结果；FromCache=true 表示云端不可达，已降级使用本地缓存。
type HeartbeatResult struct {
	ServerTime      int64              `json:"server_time"`
	NextIntervalSec int64              `json:"next_interval_sec"`
	Actions         []DownstreamAction `json:"actions"`
	RevokedLicenses []RevokedLicense   `json:"revoked_licenses"`
	FromCache       bool               `json:"from_cache"`
	SignatureErrors []string           `json:"signature_errors,omitempty"`
}

// PluginItem 为插件清单中的一条可用插件。
type PluginItem struct {
	Name           string         `json:"name"`
	Version        string         `json:"version"`
	DisplayName    string         `json:"display_name"`
	RequiredSKU    string         `json:"required_sku"`
	MinCoreVersion string         `json:"min_core_version"`
	SHA256         string         `json:"sha256"`
	URL            string         `json:"url"`
	Allowed        bool           `json:"allowed"`
	Revoked        bool           `json:"revoked,omitempty"`
	Compatible     bool           `json:"compatible"`
	Dependencies   []PluginDepRef `json:"dependencies"`
}

type PluginDepRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Client 为云端联动客户端，可注入自定义 HTTP 客户端与本地缓存目录。
type Client struct {
	BaseURL     string
	InstallID   string
	MachineID   string
	DeviceToken string
	Pub         ed25519.PublicKey
	Kid         string
	HTTP        *http.Client
	CacheDir    string
	// GrantedSKUs 为当前 License 授予的 SKU 列表；非空时插件清单请求追加 granted_skus
	// （授权中心按列表判定每个插件的 allowed，支持一证多 SKU）。
	GrantedSKUs []string
}

// NewClient 构造客户端，默认超时 3 秒。
func NewClient(baseURL, installID, machineID, deviceToken string, pub ed25519.PublicKey, kid string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"), InstallID: installID, MachineID: machineID,
		DeviceToken: deviceToken, Pub: pub, Kid: kid,
		HTTP: &http.Client{Timeout: CloudCallTimeout},
	}
}

// canonicalJSON 按 key 字典序输出无多余空白的 JSON，与授权中心签名对象一致。
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		buf.Write(b)
	case float64:
		buf.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
	case int:
		buf.WriteString(strconv.Itoa(x))
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonical(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}

// VerifyEnvelope 用云端公钥验签签名信封的 payload 规范 JSON，并核对 kid。
func VerifyEnvelope(env Envelope, pub ed25519.PublicKey, kid string) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("网关未配置有效的云端公钥")
	}
	if kid != "" && env.Kid != kid {
		return fmt.Errorf("%w：kid 不匹配（期望 %s，实际 %s）", ErrSignatureInvalid, kid, env.Kid)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrSignatureInvalid
	}
	canonical, err := canonicalJSON(env.Payload)
	if err != nil {
		return ErrSignatureInvalid
	}
	if !ed25519.Verify(pub, canonical, sig) {
		return ErrSignatureInvalid
	}
	return nil
}

// doRaw 统一发起云端 HTTP 请求并返回原始响应体；自动附加 device_token 与上行防重放头。
func (c *Client) doRaw(ctx context.Context, method, path string, body any) (int, []byte, error) {
	if c.BaseURL == "" {
		return 0, nil, errors.New("云端地址未配置")
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// 每次 Cloud Bridge 调用都携带可追踪的请求 ID；服务端会在响应和签名信封中回传同值。
	req.Header.Set("X-Request-Id", NewNonce())
	if c.DeviceToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.DeviceToken)
	}
	if c.InstallID != "" {
		req.Header.Set("X-Install-Id", c.InstallID)
	}
	if c.MachineID != "" {
		req.Header.Set("X-Machine-Id", c.MachineID)
	}
	now := time.Now().Unix()
	req.Header.Set("X-Timestamp", strconv.FormatInt(now, 10))
	req.Header.Set("X-Nonce", NewNonce())

	cli := c.HTTP
	if cli == nil {
		cli = &http.Client{Timeout: CloudCallTimeout}
	}
	resp, err := cli.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// doJSON 在 doRaw 基础上解析统一 {code,message,request_id,data} 契约，
// 同时兼容旧版 {success,data,message} 响应。
func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) (int, error) {
	respStatus, raw, err := c.doRaw(ctx, method, path, body)
	if err != nil {
		return respStatus, err
	}
	var env struct {
		Success   *bool           `json:"success"`
		Code      *int            `json:"code"`
		Data      json.RawMessage `json:"data"`
		Message   string          `json:"message"`
		RequestID string          `json:"request_id"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return respStatus, fmt.Errorf("云端响应格式错误：%w", err)
	}
	// code=0 是新契约的唯一成功标志；缺少 code 时回退到 success 兼容字段。
	success := false
	if env.Code != nil {
		success = *env.Code == 0
	} else if env.Success != nil {
		success = *env.Success
	}
	switch respStatus {
	case http.StatusUnauthorized:
		return respStatus, ErrUnauthorized
	case http.StatusForbidden:
		if strings.Contains(env.Message, "套餐") {
			return respStatus, ErrSKUForbidden
		}
		return respStatus, fmt.Errorf("403 FORBIDDEN：%s", env.Message)
	case http.StatusConflict:
		return respStatus, fmt.Errorf("%w：%s", ErrReplayDetected, env.Message)
	}
	if respStatus < 200 || respStatus >= 300 || !success {
		return respStatus, fmt.Errorf("云端调用失败（HTTP %d）：%s", respStatus, env.Message)
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return respStatus, err
		}
	}
	return respStatus, nil
}

// ExchangeDeviceToken 凭授权编号与机器码换取/轮换 device_token。
func (c *Client) ExchangeDeviceToken(ctx context.Context, licID, machineID string) (string, error) {
	var data struct {
		DeviceToken string `json:"device_token"`
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/cloud/device/token", map[string]any{
		"lic_id": licID, "machine_id": machineID, "install_id": c.InstallID,
	}, &data)
	if err != nil {
		return "", err
	}
	if data.DeviceToken == "" {
		return "", errors.New("云端未返回 device_token")
	}
	c.DeviceToken = data.DeviceToken
	return data.DeviceToken, nil
}

// Heartbeat 上报状态并拉取下行动作与增量撤销列表：
// 验签失败的动作按 §2.3 丢弃并计入 SignatureErrors；云端不可达时返回本地缓存（FromCache=true）。
func (c *Client) Heartbeat(ctx context.Context, state HeartbeatState) (*HeartbeatResult, error) {
	q := url.Values{}
	if state.Since > 0 {
		q.Set("since", strconv.FormatInt(state.Since, 10))
	}
	path := "/api/cloud/heartbeat"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	body := map[string]any{
		"install_id":         c.InstallID,
		"machine_id":         c.MachineID,
		"core_version":       state.CoreVersion,
		"state":              state.State,
		"license_version":    state.LicenseVersion,
		"config_fingerprint": state.ConfigFingerprint,
		"plugin_versions":    state.PluginVersions,
		"uptime_sec":         state.UptimeSec,
		"pending_actions":    state.PendingActions,
		"ts":                 time.Now().Unix(),
	}
	var data struct {
		ServerTime      int64              `json:"server_time"`
		NextIntervalSec int64              `json:"next_interval_sec"`
		Actions         []DownstreamAction `json:"actions"`
		RevokedLicenses []RevokedLicense   `json:"revoked_licenses"`
	}
	_, err := c.doJSON(ctx, http.MethodPost, path, body, &data)
	if err != nil {
		cached := c.loadCache()
		cached.FromCache = true
		return cached, err
	}
	res := &HeartbeatResult{
		ServerTime: data.ServerTime, NextIntervalSec: data.NextIntervalSec,
		RevokedLicenses: data.RevokedLicenses,
	}
	if res.NextIntervalSec < 30 {
		res.NextIntervalSec = 60
	}
	for _, act := range data.Actions {
		if err := VerifyEnvelope(act.Payload, c.Pub, c.Kid); err != nil {
			res.SignatureErrors = append(res.SignatureErrors, act.ActionID+": "+err.Error())
			continue // 验签失败丢弃该载荷，不加载
		}
		res.Actions = append(res.Actions, act)
	}
	c.saveCache(res)
	return res, nil
}

// ReportUsage 上报一个聚合用量窗口，兼容服务端单条载荷。
func (c *Client) ReportUsage(ctx context.Context, report UsageReport) error {
	if report.MachineID == "" {
		report.MachineID = c.MachineID
	}
	if report.MachineID == "" {
		return errors.New("用量上报失败：machine_id 不能为空")
	}
	if report.Requests < 0 || report.Tokens < 0 || report.Cost < 0 || report.WindowEnd < report.WindowStart {
		return errors.New("用量上报失败：数值或时间窗口无效")
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/usage", report, nil)
	return err
}

// ReportUsageBatch 以 CLOUD-BRIDGE v1 批量格式上报用量；每批最多 500 条。
func (c *Client) ReportUsageBatch(ctx context.Context, reports []UsageReport) error {
	if len(reports) == 0 || len(reports) > 500 {
		return errors.New("用量批量上报失败：记录数必须为 1 到 500")
	}
	for i := range reports {
		if reports[i].MachineID == "" {
			reports[i].MachineID = c.MachineID
		}
		if reports[i].MachineID == "" || reports[i].Model == "" || reports[i].Requests < 0 || reports[i].Tokens < 0 || reports[i].Cost < 0 || reports[i].WindowEnd < reports[i].WindowStart {
			return fmt.Errorf("用量批量上报失败：第 %d 条记录无效", i+1)
		}
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/usage", map[string]any{"reports": reports}, nil)
	return err
}

// ReportHealth 上报单条渠道健康聚合指标。
func (c *Client) ReportHealth(ctx context.Context, health ChannelHealth) error {
	if health.Channel == "" || health.SampleCount <= 0 || health.SuccessRate < 0 || health.SuccessRate > 1 || health.AvgLatencyMS < 0 {
		return errors.New("健康上报失败：指标无效")
	}
	body := map[string]any{
		"machine_id": c.MachineID, "channel": health.Channel,
		"success_rate": health.SuccessRate, "avg_latency_ms": health.AvgLatencyMS,
		"error_types": health.ErrorTypes, "sample_count": health.SampleCount,
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/health", body, nil)
	return err
}

// ReportTelemetry 仅在显式启用时上报白名单字段；关闭时不发起任何网络请求。
func (c *Client) ReportTelemetry(ctx context.Context, cfg TelemetryConfig, payload map[string]any) error {
	if !cfg.Enabled {
		return nil
	}
	if c.MachineID == "" {
		return errors.New("遥测上报失败：machine_id 不能为空")
	}
	whitelist := cfg.Whitelist
	if len(whitelist) == 0 {
		whitelist = DefaultWhitelist()
	}
	body := Sanitize(payload, whitelist)
	body["machine_id"] = c.MachineID
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/telemetry/report", body, nil)
	return err
}

// AckAction 上报下行动作执行结果。
func (c *Client) AckAction(ctx context.Context, actionID string, success bool, detail string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/api/cloud/action/result", map[string]any{
		"action_id": actionID, "success": success, "detail": detail,
	}, nil)
	return err
}

// RequestUnbind 提交设备解绑审批（必须运营审批，不允许自助即时解绑），返回审批单 ID。
func (c *Client) RequestUnbind(ctx context.Context, licID, reason string) (string, error) {
	var data struct {
		Request struct {
			ID string `json:"id"`
		} `json:"request"`
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/cloud/license/unbind/apply", map[string]any{
		"lic_id": licID, "install_id": c.InstallID, "machine_id": c.MachineID, "reason": reason,
	}, &data)
	return data.Request.ID, err
}

// PluginManifest 拉取插件清单并验签顶层信封；仅返回 allowed=true 且 compatible=true 的插件。
func (c *Client) PluginManifest(ctx context.Context, sku, tags, coreVersion string) ([]PluginItem, error) {
	q := url.Values{}
	q.Set("install_id", c.InstallID)
	if len(c.GrantedSKUs) > 0 {
		q.Set("granted_skus", strings.Join(c.GrantedSKUs, ","))
	}
	if sku != "" {
		q.Set("sku", sku)
	}
	if tags != "" {
		q.Set("tags", tags)
	}
	if coreVersion != "" {
		q.Set("core_version", coreVersion)
	}
	// 插件清单按 CLOUD-BRIDGE §2.3 返回顶层签名信封（data 中为同一信封，供兼容解析）。
	_, raw, err := c.doRaw(ctx, http.MethodGet, "/api/cloud/plugin/manifest?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if env.Sig == "" {
		var wrapped struct {
			Success bool     `json:"success"`
			Message string   `json:"message"`
			Data    Envelope `json:"data"`
		}
		if err := json.Unmarshal(raw, &wrapped); err != nil || !wrapped.Success {
			return nil, fmt.Errorf("插件清单响应异常：%s", wrapped.Message)
		}
		env = wrapped.Data
	}
	if err := VerifyEnvelope(env, c.Pub, c.Kid); err != nil {
		return nil, err
	}
	list, _ := env.Payload["plugins"].([]any)
	items := make([]PluginItem, 0, len(list))
	for _, raw := range list {
		b, _ := json.Marshal(raw)
		var p PluginItem
		if err := json.Unmarshal(b, &p); err != nil {
			continue
		}
		if p.Allowed && p.Compatible && !p.Revoked {
			items = append(items, p)
		}
	}
	return items, nil
}

// DownloadPlugin 下载插件 zip 并做三重校验：HTTP 状态、SHA256、zip 内 manifest.json Ed25519 签名；
// 全部通过后才原子落盘，否则丢弃（PLUGIN-DISTRIBUTION.md §2/§7）。
func (c *Client) DownloadPlugin(ctx context.Context, name, version, dest string) error {
	_, err := c.DownloadPluginWithSig(ctx, name, version, dest)
	return err
}

// DownloadPluginWithSig 与 DownloadPlugin 相同，并返回已通过校验的 manifest 签名（Base64）。
// 供网关侧 plugin-host 安装时再次对 manifest.json 原始字节验签（InstallZip 需要 sig 参数）。
func (c *Client) DownloadPluginWithSig(ctx context.Context, name, version, dest string) (string, error) {
	q := url.Values{}
	q.Set("name", name)
	if version != "" {
		q.Set("version", version)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/cloud/plugin/download?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("X-Request-Id", NewNonce())
	if c.DeviceToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.DeviceToken)
	}
	if c.InstallID != "" {
		req.Header.Set("X-Install-Id", c.InstallID)
	}
	if c.MachineID != "" {
		req.Header.Set("X-Machine-Id", c.MachineID)
	}
	req.Header.Set("X-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("X-Nonce", NewNonce())
	cli := c.HTTP
	if cli == nil {
		cli = &http.Client{Timeout: CloudCallTimeout}
	}
	resp, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载插件失败（HTTP %d）", resp.StatusCode)
	}
	const maxPluginZipBytes = 48 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPluginZipBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPluginZipBytes {
		return "", ErrPluginIntegrity
	}
	sum := sha256.Sum256(data)
	wantSHA256 := strings.TrimSpace(resp.Header.Get("X-Plugin-SHA256"))
	if wantSHA256 == "" || !strings.EqualFold(hex.EncodeToString(sum[:]), wantSHA256) {
		return "", ErrPluginIntegrity
	}
	sig := resp.Header.Get("X-Plugin-Sig")
	if len(sig) == 0 {
		return "", ErrSignatureInvalid
	}
	// 校验 zip 内 manifest.json 原始字节的 Ed25519 签名（与授权中心 .sig 一致）。
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrPluginIntegrity
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return "", ErrSignatureInvalid
	}
	verified := false
	for _, f := range zr.File {
		if strings.TrimPrefix(f.Name, "./") != "manifest.json" || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", ErrPluginIntegrity
		}
		raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		_ = rc.Close()
		if err != nil || !ed25519.Verify(c.Pub, raw, sigBytes) {
			return "", ErrSignatureInvalid
		}
		verified = true
		break
	}
	if !verified {
		return "", ErrPluginIntegrity
	}
	if dest == "" {
		return sig, nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return "", err
	}
	tmp := dest + ".tmp." + NewNonce()
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return sig, nil
}

// saveCache 将最近一次成功心跳的 actions 与撤销列表写入本地缓存（断网降级用）。
func (c *Client) saveCache(res *HeartbeatResult) {
	if c.CacheDir == "" {
		return
	}
	_ = os.MkdirAll(c.CacheDir, 0700)
	payload := map[string]any{"actions": res.Actions, "revoked_licenses": res.RevokedLicenses, "server_time": res.ServerTime}
	b, err := json.Marshal(payload)
	if err == nil {
		_ = os.WriteFile(filepath.Join(c.CacheDir, "heartbeat-cache.json"), b, 0600)
	}
}

// loadCache 读取本地心跳缓存。
func (c *Client) loadCache() *HeartbeatResult {
	res := &HeartbeatResult{}
	if c.CacheDir == "" {
		return res
	}
	b, err := os.ReadFile(filepath.Join(c.CacheDir, "heartbeat-cache.json"))
	if err != nil {
		return res
	}
	_ = json.Unmarshal(b, res)
	return res
}
