#!/usr/bin/env bash
# =============================================================================
# PrismHub 本地一键启动（bash 版；适用于 Git Bash / macOS / Linux）
# -----------------------------------------------------------------------------
# 功能：
#   1) 编译并后台启动授权中心 authcenter（默认 127.0.0.1:8080），
#      运行数据（authcenter.json、priv.key）放在 deploy/.runtime/；
#   2) 用 python3 自带的 http.server 在 127.0.0.1:8898 托管静态站点，
#      根目录为 prismhub 根，因此 /website/index.html、/console/index.html、/admin/index.html 都可访问；
#   3) 把后台进程 PID 写入 deploy/.runtime/pids.txt，供 stop-local.sh 停止使用。
#
# 用法：
#   ./start-local.sh [--no-web] [--api-port 8080] [--web-port 8898] [--restart]
#   也可用环境变量：API_PORT=8080 WEB_PORT=8898 ./start-local.sh
# =============================================================================
set -u

# ------------------------------ 路径常量 ------------------------------
DEPLOY_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT_DIR=$(CDPATH= cd -- "$DEPLOY_DIR/.." && pwd)
AUTH_DIR="$ROOT_DIR/authorization-center"
LICENSE_DIR="$ROOT_DIR/license/go"
RUNTIME_DIR="$DEPLOY_DIR/.runtime"
PID_FILE="$RUNTIME_DIR/pids.txt"

API_PORT="${API_PORT:-8080}"
WEB_PORT="${WEB_PORT:-8898}"
NO_WEB=0
RESTART=0

usage() {
  cat <<'USAGE'
  cat <<'USAGE'
用法: ./start-local.sh [选项]
  --no-web          仅启动授权中心，不启动静态站点服务
  --api-port PORT   授权中心监听端口（默认 8080，也可用环境变量 API_PORT）
  --web-port PORT   静态站点端口（默认 8898，也可用环境变量 WEB_PORT）
  --restart         先停止已有实例再启动
  -h, --help        显示本帮助
USAGE
}

# ------------------------------ 参数解析 ------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    --no-web) NO_WEB=1 ;;
    --restart) RESTART=1 ;;
    --api-port)
      [ $# -ge 2 ] || { echo "[错误] --api-port 需要一个端口号" >&2; exit 1; }
      API_PORT="$2"; shift ;;
    --api-port=*) API_PORT="${1#*=}" ;;
    --web-port)
      [ $# -ge 2 ] || { echo "[错误] --web-port 需要一个端口号" >&2; exit 1; }
      WEB_PORT="$2"; shift ;;
    --web-port=*) WEB_PORT="${1#*=}" ;;
    -h|--help) usage; exit 0 ;;
    *) echo "[错误] 未知参数：$1" >&2; usage; exit 1 ;;
  esac
  shift
done

case "$API_PORT" in ''|*[!0-9]*) echo "[错误] API 端口必须为数字：$API_PORT" >&2; exit 1 ;; esac
case "$WEB_PORT" in ''|*[!0-9]*) echo "[错误] Web 端口必须为数字：$WEB_PORT" >&2; exit 1 ;; esac

# ------------------------------ 辅助函数 ------------------------------
info() { printf '%s\n' "$*"; }
warn() { printf '[警告] %s\n' "$*" >&2; }
fail() { printf '[错误] %s\n' "$*" >&2; exit 1; }

# 判断本机 TCP 端口是否已有进程监听（依赖 bash 的 /dev/tcp；不支持时一律视为未占用）
port_in_use() {
  (exec 3<>"/dev/tcp/127.0.0.1/$1") >/dev/null 2>&1
}

# 挑选可用的 HTTP 客户端（curl 优先，其次 wget），用于就绪探测
HTTP_CLIENT=""
if command -v curl >/dev/null 2>&1; then
  HTTP_CLIENT="curl"
elif command -v wget >/dev/null 2>&1; then
  HTTP_CLIENT="wget"
fi

http_ok() {
  case "$HTTP_CLIENT" in
    curl) curl -fsS -m 2 -o /dev/null "$1" >/dev/null 2>&1 ;;
    wget) wget -q -T 2 -O /dev/null "$1" >/dev/null 2>&1 ;;
    *) return 1 ;;
  esac
}

# Windows（Git Bash / MSYS / Cygwin）下 Go 编译产物带 .exe 后缀
case "$(uname -s 2>/dev/null || echo unknown)" in
  MINGW*|MSYS*|CYGWIN*) EXE_SUFFIX=".exe" ;;
  *) EXE_SUFFIX="" ;;
esac
BIN="$RUNTIME_DIR/authcenter$EXE_SUFFIX"

# ------------------------------ 运行目录与已有实例 ------------------------------
mkdir -p "$RUNTIME_DIR" || fail "无法创建运行目录：$RUNTIME_DIR"

# --restart：先调用 stop-local.sh 停止已有实例
if [ "$RESTART" -eq 1 ] && [ -f "$DEPLOY_DIR/stop-local.sh" ]; then
  info "[0/2] --restart：先停止已有实例..."
  bash "$DEPLOY_DIR/stop-local.sh好看的" || true
fi
