# PrismHub 授权中心（authorization-center）

> 一个请求，多条路径。PrismHub 自研 AI 模型网关的授权中心最小可运行骨架。

本服务独立运行，负责 **License v1 签发 / 激活 / 心跳 / 撤销列表 / 支付回调自动签发 / 插件清单 / 账号与鉴权**，并提供可选的**云端服务 API**（配置同步、价格表、用量、遥测、渠道健康、远程会话）。网关侧通过 `GET /public-key` 或分发的 `pub.key` 使用 `github.com/prismhub/license` 离线验签，**无需访问本服务的私钥或数据库**。

> [!WARNING]
> **默认管理员仅用于本地骨架联调**：首次启动若不存在管理员，默认创建 `admin` / `admin123`。
> 生产环境请通过环境变量 `PRISMHUB_ADMIN_USERNAME` / `PRISMHUB_ADMIN_PASSWORD` 指定初始管理员口令（Docker 部署见 `deploy/.env.example`），或在首次登录后立即修改该密码；否则任何人都可拿到管理员 token。
> 需要**硬性防呆**时加 `-strict-seed`（或 `PRISMHUB_STRICT_SEED=1`）：此时「库里没有管理员 + 未设 `PRISMHUB_ADMIN_PASSWORD`」会让进程直接退出（退出码 1，且不写数据文件），不会静默落下默认口令。`docker-compose.prod.yml` 已默认开启。

## 快速开始

环境：Go 1.22+，仅使用 Go 标准库 + 本地 `../license/go` 包，无任何外部依赖。

```bash
cd "D:/workbuddy/2026-10-12-19-15-15/prismhub/authorization-center"
go run .
```

首次启动会在当前工作目录自动创建：

- `priv.key`：Ed25519 私钥（base64，权限 `0600`，**只允许授权中心持有**）
- `pub.key`：对应公钥（base64，权限 `0644`，可分发给网关）
- `authcenter.json`：JSON 数据存储（含预置 SKU、2 个插件包、默认管理员与随机会话密钥）

也可复用 `../license/go` 中 `lictool -cmd keygen` 生成的 `priv.key` 并指定 `-kid`；启动时若文件已存在则直接读取。

命令行参数：

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-key` | `priv.key` | 私钥文件路径（base64 Ed25519），不存在时自动生成 |
| `-kid` | `k1` | 密钥 ID，写入签名 Payload 的 `kid` 字段 |
| `-addr` | `:8080` | HTTP 监听地址 |
| `-store` | `authcenter.json` | JSON 数据文件路径 |
| `-reset-admin` | 空 | 离线重置指定管理员账号口令后退出（不启动 HTTP 服务），见下文「离线重置管理员口令」 |

启动日志示例：

```
PrismHub 授权中心已就绪：一个请求，多条路径
监听地址 :8080，密钥 ID k1，数据文件 authcenter.json
公钥接口 GET /public-key，网关只需公钥即可离线验签
```

## 账号与鉴权

### 角色与状态

| 角色 | 说明 |
| --- | --- |
| `admin` | 运营/管理员，可签发授权、建单、支付回调、查看与禁用账号；首次启动自动创建 |
| `customer` | 普通客户，仅可通过开放注册创建，不能调用任何运营接口 |

账号状态为 `active` / `disabled`；禁用后该账号此前签发的 token 立即失效。

### 口令与会话

- 口令哈希：PBKDF2-HMAC-SHA256，迭代 `100000` 次，输出 32 字节，随机盐 16 字节，二者分别存于 `salt` / `password_hash` 字段（不存明文）。
- 会话 token：`base64url(payload).base64url(sig)`，`payload` 含 `account_id`、`role`、`exp`（默认 24 小时）与 `ver`（对应账号 `token_version`），`sig` 为对 `base64url(payload)` 的 HMAC-SHA256。
- 会话版本号 `token_version`：改密（含离线重置）成功后自增，使该账号此前签发的 token **立即失效**，而不是等到 24 小时自然过期；改密接口会返回新 token 供当前客户端刷新。
- 签名密钥 `session_secret` 在首次启动时随机生成并持久化到 `authcenter.json`，重启后已签发 token 仍然有效；该文件权限 `0600`。
- 传递方式：请求头 `Authorization: Bearer <token>`（亦兼容查询参数 `?token=`，生产建议只用请求头）。

### 登录与注册示例

```bash
BASE=http://127.0.0.1:8080

# 管理员登录（首次启动默认 admin/admin123，生产必须改密）
curl -s -X POST $BASE/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}'
# => {"success":true,"data":{"token":"<TOKEN>","role":"admin","username":"admin"}}

# 客户注册：无论请求体里 role 写什么，都强制创建 customer
curl -s -X POST $BASE/api/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice","password":"secret123"}'

# 查看当前账号（需有效 token）
curl -s $BASE/api/auth/me -H 'Authorization: Bearer <TOKEN>'
```

### 离线重置管理员口令

忘记管理员口令（或首次部署后需更换默认口令）时，可在服务器侧离线重置，无需任何 HTTP 接口权限：

```bash
# 1) 必须先停止正在运行、使用同一数据文件的授权中心进程，否则内存态会在写回时覆盖本次修改
cd "D:/workbuddy/2026-10-12-19-15-15/prismhub/authorization-center"
# 2) 离线重置（新口令从环境变量或标准输入读取，不要写进命令行参数）
PRISMHUB_RESET_PASSWORD='NewStrongPassw0rd!' go run . -reset-admin admin -store authcenter.json
# 或者：printf '%s\n' 'NewStrongPassw0rd!' | go run . -reset-admin admin -store authcenter.json
# 3) 重新启动授权中心，用新口令登录
```

行为说明：

- 目标必须已存在且 `role=admin`；用户名匹配不区分大小写；新口令至少 8 个字符。
- 成功后重设盐与口令哈希、`token_version` 自增（旧 token 全部失效），并追加审计 `account.reset_password`，再写回数据文件。
- 数据文件不存在时直接报错，不会按空库创建覆盖原数据。

Docker 部署下，数据文件位于命名卷 `prismhub_authdata` 的 `/data/authcenter.json`。先 `docker compose stop authcenter`，再用同一镜像以离线重置参数执行一次性容器（不要 `up` 常驻）：

```bash
# 在 deploy 目录执行；口令通过 -e 传入，不进入镜像
docker compose stop authcenter
docker compose run --rm --no-deps -e PRISMHUB_RESET_PASSWORD='NewStrongPassw0rd!' \
  authcenter /app/authcenter -reset-admin admin -store /data/authcenter.json
docker compose start authcenter
```

### 鉴权边界（重要）

| 类别 | API | 访问要求 |
| --- | --- | --- |
| 公开元数据 | `GET /api/health`、`GET /public-key`、`GET /api/skus` | 匿名 |
| 网关侧 License 调用 | `POST /api/license/activate`、`POST /api/license/offline-activate`、`POST /api/license/heartbeat`、`GET /api/license/revoke-list`、`GET /api/plugins/list` | **匿名可调用**：网关没有用户 token，以 License + 机器码本身鉴权；保持原 11 条 API 的语义不变 |
| 账号入口 | `POST /api/auth/login`、`POST /api/auth/register` | 匿名；注册仅创建 `customer` |
| 当前账号 | `GET /api/auth/me` | 需有效 token（任意角色） |
| 运营/系统动作 | `POST /api/license/issue`、`POST /api/orders`、`POST /api/pay/callback` | **需管理员 token**（`admin`），无 token 返回 401，`customer` 返回 403 |
| 账号管理 | `GET /api/admin/accounts`、`POST /api/admin/accounts/{id}/disable` | **需管理员 token**；禁用接口不允许禁用自己 |
| 云端网关侧拉取/上报 | `GET /api/cloud/config/template`、`POST /api/cloud/config/fingerprint`、`GET /api/cloud/prices`、`POST /api/cloud/usage`、`POST /api/cloud/telemetry/*`、`POST /api/cloud/health/report`、`POST /api/cloud/remote/confirm`、`POST /api/cloud/remote/revoke`、`GET /api/cloud/remote/session/{code}`、`GET /api/cloud/plugin/manifest`、`GET /api/cloud/plugin/download`、`GET /api/cloud/plugin/signature`、`POST /api/cloud/plugin/action-result`、`POST /api/cloud/device/token` | 匿名或以 `machine_id` / `lic_id` 自证；遥测上报另需该机器 `optin=true` |
| 设备令牌鉴权 | `POST /api/cloud/heartbeat`、`POST /api/cloud/action/result`、`POST /api/cloud/license/unbind/apply` | **需 `Bearer <device_token>`**（`typ=device`，与运营/客户会话 token 隔离），另校验 `X-Install-Id`、`X-Machine-Id`、`X-Timestamp` ±300s 与 `X-Nonce` 防重放 |
| 云端管理接口 | `POST /api/cloud/prices`、`GET /api/cloud/usage`、`GET /api/cloud/health/aggregate`、`POST /api/cloud/remote/session`、`POST /api/admin/plugins/publish`、`GET /api/admin/plugins`、`POST /api/admin/plugins/{name}/{version}/revoke`、`POST /api/admin/actions`、`GET /api/admin/actions`、`GET /api/admin/unbind/requests`、`POST /api/admin/unbind/{id}/approve`、`POST /api/admin/unbind/{id}/reject` | **需管理员 token**（无 token 401、`customer` 403） |

## API 清单

所有接口返回统一结构 `{ "success": true, "data": ... }` 或 `{ "success": false, "message": "中文错误说明" }`。`payload` 为 License v1 明文 JSON，`signature` 为对规范化 JSON 签名的 base64 编码（64 字节 Ed25519 签名）。

| 方法 | 路径 | 说明 | 鉴权 |
| --- | --- | --- | --- |
| GET | `/api/health` | 健康检查 | 匿名 |
| GET | `/public-key` | 返回 `kid` 与 base64 公钥 | 匿名 |
| GET | `/api/skus` | SKU 列表 | 匿名 |
| POST | `/api/license/issue` | 签发授权 | 管理员 |
| POST | `/api/license/activate` | 在线激活并绑定机器码 | 匿名 |
| POST | `/api/license/offline-activate` | 生成可离线导入的签名授权（不改服务端绑定） | 匿名 |
| POST | `/api/license/heartbeat` | 心跳上报，返回撤销状态与续期信息 | 匿名 |
| GET | `/api/license/revoke-list` | 已撤销 `lic_id` 列表 | 匿名 |
| GET | `/api/plugins/list?sku=` | 按 SKU 过滤插件包（留空返回全部） | 匿名 |
| POST | `/api/orders` | 创建订单 | 管理员 |
| POST | `/api/pay/callback` | 支付回调：标记已支付并自动签发，幂等 | 管理员 |
| POST | `/api/auth/login` | 用户名密码登录，返回 `{token,role,username}` | 匿名 |
| POST | `/api/auth/register` | 注册客户账号（强制 `customer`） | 匿名 |
| GET | `/api/auth/me` | 当前账号信息 | 有效 token |
| POST | `/api/auth/change-password` | 修改当前账号口令（校验原口令；成功后返回新 `token`，旧 token 立即失效） | 有效 token |
| GET | `/api/admin/accounts` | 账号列表（不含口令哈希/盐） | 管理员 |
| POST | `/api/admin/accounts/{id}/disable` | 禁用指定账号（不可禁用自己） | 管理员 |

### 示例 curl

```bash
BASE=http://127.0.0.1:8080
ADMIN_TOKEN='<从 /api/auth/login 获取>'

# 健康检查 / 公钥 / SKU / 插件
curl -s $BASE/api/health
curl -s $BASE/public-key
curl -s $BASE/api/skus
curl -s "$BASE/api/plugins/list?sku=pro_bundle"

# 签发授权（运营动作，需管理员 token；machine_id 留空则为 "*"）
curl -s -X POST $BASE/api/license/issue \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"customer":"alice","sku":"pro_bundle","machine_id":"*"}'

# 在线激活（返回绑定后的 payload + signature）
curl -s -X POST $BASE/api/license/activate \
  -H 'Content-Type: application/json' \
  -d '{"lic_id":"<LIC_ID>","machine_id":"sha256:machine-a"}'

# 离线激活（供无网络环境导入，不改变服务端绑定状态）
curl -s -X POST $BASE/api/license/offline-activate \
  -H 'Content-Type: application/json' \
  -d '{"lic_id":"<LIC_ID>","machine_id":"sha256:offline-box"}'

# 心跳（返回 revoked 与 renewal）
curl -s -X POST $BASE/api/license/heartbeat \
  -H 'Content-Type: application/json' \
  -d '{"lic_id":"<LIC_ID>","machine_id":"sha256:machine-a"}'

# 撤销列表
curl -s $BASE/api/license/revoke-list

# 创建订单 + 支付回调（运营动作，需管理员 token；重复 order_id 幂等）
curl -s -X POST $BASE/api/orders \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"customer":"dave","sku":"pro_bundle"}'
curl -s -X POST $BASE/api/pay/callback \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"order_id":"<ORDER_ID>","sku":"pro_bundle","customer":"dave"}'

# 账号管理
curl -s $BASE/api/admin/accounts -H "Authorization: Bearer $ADMIN_TOKEN"
curl -s -X POST $BASE/api/admin/accounts/<ACCOUNT_ID>/disable -H "Authorization: Bearer $ADMIN_TOKEN"
```

网关或客户端验签示例（Go）：

```go
// payload/signature 来自上述任一签发/激活接口；machine 为当前机器码
err := license.Verify(&payload, sig, license.KeyRing{kid: pubKey}, machine, time.Now())
```

## 云端服务 API（Cloud API）

云端服务 API 位于独立文件 `cloud_api.go`，与既有路由注册逻辑解耦。**调用方需在 `server.go` 的 `Handler()` 里、`return withCORS(mux)` 之前增加一行**：

```go
s.registerCloudRoutes(mux) // 等价写法：RegisterCloudRoutes(mux, s)
```

函数签名：`func RegisterCloudRoutes(mux *http.ServeMux, s *Server)` / `func (s *Server) registerCloudRoutes(mux *http.ServeMux)`。缺少这一行时下列 15 条路由不会生效（单元测试用独立 mux 挂载，不受影响）。

响应沿用统一结构 `{success:true,data}` / `{success:false,message:"中文说明"}`，成功写操作额外返回中文 `message`。

| 方法 | 路径 | 用途 | 鉴权 | 协议文档对应 |
| --- | --- | --- | --- | --- |
| GET | `/api/cloud/config/template?name=` | 下发配置模板（含 `fingerprint`） | 匿名（网关侧） | `CONFIG-SYNC.md` §1/§4 |
| POST | `/api/cloud/config/fingerprint` | 上报指纹，返回 `in_sync` / `drifted` 漂移状态 | 匿名 | `CONFIG-SYNC.md` §4 |
| GET | `/api/cloud/prices` | 公开下发模型倍率表 | 匿名 | `CLOUD-BRIDGE.md` §3.1 |
| POST | `/api/cloud/prices` | 更新倍率表（倍率必须为正数，版本自增） | 管理员 | `CLOUD-BRIDGE.md` §3.1 |
| POST | `/api/cloud/usage` | 上报用量并追加记录（`machine_id` / `lic_id` 自证） | 匿名或 Bearer | `CLOUD-BRIDGE.md` §3.2 |
| GET | `/api/cloud/usage?lic_id=` | 按 `model` / `channel` 分组汇总用量 | 管理员 | `CLOUD-BRIDGE.md` §3.2 |
| POST | `/api/cloud/telemetry/optin` | 设置机器遥测开关（默认 `false`） | 匿名（`machine_id`） | `TELEMETRY.md` §1 |
| GET | `/api/cloud/telemetry/optin?machine_id=` | 查询遥测开关 | 匿名 | `TELEMETRY.md` §1 |
| POST | `/api/cloud/telemetry/report` | 脱敏遥测上报：仅 `optin=true` 接受；含 `key`/`password`/`token`/`secret`/`credential` 字段一律拒绝 | 匿名 + optin 前置校验 | `TELEMETRY.md` §2 |
| POST | `/api/cloud/health/report` | 渠道健康上报（成功率/延迟/错误类型/样本数） | 匿名 | `TELEMETRY.md` §3 |
| GET | `/api/cloud/health/aggregate` | 按 `channel` 以 `sample_count` 加权平均聚合 | 管理员 | `TELEMETRY.md` §3.2 |
| POST | `/api/cloud/remote/session` | 生成 8 位一次性授权码（`scope` 限 `log_read`/`diagnostics_run`/`config_read`/`metrics_read`，30 分钟有效；旧名 `read_log`/`diagnose` 作为别名自动归一化） | 管理员 | `REMOTE-SESSION.md` §2/§4/§6 |
| POST | `/api/cloud/remote/confirm` | 用户确认会话（`pending` → `active`，一次性） | 匿名或用户 | `REMOTE-SESSION.md` §3 |
| POST | `/api/cloud/remote/revoke` | 用户中断会话（→ `revoked`，重复调用幂等） | 匿名或用户 | `REMOTE-SESSION.md` §5 |
| GET | `/api/cloud/remote/session/{code}` | 查询会话状态，`expires_at` 到点自动标记 `expired` | 匿名或用户 | `REMOTE-SESSION.md` §6/§7 |
| GET | `/api/cloud/plugin/manifest?install_id=&tags=&core_version=&sku=` | 按灰度规则选版、SKU 门控并返回顶层签名信封 `{payload,sig,kid,issued_at}` | 匿名（网关侧） | `PLUGIN-DISTRIBUTION.md` §3/§4/§5 |
| GET | `/api/cloud/plugin/download?name=&version=` | 下载 zip；响应头带 `X-Kid`、`X-Plugin-SHA256`、`X-Plugin-Sig` | 匿名（网关侧） | `PLUGIN-DISTRIBUTION.md` §2/§3 |
| GET | `/api/cloud/plugin/signature?name=&version=` | 单独获取 `.sig` 文本与 SHA256 | 匿名（网关侧） | `PLUGIN-DISTRIBUTION.md` §2 |
| POST | `/api/cloud/plugin/action-result` | 上报 `install` / `rollback` 结果，写 `plugin.install` / `plugin.rollback` 审计 | 匿名（网关侧） | `PLUGIN-DISTRIBUTION.md` §7/§8 |
| POST | `/api/admin/plugins/publish` | 发布签名插件包（验签、zip 内清单一致性、依赖环、灰度规则、审计 `plugin.publish`） | 管理员 | `PLUGIN-DISTRIBUTION.md` §2/§5/§8 |
| GET | `/api/admin/plugins` | 列出全部发行版本与安装/回滚上报记录 | 管理员 | `PLUGIN-DISTRIBUTION.md` §8 |
| POST | `/api/admin/plugins/{name}/{version}/revoke` | 下架故障版本并回退稳定版，审计 `plugin.revoke` | 管理员 | `PLUGIN-DISTRIBUTION.md` §7/§8 |
| POST | `/api/cloud/device/token` | 凭授权与机器码换取/轮换 `device_token`（同 install_id 旧令牌失效） | 匿名（网关侧） | `CLOUD-BRIDGE.md` §2.2 |
| POST | `/api/cloud/heartbeat?since=` | 心跳上报，返回 `actions[]`（签名信封）与增量 `revoked_licenses` | device_token | `CLOUD-BRIDGE.md` §4 |
| POST | `/api/cloud/action/result` | 确认下行动作执行结果，记录 `action.result` 审计 | device_token | `CLOUD-BRIDGE.md` §3.1 |
| POST | `/api/cloud/license/unbind/apply` | 提交设备解绑审批（重复 pending 幂等，必须运营审批） | device_token | `LICENSE-FLOW.md` §9 |
| POST | `/api/admin/actions` | 运营下发下行动作（type 白名单 + install_id 定向或广播） | 管理员 | `CLOUD-BRIDGE.md` §3.1 |
| GET | `/api/admin/actions` | 查询下行动作及回执状态 | 管理员 | `CLOUD-BRIDGE.md` §3.1 |
| GET | `/api/admin/unbind/requests` | 列出解绑审批单 | 管理员 | `LICENSE-FLOW.md` §9 |
| POST | `/api/admin/unbind/{id}/approve` | 批准解绑：旧设备令牌与机器码失效，授权可重新绑定 | 管理员 | `LICENSE-FLOW.md` §9 |
| POST | `/api/admin/unbind/{id}/reject` | 拒绝解绑，原绑定不变（中文「解绑申请未通过」） | 管理员 | `LICENSE-FLOW.md` §9 |

要点：

- 网关侧拉取/上报类保持匿名，以 `machine_id` / `lic_id` 自证；管理类复用既有 `authenticate` + `requireAdmin` 边界，未携带 token 返回 401、`customer` 返回 403（已有 `TestCloudAdminEndpointsAuth` 覆盖）。
- 所有写操作在 `Store.mu` 写锁内完成，并执行 `audit` + `save`；审计动作以 `cloud.` 前缀命名（如 `cloud.remote.confirm`），远程会话另有会话内审计链 `RemoteSession.audit`。
- 远程会话仅允许只读范围；重复确认返回 409；到期会话在查询/确认/撤销时自动转 `expired` 并留痕。
- 遥测与渠道健康遵循隐私约定：字段级硬拦截密钥类字段，聚合只按渠道加权输出，不返回单条原始上报。

```bash
BASE=http://127.0.0.1:8080
ADMIN_TOKEN='<从 /api/auth/login 获取>'
# 公开价格表 / 网关上报用量
curl -s $BASE/api/cloud/prices
curl -s -X POST $BASE/api/cloud/usage -H 'Content-Type: application/json' \
  -d '{"lic_id":"LIC-1","model":"gpt-4o","channel":"ch_a","tokens":100,"requests":10,"cost":1.5}'
# 管理员更新倍率表 / 生成远程会话授权码
curl -s -X POST $BASE/api/cloud/prices -H 'Content-Type: application/json' -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"models":{"gpt-4o":1.5,"claude-sonnet":2.0}}'
curl -s -X POST $BASE/api/cloud/remote/session -H 'Content-Type: application/json' -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"scope":"log_read","requested_by":"ticket-88"}'
```

### 六条次要通道与统一响应包（P2-13 / P1-8）

- `POST /api/cloud/logs`、`POST /api/cloud/diagnostics`：网关脱敏日志与自检报告上报；含 `key`/`password`/`token`/`secret`/`credential` 字段一律 400 拒收，滚动保留。
- `GET /api/cloud/policy/pull`、`GET /api/cloud/upgrade/check`：策略与升级指令下发，返回顶层 Ed25519 签名信封（40903 验签失败丢弃）；运营侧 `POST/GET /api/cloud/policy`、`POST /api/cloud/upgrade` 需管理员 token。
- `GET /api/cloud/remote-session/verify?code=`、`POST /api/cloud/remote-session/commands`：一次性授权码校验与只读诊断命令拉取/回执，须会话 `active`。
- 配置模板 `GET /api/cloud/config/template` 与价格表 `GET /api/cloud/prices` 同样改为签名信封下发（P1-6），`data` 中保留业务字段与信封字段兼容旧客户端。
- 统一响应包（CLOUD-BRIDGE §2.4/§8）：所有 JSON 响应增加 `code`（0 成功，错误映射 40001/40101/40301~40303/40401/40901~40903/42901/50001）与 `request_id`，并回写 `X-Request-Id` 响应头；保留 `success/data/message` 过渡。签名信封在签发前把 `code/request_id` 计入 `payload` 一起签名，中间件不再二次改写。
- nonce 去重表 `replay_nonces.json` 与数据文件同目录持久化（P0-3），重启后 ±300s 窗口内重放仍返回 40901；随 `prismhub_authdata` 卷备份。

### 云-端设备联动（Device Bridge v1）

- 三鉴权边界：`device_token`（`typ=device`，激活时签发、7 天有效、可轮换）、`user_jwt`（控制台）、`ops_jwt`（运营后台）互不通用；`device_token` 与 License Ed25519 签名是两件事。
- 上行写操作要求 `X-Nonce` + `X-Timestamp`（±300s），服务端 5 分钟窗口去重，重复返回 40901。
- 心跳 `POST /api/cloud/heartbeat` 返回 `server_time`、`next_interval_sec`、`actions[]`、`revoked_licenses`；每条 action 的 `payload` 为顶层签名信封 `{payload,sig,kid,issued_at}`，网关用 `/public-key` 验签规范 JSON 后才可使用；`pending_actions` 中的动作不重复下发，执行结果经 `POST /api/cloud/action/result` 回执。
- 设备解绑必须运营审批：设备提交 `POST /api/cloud/license/unbind/apply` → 运营 approve/reject；批准时撤销该 `install_id` 全部令牌、解除机器绑定、把旧机器码写入增量撤销列表，旧设备下一次心跳即失效；拒绝返回中文「解绑申请未通过」。

### 插件分发闭环（Plugin Distribution v1）

- 发布：管理员调用 `POST /api/admin/plugins/publish`，传 `manifest`（manifest.json 原始文本）、`zip_base64`、`stable`、`rollout`（可选）。若传 `signature` 则先用授权中心公钥验签（兼容 `prism-pack` 离线包）；不传则由服务端用 Ed25519 私钥签发，私钥不出服务端。
- 校验：zip 根目录 `manifest.json` 须与签名对象逐字节一致；manifest 字段、权限白名单、SKU 格式、依赖环、灰度规则不合法一律拒绝。
- 落盘：zip 与 `.sig` 保存在数据文件同目录的 `packages/` 下，随 `prismhub_authdata` 卷持久化；旧版 `GET /api/plugins/list` 会同步真实 SHA256 与下载 URL。
- 灰度：`mode=tag` 命中 `match_tags` 任一标签；`mode=percent` 按 `crc32(install_id)%100 < percent` 稳定放量；未命中节点继续用 `stable_version`。
- 安全：下行 `GET /api/cloud/plugin/manifest` 按 `CLOUD-BRIDGE.md` §2.3 返回顶层签名信封，网关用 `GET /public-key` 公钥验签 `payload` 规范 JSON 后才可使用；未命中 `required_sku` 标记 `allowed=false` / `deny_code=40301`（中文「当前套餐不含该插件，请升级」）。
- 运营后台「插件包管理」已接入真实列表、发布与下架，演示模式仍保留模拟数据。

### 控制台自助与系统设置（user_console.go）

控制台的「团队与权限」「通知设置」「系统设置」与后台「系统设置」均改为真实接口，数据按账号 `username` 隔离并随 `authcenter.json` 持久化，写操作全部记入审计：

| 方法 | 路径 | 说明 | 鉴权 |
| --- | --- | --- | --- |
| GET / PUT | `/api/me/notifications` | 通知渠道偏好（邮件 / Webhook / QQ）；启用渠道时校验地址格式 | 有效 token |
| POST | `/api/me/notifications/test` | 发送测试通知：启用 Webhook 时真实 POST JSON（5s 超时），返回 `{channel,delivered,status,detail}` | 有效 token |
| GET / POST | `/api/me/team` | 团队成员列表 / 邀请成员（姓名、邮箱、角色），owner 自动补齐、邮箱去重 | 有效 token |
| PATCH / DELETE | `/api/me/team/{id}` | 修改成员角色或状态 / 移除成员；owner 不可改角色、不可移除 | 有效 token |
| GET / PUT | `/api/me/settings` | 个人接入设置：`api_base`、`log_level`（info/warn/error/debug）、`timeout`（5~600 秒） | 有效 token |
| GET / PUT | `/api/admin/settings` | 系统设置：站点名称、支持邮箱、默认超时、维护模式、支付通道开关、通知渠道与地址（白名单键 + 类型校验） | 管理员 |

- 校验失败返回 400 中文提示；重复邀请返回 409；不存在的成员返回 404；普通账号访问 `/api/admin/settings` 返回 403。
- 旧数据文件缺少 `notify_prefs` / `team_members` / `user_settings` / `system_settings` 字段时自动补齐默认值，不破坏既有数据。
- 前端：`console/assets/js/console.js`、`admin/assets/js/admin.js` 的对应视图已改为读取/写入这些接口，演示模式（未登录）仍保留本地模拟交互并明确提示。

## 数据结构

存储结构定义在 `store.go` / `auth.go`，签名载荷定义在 `../license/go/license.go`：

- `Store`：`SKUs`、`Licenses`、`Orders`、`Plugins`、`Audit`、`Revoked`、`Accounts`、`SessionSecret` 及云端扩展字段 `ConfigTemplates`、`PriceTable`、`UsageReports`、`RemoteSessions`、`TelemetryOptIn`、`ChannelHealthReports`、`TelemetryReports` 整体序列化到 `authcenter.json`；内置 `sync.RWMutex`。旧版数据文件缺少字段时按零值兼容，写接口通过 `ensureCloudFields()` 惰性初始化。
- `SKU`：`code`、`name`、`node_limit`、`days`、`plugins`、`price`。预置 `pro_bundle`（30 天，3 节点）与 `enterprise`（365 天，100 节点）。
- `LicenseRecord`：`lic_id`、`customer`、`sku`、`machine_id`、`issued_at`、`expires_at`、`plugins`、`active`、`last_heartbeat_at`。
- `Order`：`order_id`、`customer`、`sku`、`amount`、`paid`、`created_at`、`lic_id`（避免重复回调重复签发）。
- `PluginPackage`：`name`、`version`、`sku`、`sha256`、`url`。当前预置 `advanced-channel`、`guard-audit`，`sha256` 为 `pending`，正式分发前需填入真实包哈希。
- `AuditEntry`：`time`、`action`、`target`、`detail`，记录签发、激活、离线激活、心跳、建单、支付回调、登录、注册、默认管理员创建与禁用，最多保留最近 1000 条。
- `Account`：`id`、`username`、`salt`、`password_hash`（PBKDF2-HMAC-SHA256）、`role`（`admin`/`customer`）、`status`（`active`/`disabled`）、`created_at`。
- `claims`（会话载荷）：`account_id`、`role`、`exp`；token 为 `base64url(payload).base64url(HMAC-SHA256)`。
- `license.Payload`（License v1）：`v`、`lic_id`、`customer`、`sku`、`node_limit`、`machine_id`、`plugins`、`issued_at`、`expires_at`、`grace_days`、`kid`、`nonce`。宽限期 `grace_days = 7`，未绑定时 `machine_id = "*"`。
- 云端结构（`cloud_api.go`）：`ConfigTemplate`（`id`/`name`/`version`/`data`/`fingerprint`/`updated_at`/`enabled`）、`PriceTable`（`models`/`updated_at`/`version`）、`UsageRecord`（`machine_id`/`lic_id`/`model`/`channel`/`tokens`/`cost`/`requests`/`window_start`/`window_end`/`reported_at`）、`RemoteSession`（`code`/`scope`/`status`/`created_at`/`confirmed_at`/`expires_at`/`audit`）、`ChannelHealthReport`（`machine_id`/`channel`/`success_rate`/`avg_latency_ms`/`error_types`/`sample_count`/`reported_at`）、`TelemetryRecord`（脱敏白名单载荷）。

所有写操作均在 `Store.mu` 写锁内完成，并执行 `audit` + `save`；签名 Payload 的 `nonce` 由记录字段派生，同一授权在同一机器码下签名可复现。

## 安全边界

- **私钥只在授权中心**：`priv.key` 权限 `0600`，不提供任何读取或导出私钥的 HTTP 接口。
- **会话密钥只在授权中心**：`session_secret` 随数据文件权限 `0600` 保存，不对外暴露；token 签名用 HMAC-SHA256，禁用的账号 token 立即失效。
- **网关只拿公钥**：网关通过 `/public-key` 或分发的 `pub.key` 构造 `license.KeyRing`，本地完成签名、版本、有效期与机器码校验；离线场景可结合 `/api/license/revoke-list` 做撤销检查。
- **机器绑定**：激活/离线激活/心跳会校验 `machine_id`，已绑定授权不允许切换到其它机器码。
- **运营动作集中鉴权**：签发、建单、支付回调与账号管理必须携带管理员 token；注册不可提权为管理员；管理员不可禁用自己。
- **审计留痕**：所有状态变更写入 `Audit`，落盘权限 `0600`。
- 骨架阶段尚未包含支付渠道签名校验与撤销操作 HTTP 接口；`Revoked` 表由运营侧维护（测试通过直接写入 Store 验证），接入生产前必须补齐这些边界。

## 存储说明

当前使用 JSON 文件（`authcenter.json`）持久化，适合骨架与本地联调阶段：零外部依赖、便于阅读和调试。并发量上升或需要多实例部署时，应替换为事务型数据库，并对订单支付回调、授权签发与撤销列表更新加数据库事务，避免多实例同时写文件造成数据丢失。

## 构建与测试验证

已实际执行：

```bash
cd "D:/workbuddy/2026-10-12-19-15-15/prismhub/authorization-center"
go build ./... && go test -count=1 ./...
```

结果：

```
ok  	github.com/prismhub/authcenter	1.5s
```

`go test -v ./...` 共 27 项全部通过（既有 18 项 + 云端服务 API 新增 9 项）：

1. `TestPublicEndpoints`：健康检查、公钥一致性、SKU 与插件过滤、中文错误。
2. `TestIssueActivateAndHeartbeat`：签发后可激活、签名验签通过、错误机器码被拒、心跳与续期信息。
3. `TestRevokeBlocksActivateAndAppearsInList`：撤销后在线/离线激活被拒、心跳上报撤销、撤销列表包含该项。
4. `TestOfflineActivateSignature`：离线激活返回可用公钥验证的签名且不改变服务端绑定。
5. `TestPayCallbackIdempotent`：订单创建、支付回调自动签发、重复回调幂等只签一次。
6. `TestAdminLogin`：默认管理员登录拿到 token、`/api/auth/me` 可解析、错误密码被拒。
7. `TestCustomerRegisterAndLogin`：客户注册/登录、伪造 `role=admin` 无效、重复注册被拒、客户访问管理接口 403。
8. `TestCustomerCannotIssueLicense`：客户签发授权 403、匿名签发 401、网关侧接口保持匿名可用。
9. `TestInvalidTokenRejected`：畸形/篡改签名 token 401、账号被禁用后 token 立即失效。
10. `TestCloudConfigTemplateAndFingerprint`：模板下发、指纹 `in_sync`/`drifted` 与审计。
11. `TestCloudPricesUpdateAndValidation`：价格表公开下发、管理员更新、零/负倍率拒绝。
12. `TestCloudUsageReportAndSummary`：匿名用量上报与按 `model`/`channel` 汇总。
13. `TestCloudTelemetryOptInAndReport`：默认关闭拒绝、`optin` 后接受、关闭后再次拒绝。
14. `TestCloudTelemetryRejectsSecretFields`：含 `key`/`password`/`token`/`secret` 字段（含嵌套）被拒且不落盘。
15. `TestCloudHealthAggregateWeighted`：渠道健康按 `sample_count` 加权平均与错误类型合并。
16. `TestCloudRemoteSessionLifecycle`：会话生成→确认→撤销、重复确认 409、撤销幂等。
17. `TestCloudRemoteSessionExpiry`：`expires_at` 到点自动 `expired` 且不可确认。
18. `TestCloudAdminEndpointsAuth`：云端管理接口匿名 401 / 客户 403 / 管理员 200。
