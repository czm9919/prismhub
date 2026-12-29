#!/usr/bin/env bash
# PrismHub 一键回滚到指定 GHCR 版本（不修改仓库中的 docker-compose.yml）。
# 用法：./rollback.sh <版本号>
set -euo pipefail
TAG="${1:?用法：./rollback.sh <版本号>}"
DIR="$(cd "$(dirname "$0")/../deploy" && pwd)"
cd "$DIR"
REGISTRY="${REGISTRY:-ghcr.io}"
OWNER="${OWNER:-czm9919}"
OVERRIDE="$DIR/docker-compose.tag.yml"
HEALTH_URL="${PRISMHUB_HEALTH_URL:-http://127.0.0.1:18088/api/health}"
NOTIFY="$DIR/../scripts/notify.sh"
notify() { if [ -f "$NOTIFY" ]; then PRISMHUB_DEPLOY_VERSION="$TAG" bash "$NOTIFY" "$@" || true; fi; }

cat > "$OVERRIDE" <<EOF
services:
  authcenter:
    image: ${REGISTRY}/${OWNER}/prismhub-authcenter:${TAG}
  web:
    image: ${REGISTRY}/${OWNER}/prismhub-web:${TAG}
EOF
PROD_ARGS=()
if [ "${PRISMHUB_DEV:-0}" != "1" ] && [ -f "$DIR/docker-compose.prod.yml" ]; then
  PROD_ARGS=(-f docker-compose.prod.yml)
fi
docker compose -f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE" pull
docker compose -f docker-compose.yml "${PROD_ARGS[@]}" -f "$OVERRIDE" up -d
for i in $(seq 1 30); do
  if curl -fsS "$HEALTH_URL" >/dev/null 2>&1; then
    echo "$TAG" > .deployed-version
    echo "已回滚到 $TAG"
    notify info "已回滚到 ${TAG}" "健康检查通过：${HEALTH_URL}"
    exit 0
  fi
  sleep 1
done
echo "回滚后健康检查失败：$HEALTH_URL" >&2
notify failure "回滚失败 ${TAG}" "回滚后健康检查未通过：${HEALTH_URL}"
exit 1
