# PrismHub 自动部署方案

目标：代码推送后自动完成测试、构建、发布、部署；出问题能一键回滚。全部基于 GitHub Actions + GHCR + Docker Compose，不依赖外部付费服务。

## 1. 三种触发模式

| 模式 | 触发 | 动作 | 适用 |
|---|---|---|---|
| CI 校验 | 任意分支 push / PR | 跑测试 + 前端语法检查，不发布 | 日常开发 |
| 预发布 | push 到 `develop` | 构建镜像推 GHCR，打 `dev` 标签 | 联调环境 |
| 正式发布 | push tag `v*` | 构建镜像推 GHCR，打版本号 + `latest`，部署到生产 | 正式 |

## 2. 流水线步骤

```
push / tag
   ↓
① CI 校验：全部 10 个 Go 模块（license/go、authorization-center、plugin-sdk、gateway-license、gateway-cloud、plugin-host、plugin-tools、3 个 plugins）gofmt/vet/build/test；前端 node --check；JSON 校验
   ↓
② 构建镜像：push `develop` 打 `dev-<短sha>` + `dev` 标签（预发布，不自动部署生产）；push tag `v*` 打版本号 + `latest` 并部署
   ↓
③ 推送 GHCR：ghcr.io/<owner>/prismhub-authcenter:<tag>、prismhub-web:<tag>
   ↓
④ 部署：生产机拉取新镜像 → docker compose up -d → 健康检查
   ↓
⑤ 通知：`release.yml` 的 `notify` job 按 `DEPLOY_WEBHOOK_URL`（钉钉/企业微信等 Webhook）或 `NOTIFY_SMTP_*` 邮件推送构建/部署结果；未配置 Secrets 时仅在 Actions 日志输出中文摘要。本机部署脚本 `scripts/deploy.sh` / `scripts/rollback.sh` 已内置同样能力（调用 `scripts/notify.sh`，配置写入 `deploy/.env` 即可生效，可用 `NOTIFY_DRY_RUN=1` 预演）
```

## 3. 镜像与版本

- 镜像名：`ghcr.io/<owner>/prismhub-authcenter:<version>`、`ghcr.io/<owner>/prismhub-web:<version>`
- 版本来源：git tag（如 `v1.0.0`）；开发分支用 `dev-<短sha>`
- `latest` 只在正式 tag 时更新
- 每个镜像带 OCI label：版本、commit sha、构建时间

## 4. 生产机部署

两种任选：

**A. SSH 直接部署（简单）**
- `scripts/deploy.sh` / `scripts/rollback.sh` **默认叠加** `deploy/docker-compose.prod.yml`：关闭 18080 直连调试口（仅保留 18088 统一入口）、容器禁止提权、日志轮转；本地调试如需保留 18080 可用 `PRISMHUB_DEV=1 ./deploy.sh --build`
- 生产覆盖层里**删端口用 `!reset`、改端口用 `!override`**：`!reset` 是把字段重置成零值（带的值会被忽略，写错就是 `ports` 清空、18088 不可达），只有 `!override` 才是「用给定值替换」。两者都要 compose v2.24.4+，`deploy.sh` 已在拉起前预检版本，低版本直接给出升级提示而不是一句莫名的 yaml 报错
- web 默认只绑 `127.0.0.1:18088`：对外必须挂宿主机 TLS 反代（`deploy/nginx-tls.conf.example`）或隧道。没有 TLS 就先设 `PRISMHUB_BIND_ADDR=0.0.0.0` 直连，等于管理员口令明文过公网，只能当临时手段
- 镜像拉取失败时 `deploy.sh` 会区分「未登录/无权限」（私有 GHCR 包，需 `docker login ghcr.io` + `read:packages`）与「tag 不存在」，并清掉临时 override，避免后续手工 `up` 踩到指向不存在 tag 的文件
- GitHub Actions 用 `appleboy/ssh-action` 登录生产机
- 执行：`cd /opt/prismhub && git pull && docker compose pull && docker compose up -d`
- 需要把 SSH 私钥存为 GitHub Secrets

**B. 服务器轮询（更简单、无需暴露 SSH）**
- 生产机 cron 每 5 分钟跑一次 `scripts/poll-deploy.sh`
- 脚本查 GHCR 最新 tag，与本地 `.deployed-version` 比对，不同则拉取并重启
- 缺点：最多 5 分钟延迟

建议：先用 B 跑通，稳定后加 A 做即时部署。

## 5. 数据安全

- 私钥 `priv.key`、`SessionSecret`、数据库 `authcenter.json` 绝不进镜像和仓库
- 生产机用 Docker volume `prismhub_authdata` 持久化，已提供 `deploy/backup-authdata.sh` 纳入每日备份（只读挂载、保留 14 天；无 docker 权限时可配置免密 sudo 或 `SUDO_PASSWORD`，口令不写入脚本）
- 配套 `deploy/restore-authdata.sh` 做恢复：先校验归档里确有 `authcenter.json`，覆盖前自动对当前卷再备份一次，解包后把属主修回容器运行用户（uid 100 / gid 101），否则恢复出来的文件是 root 属主、`0600`，容器直接读不到
  ```bash
  # 恢复（会要求输入 yes 确认；演练到另一个卷用 PRISMHUB_VOLUME=xxx 且不会拦生产容器）
  cd deploy && ./restore-authdata.sh backups/prismhub-authdata-20261230-184317.tar.gz --stop
  ```
  备份脚本不再写死镜像名：按 `PRISMHUB_BACKUP_IMAGE` → 运行中 `prismhub-authcenter` 的实际镜像 → 本地 `local` 镜像 依次解析，避免生产（`ghcr.io/...`）上找不到镜像导致每天「备份失败但没人发现」。
- GitHub Secrets 只存：SSH 私钥（模式 A）、`DEPLOY_WEBHOOK_URL` / `NOTIFY_SMTP_*`（可选部署通知）、GHCR token（GITHUB_TOKEN 自动提供，通常不用手动配）
- 生产首次启动请通过 `deploy/.env` 设置 `PRISMHUB_ADMIN_USERNAME` / `PRISMHUB_ADMIN_PASSWORD` 覆盖默认口令；已有数据需改密请走后台「系统设置 → 账号安全」，忘记口令可用 `authcenter -reset-admin` 离线重置

## 6. 回滚

- 保留最近 3 个版本的镜像（GHCR 自动保留）
- 回滚：把 compose 里的 tag 改回旧版本 → `docker compose up -d`
- 数据库回滚：用备份的 `authcenter.json` 覆盖 volume 内的文件 —— 不要手工 `docker cp`，用 `deploy/restore-authdata.sh`，它会顺带修属主/权限并先做一次自保备份
- 一键脚本：`scripts/rollback.sh <version>`

## 7. 健康检查与放行

- 部署后请求 `/api/health`（或 `/v1/...` 协议路径），返回 `code: 0`、`data.status: ok` 且 `kid` 匹配才继续
- 失败自动回滚到上一版本并通知
- 前端静态资源走 nginx，健康检查和 API 走 authcenter

## 8. 前端部署

- 官网、控制台、运营后台都是静态文件，随 `prismhub-web` 镜像一起发布
- nginx 路径：`/website/`、`/console/`、`/admin/`
- API 走 `/api/` 反代到 authcenter，前端默认 API 基址填相对路径 `/api` 即可（本地开发用 `http://127.0.0.1:8080`）

## 9. 需要补的文件

| 文件 | 作用 |
|---|---|
| `.github/workflows/ci.yml` | 测试 + 语法检查 |
| `.github/workflows/release.yml` | 构建推镜像 + 触发部署 |
| `deploy/docker-compose.prod.yml` | 生产编排（环境变量、volume、健康检查） |
| `scripts/deploy.sh` | 生产机拉起、健康检查、失败回滚 |
| `scripts/rollback.sh` | 一键回滚 |
| `scripts/poll-deploy.sh` | 模式 B 的轮询脚本 |
| `deploy/backup-authdata.sh` | 每日备份 `prismhub_authdata` 并清理过期归档 |
| `deploy/restore-authdata.sh` | 从归档恢复数据卷（校验归档、自保备份、修属主权限） |
| `deploy/docker-compose.prod.yml` | 生产覆盖层：关闭 18080 调试口、web 绑回环、禁止提权与日志轮转 |
| `deploy/nginx-tls.conf.example` | 宿主机 TLS 反代示例（80→443、HSTS、覆盖式 XFF、ACME 续期路径） |
| `_accept/probe-xff-throttle.py` | 验证伪造 `X-Forwarded-For` 绕不过登录节流（第 6 次必须 429） |
| `_accept/probe-register-throttle.py` | 验证开放注册的来源限流生效（第 11 次必须 429） |

## 10. 落地顺序

1. 先把仓库推到 GitHub（建 `prismhub` 仓库）
2. 补 ci.yml，跑通自动测试
3. 补 release.yml，跑通镜像构建与推送
4. 生产机部署 Docker + Compose，跑通手动部署
5. 接 SSH 或轮询自动部署
6. 加通知与回滚脚本

## 11. 结论

**可以自动部署，而且成本低。** 现在的代码结构（本地 Go 模块 + 静态前端 + Compose）就是为了能塞进流水线设计的。最小可用版本只需要 ci.yml + release.yml + 一台装了 Docker 的机器，一两天能跑通。

## 12. 生产状态检查清单（已落地）

| 项 | 状态 |
|---|---|
| 统一入口仅暴露 18088（web）；authcenter 18080 不再映射宿主机 | 已落地（prod 覆盖层 + deploy/rollback 默认叠加） |
| 对外 HTTPS：宿主机 TLS 反代示例（80→443、HSTS、ACME webroot、64m 上传） | 已落地 `deploy/nginx-tls.conf.example`；自签证书实测 https `/api/health` 200 + HSTS、http 301 |
| 反代不放大伪造 XFF（登录节流不可绕过） | 已落地：容器 nginx 用 `$remote_addr` 覆盖 XFF，默认不启用 realip；`_accept/probe-xff-throttle.py` 第 6 次 429 |
| 开放注册不能把自己刷死（来源限流 + 账号总数上限 + 关闭开关） | 已落地：`rate_guard.go`（10 分钟 10 次 / IP，锁定 10 分钟）、`PRISMHUB_MAX_ACCOUNTS`（默认 5000）、`PRISMHUB_REGISTER_OPEN=0` 可关闭；`_accept/probe-register-throttle.py` 第 11 次 429；PBKDF2 已移出写锁 |
| /v1 协议路径（CLOUD-BRIDGE §7 已实现部分）经 nginx + authcenter 非破坏性映射到既有 /api 处理器 | 已落地（`v1_alias.go`，旧 /api 不变，未映射 /v1 返回 40401） |
| 插件跨平台包：`bin/<name>`（Linux amd64）+ `bin/<name>.exe`（Windows amd64），manifest entrypoint=`bin/<name>` | 已发布 advanced-channel 1.2.1 / guard-audit 1.1.4 / enterprise-sso 1.0.3 |
| 插件运行时宿主（安装验签/SKU 门控/独立进程/失败回滚） | 已实现 `plugin-host`（待网关主进程嵌入调用） |
| CI 覆盖全部 Go 模块（含 plugin-host） | 已更新 `.github/workflows/ci.yml` |
| 每日 authdata 备份（root crontab 0 3 * * *） | 已登记，保留 14 天 |
| 部署/回滚事件通知（Webhook 钉钉/企业微信/通用 JSON、SMTP 邮件） | 已落地 `scripts/notify.sh`，`deploy.sh` 成功/失败/异常中断与 `rollback.sh` 自动触发；渠道在 `deploy/.env` 配置，未配置时自动跳过且不阻塞部署 |
| 控制台「团队与权限 / 通知设置 / 系统设置」与后台「系统设置」改用真实接口 | 已落地（`user_console.go`，持久化 + 校验 + 审计；Webhook 测试通知真实投递） |
