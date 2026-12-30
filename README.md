# PrismHub（棱镜网关）

**一个请求，多条路径。** 面向自研场景的 AI 模型网关：路由、计费、鉴权、插件体系全部自主掌控。

- 核心 **AGPL-3.0 开源免费**，可完全离线运行；
- 云端能力（授权中心、模型市场、配置同步、监控）**全部可选**——云端挂了，网关不停；
- 商业插件独立进程运行、签名分发、验签加载，按 SKU 授权，不链接核心代码。

> 本项目**基于开源项目深度定制，AGPL 归属与上游版权完整保留**。自研部分与上游边界在代码注释与本文档中写明，不做「完全自研」的表述。

---

## 目录结构

| 目录 | 作用 | 语言/运行时 |
|---|---|---|
| `authorization-center/` | 授权中心：账号、License 签发与撤销、设备令牌、插件分发与签名、审计 | Go |
| `license/` | License v1 规范实现与 `lictool` 命令行 | Go |
| `gateway-license/` | 网关侧授权校验（公钥验签、状态机、宽限期） | Go |
| `gateway-cloud/` | 网关侧云-端联动客户端（心跳、配置同步、遥测、插件下载） | Go |
| `plugin-sdk/` | 插件 manifest v2 与 Go SDK | Go |
| `plugin-host/` | 插件宿主：独立进程、验签、生命周期、崩溃隔离 | Go |
| `plugin-tools/` | `prism-pack`：插件打包与签名工具 | Go |
| `plugins/` | 随包商业插件（advanced-channel / guard-audit / enterprise-sso） | Go |
| `dist-plugins/` | 随包插件构建产物（可复现生成，供授权中心播种） | zip |
| `console/` | 用户控制台（纯前端，hash 路由） | 静态 HTML/JS |
| `admin/` | 运营后台（纯前端，hash 路由） | 静态 HTML/JS |
| `website/` | 官网（静态站点） | 静态 HTML/CSS |
| `brand/` | 商标与视觉资产 | SVG/PNG |
| `deploy/` | Docker Compose、Nginx、构建镜像、备份脚本 | Docker |
| `docs/` | 云-端协议规范（7 份）与自动部署说明 | Markdown |

## 快速开始（本地）

```bash
# 授权中心（默认 :8080，首次启动自动创建 admin/admin123 —— 仅本地骨架默认）
cd authorization-center && go run . -addr 127.0.0.1:8080 -store ./authcenter.json -key ./priv.key

# 打开控制台 / 后台 / 官网（任意静态服务器，从仓库根目录起）
python -m http.server 18080
# 控制台  http://127.0.0.1:18080/console/index.html
# 运营后台 http://127.0.0.1:18080/admin/index.html
# 官网    http://127.0.0.1:18080/website/index.html
```

两站登录框的「API 地址」填授权中心地址（留空则用当前站点源）。接口不可达时会给出中文提示并保留演示数据视图，不会白屏。

## 生产部署

完整流程见 [`docs/AUTO-DEPLOY.md`](docs/AUTO-DEPLOY.md)，一条命令起全栈：

```bash
cd deploy && cp .env.example .env   # 必填：管理员口令、域名、镜像版本
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d
```

> 生产覆盖层必须与基础编排叠加，单独 `-f docker-compose.prod.yml` 会缺服务定义。
> 生产覆盖层里删端口用 `!reset`、改端口用 `!override`——两者语义不同，写反了结果是
> `ports` 被整体清空、站点 18088 直接不可达（需要 compose v2.24.4+，`scripts/deploy.sh` 已预检）。

**第一步永远是体检，不是直接部署。** 拿到一台新服务器、填完 `deploy/.env` 之后先跑：

```bash
bash scripts/preflight.sh                # 9 类检查，只读，不改任何东西
bash scripts/preflight.sh --allow-local   # 本机演练：宿主非 Linux、缺 .env 等降为 warn
```

它按顺序查：运行环境（是否 Linux、Docker/Compose 版本）、资源余量、编排可解析、端口占用
（区分「被本项目容器占着」和「被别的服务占着」）、镜像源连通性、`deploy/.env` 口令强度、
域名解析与 TLS 证书、运维依赖（cron/备份脚本）、数据卷现状。
**退出码 0 = 可以部署；1 = 存在 FAIL，先修再动。** 注意它只是体检，不会替你 `compose up`。

站点起来之后再跑只读验收（不写测试数据，可以直接对生产跑）：

```bash
python3 _accept/verify-production.py --base https://你的域名 --admin-user admin
```

`--allow-http` 只在链路还不通 TLS 时临时用；HTTP 入口会让口令明文过网，不能算完成上线。

**上线前必须做的五件事**（做不到就不要对外）：

1. **改掉默认管理员口令。** 通过环境变量 `PRISMHUB_ADMIN_PASSWORD` 设定，或登录后用 `-reset-admin` 离线重置。仓库默认口令只用于本地骨架。
   > 叠加 `docker-compose.prod.yml` 时默认开启**严格播种**（`PRISMHUB_STRICT_SEED=1`）：数据卷里还没有管理员、又没填 `PRISMHUB_ADMIN_PASSWORD` 时，容器会**直接启动失败**并在日志说明原因，而不是静默落成 `admin123`。已有管理员的库不受影响，重启照常通过。裸跑二进制想启用同样保护，加 `-strict-seed` 或 `PRISMHUB_STRICT_SEED=1`。
2. **确认跨源策略。** 跨源默认**关闭**：不回 `Access-Control-Allow-Origin`，只允许同源访问。三站与接口同域名部署（推荐）时无需任何配置。只有控制台 / 运营后台在**独立域名**时才需要设 `PRISMHUB_CORS_ORIGINS=https://console.example.com,...`（对应启动参数 `-cors-origins`）。`*` 会被源码主动忽略，不会退回放开全网；所有响应恒带 `Vary: Origin`，避免 CDN 缓存串源。对外必须只经 HTTPS 暴露。
3. **保护私钥与数据文件。** `priv.key` 只在授权中心，网关侧只持公钥；`authcenter.json` 含账号哈希与授权记录，需备份且不可公开。二者均已在 `.gitignore` 中排除。
   > 备份与恢复是一对，不能只做前半截：`deploy/backup-authdata.sh` 每日归档，`deploy/restore-authdata.sh` 负责还原（校验归档含 `authcenter.json`、覆盖前自动再备份一次、解包后把属主修回容器运行用户 `100:101`）。恢复演练：`PRISMHUB_VOLUME=<另一个卷> ./restore-authdata.sh <归档> --yes`，不会碰生产容器。
4. **把 HTTPS 挡在前面。** 容器里的 web 只监听 `127.0.0.1:18088`（`docker-compose.prod.yml` 默认如此，`PRISMHUB_BIND_ADDR=0.0.0.0` 是应急直连口，等于把口令明文挂到公网，不能算上线）。宿主机 TLS 反代照抄 [`deploy/nginx-tls.conf.example`](deploy/nginx-tls.conf.example)：80→443 301（保留 ACME 续期路径）、TLSv1.2/1.3、HSTS、64m 上传、**覆盖式** `X-Forwarded-For`。落地验收（自签证书即可先验链路）：`/api/health` 走 https 返回 200 且带 `Strict-Transport-Security`，http 访问返回 301。

   > 反代的 XFF 只在你放开 `deploy/nginx.conf` 里的 realip 后才会被后端采纳。默认是「谁都不信」：
   > 容器 nginx 用自己对端地址覆盖 XFF，伪造值一定无效，代价是按 IP 节流退化成「同一用户名全局计数」。
   > 想恢复真实客户端 IP 用于审计，三条前提缺一不可——18088 只绑回环、反代用覆盖写法、realip 白名单只填反代自身地址（绝不要填 `0.0.0.0/0`）。
5. **明确注册策略。** 开放注册默认带来源限流（10 分钟 10 次 / IP）与账号总数上限（默认 5000），但**先想清楚要不要开放**：只做邀请码或线下开通就把 `PRISMHUB_REGISTER_OPEN=0`，账号改由管理员创建。开放注册就等于把「谁都能调用一次 PBKDF2 + 重写整个数据文件」这个口子留给公网，限流只是把它压到可承受范围。

## 构建与测试

```bash
# 全量测试（10 个模块，零外部依赖，仅授权中心与 gateway-cloud 依赖 golang.org/x/crypto）
for m in license/go authorization-center gateway-license gateway-cloud \
         plugin-sdk plugin-tools plugin-host \
         plugins/advanced-channel plugins/guard-audit plugins/enterprise-sso; do
  (cd "$m" && go test -count=1 ./...) || echo "FAIL $m"
done

# 端到端冒烟（需先编译 authorization-center 到 _smoke/authcenter.exe）
cd authorization-center && go build -o ../_smoke/authcenter.exe .
python ../_smoke/smoke.py
```

冒烟脚本只用标准库、只打真实 HTTP，断言失败即非零退出，覆盖 13 个分组（健康/公钥、注册登录、管理员边界、插件播种可见性、SKU 目录、插件门控、配置模板、用量、告警、撤销、`/v1` 别名、设备通道、重启持久化）。

### 上线判定：容器化端到端验收（58 项）

进程态冒烟只能证明代码逻辑，证明不了「镜像 + 编排 + 反代」这一层。上线前必须跑这条：

```bash
cd deploy
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build
cd .. && python _accept/smoke-compose.py http://127.0.0.1:18088 "$PRISMHUB_ADMIN_PASSWORD"
```

`通过 N 项，失败 0 项` + 末行「容器化部署验收全绿」才算可上线。它覆盖三站入口与静态回落、
`/v1` 别名层（携凭证 200 / 无凭证 401 / 未映射 404）、管理员登录与插件就地签发、
授权签发→激活→令牌轮换→心跳、**两处越权门控**（pro 档自报 enterprise 403、直连下载 403）、
插件 SHA256 与清单一致、撤销后令牌立即失效。

### 上线判定：Cloud Bridge 真实联调

网关侧与云端跑通同一条链路（真实 HTTP，不是 mock）：

```bash
cd gateway-cloud
PRISMHUB_LIVE_BASE=http://127.0.0.1:18088 \
PRISMHUB_LIVE_ADMIN_PW="$PRISMHUB_ADMIN_PASSWORD" \
go test -run TestLiveBridgeE2E -v -count=1
```

链路：签发 → 激活 → 心跳验签 → 插件清单验签 → 插件下载验签（SHA256）→ 解绑申请 → 管理员审批 → 旧令牌失效。
插件版本从清单动态获取，不硬编码（硬编码会随发版失效，造成假失败）。

### 上线判定：插件宿主真实进程加载

上面两条证明「云端会签发、网关能下载验签」，还差最后一环：**宿主真的把商业插件作为独立进程拉起来并调用成功**。
单元测试用的是自签包，证明不了生产链路，所以这条要用授权中心真实下发的包：

```bash
# 1) 从运行中的授权中心取一份真实包 + 签名 + 公钥（脚本会校验 SHA256 与清单一致）
python _accept/fetch-live-plugin.py http://127.0.0.1:18088 "$PRISMHUB_ADMIN_PASSWORD" guard-audit

# 2) 用产物跑宿主联调（路径与签名见上一步输出）
cd plugin-host
PRISMHUB_LIVE_ZIP=<上一步落盘的 guard-audit.zip> \
PRISMHUB_LIVE_SIG='<signature>' \
PRISMHUB_LIVE_PUBKEY='<public_key>' \
go test -run TestLiveOfficialPlugin -v -count=1
```

通过标准：日志出现「插件已启动：`guard-audit@1.1.4`（PID …）」且「真实插件进程调用通过」——
即验签 → 安装 → 拉起子进程 → 高风险词命中 `pass=false` → 正常内容放行全部成立。

### 上线判定：备份能恢复（不是「有备份文件」）

备份脚本跑成功 ≠ 能恢复。两个真实坑：归档可能写进容器层随 `--rm` 一起消失；解包出来的文件若是 root 属主，
容器（uid 100）读不到 `0600` 的 `authcenter.json`，直接起不来。一条命令验完：

```bash
bash _accept/accept-backup-restore.sh "$PRISMHUB_ADMIN_PASSWORD"
```

它做三件事：备份 → 恢复到独立卷 → 用恢复出来的卷**真起一个授权中心**（端口 18099）并校验健康检查与管理员登录。
通过标准：7/7 全 ok（备份落盘、恢复成功、属主 100:101、健康检查 ok、管理员可登录）。演练全程不碰生产容器与生产卷。

### 上线判定：伪造 XFF 绕不过登录节流

登录节流按「用户名 + 客户端 IP」计数（15 分钟 5 次失败即锁定），`clientIP()` 取 `X-Forwarded-For` 的
**第一个**地址。任何「追加式」XFF 写法都会把节流 key 交给攻击者：

```bash
python _accept/probe-xff-throttle.py http://127.0.0.1:18088
```

连打 5 次失败登录、每次都换一个伪造 `X-Forwarded-For`，第 6 次必须是 **429**。
若第 6 次仍是 401，说明反代把客户端伪造值透传下去了（`$proxy_add_x_forwarded_for`，
或给 `set_real_ip_from` 填了过宽的内网段），节流形同虚设。

### 上线判定：开放注册不能把自己刷死

`/api/auth/register` 无需鉴权，而每次调用都要跑一遍 PBKDF2（10 万次迭代）并**整体重写** `authcenter.json`，
重名检查还是线性扫描。完全不限流时，脚本几分钟就能把账号表刷到几千条，把授权中心拖慢（自我 DoS）。
现在按来源 IP 限流（10 分钟 10 次，超限锁定 10 分钟），并可选账号总数上限：

```bash
python _accept/probe-register-throttle.py http://127.0.0.1:18088
```

前 10 次注册（每次换一个伪造 XFF）返回 200，第 11、12 次必须 **429** 且提示含「频繁」。
若伪造 XFF 能"换出"新配额，说明 nginx 又把 XFF 透传下去了。
探针会留下 10 个 `_probe_reg_*` 测试账号（无任何授权，仅验证限流用）。

策略开关（都是 authcenter 启动参数，容器里走环境变量）：

| 变量 | 默认 | 含义 |
|---|---|---|
| `PRISMHUB_REGISTER_OPEN` | `1` | 置 `0` 关闭自助注册，账号只能由管理员开通（返回 403） |
| `PRISMHUB_MAX_ACCOUNTS` | `5000` | 账号总数上限，`<=0` 不限制；到达后注册返回 403 而不是继续膨胀 |

### 关闭自助注册之后，账号从哪来

`PRISMHUB_REGISTER_OPEN=0` 关掉的是**公网入口**，不是运营者的开户能力。开户走两条等价通路：

- 运营后台 → **账号管理** → 新建账号（填用户名、初始密码、角色）；
- `POST /api/admin/accounts`（需管理员 token）。

这两条通路与公开注册在位阶上有三处刻意差异，都属于设计而非遗漏：

| 维度 | 公开注册 | 管理员建号 |
|---|---|---|
| 来源限流 | 10 分钟 10 次 / IP | **不限制**（限流是给匿名接口设的，管理员已有 token） |
| 账号总数上限 | 受 `PRISMHUB_MAX_ACCOUNTS` 约束 | **不受约束**（否则账号被刷满后运营者会被锁在自己设的上限外面，只能去改数据文件） |
| 角色 | 强制 `customer`（请求里的 `role` 被忽略） | 可选 `customer` / `admin` |
| 口令下限 | 6 位（客户自助，容忍度优先） | **8 位**（与改密一致，多为正式客户/同事账号） |

禁用与恢复是**成对**的（`POST /api/admin/accounts/{id}/disable|enable`）：只有禁用没有恢复等于单向门，
误禁一个客户就只能去改 JSON。`enable` 幂等（已 active 返回 `changed:false`），
禁用**即刻**让该账号已签发的会话失效——`authenticate` 每次请求都在读锁下校验
`status`/`role`/`token_version`，不依赖 token 黑名单，所以不需要等待过期。
后端禁止禁用当前登录账号（返回 400），前端直接把那一行换成"当前账号"文字而不是让人点了才报错。
三个动作都写审计：`account.create` / `account.disable` / `account.enable`，`detail` 里带操作人。

验收（打真实容器，不是单测）：

```bash
python _accept/probe-accounts-e2e.py                      # 28 项：建号/登录/越权/禁用/恢复/审计/校验边界
node   _accept/shot-auth-ui.mjs --out shots-auth          # 22 项：后台账号页与用户端注册态的真实渲染 + 截图
node   _accept/probe-console-register.mjs                 # 12 项：注册 → 自动登录 → reload 后的完整用户路径
```

用户端 `/console/` 的登录卡片带注册入口（自注册成功后自动登录，免二次输入）；
站点关闭自助注册时，注册会直接显示服务端原文"当前未开放自助注册，请联系管理员开通账号"，
而不是笼统一句"注册失败"。

## 安全边界（设计约束，不是待办）

- **密钥不出本地**：渠道密钥与模型 Key 只存网关本地，云端只下发策略与签名包。
- **身份不靠自证**：插件下发的 SKU 门控以服务端授权记录（`licenseGatesLocked`）为唯一来源；设备令牌已绑定具体授权，客户端自报的 `sku` **只能收窄、不能放大**，伪造 `granted_skus` 无效。清单、下载、签名三个接口同一口径。
- **下行必验签**：插件包与配置均带 Ed25519 签名，校验失败一律拒绝。
- **遥测默认关闭**：用户主动开启才上报，字段白名单，不含请求内容。
- **远程会话须授权**：一次性授权码 + 用户确认 + 只读 + 可中断 + 全程审计。

## 已知限制

- 控制台与后台是**纯前端 + 真实接口**：后端未提供的列表（如真实订单）会显示空态或演示数据，界面上有明确标注。
- `deploy/` 的 Compose 面向单机；多副本与高可用未包含在内。
- 插件体系当前是**随包 3 个商业插件**（`advanced-channel` / `guard-audit` / `enterprise-sso`，见 `plugins/README.md`），走「授权中心签发 → gateway-cloud 下载验签 → plugin-host 独立进程加载」这条链路。插件市场里没有第三方上架流程，新增插件需按 `plugin-sdk` 的 manifest v2 自行打包并发布。

## 许可

核心采用 **AGPL-3.0**，许可全文见 [`COPYING`](COPYING)，归属与上游边界见 [`NOTICE.md`](NOTICE.md)。上游版权与归属声明保留在对应文件头。商业插件与云端服务为单独授权，不在此许可范围内。