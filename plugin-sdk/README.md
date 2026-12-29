# PrismHub 插件 SDK（Go）

> PrismHub —— 一个请求，多条路径。核心 AGPL-3.0 开源免费，商业插件收费。

本目录提供 PrismHub 插件生态的 Go SDK 与 **manifest v2** 规范。SDK 只定义数据契约与校验工具，帮助网关安全地识别、鉴权、加载插件，以及帮助插件作者正确声明能力。

---

## 1. SDK 用途

- 提供 `Manifest` 结构体与 `LoadManifest` / `Validate` 等校验函数，供网关加载插件前做统一检查；
- 提供 `CheckCompat`、`CheckSKU`、`VerifySignature` 等门控与验签工具；
- 提供最小示例插件，演示商业插件如何以独立进程方式接入。

模块路径：`github.com/prismhub/plugin-sdk`，仅依赖 Go 标准库，无外部依赖。

---

## 2. 法务边界：为什么必须独立进程

PrismHub 核心以 AGPL-3.0 开源。为保持商业插件的独立闭源合法性，法务要求：

- 商业插件**必须是独立进程**，通过公开 API（本地 Socket / HTTP / 标准输入输出）与核心通信；
- **不得 import 核心内部包**，不得与核心编译成同一个二进制；
- 核心只读 manifest + 公开 API，不链接插件实现。

因此本 SDK 只放数据契约与校验，不含任何核心内部逻辑，商业插件可安全引用而不污染授权边界。

---

## 3. 快速开始

```bash
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugin-sdk

# 格式化
gofmt -w .

# 构建全部包（含示例插件）
go build ./...

# 运行单元测试
go test ./...
```

在自己的 Go 代码中使用：

```go
import pluginsdk "github.com/prismhub/plugin-sdk"

m, err := pluginsdk.LoadManifest("manifest.json")
if err != nil { /* 处理读取/必填字段错误 */ }
if err := pluginsdk.Validate(m); err != nil { /* 处理语义校验错误 */ }
if err := pluginsdk.CheckCompat(m, "v1.3.0"); err != nil { /* 核心版本过低 */ }
if !pluginsdk.CheckSKU(m, grantedSKUs) { /* 未授权，拒绝加载 */ }
if err := pluginsdk.VerifySignature("manifest.json", "manifest.sig", pub); err != nil { /* 验签失败 */ }
```

---

## 4. manifest 字段速查

完整规范见 [MANIFEST-v2.md](./MANIFEST-v2.md)，完整示例见 [manifest.example.json](./manifest.example.json)（含免费 `price-sync` 与商业 `guard-audit` 两个插件）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 唯一标识，小写字母/数字/点/连字符 |
| `version` | string | 是 | 插件语义版本 `v?主.次.修订` |
| `display_name` | string | 否 | 展示名称 |
| `description` | string | 否 | 简介 |
| `author` | string | 否 | 作者/厂商 |
| `entrypoint` | string | 是 | 可执行入口（相对插件目录） |
| `runtime` | string | 是 | 运行时类型，如 `process` |
| `permissions` | string[] | 否 | 权限白名单，详见规范第 3 节 |
| `required_sku` | string | 否 | 空=免费放行；非空需命中授权 SKU |
| `min_core_version` | string | 否 | 最低核心版本，如 `v1.2.0` |
| `dependencies` | object[] | 否 | 依赖插件 `{name, version}` |
| `signature` | string | 否 | 签名（十六进制）；验签对象为 manifest 原始字节 |

常见权限：`http_outbound`、`config_read`、`config_write`、`metrics_write`、`log_write`、`hook.request`、`hook.response`、`model_invoke`、`storage_read`、`storage_write`、`billing_read`。

---

## 5. 如何签名

签名对象为 **manifest 文件的原始字节**，使用 Ed25519：

```go
pub, priv, _ := ed25519.GenerateKey(rand.Reader)
// 发布方：对 manifest 原始字节签名，写入 .sig
pluginsdk.SignManifest("manifest.json", "manifest.sig", priv)
// 加载方：用内置公钥验签
pluginsdk.VerifySignature("manifest.json", "manifest.sig", pub)
```

配套分发包约定：`<name>-<version>.zip` 随附 `.sig` 签名文件；网关验签通过后才加载，失败按分发规范回滚。

---

## 6. 如何接入网关

1. 插件作者编写 `manifest.json`，声明 `name`/`version`/`entrypoint`/`runtime` 与所需权限、SKU、依赖；
2. 商业插件用私钥签名，发布包附 `.sig`；
3. 网关按第 3 节顺序校验：`LoadManifest` → `Validate` → `VerifySignature` → `CheckCompat` → `CheckSKU`；
4. 全部通过后以**独立进程**启动 `entrypoint`，通过 `PLUGIN_SOCKET` 等公开通道通信，核心不 import 插件代码；
5. 示例插件见 [examples/guard-audit/main.go](./examples/guard-audit/main.go)：从环境变量 `MANIFEST_PATH`、`PLUGIN_SOCKET` 读取配置，逐行读取 stdin 的 JSON 作为 `hook.request`，附加审计标记后写回 stdout。

运行示例：

```bash
echo '{"model":"gpt-4","prompt":"hello"}' | \
  MANIFEST_PATH=./manifest.example.json PLUGIN_SOCKET=unix:///tmp/prism.sock \
  go run ./examples/guard-audit
```

---

## 7. 验证结果（实测）

在 `go1.27.1 windows/amd64`、`module go 1.22` 环境下实测（2026-12-21）：

- `gofmt -w .` 后 `gofmt -l .` 输出为空（全部已格式化）；
- `go build ./...` —— **通过**（BUILD OK）；
- `go test ./...` —— **通过**（`ok github.com/prismhub/plugin-sdk 0.205s`，示例包无测试文件）；
- `python json.load` 校验 `manifest.example.json` —— **合法**，含 2 个插件；
- 示例插件实际运行 —— 成功读取 `hook.request` JSON 并输出 `{"audit_result":"pass","audited_by":"guard-audit",...}`。

测试覆盖：LoadManifest 解析示例、必填字段缺失报错、Validate 拒绝未知权限、Validate 拒绝自依赖、CheckCompat 版本比较、CheckSKU 免费放行/商业拒绝、VerifySignature 正确签名通过且篡改后失败。
