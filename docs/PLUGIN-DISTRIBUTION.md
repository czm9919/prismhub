# PrismHub 插件分发规范（Plugin Distribution v1）

版本：v1 · 依赖：[插件 SDK manifest v2](../plugin-sdk/manifest.example.json) · 签名算法：Ed25519

> 商业插件基于开源项目深度定制、以独立进程运行，AGPL 归属保留；插件**不是**核心编译的一部分。本文定义插件包格式、分发双通道、SKU 门控、灰度、依赖解析与回滚。基础通信遵循 [CLOUD-BRIDGE.md](CLOUD-BRIDGE.md)。

## 1. 设计原则

- 签名分发：网关验签通过后才加载，验签失败丢弃（错误码 `40903`）。
- 独立进程：插件通过公开 API 与核心通信，不得 import 核心内部包。
- SKU 门控：按 License 授权的 SKU 放行，未授权插件禁用而非崩溃。
- 失败可回滚：依赖缺失、版本不兼容、加载异常时自动回滚到上一可用版本。

## 2. 签名包格式

一个插件发行单元由**压缩包**和**独立签名文件**组成，二者同目录：

```
<name>-<version>.zip      # 插件目录打包：manifest.json + bin/ + 资源
<name>-<version>.sig      # 对 manifest.json 原始字节的 Ed25519 签名（Base64 文本）
```

- 签名对象：`manifest.json` 的**全部原始字节**（与 SDK `VerifySignature(manifestPath, sigPath, pub)` 一致）。
- 私钥在授权中心；网关内置公钥与 `kid` 对应验证。
- 网关验签流程：解压 zip → 取出 `manifest.json` → 调用验签 → 通过后校验字段与依赖 → 加载独立进程。

### manifest v2 字段

完整定义见 [SDK 结构体](../plugin-sdk/sdk.go) 与 [示例](../plugin-sdk/manifest.example.json)。关键字段：

| 字段 | 含义 | 必填 |
|---|---|---|
| `name` | 唯一标识，小写字母/数字/点/连字符 | 是 |
| `version` | 语义版本 `v?\d+\.\d+\.\d+` | 是 |
| `entrypoint` | 可执行入口，相对插件目录 | 是 |
| `runtime` | 运行时类型，如 `process` / `wasm` | 是 |
| `permissions` | 权限白名单，见下表 | 否 |
| `required_sku` | 门控 SKU，空串表示免费插件 | 否 |
| `min_core_version` | 最低兼容核心版本 | 否 |
| `dependencies` | 依赖数组，元素 `{name, version}`（最低兼容版本） | 否 |
| `display_name` / `description` / `author` | 展示信息 | 否 |
| `signature` | 清单内可选签名字段（十六进制），独立于 `.sig` 文件 | 否 |

示例：

```json
{
  "name": "guard-audit",
  "version": "2.1.4",
  "display_name": "守卫审计",
  "description": "商业插件：请求/响应钩子做内容审计与留存。",
  "author": "PrismHub Labs",
  "entrypoint": "bin/guard-audit",
  "runtime": "process",
  "permissions": ["config_read", "config_write", "hook.request", "hook.response", "metrics_write", "log_write", "storage_write"],
  "required_sku": "prismhub.pro",
  "min_core_version": "v1.2.0",
  "dependencies": [{ "name": "price-sync", "version": "1.0.0" }],
  "signature": ""
}
```

权限白名单（`permissions` 仅可取以下值，未知项在校验阶段拒绝）：`http_outbound`、`config_read`、`config_write`、`metrics_write`、`log_write`、`hook.request`、`hook.response`、`model_invoke`、`storage_read`、`storage_write`、`billing_read`。

## 3. 下载与分发通道

### 3.1 在线下载

1. 网关心跳拉取 `data.actions[]` 中的 `plugin_update` 动作，或调用 `GET /v1/plugin/manifest` 获取目标版本与灰度规则。
2. 校验 `required_sku` 命中授权、`min_core_version` 满足、依赖可解析。
3. 从 `GET /v1/plugin/download?name=<name>&version=<version>` 下载 zip 与 `.sig`（响应头可带 `X-Kid` 指示签名密钥版本）。
4. 验签 → 校验 manifest 语义（版本/权限/SKU 格式/依赖环）→ 落临时目录。
5. 原子替换到插件目录，重启该插件进程，上报 `plugin.install` 审计与 `action_result`。

### 3.2 离线导入

1. 用户在联网设备从授权网站下载签名包（`zip` + `.sig`）。
2. 通过控制台/网关界面导入；网关读取 `.sig` 对 `manifest.json` 原始字节验签。
3. 验签通过后按同一套字段/依赖/SKU 校验流程安装。
4. 离线安装的插件在恢复联网后上报安装记录，云端补审计（不重复下发同版本）。

> 无论在线或离线，**未验签通过的插件绝不加载**。

## 4. SKU 门控

- `required_sku` 为空：免费插件，任何已激活（含未激活的开源核心）网关均可加载。
- `required_sku` 非空：必须命中授权中心的插件放行集合（License payload 的 `plugins` / `sku` 所代表的权益，见 [LICENSE-FLOW.md](LICENSE-FLOW.md)）。
- 未命中：插件保持已下载但不加载，控制台显示中文「当前套餐不含该插件，请升级」，错误码 `40301`。
- 门控在**加载时**判定，续期/降级授权后下次校验周期动态调整，无需重启网关。

## 5. 版本管理与灰度

### 5.1 版本管理

- 每个插件按 `name` 维护版本序列；网关本地保留当前版本与上一版本用于回滚。
- 版本号遵循语义版本；`min_core_version` 保证插件不早于核心要求的版本加载。

### 5.2 按节点标签灰度

运营发布时指定灰度规则，网关在 `GET /v1/plugin/manifest` 返回命中结果：

```json
{
  "name": "guard-audit",
  "stable_version": "2.1.3",
  "target_version": "2.1.4",
  "rollout": {
    "mode": "tag",
    "match_tags": ["beta", "node-group-a"],
    "percent": 20,
    "node_hash_bucket": 13
  }
}
```

- `mode=tag`：仅命中 `match_tags` 中任一标签的节点收到 `target_version`。
- `mode=percent`：对 `crc32(install_id) % 100 < percent` 的节点放量（稳定哈希，避免抖动）。
- 未命中节点继续用 `stable_version`。

### 5.3 A/B 发布

- 同一插件可并存两个通道：`stable` 与 `candidate`（A/B）。
- 按灰度规则把部分节点指向 `candidate`，其余保持 `stable`。
- A/B 期间两版本签名均由同一 `kid` 私钥签发；网关按命中结果选择加载哪一版。
- 通过遥测（仅用户开启后）观察 candidate 的错误率/延迟，决定是否全量。见 [TELEMETRY.md](TELEMETRY.md)。

## 6. 依赖解析

- 安装前读取每个 `dependencies[i]`：`{name, version}`，`version` 为最低兼容版本。
- 解析规则：
  1. 本地已有依赖且版本 ≥ 要求：通过。
  2. 本地缺失或版本过低：递归拉取满足版本的最低可用版本。
  3. 检测到依赖环（A→B→A）：拒绝加载并报中文「插件依赖存在循环」，错误码 `40902`。
  4. 依赖插件未命中其自身 SKU：拒绝加载并提示开通对应套餐。
- 依赖版本比较按语义版本逐段比较（`v` 前缀忽略）。

## 7. 回滚策略

| 触发 | 处置 |
|---|---|
| 验签失败 | 丢弃新包，保留当前版本（`40903`） |
| 依赖解析失败 / 版本环 | 放弃安装，保留当前版本 |
| 加载后进程异常退出 | 自动切回上一版本并禁用故障版本 |
| 心跳健康检查连续失败 | 标记该版本为故障，云端可下发回退动作 |
| 用户手动回滚 | 控制台选择历史版本重新安装 |

回滚保留规则：本地保留最近可用版本，回滚后上报 `plugin.rollback` 审计；故障版本在云端标记，避免再次推送到同组节点。

## 8. 审计留痕

所有写操作在授权中心记录 `AuditEntry`（见 [授权中心 store](../authorization-center/store.go)），字段 `time / action / target / detail`：

| 动作 | 触发 |
|---|---|
| `plugin.publish` | 运营发布新版本/灰度/A-B |
| `plugin.install` | 网关在线/离线安装成功 |
| `plugin.rollback` | 自动或手动回滚 |
| `plugin.revoke` | 版本被标记故障/下架 |

审计可通过 `GET /v1/admin/audit` 查询，保留最近 1000 条（超出滚动裁剪），用于合规追溯。

## 4. 网关侧运行时宿主（plugin-host）

分发链路的最后一环由独立模块 `plugin-host/` 实现（`github.com/prismhub/plugin-host`，依赖 `plugin-sdk`）：

1. `InstallZip(zipPath, sig, sha256)`：校验 zip 完整性 → 安全解压（拒绝越界路径/超大条目）→ 对 zip 内 `manifest.json` 原始字节做 Ed25519 验签 → manifest/权限白名单/SKU 格式校验 → 校验 `runtime=process` 与入口文件 → 原子写入 `<Dir>/plugins/<name>/<version>/` 并更新 `registry.json`；依赖缺失拒绝安装。
2. 门控与兼容：安装成功不代表启用；`StartAll` / `Call` 启动前检查 `required_sku`（需命中 `GrantedSKUs`）、`min_core_version` 与依赖版本，不满足则**禁用而非崩溃**，`SetGrantedSKUs` 收回授权时立即停用。
3. 独立进程与 stdio JSON：按 `entrypoint` 启动子进程（兼容 Windows `.exe` 后缀），逐行 JSON 收发，单次调用超时默认 3s；注入 `PRISM_PLUGIN_NAME` / `PRISM_PLUGIN_VERSION`。
4. 失败回滚：进程崩溃/超时/退出时自动切换到低一语义版本并重启；回滚失败则保持禁用并记录 `LastError`，核心数据面不受影响。
5. 钩子分派：`DispatchHook(ctx, "hook.request"|"hook.response", content)` 仅分发给声明了对应权限且已启用的插件；任一插件 `pass=false` 则 `Blocked=true`，单个插件失败记入 `Errors`（fail-open），由调用方决定是否拦截。

宿主是库模块（非独立服务），由网关主进程嵌入使用；完整 API 与实测见 [plugin-host/README.md](../plugin-host/README.md)。
