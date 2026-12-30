#!/usr/bin/env bash
# 备份/恢复链路的可重复验收：备份 -> 恢复到独立卷 -> 用恢复出来的卷真起一个授权中心 -> 校验登录与数据量。
#
# 为什么要有它：备份脚本「跑成功」不等于「能恢复」。常见坑是归档写进容器层随 --rm 一起消失、
# 文件属主变成 root 导致容器读不到 0600 的 authcenter.json。这条脚本把三件事一次验完，
# 任何一步失败都非 0 退出，不允许「看着有文件就算过」。
#
# 用法：
#   bash _accept/accept-backup-restore.sh [管理员口令]
#   口令用于验证恢复后的实例能否登录；不给则只验健康检查与文件完整性。
#
# 依赖：本机可用的 docker、一个本地已存在的 authcenter 镜像（默认取运行中的 prismhub-authcenter）。
set -uo pipefail

PW="${1:-${PRISMHUB_ADMIN_PASSWORD:-}}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PROBE_VOL="prismhub_accept_restore_$$"
PROBE_CT="prismhub-accept-restore-$$"
PROBE_PORT="${PRISMHUB_ACCEPT_PORT:-18099}"
TMPDIR_HOST="${TMPDIR_HOST:-$ROOT/.accept-tmp}"
PASS=0
FAIL=0

ok()   { echo "  ok   $*"; PASS=$((PASS+1)); }
bad()  { echo "  FAIL $*"; FAIL=$((FAIL+1)); }
cleanup() {
  docker rm -f "$PROBE_CT" >/dev/null 2>&1 || true
  docker volume rm "$PROBE_VOL" >/dev/null 2>&1 || true
  rm -rf "$TMPDIR_HOST" 2>/dev/null || true
}
trap cleanup EXIT

echo "== 1. 生成备份 =="
mkdir -p "$TMPDIR_HOST"
# Docker Desktop（Windows）只接受盘符路径，这里统一转一下；Linux 上原样保留。
case "$TMPDIR_HOST" in
  /[a-zA-Z]/*) TMPDIR_HOST="$(cd "$(dirname "$TMPDIR_HOST")" && pwd)/$(basename "$TMPDIR_HOST")" ;;
esac
if [ -d "$ROOT/.accept-tmp" ]; then
  WINDIR="$(cd "$ROOT" && pwd -W 2>/dev/null || echo "$ROOT")/.accept-tmp"
else
  WINDIR="$TMPDIR_HOST"
fi
if MSYS_NO_PATHCONV=1 BACKUP_DIR="$WINDIR" bash "$ROOT/deploy/backup-authdata.sh" >"$TMPDIR_HOST/backup.log" 2>&1; then
  ok "备份脚本执行成功"
else
  bad "备份脚本失败，日志：$(tail -3 "$TMPDIR_HOST/backup.log" | tr '\n' ' ')"
  echo; echo "通过 $PASS 项，失败 $FAIL 项"; exit 1
fi
ARCHIVE="$(ls -1t "$TMPDIR_HOST"/prismhub-authdata-*.tar.gz 2>/dev/null | head -1 || true)"
if [ -n "$ARCHIVE" ] && [ -s "$ARCHIVE" ]; then
  ok "归档已落盘：$(basename "$ARCHIVE")（$(du -h "$ARCHIVE" | cut -f1)）"
else
  bad "归档未落盘（Docker 写进了容器层）"
  echo; echo "通过 $PASS 项，失败 $FAIL 项"; exit 1
fi

echo "== 2. 恢复到独立卷 =="
docker volume create "$PROBE_VOL" >/dev/null || { bad "无法创建探针卷"; exit 1; }
if MSYS_NO_PATHCONV=1 PRISMHUB_VOLUME="$PROBE_VOL" BACKUP_DIR="$WINDIR" \
     bash "$ROOT/deploy/restore-authdata.sh" "$ARCHIVE" --yes >"$TMPDIR_HOST/restore.log" 2>&1; then
  ok "恢复脚本执行成功"
else
  bad "恢复脚本失败，日志：$(tail -3 "$TMPDIR_HOST/restore.log" | tr '\n' ' ')"
  echo; echo "通过 $PASS 项，失败 $FAIL 项"; exit 1
fi
OWNER="$(docker run --rm --entrypoint sh -v "$PROBE_VOL:/data" "$(docker inspect prismhub-authcenter --format '{{.Config.Image}}' 2>/dev/null || echo prismhub/authcenter:local)" \
  -c 'ls -ln /data/authcenter.json' 2>/dev/null || true)"
case "$OWNER" in
  *" 100 "*" 101 "*) ok "恢复后 authcenter.json 属主已修回 100:101" ;;
  *) bad "恢复后属主不对（容器会读不到）：${OWNER:-取不到}" ;;
esac

echo "== 3. 用恢复卷真起一个授权中心 =="
IMG="$(docker inspect prismhub-authcenter --format '{{.Config.Image}}' 2>/dev/null || echo prismhub/authcenter:local)"
docker rm -f "$PROBE_CT" >/dev/null 2>&1 || true
if MSYS_NO_PATHCONV=1 docker run -d --name "$PROBE_CT" -p "${PROBE_PORT}:8080" \
     -e PRISMHUB_STRICT_SEED=1 -v "$PROBE_VOL:/data" "$IMG" >/dev/null 2>&1; then
  ok "探针容器已启动（端口 ${PROBE_PORT}）"
else
  bad "探针容器启动失败"; echo; echo "通过 $PASS 项，失败 $FAIL 项"; exit 1
fi
HEALTH=""
for _ in $(seq 1 20); do
  HEALTH="$(curl -s -m 3 "http://127.0.0.1:${PROBE_PORT}/api/health" 2>/dev/null || true)"
  case "$HEALTH" in *'"status":"ok"'*) break ;; esac
  sleep 1
done
case "$HEALTH" in
  *'"status":"ok"'*) ok "健康检查通过（恢复出的数据可正常加载）" ;;
  *) bad "健康检查未通过：$(docker logs --tail=5 "$PROBE_CT" 2>&1 | tr '\n' ' ')" ;;
esac

if [ -n "$PW" ]; then
  CODE="$(curl -s -m 5 -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:${PROBE_PORT}/api/auth/login" \
    -H 'Content-Type: application/json' -d "{\"username\":\"admin\",\"password\":\"$PW\"}" 2>/dev/null || true)"
  if [ "$CODE" = "200" ]; then
    ok "管理员可登录（口令与备份时点一致）"
  else
    bad "管理员登录返回 ${CODE}，口令可能与备份时点不一致"
  fi
fi

echo
echo "通过 $PASS 项，失败 $FAIL 项"
[ "$FAIL" -eq 0 ] || exit 1
