#!/usr/bin/env bash
# PrismHub 部署：切换版本、重启、健康检查、失败回滚。
# 用法：
#   ./deploy.sh                    # 按 compose 当前配置启动（本地构建镜像时直接用）
#   ./deploy.sh --build            # 先本地构建镜像再启动（测试/官网授权站推荐）
#   ./deploy.sh v1.0.0             # 拉取 GHCR 指定 tag 并启动
# 生产加固：默认叠加 docker-compose.prod.yml（关闭 18080 调试口、容器禁提权、日志轮转）；
# 本地调试如需保留 18080 直连口，执行 `PRISMHUB_DEV=1 ./deploy.sh --build`。
# 说明：
#   - 版本切换通过临时 override 文件 docker-compose.tag.yml 实现，不修改仓库中的 docker-compose.yml；
#   - 健康检查默认走 web 入口 18088（与 deploy/nginx.conf 一致），可用 PRISMHUB_HEALTH_URL 覆盖。
set -euo pipefail
DIR="$(cd "$(dirname "$0")/../deploy" && pwd)"
cd "$DIR"

MODE="${PRISMHUB_DEPLOY_MODE:-auto}"
TAG="${1:-}"
if [ "$TAG" = "--build" ]; then
  MODE=build
  TAG=""
fi
OVERRIDE="$DIR/docker-compose.tag.yml"
# Windows（Git Bash）下 docker.exe 只认盘符路径，直接传 /d/... 会被拼成 D:\d\...；
# 生产机是 Linux，不受影响，这里只做兼容，便于在本机演练整套部署脚本。
if command -v cygpath >/dev/null 2>&1; then
  OVERRIDE_FLAG="$(cygpath -m "$OVERRIDE")"
else
  OVERRIDE_FLAG="$OVERRIDE"
fi
HEALTH_URL="${PRISMHUB_HEALTH_URL:-http://127.0.0.1:18088/api/health}"
PREV_TAG="$(cat .deployed-version 2>/dev/null || true)"
# 部署事件通知（P2-14）：成功/失败/异常中断时调用 scripts/notify.sh，未配置渠道时自动跳过。
NOTIFY="$DIR/../scripts/notify.sh"
NOTIFY_DONE=0
notify() {
  [ "$NOTIFY_DONE" = "1" ] && return 0
  NOTIFY_DONE=1
  if [ -f "$NOTIFY" ]; then PRISMHUB_DEPLOY_VERSION="${TAG:-local}" bash "$NOTIFY" "$@" || true; fi
}
trap 'notify failure "部署异常中断 ${TAG:-local}" "脚本在部署过程中异常退出，请检查服务器日志"' ERR
rm -f "$OVERRIDE_FLAG"
# 默认启用生产覆盖层；PRISMHUB_DEV=1 时仅用于本地调试（保留 18080 直连调试口）。
PROD_ARGS=()
if [ "${PRISMHUB_DEV:-0}" != "1" ] && [ -f "$DIR/docker-compose.prod.yml" ]; then
  PROD_ARGS=(-f docker-compose.prod.yml)
fi

# .env 是 docker compose 的配置来源，但**不是** shell 的环境来源：
# compose 会自动读 deploy/.env，而本脚本里的 ${PRISMHUB_ADMIN_PASSWORD} 之类判断
# 读的是当前 shell 环境。不显式加载的话会出现一个很坑的场景：
#   运维按提示把口令写进 deploy/.env → 跑 deploy.sh → 脚本说「未设置 PRISMHUB_ADMIN_PASSWORD」→ 中止。
# 所以这里在 docker compose 之前先把 .env 读进环境（已存在的环境变量优先，与 compose 的优先级一致）。
if [ -f "$DIR/.env" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    # 跳过空行与注释
    case "$line" in '' | '#'*) continue ;; esac
    case "$line" in *=*) ;; *) continue ;; esac
    key="$(printf '%s' "${line%%=*}" | tr -d '[:space:]')"
    # 只接受合法变量名，避免把奇怪内容当变量名
    case "$key" in '' | [0-9]* | *[!A-Za-z0-9_]*) continue ;; esac
    val="${line#*=}"
    # 去掉成对引号
    case "$val" in \"*\") val="${val#\"}"; val="${val%\"}" ;; \'*\') val="${val#\'}"; val="${val%\'}" ;; esac
    # 环境里已有非空值时不覆盖（显式 export 优先）
    if [ -z "$(printenv "$key" 2>/dev/null || true)" ]; then
      export "$key=$val"
    fi
  done < "$DIR/.env"
  echo "已加载 $DIR/.env 中的部署变量"
fi

echo "[1/4] 记录当前版本：${PREV_TAG:-未记录}"

# docker-compose.prod.yml 用 ports 的 !reset 扩展语法移除 18080 调试口，需要 Compose v2.24.4+。
# 版本低了会在解析阶段直接失败，报错与「部署失败」毫无关系（通常是一句莫名的 yaml 类型错误），
# 这里提前拦下来，省掉一轮瞎猜。
if [ "${PRISMHUB_DEV:-0}" != "1" ] && [ ${#PROD_ARGS[@]} -gt 0 ]; then
  COMPOSE_VER="$(docker compose version --short 2>/dev/null | sed 's/^v//' || true)"
  if [ -n "$COMPOSE_VER" ] && [ "$(printf '%s\n%s\n' "2.24.4" "$COMPOSE_VER" | sort -V | head -1)" != "2.24.4" ]; then
    echo "错误：docker compose 版本过低（当前 ${COMPOSE_VER}），生产覆盖层需要 2.24.4 及以上。" >&2
    echo "      docker-compose.prod.yml 用 ports 的 !reset 移除调试端口，低版本在解析阶段就会失败。" >&2
    echo "      请升级 docker compose（Docker Engine 24+ 自带的 compose 插件已满足）。" >&2
    notify failure "部署中止 ${TAG:-local}" "docker compose 版本 ${COMPOSE_VER} 低于 2.24.4，无法解析生产覆盖层"
    exit 1
  fi
fi

# 生产覆盖层开启了严格播种（PRISMHUB_STRICT_SEED=1）：全新数据卷 + 无管理员口令时
# authcenter 会拒绝启动，此时健康检查必然失败、脚本只会报「未通过」并回滚，
# 真正的病因藏在容器日志里。这里提前预检，把原因直接说清楚。
if [ "${PRISMHUB_DEV:-0}" != "1" ] && [ -f "$DIR/docker-compose.prod.yml" ]; then
  if [ -z "${PRISMHUB_ADMIN_PASSWORD:-}" ] && ! docker volume inspect prismhub_authdata >/dev/null 2>&1; then
    echo "错误：即将首次部署（数据卷 prismhub_authdata 不存在），但未设置 PRISMHUB_ADMIN_PASSWORD。" >&2
    echo "      生产编排开启了严格播种，授权中心会拒绝以仓库默认口令启动。" >&2
    echo "      请在 $DIR/.env 填写 PRISMHUB_ADMIN_PASSWORD=<强口令> 后重试（或显式 export 该变量）。" >&2
    notify failure "部署中止 ${TAG:-local}" "首次部署未设置 PRISMHUB_ADMIN_PASSWORD，严格播种已阻断启动"
    exit 1
  fi
fi

if [ "$MODE" = "auto" ]; then
  # 传了具体版本号（./deploy.sh v1.0.0）就必须走 registry 分支拉取该 tag；
  # 不能只看 docker-compose.yml 里是否写了 ghcr.io —— 该文件用本地镜像名，
  # 原先的 grep 判定会让版本号被静默忽略，行为退化成「总是本地构建」。
  if [ -n "$TAG" ] || grep -q 'ghcr\.io/' docker-compose.yml; then
    MODE=registry
  else
    MODE=build
  fi
fi

if [ "$MODE" = "registry" ]; then
  REGISTRY="${REGISTRY:-ghcr.io}"
  OWNER="${OWNER:-czm9919}"
  TAG="${TAG:-latest}"
  cat > "$OVERRIDE" <<EOF
services:
  authcenter:
    image: ${REGISTRY}/${OWNER}/prismhub-authcenter:${TAG}
  web:
    image: ${REGISTRY}/${OWNER}/prismhub-web:${TAG}
EOF
  echo "[2/4] 切换到 ${REGISTRY}/${OWNER}:${TAG} 并拉取镜像..."
  # GHCR 包默认是私有的：没登录过就是一句 "unauthorized"，看起来像代码问题。
  # 这里把病因和修法直接写出来，并把拉取输出留在 /tmp 以便排查。
  PULL_LOG="$(mktemp -t prismhub-pull-XXXXXX.log)"
  if ! docker compose -f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE_FLAG" pull 2>"$PULL_LOG"; then
    if grep -qiE 'unauthorized|denied|403|authentication required' "$PULL_LOG"; then
      echo "错误：拉取 ${REGISTRY} 镜像被拒绝（未登录或无权限）。" >&2
      echo "      私有包需要先在服务器上登录，然后用同一个账号重试：" >&2
      echo "        echo <PAT> | docker login ${REGISTRY} -u <GitHub 用户名> --password-stdin" >&2
      echo "      PAT 只需 read:packages 权限；也可在 GitHub 包设置里把镜像改为 public。" >&2
    elif grep -qiE 'not found|manifest unknown' "$PULL_LOG"; then
      echo "错误：${REGISTRY}/${OWNER}/prismhub-authcenter:${TAG} 不存在。" >&2
      echo "      确认 release 已成功推送该 tag（git tag vX.Y.Z 后由 release.yml 构建）。" >&2
    else
      echo "错误：镜像拉取失败，详细输出见 ${PULL_LOG}。" >&2
    fi
    tail -20 "$PULL_LOG" >&2 || true
    notify failure "部署中止 ${TAG:-local}" "镜像拉取失败：$(tail -3 "$PULL_LOG" 2>/dev/null | tr '\n' ' ' | cut -c1-200)"
    # 清掉临时 override：留着一个指向拉不到 tag 的文件，会让后续手工 docker compose up 直接踩坑。
    rm -f "$OVERRIDE_FLAG"
    exit 1
  fi
  rm -f "$PULL_LOG"
  COMPOSE_ARGS=(-f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE_FLAG")
else
  echo "[2/4] 本地构建镜像（不修改 docker-compose.yml）..."
  docker compose -f docker-compose.yml "${PROD_ARGS[@]}" build
  COMPOSE_ARGS=(-f docker-compose.yml "${PROD_ARGS[@]}")
fi

echo "[3/4] 启动服务..."
docker compose "${COMPOSE_ARGS[@]}" up -d

echo "[4/4] 健康检查（最多 30 秒）：$HEALTH_URL"
# 不假设服务器一定装了 curl：精简镜像/最小化系统常常只有 wget，缺一个就永远判失败。
health_ok() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsS "$HEALTH_URL" >/dev/null 2>&1
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O /dev/null "$HEALTH_URL" >/dev/null 2>&1
  else
    return 1
  fi
}
if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
  echo "错误：服务器上既没有 curl 也没有 wget，无法做健康检查。" >&2
  echo "      请安装其一（apt install curl / yum install curl）后重试。" >&2
  notify failure "部署失败 ${TAG:-local}" "缺少 curl 与 wget，无法执行健康检查"
  exit 1
fi
for i in $(seq 1 30); do
  if health_ok; then
    echo "${TAG:-local}" > .deployed-version
    echo "部署成功：${TAG:-local}"
    notify success "部署成功 ${TAG:-local}" "健康检查通过：${HEALTH_URL}"
    exit 0
  fi
  sleep 1
done

echo "健康检查失败，尝试回滚..." >&2
# 只报「健康检查未通过」会把病因藏起来（例如严格播种拒绝启动、端口占用、卷权限）。
# 这里把最近日志直接打出来，运维不必再猜。
echo "--- authcenter 最近日志（定位失败原因）---" >&2
docker compose "${COMPOSE_ARGS[@]}" logs --tail=40 authcenter >&2 2>&1 || true
REASON="$(docker compose "${COMPOSE_ARGS[@]}" logs --tail=5 authcenter 2>&1 | tr '\n' ' ' | cut -c1-200 || true)"
if [ "$MODE" = "registry" ] && [ -n "$PREV_TAG" ] && [ "$PREV_TAG" != "local" ] && [ "$PREV_TAG" != "$TAG" ]; then
  cat > "$OVERRIDE" <<EOF
services:
  authcenter:
    image: ${REGISTRY}/${OWNER}/prismhub-authcenter:${PREV_TAG}
  web:
    image: ${REGISTRY}/${OWNER}/prismhub-web:${PREV_TAG}
EOF
  docker compose "${COMPOSE_ARGS[@]}" up -d
  echo "已回退到 ${PREV_TAG}" >&2
  notify failure "部署失败 ${TAG:-local}" "健康检查未通过：${HEALTH_URL}；已尝试回滚至 ${PREV_TAG}；日志：${REASON}"
else
  echo "无可用旧版本自动回退；请查看 docker compose logs 后手动恢复镜像。" >&2
  notify failure "部署失败 ${TAG:-local}" "健康检查未通过：${HEALTH_URL}；无可用旧版本可回滚；日志：${REASON}"
fi
exit 1
