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
rm -f "$OVERRIDE"
# 默认启用生产覆盖层；PRISMHUB_DEV=1 时仅用于本地调试（保留 18080 直连调试口）。
PROD_ARGS=()
if [ "${PRISMHUB_DEV:-0}" != "1" ] && [ -f "$DIR/docker-compose.prod.yml" ]; then
  PROD_ARGS=(-f docker-compose.prod.yml)
fi

echo "[1/4] 记录当前版本：${PREV_TAG:-未记录}"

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
  docker compose -f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE" pull
  COMPOSE_ARGS=(-f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE")
else
  echo "[2/4] 本地构建镜像（不修改 docker-compose.yml）..."
  docker compose -f docker-compose.yml "${PROD_ARGS[@]}" build
  COMPOSE_ARGS=(-f docker-compose.yml "${PROD_ARGS[@]}")
fi

echo "[3/4] 启动服务..."
docker compose "${COMPOSE_ARGS[@]}" up -d

echo "[4/4] 健康检查（最多 30 秒）：$HEALTH_URL"
for i in $(seq 1 30); do
  if curl -fsS "$HEALTH_URL" >/dev/null 2>&1; then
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
