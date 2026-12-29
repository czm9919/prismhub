#!/usr/bin/env bash
# PrismHub 授权中心数据卷备份：authcenter.json（账号、审计、SessionSecret）+ priv.key / pub.key。
# 用法：
#   ./backup-authdata.sh            # 备份到 deploy/backups/，保留最近 14 天
#   BACKUP_DIR=/srv/ph-backups KEEP_DAYS=30 ./backup-authdata.sh
# 建议 crontab（每天凌晨 3 点；若当前用户无 docker 权限，脚本会自动尝试 sudo -n）：
#   0 3 * * * /home/userroot/prismhub/deploy/backup-authdata.sh >> /var/log/prismhub-backup.log 2>&1
set -euo pipefail
DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR"
BACKUP_DIR="${BACKUP_DIR:-$DIR/backups}"
KEEP_DAYS="${KEEP_DAYS:-14}"
VOLUME="${PRISMHUB_VOLUME:-prismhub_authdata}"
IMAGE="${PRISMHUB_BACKUP_IMAGE:-prismhub/authcenter:local}"
STAMP="$(date +%Y%m%d-%H%M%S)"
NAME="prismhub-authdata-${STAMP}.tar.gz"

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"

# Docker 权限：优先直接用当前用户；无权限时尝试免密 sudo，或由 SUDO_PASSWORD 提供口令（不写入脚本）。
# cron 场景可把 export SUDO_PASSWORD='...' 放在 0600 权限的私有环境文件中，再由 crontab source 后调用。
if docker info >/dev/null 2>&1; then
  USE_SUDO=0
elif [ -n "${SUDO_PASSWORD:-}" ] && printf '%s\n' "$SUDO_PASSWORD" | sudo -S -p '' docker info >/dev/null 2>&1; then
  USE_SUDO=1
elif sudo -n docker info >/dev/null 2>&1; then
  USE_SUDO=1
else
  echo "无法连接 Docker：请确认当前用户具备 docker 权限，或配置免密 sudo / SUDO_PASSWORD 后重试" >&2
  exit 1
fi

docker_cmd() {
  if [ "$USE_SUDO" = "1" ] && [ -n "${SUDO_PASSWORD:-}" ]; then
    printf '%s\n' "$SUDO_PASSWORD" | sudo -S -p '' docker "$@"
  elif [ "$USE_SUDO" = "1" ]; then
    sudo -n docker "$@"
  else
    docker "$@"
  fi
}

# 以只读方式挂载命名卷，复用已存在的 authcenter 镜像内 busybox tar，无需额外拉取镜像；
# 容器内以 root 读取 0600 的数据文件，归档后把属主改回调用者，避免备份文件无法读取。
docker_cmd run --rm --entrypoint sh --user root \
  -v "${VOLUME}:/data:ro" \
  -v "${BACKUP_DIR}:/backup" \
  "$IMAGE" -c "tar czf /backup/${NAME} -C /data ."

if [ "$USE_SUDO" = "1" ]; then
  if [ -n "${SUDO_PASSWORD:-}" ]; then
    printf '%s\n' "$SUDO_PASSWORD" | sudo -S -p '' chown "$(id -u):$(id -g)" "${BACKUP_DIR}/${NAME}"
  else
    sudo -n chown "$(id -u):$(id -g)" "${BACKUP_DIR}/${NAME}"
  fi
fi
chmod 600 "${BACKUP_DIR}/${NAME}"
SIZE="$(du -h "${BACKUP_DIR}/${NAME}" | cut -f1)"
echo "备份完成：${BACKUP_DIR}/${NAME}（${SIZE}）"

# 清理过期备份（按修改时间）
find "$BACKUP_DIR" -maxdepth 1 -type f -name 'prismhub-authdata-*.tar.gz' \
  -mtime "+${KEEP_DAYS}" -print -delete
echo "已清理超过 ${KEEP_DAYS} 天的旧备份"
