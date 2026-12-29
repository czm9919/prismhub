# PrismHub 插件 Manifest v2 规范

> 品牌标语：**一个请求，多条路径**。
> 本规范定义 PrismHub 插件的描述文件 `manifest.json`（v2）的全部字段、取值约定与校验流程。
> 本规范适用于免费插件与商业插件；商业插件在法务上必须作为**独立进程**运行，仅通过公开 API 与核心通信。

---

## 1. 设计目标与法务边界

PrismHub 核心以 **AGPL-3.0** 开源免费；商业插件单独收费。为满足法务隔离边界，商业插件：

1. 必须是**独立进程**，通过公开 API（HTTP / 本地 Socket / 标准输入输出）与核心通信；
2. **不得 import 核心内部包**，不得与核心编译成同一个二进制；
3. manifest 是核心识别、鉴权、加载插件的**唯一可信入口**，所有字段在加载前都要校验。

manifest v2 就是这个边界的契约：核心只读 manifest + 公开 API，永不链接插件内部实现。

---

## 2. 字段总览

下表列出 `manifest.json` 根对象的全部字段。示例文件见 `manifest.example.json`（含免费插件 `price-sync` 与商业插件 `guard-audit` 两个例子）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 插件唯一标识，小写字母/数字/点/连字符，正则 `^[a-z0-9][a-z0-9._-]*$`。 |
| `version` | string | 是 | 插件自身语义版本，形如 `1.3.0` 或 `v1.3.0`。 |
| `display_name` | string | 否 | 展示名称，供管理后台与控制台显示。 |
| `description` | string | 否 | 一句话简介。 |
| `author` | string | 否 | 作者或厂商名称。 |
| `entrypoint` | string | 是 | 可执行入口，相对插件目录，如 `bin/guard-audit`。 |
| `runtime` | string | 是 | 运行时类型，当前支持 `process`（独立进程）。 |
| `permissions` | string[] | 否 | 权限清单，元素必须属于已知权限白名单，详见第 3 节。 |
| `required_sku` | string | 否 | 门控 SKU。空字符串表示免费插件直接放行；非空时需用户授权 SKU 命中才允许加载。 |
| `min_core_version` | string | 否 | 最低核心版本，形如 `v1.2.0`。低于该版本的核心拒绝加载。 |
| `dependencies` | object[] | 否 | 依赖的其它插件列表，元素含 `name` 与 `version`（最低兼容版本）。 |
| `signature` | string | 否 | 清单字符串签名（十六进制存放）；独立的验签流程见第 6 节，验签对象为 manifest 文件原始字节。 |

### 2.1 字段示例

```json
{
  "name": "guard-audit",
  "version": "2.1.4",
  "display_name": "守卫审计",
  "description": "商业插件：请求/响应内容审计与留存。",
  "author": "PrismHub Labs",
  "entrypoint": "bin/guard-audit",
  "runtime": "process",
  "permissions": ["config_read", "hook.request", "hook.response", "metrics_write"],
  "required_sku": "prismhub.pro",
  "min_core_version": "v1.2.0",
  "dependencies": [{ "name": "price-sync", "version": "1.0.0" }],
  "signature": ""
}
```

---

## 3. permissions 权限清单模型

`permissions` 采用**最小权限白名单**：插件只能声明其运行所必需的权限，核心在加载时逐项校验，未知权限直接拒绝。

| 权限 | 含义 |
| --- | --- |
| `http_outbound` | 允许发起对外 HTTP 请求。 |
| `config_read` | 读取自己的配置项。 |
| `config_write` | 写入自己的配置项。 |
| `metrics_write` | 写入监控指标。 |
| `log_write` | 写运行日志。 |
| `hook.request` | 挂载请求钩子（在请求进入模型前处理）。 |
| `hook.response` | 挂载响应钩子（在返回给调用方前处理）。 |
| `model_invoke` | 调用网关的模型推理能力。 |
| `storage_read` | 读取插件私有存储。 |
| `storage_write` | 写入插件私有存储。 |
| `billing_read` | 读取用量/计费信息（只读）。 |

规则：

- 元素必须是上表中的已知值，否则 `Validate` 返回错误；
- 同一权限不可重复声明；
- `hook.request` / `hook.response` 是商业审计类插件最常用的钩子权限；
- 权限仅表示“允许申请”，真正生效仍需网关侧授权确认。

---

## 4. required_sku 门控

`required_sku` 是商业化的核心开关：

- **空字符串（或字段缺失）**：免费插件，核心直接放行（`CheckSKU` 返回 `true`），无需任何授权。
- **非空字符串**：商业插件，用户必须持有对应 SKU。`CheckSKU` 会遍历 `grantedSKUs`，命中才放行，否则拒绝加载。
- SKU 格式正则：`^[a-z0-9][a-z0-9._-]*$`，如 `prismhub.pro`、`prismhub.enterprise`。

示例：`price-sync` 的 `required_sku` 为空（免费）；`guard-audit` 为 `prismhub.pro`（专业版才可用）。

---

## 5. dependencies 依赖与最低核心版本检查

### 5.1 插件依赖

`dependencies` 是数组，每个元素：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | 被依赖插件的 `name`。 |
| `version` | string | 最低兼容版本，如 `1.0.0`。 |

校验规则（简单检查）：

- 依赖项必须有 `name`；
- 不允许依赖自身（直接环）；
- 不允许重复依赖同一插件。

### 5.2 最低核心版本检查

`min_core_version` 描述插件要求的最低核心版本。核心加载前调用 `CheckCompat`，按 `v主.次.修订` 逐段数字比较：

- 核心版本 ≥ `min_core_version`：兼容，放行；
- 核心版本 < `min_core_version`：拒绝加载并返回中文错误；
- `min_core_version` 为空：无版本要求，直接放行。

---

## 6. 签名与验签流程

商业插件必须签名，确保 manifest 未被篡改。流程：

1. 发布方持有 Ed25519 私钥，插件包随附 `manifest.json` 与独立签名文件 `<name>-<version>.zip.sig`（或等价 `manifest.sig`）。
2. 签名对象为 **manifest 文件的原始字节**（不是解析后的 JSON，也不是插件二进制）。
3. 核心加载前调用 `VerifySignature(manifestPath, sigPath, pub)`：读取 manifest 原始字节与签名，用 `ed25519.Verify` 验签。
4. 验签通过才进入 SKU 检查与加载；失败则拒绝加载并按分发规范回滚。
5. 公钥由核心/授权中心内置或配置，私钥离线保管。

SDK 提供 `SignManifest`（发布方签名）与 `VerifySignature`（加载方验签）两个对称函数。

---

## 7. 版本兼容规则

- **插件版本 `version`**：语义版本 `v?主.次.修订`，用于升级判断与依赖最低版本匹配。
- **核心版本**：由网关提供，与 `min_core_version` 比较，遵循逐段数字比较（见 5.2）。
- **依赖版本**：`dependencies[].version` 表示被依赖插件的最低兼容版本。
- 版本比较不做预发布标签（如 `-rc1`）解析，仅比较三段数字；非法版本在 `Validate` / `CheckCompat` 阶段报错。

---

## 8. 校验顺序（核心加载流程建议）

1. `LoadManifest(path)`：读取文件、解析 JSON、校验必填字段（name/version/entrypoint/runtime）。
2. `Validate(m)`：校验 version 语义、权限白名单、SKU 格式、依赖环。
3. `VerifySignature(manifestPath, sigPath, pub)`：验签（商业插件强制）。
4. `CheckCompat(m, coreVersion)`：最低核心版本检查。
5. `CheckSKU(m, grantedSKUs)`：SKU 门控。
6. 全部通过后，以**独立进程**启动 `entrypoint`，仅通过公开 API 通信。
