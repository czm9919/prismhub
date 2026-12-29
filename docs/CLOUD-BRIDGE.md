# PrismHub 云-端联动总规范（Cloud Bridge v1）

版本：v1 · 状态：草案定稿 · 传输：HTTPS + JSON · 面向实现

> PrismHub 本地网关核心基于开源项目深度定制，AGPL 归属保留，开源免费且可完全离线运行。云端能力**全部可选**：云端不可达时网关不得停止转发请求。本文定义网关与云端之间的统一通信约定，其余协议文档均以此文的基础约定为准。

## 1. 三层与一条通道

| 层 | 面向 | 职责 | 与云端的关系 |
|---|---|---|---|
| 官网公开层 | 访客 | 展示、获客、文档、市场、定价 | 只读公开 API，无需鉴权 |
| 账户控制台 | 注册用户 | 自助管理 License / 节点 / 插件 / 配置 / 用量 / 告警 | 用户身份鉴权（user token） |
| 授权中心后台 | 运营 | 签发 / 撤销 / SKU / 支付 / 审计 / 分发 | 运营鉴权 + 审计强制 |
| 本地网关 | 用户自托管 | 请求路由、插件运行、策略执行 | 设备鉴权，可选联网 |

三层与网关之间**只有一套底层 Cloud API**，路径统一以 `/v1` 开头。

- 基础地址 `{CLOUD_BASE}`：默认 `https://cloud.prismhub.example.com`，允许自建指向私有部署。
- 所有时间字段为 Unix 秒（`int64`）；所有 ID、nonce 为字符串。
- 字段名统一 `snake_case`；未知字段一律忽略（前向兼容）。

## 2. 基础约定

### 2.1 通用请求头

| Header | 必填 | 说明 |
|---|---|---|
| `Authorization` | 是 | `Bearer <token>`，token 类型见 2.2 |
| `X-Request-Id` | 是 | UUID v4，幂等与链路追踪键 |
| `X-Install-Id` | 是（设备） | 网关首次启动生成并持久化的 UUID |
| `X-Machine-Id` | 是（设备） | `sha256:...` 机器码，见 [License v1](../license/LICENSE-v1.md) |
| `X-Nonce` | 是（设备） | 每次请求随机串，服务端去重防重放 |
| `X-Timestamp` | 是（设备） | Unix 秒，允许偏差 ±300s，超出拒绝 |
| `X-Sdk-Version` | 否 | 网关核心版本，用于兼容判定 |

上行写操作（用量、日志、自检、激活、解绑等）必须携带 `X-Nonce` + `X-Timestamp`，服务端在 5 分钟窗口内对 `(install_id, nonce)` 去重，重复返回 `40901`。

### 2.2 三种鉴权方式

| 方式 | token 来源 | 使用场景 | 私钥位置 |
|---|---|---|---|
| `device_token` | 激活成功后云端签发，网关本地保存 | 心跳、用量、配置/插件/策略拉取 | 设备令牌（可轮换） |
| `user_jwt` | 控制台登录签发 | 用户自助管理接口 | 用户侧 |
| `ops_jwt` | 授权中心后台登录签发 | 签发、撤销、SKU、分发、审计 | 运营侧 |

License 签名的 **Ed25519 私钥只在云端**，网关只内置公钥；`device_token` 与 License 签名是两件事，不可混用。详见 [LICENSE-FLOW.md](LICENSE-FLOW.md)。

### 2.3 下行签名信封

所有**云端 → 网关**的业务载荷必须封装为签名信封，网关验签通过后才可使用，验签失败按 `40903` 处理并忽略该载荷：

```json
{
  "payload": { "...业务字段...": "..." },
  "sig": "MEUCIQ...base64(Ed25519 原始签名)",
  "kid": "k1",
  "issued_at": 1797850000
}
```

- 签名对象为 `payload` 的规范 JSON（key 按字典序、无多余空白、UTF-8）。
- `kid` 指向密钥版本；网关保存最近 N 个公钥，轮换过渡期都验。见 [LICENSE-FLOW.md §密钥轮换](LICENSE-FLOW.md#8-密钥轮换过渡)。

### 2.4 统一响应包

```json
{
  "code": 0,
  "message": "ok",
  "request_id": "b1a2...",
  "data": { }
}
```

- `code == 0` 成功；非 0 见第 7 节错误码。
- `message` 面向用户，默认中文；协议内部日志同时记录英文 code 名。
- 分页统一 `data.items` + `data.next_cursor`。

## 3. 双向通道表

### 3.1 下行（云端 → 网关）

| 通道 | 触发方式 | 载荷要点 | 签名 | 断网行为 |
|---|---|---|---|---|
| 授权 / License | 激活时下发；心跳对比版本 | `payload`（见 License v1）+ `sig` + `kid` | 是 | 用本地缓存签名 License |
| 配置 | 用户发布后心跳拉取 | 密文信封 + 指纹 + 版本号 | 是 | 沿用本地已应用配置 |
| 插件 | 灰度命中 / 用户安装 | 包地址 + SHA256 + manifest + 签名 | 是（包另带 `.sig`） | 跳过更新，现有插件照常运行 |
| 策略 | 运营发布 / 控制台保存 | 路由规则、限流、分组放行 | 是 | 沿用本地策略快照 |
| 价格表 | 运营发布 | SKU 价格、币种、生效时间 | 是 | 沿用本地价格快照 |
| 升级指令 | 运营定向 / 全量 | 目标版本、灰度比例、强制标志 | 是 | 忽略，下次心跳补拉 |

下行统一走心跳响应体 `data.actions[]` 或专用拉取接口，网关按 `action.type` 分派到对应处理器；处理成功上报 `action_result`。

### 3.2 上行（网关 → 云端）

| 通道 | 上报接口 | 频率 | 载荷要点 | 断网行为 |
|---|---|---|---|---|
| 心跳 | `POST /v1/heartbeat` | 60s ± 10% 抖动 | 版本、状态、待处理动作 | 本地排队，恢复后补发 |
| 用量 | `POST /v1/usage` | 每 5 分钟批量 | 请求数、token 数、模型、渠道 | 本地落盘队列，最多缓存 7 天 |
| 健康 | `POST /v1/health` | 随心跳 | CPU/内存/连接数/上游可达性 | 仅本地记录 |
| 日志 | `POST /v1/logs` | 批量，用户开启后 | 脱敏后的运行日志 | 本地落盘，不阻塞请求 |
| 自检报告 | `POST /v1/diagnostics` | 用户触发 / 每日一次 | 配置项检查、依赖校验结果 | 本地生成，待联网上传 |
| 配置指纹 | 随心跳 `config_fingerprint` | 每次心跳 | 当前生效配置的 SHA256 | 缓存比对结果 |

**绝不上传**：渠道密钥、模型 API Key、用户密钥、License 私钥材料、原始硬件信息。详见 [TELEMETRY.md](TELEMETRY.md)。

## 4. 心跳协议

### 4.1 间隔与抖动

- 固定间隔 `60s`，每次实际间隔 `60s × (0.9 ~ 1.1)` 随机抖动，避免同步风暴。
- 首次启动立即发送一次；收到云端 `40901/40102` 按对应错误处置。
- 心跳既是状态上报，也是下行指令的捎带通道（`data.actions[]`）。

### 4.2 请求体

```json
{
  "install_id": "9b1e...uuid",
  "machine_id": "sha256:9f2c...",
  "core_version": "1.4.2",
  "state": "online",
  "license_version": "k1-1797850000",
  "config_fingerprint": "sha256:3d21...",
  "plugin_versions": {
    "advanced-channel": "1.2.0",
    "guard-audit": "1.1.3"
  },
  "uptime_sec": 86400,
  "pending_actions": ["act_88", "act_89"],
  "ts": 1797850000
}
```

| 字段 | 含义 |
|---|---|
| `state` | `online` / `offline` / `grace` / `degraded`，见第 8 节 |
| `license_version` | `kid-issued_at`，用于云端判断是否需要下发新 License |
| `config_fingerprint` | 当前生效配置指纹，见 [CONFIG-SYNC.md](CONFIG-SYNC.md) |
| `pending_actions` | 已接收未确认的 action id，云端据此补发或去重 |

### 4.3 响应体

```json
{
  "code": 0,
  "data": {
    "server_time": 1797850060,
    "next_interval_sec": 60,
    "actions": [
      {
        "action_id": "act_90",
        "type": "config_apply",
        "payload": { "...签名信封..." }
      }
    ],
    "revoked_licenses": []
  }
}
```

- `next_interval_sec` 允许云端动态调整心跳间隔（范围 30~300）。
- `revoked_licenses` 为增量撤销列表，见 [LICENSE-FLOW.md §撤销列表同步](LICENSE-FLOW.md#6-撤销列表同步)。

### 4.4 退避策略

连续失败时采用指数退避 + 抖动，成功即重置：

| 连续失败次数 | 退避间隔 |
|---|---|
| 1 | 2s |
| 2 | 4s |
| 3 | 8s |
| 4 | 16s |
| 5 | 32s |
| ≥6 | 300s（5 分钟上限） |

退避期间网关**照常处理本地请求**，仅暂停云端联动。

## 5. 断网降级原则

1. **核心不依赖云端**：请求路由、限流、插件执行、本地配置在本地完成；云端挂了网关不停。
2. **缓存优先**：签名 License、配置、策略、价格表在成功后写入本地缓存并校验签名，断网时直接使用。
3. **队列补偿**：用量/日志/自检落本地磁盘队列，恢复联网后按 `X-Request-Id` 幂等补发；队列上限按磁盘配额丢弃最旧非关键日志，但**用量数据优先保留**。
4. **不阻塞用户请求**：任何云端调用超时设为 `3s`，失败不得阻塞数据面请求。
5. **明确告知**：进入 `grace`/`degraded` 时在控制台与网关日志给出中文提示，不静默失败。

## 6. 安全边界

| 边界 | 约束 |
|---|---|
| 遥测 | 默认关闭，用户主动开启才上报；可随时关闭并清除历史 |
| 密钥 | 不上传渠道密钥、模型 Key、用户密钥；私钥仅云端 |
| 远程会话 | 必须用户授权、可中断、全程审计；见 [REMOTE-SESSION.md](REMOTE-SESSION.md) |
| 下行内容 | 全部签名验签，验签失败丢弃并告警 |
| 上行写操作 | nonce + 时间戳防重放，设备令牌绑定 install_id |
| 配置 | 端到端加密，云端只存密文；见 [CONFIG-SYNC.md](CONFIG-SYNC.md) |
| 插件 | 签名分发、验签后加载、独立进程；见 [PLUGIN-DISTRIBUTION.md](PLUGIN-DISTRIBUTION.md) |

## 7. API 清单

鉴权列：`device`=设备令牌，`user`=用户 JWT，`ops`=运营 JWT，`public`=公开无需鉴权。

| 路径 | 方法 | 用途 | 鉴权 |
|---|---|---|---|
| `/v1/heartbeat` | POST | 心跳上报 + 拉取下行动作 | device |
| `/v1/usage` | POST | 批量上报用量 | device |
| `/v1/health` | POST | 上报健康指标 | device |
| `/v1/logs` | POST | 批量上报脱敏日志（可选） | device |
| `/v1/diagnostics` | POST | 上传自检报告 | device |
| `/v1/license/activate` | POST | 在线激活，换取签名 License | device |
| `/v1/license/offline-request` | POST | 生成离线激活请求 | device |
| `/v1/license/revoke-list` | GET | 拉取增量撤销列表 | device |
| `/v1/license/unbind/apply` | POST | 提交设备解绑审批 | device |
| `/v1/config/pull` | GET | 拉取加密配置与指纹 | device |
| `/v1/config/fingerprint` | POST | 上报配置指纹/漂移结果 | device |
| `/v1/plugin/manifest` | GET | 获取插件清单与灰度规则 | device |
| `/v1/plugin/download` | GET | 下载签名插件包 | device |
| `/v1/policy/pull` | GET | 拉取路由/限流/分组策略 | device |
| `/v1/prices` | GET | 拉取价格表 | public |
| `/v1/upgrade/check` | GET | 查询升级指令 | device |
| `/v1/remote-session/verify` | GET | 校验一次性授权码 | device |
| `/v1/remote-session/commands` | POST | 拉取/确认远程诊断命令 | device |
| `/v1/telemetry/report` | POST | 上报可选的渠道健康众包数据 | device |
| `/v1/console/licenses` | GET/POST | 用户自助查看/管理 License | user |
| `/v1/console/nodes` | GET/POST | 用户自助管理节点 | user |
| `/v1/console/plugins` | GET/POST | 用户自助安装/卸载插件 | user |
| `/v1/console/config` | GET/POST | 用户自助编辑/发布配置 | user |
| `/v1/console/usage` | GET | 用户查看用量 | user |
| `/v1/console/alerts` | GET/POST | 用户告警规则 | user |
| `/v1/admin/skus` | GET/POST | 运营 SKU 管理 | ops |
| `/v1/admin/licenses/issue` | POST | 运营签发 License | ops |
| `/v1/admin/licenses/revoke` | POST | 运营撤销 License | ops |
| `/v1/admin/plugins/publish` | POST | 运营发布插件（含灰度/A-B） | ops |
| `/v1/admin/audit` | GET | 运营审计查询 | ops |

## 8. 错误码约定

统一结构 `{"code":<int>,"message":"<中文>","request_id":"..."}`。`message` 为用户可见中文提示。

| code | 英文标识 | 中文消息 | 网关处置 |
|---|---|---|---|
| 0 | OK | 成功 | — |
| 40001 | INVALID_PARAM | 请求参数错误 | 记录日志，不重试 |
| 40101 | UNAUTHORIZED | 设备未授权或令牌无效 | 触发重新激活引导 |
| 40102 | TOKEN_EXPIRED | 令牌已过期 | 用刷新令牌续期，失败则重新激活 |
| 40301 | SKU_FORBIDDEN | 当前套餐无权使用该功能 | 禁用对应插件并提示开通 |
| 40302 | LICENSE_REVOKED | 许可证已被撤销 | 立即降级为只读，见 [LICENSE-FLOW.md](LICENSE-FLOW.md) |
| 40303 | LICENSE_EXPIRED | 许可证已过期 | 进入宽限期只读 |
| 40401 | NOT_FOUND | 资源不存在 | 不重试 |
| 40901 | REPLAY_DETECTED | 请求重复或已过期 | 丢弃，检查时钟/nonce |
| 40902 | VERSION_CONFLICT | 资源版本冲突 | 重新拉取后重试一次 |
| 40903 | SIGNATURE_INVALID | 下行签名校验失败 | 丢弃载荷并告警，不加载 |
| 42901 | RATE_LIMITED | 请求过于频繁 | 按响应 `Retry-After` 退避 |
| 50001 | INTERNAL_ERROR | 云端服务内部错误 | 退避重试，本地继续运行 |
| 50301 | DEGRADED | 云端维护中 | 进入降级，沿用本地缓存 |

HTTP 状态码与业务码分离：鉴权类 `401`、禁止类 `403`、冲突类 `409`、限流 `429`、服务端 `5xx`，业务含义以 `code` 为准。

## 9. 网关状态机

```
        ┌────────── 云端恢复 ──────────┐
        ▼                              │
    [在线 online] ── 连续失败/超时 ──▶ [离线 offline]
        │  │                              │
        │  └─ License 到期(宽限内) ──▶ [宽限 grace]（只读，核心可用）
        │                                  │
        └─ 撤销/签名失败/降级指令 ────▶ [降级 degraded]（禁用商业插件）
                                           │
             宽限结束 / 撤销确认 ◀──────────┘（转已失效只读）
```

| 状态 | 含义 | 数据面行为 | 恢复条件 |
|---|---|---|---|
| `online` | 云端可达，授权有效 | 全功能 | — |
| `offline` | 云端不可达 | 核心全功能，用缓存，禁止需在线的操作 | 心跳成功 |
| `grace` | License 过期但在宽限内 | 核心可用，商业插件只读 | 续期 License |
| `degraded` | 撤销/验签失败/云端降级 | 核心可用，商业插件禁用 | 清除故障原因后重激活 |

**任何状态下核心转发都不停止**，这是不可突破的降级底线。

## 10. 相关文档

- [LICENSE-FLOW.md](LICENSE-FLOW.md) — 授权激活详解
- [PLUGIN-DISTRIBUTION.md](PLUGIN-DISTRIBUTION.md) — 插件分发规范
- [CONFIG-SYNC.md](CONFIG-SYNC.md) — 配置同步与漂移检测
- [REMOTE-SESSION.md](REMOTE-SESSION.md) — 远程会话规范
- [TELEMETRY.md](TELEMETRY.md) — 可选遥测
- [README.md](README.md) — 文档索引
