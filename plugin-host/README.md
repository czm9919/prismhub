# PrismHub 插件运行时宿主（plugin-host）

独立 Go 模块 `github.com/prismhub/plugin-host`（go 1.22，仅依赖 `plugin-sdk` 与标准库）。
补齐插件分发的最后一环：**把授权中心签发、gateway-cloud 下载验签后的插件包，真正以独立进程加载进网关并分派钩子**。

## 在链路中的位置

```
授权中心（发布/签名/灰度/SKU 门控）
   ↓ POST /api/admin/plugins/publish
gateway-cloud（下载 + SHA256 + manifest Ed25519 验签）
   ↓ zip + 签名（X-Plugin-Sig / .sig）
plugin-host（本模块：安装验签 → SKU/兼容/依赖门控 → 独立进程 → stdio JSON → 失败回滚）
```

## 设计底线（PLUGIN-DISTRIBUTION.md）

1. **独立进程**：仅加载 `runtime: "process"` 插件；入口文件必须位于插件目录内；不改写核心二进制，不 import 核心包。
2. **验签强制**：安装时对 zip 内 `manifest.json` 原始字节做 Ed25519 验签（支持 Base64 / 十六进制 `.sig`）；未配置公钥默认拒绝，只有显式 `AllowUnsigned`（本地开发）才跳过。
3. **SKU 门控禁用而非崩溃**：未授权 SKU / 核心版本不兼容 / 依赖缺失时插件不启动，`StartAll` 归入 `Skipped`；运行中收回 SKU 会立即停用该插件。
4. **失败自动回滚**：插件崩溃、超时（默认 3s）或进程退出时，自动回滚到上一已安装版本并重启；回滚也失败则禁用并记录 `LastError`，核心继续运行。
5. **安全解压**：检查 SHA256（可选）、拒绝绝对路径、`..` 穿越、超大条目与非 zip 内容；`manifest.json` 缺失直接拒绝。
6. **依赖顺序**：安装时校验依赖已安装且版本满足；依赖未就绪拒绝安装。

## 快速使用

```go
pub := base64.StdEncoding.DecodeString(pubB64) // 来自授权中心 /public-key
h, err := pluginhost.New(pluginhost.Options{
    Dir:         "/var/lib/prismhub/plugins",
    CoreVersion: "1.4.2",
    GrantedSKUs: []string{"prismhub.pro"}, // 来自当前 License
    PublicKey:   ed25519.PublicKey(pub),
    Kid:         "k1",
    CallTimeout: 3 * time.Second,
    Logf:        log.Printf,
})
defer h.Close()

// 1) 安装：gateway-cloud 已把 zip 落盘，sig 取自 X-Plugin-Sig（或 /api/cloud/plugin/signature）
m, err := h.InstallZip("/var/lib/prismhub/plugins/guard-audit.zip", sigB64, "")
// 2) 首次安装自动激活；升级时显式切换（失败自动回滚）
err = h.Activate("guard-audit", "1.1.3")
// 3) 请求/响应钩子分派（任一插件判定不通过即 Blocked）
dec := h.DispatchHook(ctx, "hook.request", userContent)
if dec.Blocked { /* 拦截并按 dec.Results 记录审计 */ }
// 4) 直接调用插件操作（advanced-channel: list_channels / invoke；enterprise-sso: verify / groups）
out, err := h.Call(ctx, "advanced-channel", map[string]any{"op": "list_channels"})
// 5) License 变更后更新门控（自动停用/补启动）
rep := h.SetGrantedSKUs(newSKUs)
// 6) 状态面板数据
for _, st := range h.Status() { /* st.Gated / st.Compatible / st.Running / st.LastError */ }
```

### 生命周期行为

| 场景 | 行为 |
| --- | --- |
| 首次 `InstallZip`（该插件无激活版本） | 安装并尝试启动；被门控/不兼容时静默禁用，不影响安装结果与其它插件 |
| 安装更新版本 | 仅解压并登记版本，不自动切换；调用 `Activate(name, version)` 切换，启动失败自动回滚旧版本 |
| `StartAll()` | 按注册表启动所有已授权且兼容的插件；门控/不兼容/缺依赖归入 `Skipped` |
| `Call` 时插件未运行 | 自动按门控校验后惰性启动 |
| 插件崩溃 / 超时 / 写管道失败 | 终止进程 → 回滚到低一语义版本并重启 → 记录 `LastError` |
| 插件返回 `{"error": "..."}` | 视为业务错误透传给调用方（进程保持运行），钩子分派时记入 `Errors` |
| `SetGrantedSKUs` 收回 SKU | 立即停止不再授权的插件 |
| 进程退出 `Close()` | 停止所有插件子进程 |

### 插件协议

逐行 JSON 请求/响应（与 `plugins/` 下三个示例一致）：

```json
// 请求（stdin）
{"op": "hook.request", "content": "用户输入"}
// 响应（stdout）
{"op": "hook.request", "pass": false, "hits": ["赌博"], "risk_level": "high", "suggestion": "..."}
// 业务错误
{"error": "未知操作"}
```

宿主启动插件时会注入环境变量 `PRISM_PLUGIN_NAME`、`PRISM_PLUGIN_VERSION` 以及 `Options.Env`。
入口文件解析兼容跨平台命名：生产包 `manifest.json` 的 `entrypoint` 为 `bin/<name>`，包内同时提供 `bin/<name>`（Linux amd64）与 `bin/<name>.exe`（Windows amd64）；Linux 直接命中前者，Windows 自动补 `.exe` 命中后者。

## 实测结果

```text
gofmt -l .            # 无输出
go vet ./...          # 通过
go build ./...        # 通过
go test -count=1 ./... # ok github.com/prismhub/plugin-host（9 个用例 + 真实插件包联调跳过/可选）
```

单元测试覆盖（`host_test.go`，以测试二进制自身充当独立插件进程）：
- 签名校验（错误签名、缺签名、SHA256 不符）、非法权限清单、入口/zip 路径穿越拦截；
- SKU 门控（未授权禁用不崩溃、`SetGrantedSKUs` 授权后启动、收回后停用）；
- 钩子分派（放行 / 拦截 / 插件业务错误记入 `Errors`）与动作调用（`echo`）；
- 依赖缺失拒绝安装、依赖满足后可安装并运行；核心版本过低标记不兼容并跳过启动；
- 崩溃自动回滚上一版本并恢复调用；调用超时终止进程且下次惰性重启；
- 注册表与已装版本跨宿主重启持久化；`AllowUnsigned` 仅显式开启时生效。

真实插件包联调（`live_test.go`，`TestLiveOfficialPlugin`）：

```bash
# 从线上授权中心下载 guard-audit 的 zip + X-Plugin-Sig，与 /public-key 一起注入
PRISMHUB_LIVE_ZIP=/tmp/guard-audit-1.1.3.zip \
PRISMHUB_LIVE_SIG='<X-Plugin-Sig>' \
PRISMHUB_LIVE_PUBKEY='<public_key>' \
go test -count=1 -run TestLiveOfficialPlugin -v ./...
```

实测通过：授权中心线上包验签 → 安装 → 启动真实 `guard-audit.exe` 独立进程（PID 正常）→
`hook.request` 含「赌博」内容返回 `pass=false / risk_level=high` 拦截，正常内容放行。
