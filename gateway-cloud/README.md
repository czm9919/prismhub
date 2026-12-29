# PrismHub 网关侧云-端桥接模块（gateway-cloud）

独立 Go 模块 `github.com/prismhub/gateway-cloud`，仅使用 Go 标准库（go 1.22，零外部依赖）。
提供网关与云端联动所需的**本地数据结构、指纹校验、退避算法、遥测脱敏与远程会话状态机**，不内置 HTTP 客户端，网络发送由调用方通过函数类型注入。

## 设计底线

1. **云端只发策略，本地做执行**：配置应用、漂移判定、遥测开关与会话鉴权全部在网关进程内完成。
2. **遥测默认关闭**：`TelemetryConfig.Enabled` 与 `ConfigManager.telemetryOn` 默认 `false`，仅用户显式开启后上报。
3. **隐私边界**：`Sanitize` 白名单过滤 + 递归剔除含 `key/password/token/secret/credential` 的键；不上传渠道密钥、模型 API Key、用户口令、License 私钥或精确设备/位置信息。
4. **断网全功能继续跑**：`Snapshot()` / `Restore()` 持久化已生效配置与最近 3 个历史版本，断网时直接用本地快照；心跳失败只推进退避，不阻塞数据面。
5. **下行内容先验签/验指纹**：`ApplyCloud` 必须提供期望指纹，不符即拒绝且保持当前配置不变；云端签名信封的 Ed25519 验签由调用方在入口完成（复用 `gateway-license` 的公钥验签风格）。

## 与协议文档的对应

| 模块文件 | 协议文档 | 覆盖内容 |
|---|---|---|
| `config.go` | `../docs/CLOUD-BRIDGE.md` §2.3/§3.1/§6、`../docs/CONFIG-SYNC.md` §1/§3/§4/§6 | 配置指纹（规范化 JSON + SHA256，剔除 `updated_at/nonce/runtime_status`）、云端应用校验、本地编辑与漂移检测、3 版本历史与回滚、断网快照 |
| `heartbeat.go` | `../docs/CLOUD-BRIDGE.md` §2.1/§4/§5 | 心跳/用量上报结构（snake_case、nonce、时间戳）、指数退避（1s 起步、5min 封顶、±20% 抖动、成功重置）、发送函数注入 |
| `heartbeat_loop.go` | `../docs/CLOUD-BRIDGE.md` §4.1/§4.3/§4.4/§5 | 可嵌入网关主进程的定时心跳循环：启动即发、60s ±10% 抖动、`next_interval_sec` 动态调整（30~300s）、失败退避、动作分派与回执、`pending_actions` 补发、缓存结果不重放、ctx 优雅退出 |
| `telemetry.go` | `../docs/TELEMETRY.md` §1/§2/§3 | 默认关闭配置、字段白名单与敏感键硬拦截、渠道健康按 `sample_count` 加权平均与分渠道聚合 |
| `remote.go` | `../docs/REMOTE-SESSION.md` §2~§7 | 8 位随机一次性授权码、用户手动确认才激活、最小权限范围、只读命令白名单、随时中断、自动过期、全量打码审计 |

> 说明：本模块按任务要求使用 8 位字母数字授权码（协议文档中的 6 位数字为参考形态），CodeTTL 默认 5 分钟、SessionTTL 默认 30 分钟，均可通过 `SessionManager` 字段调整；`DriftStatus` 提供 `InSync / Drifted / LocalAhead / Unknown` 四个枚举值（对应协议中的 `in_sync / local_drift / remote_ahead / unknown`）。

## 断网降级

- 心跳 `POST /v1/heartbeat` 失败 → `Backoff.Next()` 指数退避，网关核心转发照常；恢复成功调用 `Reset()`。
- 配置拉取失败 → 不调用 `ApplyCloud`，继续使用 `Current()` 指向的本地生效快照；重启后用 `Restore(snapshot)` 从磁盘恢复。
- 用量 `UsageReport` 先落本地队列，联网后由注入的 `UsageSender` 按 `X-Request-Id` 幂等补发。
- 遥测关闭或云端异常不影响路由、插件、授权。

## 隐私边界

- `Sanitize(data, whitelist)` 只放行白名单字段，且递归过滤敏感键（大小写不敏感）；空白名单不放行任何字段。
- `HeartbeatRequest` / `UsageReport` 只含机器码、指纹、版本、聚合用量，不含明文配置或密钥。
- `SessionAudit` 对授权码打码（`MaskCode`），命令与原因经 `Sanitize` 过滤，不记录密钥类字段；审计仅追加不删除。

## API 速查

### 配置同步（config.go）
```go
m := gatewaycloud.NewConfigManager()
fp := gatewaycloud.Fingerprint(data)
err := m.ApplyCloud(configJSON, fp)      // 指纹不符拒绝，旧快照入 history
err = m.LocalEdit(data)                  // 标记 source=local
st, err := m.DetectDrift(cloudFingerprint) // InSync / Drifted / LocalAhead / Unknown
err = m.Rollback()                       // 回滚最近历史并滚动版本
b, err := m.Snapshot(); err = m.Restore(b)
```
`SetTelemetryEnabled(bool)` / `TelemetryEnabled()` 管理显式遥测开关；`Current()` / `History()` 返回副本。

### 心跳与用量（heartbeat.go）
```go
b := gatewaycloud.NewBackoff(time.Second, 5*time.Minute)
d := b.Next()   // 失败退避；b.Reset() 成功重置
req := gatewaycloud.PrepareHeartbeat(gatewaycloud.HeartbeatRequest{
    MachineID: "sha256:...", Version: "1.0.0", Status: "offline",
}, time.Now(), m.Current().Fingerprint)
err := gatewaycloud.SendHeartbeat(mySender, b, req) // mySender: func(HeartbeatRequest) error
err = gatewaycloud.SendUsage(myUsageSender, report)
```

### 遥测与渠道健康（telemetry.go）
```go
cfg := gatewaycloud.NewTelemetryConfig() // Enabled == false
safe := gatewaycloud.Sanitize(rawData, cfg.Whitelist)
agg := gatewaycloud.NewHealthAggregator()
_ = agg.Add(gatewaycloud.ChannelHealth{Channel: "ch_1", SuccessRate: 0.95, AvgLatencyMS: 320, SampleCount: 20})
avg := agg.Average() // 按 SampleCount 加权
```

### 远程会话（remote.go）
```go
sm := gatewaycloud.NewSessionManager()
code := sm.IssueCode()                          // 8 位一次性码，5 分钟有效
active := sm.IsActive(code)                     // 未确认前为 false
err := sm.Confirm(code, "log_read,diagnostics_run") // 用户确认后激活，30 分钟有效
ok := sm.CommandAllowed(code, "ping")           // 白名单命令 + 审计
err = sm.Revoke(code)                           // 用户随时中断，立即失效
logs := sm.Audit()                              // 全量审计副本
```

### 云-端联动客户端（bridge_client.go）

```go
c := gatewaycloud.NewClient(baseURL, installID, machineID, deviceToken, pub, "k1")
c.CacheDir = "/var/lib/prismhub/cloud" // 断网时缓存上次心跳的 actions 与撤销列表
tok, _ := c.ExchangeDeviceToken(ctx, licID, machineID) // 激活后换取/轮换 device_token
res, err := c.Heartbeat(ctx, gatewaycloud.HeartbeatState{
    CoreVersion: "1.4.2", State: "online", Since: lastRevokedAt,
})
// res.Actions 已逐条验签（40903 的载荷被丢弃并计入 SignatureErrors）
// res.FromCache=true 表示云端不可达，已降级使用本地缓存，不阻塞数据面
_ = c.AckAction(ctx, res.Actions[0].ActionID, true, "applied")
plugins, _ := c.PluginManifest(ctx, "pro_bundle", "beta", "1.4.2")
_ = c.DownloadPlugin(ctx, "guard-audit", "1.1.3", "/var/lib/prismhub/plugins/guard-audit.zip")
uid, _ := c.RequestUnbind(ctx, licID, "更换设备") // 必须运营审批
```

- 所有云端调用超时 3s；上行写操作自动携带 `X-Timestamp`、`X-Nonce`、`X-Install-Id`、`X-Machine-Id` 与 `Bearer <device_token>`。
- 下行按 `CLOUD-BRIDGE.md` §2.3 验签规范 JSON 信封；插件包下载校验 `X-Plugin-SHA256` 与 zip 内 `manifest.json` 的 Ed25519 签名，全部通过才落盘。
- 跨服务联调：`PRISMHUB_LIVE_BASE=http://<host>:18088 PRISMHUB_LIVE_ADMIN_PW='...' go test -count=1 -v -run TestLiveBridgeE2E ./...`（未设环境变量自动跳过）。

### 定时心跳循环（heartbeat_loop.go）

网关主进程只需起一个协程，其余协议细节由 `HeartbeatRunner` 接管：

```go
c := gatewaycloud.NewClient(baseURL, installID, machineID, deviceToken, pub, "k1")
c.CacheDir = "/var/lib/prismhub/cloud"

runner := gatewaycloud.NewHeartbeatRunner(c)
runner.State = func(ctx context.Context) gatewaycloud.HeartbeatState {
    return gatewaycloud.HeartbeatState{CoreVersion: "1.4.2", State: "online"}
}
runner.HandleAction = func(ctx context.Context, act gatewaycloud.DownstreamAction) (bool, string) {
    // 按 act.Type 分派：config_apply / policy_update / plugin_update / upgrade ...
    return true, "applied"
}
runner.OnRevoked = func(ctx context.Context, items []gatewaycloud.RevokedLicense) {
    // 更新本地授权快照
}
go func() { _ = runner.Run(ctx) }() // ctx 取消即优雅退出
```

- 启动立即发送一次心跳，之后按 `60s ±10%` 抖动；云端返回的 `next_interval_sec` 在 `30~300s` 内动态生效。
- 失败走指数退避（1s→2s→…→5min 封顶），成功即重置；退避期间不阻塞网关数据面。
- 动作逐条经 `HandleAction` 执行后调用 `AckAction` 回执；回执失败的动作自动进入 `pending_actions` 下次心跳携带，成功后清除。
- `FromCache=true`（断网降级）的缓存结果**不会**重复执行旧动作、也不推进撤销游标。
- `RunOnce(ctx)` 供控制台「立即同步」手动触发；`PendingActions()` / `Since()` 暴露当前待确认动作与撤销游标。

## 实测结果

在本地环境执行（模块声明 `go 1.26.0`）：

```text
gofmt -l .            # 无输出，格式合规
go build ./...        # 通过
go test -count=1 ./... # ok github.com/prismhub/gateway-cloud（含 bridge_client 单测与可选跨服务联调）
go vet ./...          # 通过
```

测试覆盖：指纹稳定性与键顺序无关、ApplyCloud 指纹不符拒绝、LocalEdit 后 DetectDrift=Drifted、Rollback 恢复上一版本、Sanitize 递归剔除密钥字段、HealthAggregator 加权平均、Backoff 指数增长/上限/抖动、Sender 注入、Session 未确认/确认/撤销/过期全生命周期与审计、快照持久化与篡改拒绝。

### 插件清单与下载（网关主进程接入时使用）

- `Client.GrantedSKUs`：License 授予的 SKU 列表；非空时清单请求自动追加 `granted_skus`（支持一证多 SKU 门控）。
- `Client.PluginManifest(ctx, sku, tags, coreVersion)`：拉取并验签顶层签名信封，仅返回 `allowed && compatible && !revoked` 的插件。
- `Client.DownloadPlugin(ctx, name, version, dest)`：下载并校验 HTTP 状态 / `X-Plugin-SHA256` / zip 内 `manifest.json` 的 Ed25519 签名。
- `Client.DownloadPluginWithSig(...) (sig string, err error)`：同上，并返回已校验的 manifest 签名（Base64），供 `plugin-host.InstallZip(zip, sig, sha256)` 安装时再次验签。

网关主进程的完整接入方式（环境变量、心跳循环、请求钩子、插件同步）见 `../docs/GATEWAY-INTEGRATION.md`。
