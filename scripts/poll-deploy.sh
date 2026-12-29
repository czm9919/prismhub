#!/usr/bin/env bash
# PrismHub 轮询部署：比对 GHCR 最新 tag 与本地版本，不同则自动部署。
# 建议 crontab：*/5 * * * * /opt/prismhub/scripts/poll-deploy.sh >> /var/log/prismhub-deploy.log 2>&1
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$DIR"
REGISTRY="${REGISTRY:-ghcr.io}"
OWNER="${OWNER:-czm9919}"
IMAGE="${REGISTRY}/${OWNER}/prismhub-authcenter"

LATEST=$(curl -fsS "https://${REGISTRY}/v2/${OWNER}/prismhub-authcenter/tags/list" \
  | python3 -c "import sys,json,re; d=json.load(sys.stdin); ts=[t for t in d.get('tags',[]) if re.fullmatch(r'v\\d+(\\.\\d+)*', t)]; k=lambda t:[int(x) for x in re.findall(r'\\d+', t)]; print(max(ts,key=k) if ts else '')" 2>/dev/null || true)
[ -z "$LATEST" ] && { echo "无法获取最新版本"; exit 0; }
DEPLOYED=$(cat deploy/.deployed-version 2>/dev/null || echo "")
[ "$LATEST" = "$DEPLOYED" ] && { echo "已是最新 $LATEST"; exit 0; }
echo "发现新版本 $LATEST，开始部署..."
export PRISMHUB_DEPLOY_MODE=registry
exec scripts/deploy.sh "$LATEST"
