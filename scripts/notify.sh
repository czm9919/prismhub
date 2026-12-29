#!/usr/bin/env bash
# PrismHub 部署事件通知（P2-14）：Webhook（钉钉 / 企业微信 / 通用 JSON）或 SMTP 邮件。
# 设计：尽力而为、永不阻塞部署；未配置任何渠道时仅打印提示；发送结果打印到 stderr。
# 可配置环境变量（建议写入 deploy/.env，本脚本与 deploy.sh 都会自动加载）：
#   DEPLOY_WEBHOOK_URL   机器人 / 通用 Webhook 地址（可选）
#   DEPLOY_WEBHOOK_TYPE  dingtalk | wecom | generic（默认按 URL 自动识别）
#   NOTIFY_SMTP_HOST / NOTIFY_SMTP_PORT（默认 587）/ NOTIFY_SMTP_USER / NOTIFY_SMTP_PASS
#   NOTIFY_SMTP_FROM / NOTIFY_SMTP_TO（逗号分隔）/ NOTIFY_SMTP_TLS（implicit|starttls|none）
#   NOTIFY_SMTP_INSECURE=1  跳过证书校验（内网自签证书）
#   NOTIFY_TIMEOUT       单次请求超时秒数（默认 6）
#   NOTIFY_DRY_RUN=1     仅打印将发送的内容，不发起网络请求（本地验证用）
#   NOTIFY_SILENT=1      完全静默
# 用法：notify.sh <success|failure|info> <标题> [详情]
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

# 加载 deploy/.env（若存在）：仅补齐当前环境中尚未设置的变量，避免覆盖调用方显式传参。
ENV_FILE="${PRISMHUB_ENV_FILE:-$ROOT_DIR/deploy/.env}"
if [ -f "$ENV_FILE" ]; then
  while IFS='=' read -r k v; do
    case "$k" in ''|\#*) continue ;; esac
    k="$(printf '%s' "$k" | tr -d ' \t')"
    [ -z "$k" ] && continue
    v="${v%$'\r'}"
    v="${v%\"}"; v="${v#\"}"
    if [ -z "${!k:-}" ]; then export "$k=$v"; fi
  done < "$ENV_FILE"
fi

STATUS="${1:-info}"
TITLE="${2:-PrismHub 部署事件}"
DETAIL="${3:-}"
VERSION="${PRISMHUB_DEPLOY_VERSION:-$(cat "$ROOT_DIR/deploy/.deployed-version" 2>/dev/null || echo unknown)}"
HOST="$(hostname 2>/dev/null || echo unknown)"
NOW="$(date '+%Y-%m-%d %H:%M:%S' 2>/dev/null || echo)"
TIMEOUT="${NOTIFY_TIMEOUT:-6}"

TEXT="[PrismHub] ${TITLE}
状态：${STATUS}
版本：${VERSION}
主机：${HOST}
时间：${NOW}"
if [ -n "$DETAIL" ]; then
  TEXT="${TEXT}
详情：${DETAIL}"
fi

if [ "${NOTIFY_SILENT:-0}" = "1" ]; then exit 0; fi

# JSON 字符串转义（优先 python3，缺失时退回 sed 基础转义）
json_escape() {
  if command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json,sys; sys.stdout.write(json.dumps(sys.stdin.read(), ensure_ascii=False)[1:-1])'
  else
    sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e ':a;N;$!ba;s/\n/\\n/g' -e 's/\t/\\t/g'
  fi
}

send_webhook() {
  local url="$DEPLOY_WEBHOOK_URL" type="${DEPLOY_WEBHOOK_TYPE:-}"
  if [ -z "$type" ]; then
    case "$url" in
      *oapi.dingtalk.com*|*dingtalk*) type=dingtalk ;;
      *qyapi.weixin.qq.com*|*wecom*) type=wecom ;;
      *) type=generic ;;
    esac
  fi
  local payload
  if [ "$type" = "dingtalk" ] || [ "$type" = "wecom" ]; then
    payload="{\"msgtype\":\"text\",\"text\":{\"content\":\"$(printf '%s' "$TEXT" | json_escape)\"}}"
  else
    payload="{\"event\":\"deploy\",\"status\":\"$(printf '%s' "$STATUS" | json_escape)\",\"title\":\"$(printf '%s' "$TITLE" | json_escape)\",\"detail\":\"$(printf '%s' "$DETAIL" | json_escape)\",\"version\":\"$(printf '%s' "$VERSION" | json_escape)\",\"host\":\"$(printf '%s' "$HOST" | json_escape)\",\"time\":\"$(printf '%s' "$NOW" | json_escape)\"}"
  fi
  if [ "${NOTIFY_DRY_RUN:-0}" = "1" ]; then
    echo "[notify][dry-run] webhook(${type}) ${url} <= ${payload}" >&2
    return 0
  fi
  if ! command -v curl >/dev/null 2>&1; then
    echo "[notify] 未找到 curl，无法发送 Webhook" >&2
    return 1
  fi
  local code
  code="$(curl -sS -m "$TIMEOUT" -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -d "$payload" "$url" 2>/dev/null || true)"
  [ -z "$code" ] && code=000
  case "$code" in
    2??) echo "[notify] webhook(${type}) 已发送 HTTP ${code}" >&2; return 0 ;;
    *)   echo "[notify] webhook(${type}) 发送失败 HTTP ${code}" >&2; return 1 ;;
  esac
}

send_mail() {
  local host="$NOTIFY_SMTP_HOST" port="${NOTIFY_SMTP_PORT:-587}"
  local to="$NOTIFY_SMTP_TO" from="${NOTIFY_SMTP_FROM:-${NOTIFY_SMTP_USER:-prismhub@localhost}}"
  local tls="${NOTIFY_SMTP_TLS:-}"
  if [ -z "$tls" ]; then
    if [ "$port" = "465" ]; then tls=implicit; else tls=starttls; fi
  fi
  if ! command -v curl >/dev/null 2>&1; then
    echo "[notify] 未找到 curl，无法发送邮件通知" >&2
    return 1
  fi
  local url opts=()
  case "$tls" in
    implicit) url="smtps://${host}:${port}" ;;
    none)     url="smtp://${host}:${port}" ;;
    *)        url="smtp://${host}:${port}"; opts=(--ssl-reqd) ;;
  esac
  if [ -n "${NOTIFY_SMTP_USER:-}" ]; then
    opts+=(--user "${NOTIFY_SMTP_USER}:${NOTIFY_SMTP_PASS:-}")
  fi
  if [ "${NOTIFY_SMTP_INSECURE:-0}" = "1" ]; then opts+=(-k); fi
  local tmp
  tmp="$(mktemp 2>/dev/null || mktemp -t prismhub-mail)"
  {
    printf 'From: %s\r\n' "$from"
    printf 'To: %s\r\n' "$to"
    printf 'Subject: [PrismHub][%s] %s\r\n' "$STATUS" "$TITLE"
    printf 'MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n'
    printf '%s\r\n' "$TEXT"
  } > "$tmp"
  if [ "${NOTIFY_DRY_RUN:-0}" = "1" ]; then
    echo "[notify][dry-run] smtp ${url} -> ${to}" >&2
    sed -n '1,5p' "$tmp" >&2
    rm -f "$tmp"
    return 0
  fi
  local rcpt_args=() r
  IFS=',' read -r -a rcpts <<< "$to"
  for r in "${rcpts[@]}"; do
    r="$(printf '%s' "$r" | tr -d ' \t')"
    [ -n "$r" ] && rcpt_args+=(--mail-rcpt "$r")
  done
  if curl -sS -m 12 "${opts[@]}" --url "$url" --mail-from "$from" "${rcpt_args[@]}" --upload-file "$tmp" >/dev/null 2>&1; then
    echo "[notify] 邮件已发送到 ${to}" >&2
    rm -f "$tmp"
    return 0
  fi
  echo "[notify] 邮件发送失败（${url}）" >&2
  rm -f "$tmp"
  return 1
}

rc=0
if [ -n "${DEPLOY_WEBHOOK_URL:-}" ]; then send_webhook || rc=1; fi
if [ -n "${NOTIFY_SMTP_HOST:-}" ] && [ -n "${NOTIFY_SMTP_TO:-}" ]; then send_mail || rc=1; fi
if [ -z "${DEPLOY_WEBHOOK_URL:-}" ] && { [ -z "${NOTIFY_SMTP_HOST:-}" ] || [ -z "${NOTIFY_SMTP_TO:-}" ]; }; then
  echo "[notify] 未配置 DEPLOY_WEBHOOK_URL / NOTIFY_SMTP_*，跳过外部通知：${TITLE}（${STATUS}）" >&2
fi
# 通知失败仅提示，不阻塞部署流程。
exit 0
