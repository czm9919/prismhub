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

# 解析备份容器镜像：必须「本地已存在且自带 sh + tar」。
# 不再写死 prismhub/authcenter:local —— 生产走镜像仓库（ghcr.io/<owner>/prismhub-authcenter:<tag>），
# 写死本地名会让备份在服务器上从第一天起就静默失败，直到真要恢复时才发现根本没有备份。
# 顺序：显式 PRISMHUB_BACKUP_IMAGE > 运行中 authcenter 容器的实际镜像 > 本地 local 镜像。
resolve_image() {
  if [ -n "${PRISMHUB_BACKUP_IMAGE:-}" ]; then
    printf '%s' "$PRISMHUB_BACKUP_IMAGE"
    return 0
  fi
  local running
  running="$(docker_cmd inspect prismhub-authcenter --format '{{.Config.Image}}' 2>/dev/null || true)"
  if [ -n "$running" ]; then
    printf '%s' "$running"
    return 0
  fi
  if docker_cmd image inspect prismhub/authcenter:local >/dev/null 2>&1; then
    printf '%s' 'prismhub/authcenter:local'
    return 0
  fi
  return 1
}

if ! IMAGE="$(resolve_image)"; then
  echo "错误：找不到可用的备份容器镜像。" >&2
  echo "      已尝试：运行中的 prismhub-authcenter 容器、本地 prismhub/authcenter:local。" >&2
  echo "      请显式指定，例如：PRISMHUB_BACKUP_IMAGE=<本地已存在的镜像> $0" >&2
  exit 1
fi

ARCHIVE="${BACKUP_DIR}/${NAME}"

# 卷不存在时 tar 只会打出一个空包（甚至直接报错），这里提前拦一次，避免「每天都有备份文件」的假象。
if ! docker_cmd volume inspect "$VOLUME" >/dev/null 2>&1; then
  echo "错误：数据卷 ${VOLUME} 不存在，无需备份（或 PRISMHUB_VOLUME 写错了）。" >&2
  exit 1
fi

# 以只读方式挂载命名卷，复用 authcenter 镜像内的 tar，无需额外拉取镜像；
# 容器内以 root 读取 0600 的数据文件，归档后把属主改回调用者，避免备份文件无法读取。
docker_cmd run --rm --entrypoint sh --user root \
  -v "${VOLUME}:/data:ro" \
  -v "${BACKUP_DIR}:/backup" \
  "$IMAGE" -c "tar czf /backup/${NAME} -C /data ."

# 归档必须真的落到宿主机上：核心里最容易踩的是 BACKUP_DIR 不在 Docker 的可挂载路径内
#（例如 Windows 上给的是 /d/... 这种 Git Bash 路径），tar 会写进容器层然后随 --rm 一起消失。
if [ ! -s "$ARCHIVE" ]; then
  echo "错误：备份文件未生成（${ARCHIVE}）。" >&2
  echo "      常见原因：BACKUP_DIR 不在 Docker 可挂载的共享路径内，或宿主机磁盘已满。" >&2
  exit 1
fi

if [ "$USE_SUDO" = "1" ]; then
  if [ -n "${SUDO_PASSWORD:-}" ]; then
    printf '%s\n' "$SUDO_PASSWORD" | sudo -S -p '' chown "$(id -u):$(id -g)" "$ARCHIVE"
  else
    sudo -n chown "$(id -u):$(id -g)" "$ARCHIVE"
  fi
fi
chmod 600 "$ARCHIVE"
SIZE="$(du -h "$ARCHIVE" | cut -f1)"
echo "备份完成：${ARCHIVE}（${SIZE}）"

# 清理过期备份（按修改时间）
find "$BACKUP_DIR" -maxdepth 1 -type f -name 'prismhub-authdata-*.tar.gz' \
  -mtime "+${KEEP_DAYS}" -print -delete
echo "已清理超过 ${KEEP_DAYS} 天的旧备份"
