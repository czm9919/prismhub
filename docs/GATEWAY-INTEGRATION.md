# 网关主进程接入 PrismHub（GATEWAY-INTEGRATION）

> 适用对象：本地网关主进程（`new-api-hc63`，可执行文件 `hc-gateway.exe`）。
> 对应协议：`CLOUD-BRIDGE.md`（云-端联动）、`PLUGIN-DISTRIBUTION.md`（插件分发闭环）。

## 1. 集成形态

网关仓库新增独立包 `prismhub/`（`github.com/QuantumNous/new-api/prismhub`），只做「胶水」：

| 文件 | 职责 |
| --- | --- |
| `prismhub/config.go` | `PRISMHUB_*` 环境变量解析；未开启 `PRISMHUB_ENABLED` 时零副作用 |
| `prismhub/state.go` | 设备身份 `install_id` / `machine_id`、`device_token`、SKU/插件门控值、撤销记录持久化（原子写 `state.json`） |
| `prismhub/bridge.go` | 激活、心跳循环、插件同步、下行动作分派、增量撤销、状态快照 |
| `prismhub/hook.go` | 转发请求的插件钩子中间件 `RequestGuard()`，命中拦截返回 403 |

依赖关系（`go.mod` 本地 `replace`）：

```
new-api-hc63 → github.com/prismhub/plugin-host → github.com/prismhub/plugin-sdk
             → github.com/prismhub/gateway-cloud
replace: ../../prismhub/{gateway-cloud,plugin-host,plugin-sdk}
```

`main.go` 在注册路由之前挂载钩子中间件（未启用时 `Init` 返回 `nil`，完全不执行）：

```go
if prismhubRT := prismhub.Init(common.Version, os.Getenv, func(s string) { common.SysLog(s) }); prismhubRT != nil {
    defer prismhubRT.Stop()
    server.Use(prismhubRT.RequestGuard())
}
```

## 2. 环境变量

| 变量 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `PRISMHUB_ENABLED` | 是 | `false` | `1/true` 开启联动；未开启时网关行为与接入前完全一致 |
| `PRISMHUB_CLOUD_BASE` | 是 | — | 授权中心地址，例如 `http://192.168.31.150:18088` |
| `PRISMHUB_PUBKEY` / `PRISMHUB_PUBKEY_FILE` | 是（验签/下载插件） | — | 授权中心 `/public-key` 的 `public_key`（Base64 或十六进制 32 字节） |
| `PRISMHUB_KID` | 否 | `k1` | 公钥版本 |
| `PRISMHUB_LICENSE_ID` | 二选一 | — | 未配置 `DEVICE_TOKEN` 时用于自动激活并换取 `device_token` |
| `PRISMHUB_DEVICE_TOKEN` | 二选一 | — | 已有设备令牌时可直接注入，跳过激活 |
| `PRISMHUB_SKU` | 否 | 从 License 载荷读取 | 逗号分隔；覆盖/补充本地认定的 SKU 列表 |
| `PRISMHUB_CORE_VERSION` | 否 | 构建版本 → `VERSION` 文件 | 用于插件 `min_core_version` 兼容判定；非语义版本（如 `hc72`）自动回落到 `VERSION`（`v3.4.0` → `3.4.0`） |
| `PRISMHUB_DATA_DIR` | 否 | `./prismhub-data` | 状态/缓存/插件根目录 |
| `PRISMHUB_PLUGIN_DIR` | 否 | `<DATA_DIR>/plugins` | 插件宿主目录（注册表、已装版本、下载临时包） |
| `PRISMHUB_STATE_FILE` | 否 | `<DATA_DIR>/state.json` | 设备身份与授权状态 |
| `PRISMHUB_HOOK_ENABLED` | 否 | `true` | 是否启用转发请求的插件拦截钩子 |
| `PRISMHUB_HOOK_TIMEOUT_MS` | 否 | `1500` | 单次钩子分派总超时；超时按 fail-open 放行 |
| `PRISMHUB_SYNC_INTERVAL_SEC` | 否 | `900` | 插件清单周期同步间隔；心跳 `plugin_update` 也会立即触发 |
| `PRISMHUB_ALLOW_UNSIGNED` | 否 | `false` | 仅本地开发跳过插件验签，生产禁止开启 |

## 3. 运行时行为

1. **启动**：`Init` 读取配置 → 加载/生成设备身份并落盘 `state.json` → 初始化插件宿主（`plugin-host`，按持久化 SKU 门控）并 `StartAll()` → 启动三个后台协程：心跳循环、首次激活与同步、周期插件同步。云端不可达时只记录日志，不影响本地转发。
2. **激活**：本地无 `device_token` 且配置了 `PRISMHUB_LICENSE_ID` 时调用 `POST /api/license/activate`（带 `install_id`/`machine_id`/`nonce`/`ts` 防重放字段），保存 `device_token`，并从签名载荷读取 `sku` 刷新门控（自动启动已授权插件）。失败按 1s→2min 指数退避重试。
3. **心跳**：复用 `gateway-cloud.HeartbeatRunner`——启动立即发送一次，之后 60s±10% 抖动；云端 `next_interval_sec` 在 30~300s 内动态生效；失败 1s→5min 指数退避；上报 `core_version`、`state`（online/revoked）、`license_version`、`config_fingerprint`、`plugin_versions`、`uptime_sec`、`pending_actions`。心跳返回 `40101`（令牌失效）时清空令牌并异步重新激活。
4. **插件同步**（`SyncOnce`）：`GET /api/cloud/plugin/manifest`（带 `granted_skus` 与 `core_version`，顶层信封验签）→ 从清单中 `allowed=true` 的条目收集其 `required_sku`，与 License SKU 合并写入 `state.json` 的 `required_skus` 并刷新宿主门控（授权中心按 `SKU.Plugins` 判定、manifest 声明 `required_sku`，两侧命名解耦）→ 对已授权且版本有变化的插件调用 `DownloadPluginWithSig`（保存 manifest 签名，内部校验 HTTP 状态、SHA256、zip 内 `manifest.json` Ed25519 签名）→ `pluginhost.InstallZip(zip, sig, sha256)` → `Activate(name, version)`。中途失败保留旧版本运行。
5. **下行动作**（`handleAction`，二次验签后执行）：
   - `plugin_update`：立即执行一次 `SyncOnce`，回执结果；
   - `config_apply` / `policy_update`：记录并回执接收；
   - `upgrade`：记录目标版本，等待运维执行；
   - 未知类型：记录并忽略（回执成功，避免云端无限重发）。
6. **增量撤销**（`onRevoked`）：写入本地 `revoked_ids`；若撤销列表命中本机 `lic_id` 或 `machine_id`，立即 `SetGrantedSKUs(nil)` 停用全部商业插件，`state` 上报为 `revoked`。
7. **请求钩子**（`RequestGuard`）：仅处理 `POST` 且路径以 `/v1/`、`/v1beta/`、`/pg/`、`/mj/` 开头的 JSON 请求；提取 `content/prompt/system/input/instructions/text/query/question` 字段文本（上限 16KB）交给插件宿主 `DispatchHook("hook.request", ...)`；读取正文后原样还原；非 JSON、超大（>2MB）或非转发路径直接放行；插件异常/超时 fail-open 放行；任一插件 `pass=false` 返回：

   ```json
   HTTP 403
   {"error":{"message":"请求被本地插件拦截：赌博（建议拦截）","type":"new_api_error","param":"","code":"plugin_blocked"}}
   ```

## 4. 上线与验收

```bash
# 1) 构建前端内嵌产物（web/dist 不入库，构建主程序前必须先产出 index.html；
#    若工作区前端处于未完成改造导致依赖缺失，用最近一次可构建提交的 web 目录构建后复制 dist）
cd new-api-hc63/web && bun run build && cd ..
# 2) 构建集成后的网关二进制（VERSION 文件用于语义版本回落，见 PickCoreVersion）
go build -trimpath -ldflags "-s -w -X github.com/QuantumNous/new-api/common.Version=hc72" -o hc-gateway.exe .

# 2.1) 未启用联动的等价启动方式（与接入前行为一致）
set PRISMHUB_ENABLED=false

# 3) 以环境变量启动（示例，公钥取自 http://<授权中心>/public-key 的 data.public_key）
set PRISMHUB_ENABLED=true
set PRISMHUB_CLOUD_BASE=http://192.168.31.150:18088
set PRISMHUB_LICENSE_ID=<已签发且未绑定的 pro_bundle/enterprise 授权编号>
set PRISMHUB_PUBKEY=<Base64 公钥>
set PRISMHUB_DATA_DIR=D:/workbuddy/2026-10-12-19-15-15/gateway-deploy/prismhub-data
hc-gateway.exe --port 3000 --log-dir ./logs
```

日志中应依次出现（前缀 `[SYS]`）：

```
PrismHub 运行时已启动：core=hc72 cloud=... skus=[] 插件 started=0 skipped=0 failed=0
激活成功：lic=... skus=[pro_bundle] 已启用插件=[...]
插件已安装：advanced-channel@1.2.1（1 个已装版本）
插件已启动：advanced-channel@1.2.1（PID ...）
插件已安装：guard-audit@1.1.4（1 个已装版本）
插件已启动：guard-audit@1.1.4（PID ...）
插件同步完成：清单 2 项，更新 2 项，失败 0 项
插件已启动：guard-audit@1.1.4（PID ...）
心跳已恢复连接授权中心
```

验收点：
- `GET http://<网关>:3000/v1/models` 或任意已配置渠道的 `POST /v1/chat/completions`：正常内容返回 200；包含拦截词的内容返回 403 `plugin_blocked`（若已安装 `guard-audit`）；
- 授权中心后台审计/设备列表可见该 `machine_id` 的心跳与动作回执；
- 在授权中心撤销该授权并等下一次心跳/插件同步后，网关日志出现「本机授权已被撤销，已停用全部商业插件」。

## 5. 安全与降级

- 网关不持有任何私钥；所有下行载荷必须先通过 Ed25519 验签，验签失败按 `40903` 丢弃。
- 心跳与插件下载默认 3s 超时；钩子默认 1.5s 超时；任何云端故障只影响同步时效，不影响转发。
- 插件在独立进程运行，受 `plugin-host` 门控与回滚保护；进程崩溃/超时自动回滚上一版本。
- `PRISMHUB_ALLOW_UNSIGNED` 仅供本地开发，生产环境必须保持关闭。
