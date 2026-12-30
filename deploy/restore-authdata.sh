#!/usr/bin/env bash
# PrismHub 授权中心数据卷恢复：把 backup-authdata.sh 产出的归档还原回 prismhub_authdata。
#
# 为什么必须单独有这一份：只有备份、没有恢复路径，等于「有一堆没人验证过能不能用的文件」。
# 恢复里最容易踩的两点都在这里处理掉了：
#   1) 文件属主 —— 容器以 uid 100(gid 101) 的 prismhub 用户运行，authcenter.json 是 0600；
#      恢复出来的文件若是 root 属主，容器会读不到，表现为「启动即失败」；
#   2) 覆盖前先自保 —— 恢复前自动对当前卷做一次备份，恢复错了还能退回去。
#
# 用法：
#   ./restore-authdata.sh backups/prismhub-authdata-20261230-184317.tar.gz
#   ./restore-authdata.sh <归档> --yes          # 跳过交互确认（自动化/演练用）
#   ./restore-authdata.sh <归档> --stop         # 自动停掉 authcenter 容器后再恢复
set -euo pipefail
DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$DIR"

ARCHIVE_ARG="${1:-}"
if [ -z "$ARCHIVE_ARG" ] || [ "$ARCHIVE_ARG" = "-h" ] || [ "$ARCHIVE_ARG" = "--help" ]; then
  sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'
  exit 1
fi
shift || true
ASSUME_YES=0
AUTO_STOP=0
for arg in "$@"; do
  case "$arg" in
    --yes|-y) ASSUME_YES=1 ;;
    --stop) AUTO_STOP=1 ;;
    *) echo "未知参数：$arg" >&2; exit 1 ;;
  esac
done

# 归档允许写相对路径（相对本脚本目录），统一转成绝对路径。
# 同时兼容 Windows 盘符路径（D:/...），便于在 Windows 上用 Docker Desktop 做恢复演练。
case "$ARCHIVE_ARG" in
  /*) ARCHIVE="$ARCHIVE_ARG" ;;
  [A-Za-z]:[\\/]*) ARCHIVE="$ARCHIVE_ARG" ;;
  *)  ARCHIVE="$DIR/$ARCHIVE_ARG" ;;
esac
if [ ! -s "$ARCHIVE" ]; then
  echo "错误：归档不存在或为空：${ARCHIVE}" >&2
  exit 1
fi

VOLUME="${PRISMHUB_VOLUME:-prismhub_authdata}"
BACKUP_DIR="${BACKUP_DIR:-$DIR/backups}"
DATA_UID="${PRISMHUB_DATA_UID:-100}"
DATA_GID="${PRISMHUB_DATA_GID:-101}"

# ---- Docker 权限（与 backup-authdata.sh 同一套策略）----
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
  echo "错误：找不到可用的恢复容器镜像。" >&2
  echo "      请显式指定：PRISMHUB_BACKUP_IMAGE=<本地已存在的镜像> $0 ..." >&2
  exit 1
fi

if ! docker_cmd volume inspect "$VOLUME" >/dev/null 2>&1; then
  echo "错误：数据卷 ${VOLUME} 不存在。恢复前请先至少启动过一次授权中心（docker compose up -d）。" >&2
  exit 1
fi

# ---- 归档文件必须自带 authcenter.json，否则恢复等于把系统清空 ----
ARCHIVE_DIR="$(cd "$(dirname "$ARCHIVE")" && pwd)"
ARCHIVE_NAME="$(basename "$ARCHIVE")"
if ! docker_cmd run --rm --entrypoint sh -v "${ARCHIVE_DIR}:/backup:ro" "$IMAGE" \
      -c "tar tzf /backup/${ARCHIVE_NAME}" 2>/dev/null | grep -qx '\./authcenter\.json'; then
  echo "错误：归档里没有 ./authcenter.json，看起来不是授权中心的数据备份，已中止。" >&2
  exit 1
fi
echo "归档校验通过：${ARCHIVE}（含 authcenter.json）"

# ---- 目标卷若正被运行中的 authcenter 占用，必须先停：否则它会在旧文件上继续写，恢复完又被覆盖 ----
# 注意只拦「占用目标卷」的情况：把归档恢复到另一个卷做演练（PRISMHUB_VOLUME=xxx）时无需停生产容器。
CONTAINER_ID="$(docker_cmd ps -q --filter 'name=^prismhub-authcenter$' 2>/dev/null || true)"
if [ -n "$CONTAINER_ID" ]; then
  IN_USE_VOLUME="$(docker_cmd inspect "$CONTAINER_ID" \
    --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' 2>/dev/null || true)"
  if [ "$IN_USE_VOLUME" = "$VOLUME" ]; then
    if [ "$AUTO_STOP" = "1" ]; then
      echo "正在停止 authcenter 容器..."
      docker_cmd stop prismhub-authcenter >/dev/null
    else
      echo "错误：数据卷 ${VOLUME} 正被运行中的 prismhub-authcenter 占用，恢复会与它的写入冲突。" >&2
      echo "      请先执行 docker compose stop authcenter，或加 --stop 让本脚本代停。" >&2
      exit 1
    fi
  fi
fi

# ---- 覆盖前先给当前卷做一份备份（恢复错了还能退回来）----
echo "覆盖前先备份当前数据卷..."
if ! BACKUP_DIR="$BACKUP_DIR" bash "$DIR/backup-authdata.sh"; then
  echo "错误：覆盖前的自保备份失败，已中止恢复（不允许在没有退路的情况下覆盖数据）。" >&2
  exit 1
fi

if [ "$ASSUME_YES" != "1" ]; then
  echo
  echo "即将用以下归档覆盖数据卷 ${VOLUME}（当前内容会被清空，但上一步已另存一份）："
  echo "  ${ARCHIVE}"
  printf '确认继续？输入 yes 回车：'
  read -r answer
  if [ "$answer" != "yes" ]; then
    echo "已取消，数据未改动。" >&2
    exit 1
  fi
fi

# ---- 执行恢复：清空 -> 解包 -> 按容器运行用户修属主与权限 ----
docker_cmd run --rm --entrypoint sh --user root \
  -v "${VOLUME}:/data" \
  -v "${ARCHIVE_DIR}:/backup:ro" \
  "$IMAGE" -c "
    set -e
    rm -rf /data/* /data/.[!.]* 2>/dev/null || true
    tar xzf /backup/${ARCHIVE_NAME} -C /data
    chown -R ${DATA_UID}:${DATA_GID} /data
    chmod 700 /data
    chmod 600 /data/authcenter.json /data/priv.key /data/replay_nonces.json 2>/dev/null || true
    chmod 644 /data/pub.key 2>/dev/null || true
    ls -ln /data
  "

echo "恢复完成。下一步："
echo "  cd $DIR && docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d"
echo "  然后用备份里那个时点的管理员口令登录，确认账号与授权数据回来了。"
