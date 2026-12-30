#!/usr/bin/env bash
# =============================================================================
# PrismHub 上线前体检（preflight）
# -----------------------------------------------------------------------------
# 在**目标服务器**上、真正部署之前跑一遍，把「部署到一半才发现」的问题提前暴露：
#   - docker / compose 版本不够（prod 覆盖层用 !reset，低版本解析期就失败）
#   - 首次部署没配管理员口令（严格播种会拒绝启动，健康检查只会报「未通过」）
#   - 端口被别的服务占着（compose up 直接 bind 失败）
#   - 磁盘/内存不够（镜像 + 卷 + 备份至少要几个 G）
#   - 拉不到 ghcr.io（网络策略或没登录私有包）
#   - 域名没解析到本机（TLS 签发必失败）
#   - TLS 证书缺失或快到期
#   - 这台机器没有 curl 也没有 wget（deploy.sh 的健康检查会直接判失败）
#
# 用法：
#   cd prismhub/deploy
#   ../scripts/preflight.sh                     # 默认读 deploy/.env
#   PRISMHUB_DOMAIN=api.example.com ../scripts/preflight.sh
#   ../scripts/preflight.sh --allow-local       # 本机演练：端口占用/DNS 只警告不判失败
#
# 退出码：0 = 可以部署（可能有 WARN）；1 = 有 FAIL，先修
# 只读：本脚本不创建、不修改、不删除任何文件与容器。
# =============================================================================
set -uo pipefail

DEPLOY_DIR="$(cd "$(dirname "$0")/../deploy" && pwd)"
ALLOW_LOCAL=0
[ "${1:-}" = "--allow-local" ] && ALLOW_LOCAL=1

PASS=0
WARN=0
FAIL=0
declare -a FAIL_MSGS=()
declare -a WARN_MSGS=()

c_ok()   { printf '  \033[32mok\033[0m    %s\n' "$1"; PASS=$((PASS + 1)); }
c_warn() { printf '  \033[33mwarn\033[0m  %s\n' "$1"; WARN=$((WARN + 1)); WARN_MSGS+=("$1"); }
c_bad()  { printf '  \033[31mFAIL\033[0m  %s\n' "$1"; FAIL=$((FAIL + 1)); FAIL_MSGS+=("$1"); }
c_info() { printf '        %s\n' "$1"; }
section() { printf '\n[%s] %s\n' "$1" "$2"; }

echo "============================================================"
echo " PrismHub 上线前体检"
echo " 目录：$DEPLOY_DIR"
echo " 时间：$(date '+%Y-%m-%d %H:%M:%S %Z')"
echo "============================================================"

# 版本比较：a >= b 返回 0
ver_ge() {
  [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -1)" = "$2" ]
}

# ---------------------------------------------------------------- 1. 运行环境
section 1/9 "运行环境"
KERNEL="$(uname -s)"
ARCH="$(uname -m)"
if [ "$KERNEL" = "Linux" ]; then
  if [ -f /etc/os-release ]; then
    # shellcheck disable=SC1091
    PRETTY="$(. /etc/os-release && echo "${PRETTY_NAME:-unknown}")"
  else
    PRETTY="$KERNEL"
  fi
  c_ok "$PRETTY / $ARCH"
else
  if [ "$ALLOW_LOCAL" = "1" ]; then
    c_warn "当前系统是 $KERNEL（不是 Linux），仅适合本机演练"
  else
    c_bad "当前系统是 $KERNEL，生产建议 Linux x86_64（镜像按 linux/amd64 构建）"
  fi
fi
case "$ARCH" in
  x86_64 | amd64) c_ok "CPU 架构 $ARCH 与镜像一致" ;;
  *) c_warn "CPU 架构 $ARCH 不是 amd64，镜像可能无法运行（需 multi-arch 构建）" ;;
esac

# ---------------------------------------------------------------- 2. 资源
section 2/9 "资源余量"
if [ -r /proc/meminfo ]; then
  MEM_KB="$(awk '/^MemTotal:/{print $2}' /proc/meminfo)"
  MEM_MB=$((MEM_KB / 1024))
  if [ "$MEM_MB" -ge 1900 ]; then
    c_ok "内存 ${MEM_MB}MB"
  elif [ "$MEM_MB" -ge 900 ]; then
    c_warn "内存 ${MEM_MB}MB，够跑但构建镜像时可能吃紧（建议 2GB 以上或加 swap）"
  else
    c_bad "内存仅 ${MEM_MB}MB，构建镜像很可能 OOM（建议 2GB 以上）"
  fi
fi
DISK_MB="$(df -Pm "$DEPLOY_DIR" 2>/dev/null | awk 'NR==2{print $4}')"
if [ -n "${DISK_MB:-}" ]; then
  if [ "$DISK_MB" -ge 5000 ]; then
    c_ok "磁盘可用 ${DISK_MB}MB"
  elif [ "$DISK_MB" -ge 1500 ]; then
    c_warn "磁盘可用 ${DISK_MB}MB，偏紧（镜像 + 卷 + 备份建议留 5GB 以上）"
  else
    c_bad "磁盘可用仅 ${DISK_MB}MB，不够放镜像与备份（建议 5GB 以上）"
  fi
fi

# ---------------------------------------------------------------- 3. docker
section 3/9 "Docker 与 Compose"
if ! command -v docker >/dev/null 2>&1; then
  c_bad "未安装 docker（请先安装 Docker Engine 24+）"
  DOCKER_OK=0
else
  DOCKER_OK=1
  DOCKER_V="$(docker version --format '{{.Server.Version}}' 2>/dev/null || true)"
  if [ -z "$DOCKER_V" ]; then
    c_bad "docker 已安装但守护进程不可用（当前用户没权限？试 sudo 或加入 docker 组）"
  else
    c_ok "Docker Engine $DOCKER_V"
    if ver_ge "$DOCKER_V" "20.10.0"; then
      c_ok "Docker 版本满足 Compose v2 要求"
    else
      c_bad "Docker $DOCKER_V 过旧，需 20.10+（推荐 24+）"
    fi
  fi
  if docker compose version >/dev/null 2>&1; then
    COMPOSE_V="$(docker compose version --short 2>/dev/null | sed 's/^v//')"
    if ver_ge "$COMPOSE_V" "2.24.4"; then
      c_ok "Compose $COMPOSE_V（支持 !reset / !override）"
    else
      c_bad "Compose $COMPOSE_V 低于 2.24.4，生产覆盖层的 ports !reset 会解析失败，请升级"
    fi
  else
    c_bad "未安装 docker compose 插件（docker-compose v1 不支持本编排）"
  fi
fi

# ---------------------------------------------------------------- 4. 端口
section 4/9 "端口占用"
check_port() {
  local port="$1" label="$2"
  local CAN_CHECK=0 RAW="" HIT=""
  # 取「监听中的 socket」这件事在 Linux 与 Windows 上参数完全不同：
  #   Linux  : ss -ltn / netstat -ltnp
  #   Windows: netstat 只认 -a -n（给 -ltnp 会打印帮助然后 exit 0！）
  # 所以不能靠 `command -v netstat` 判断可用性，必须看输出里到底有没有 LISTEN 行，
  # 否则 Windows 下会稳定输出「空闲」这个假阳性，运维带着端口冲突上线才在 compose up 炸。
  if command -v ss >/dev/null 2>&1 && RAW="$(ss -ltn 2>/dev/null)" && printf '%s\n' "$RAW" | grep -qi 'LISTEN'; then
    CAN_CHECK=1
  elif command -v netstat >/dev/null 2>&1 && RAW="$(netstat -an 2>/dev/null)" && printf '%s\n' "$RAW" | grep -qi 'LISTEN'; then
    CAN_CHECK=1
  fi
  if [ "$CAN_CHECK" = "1" ]; then
    # 只看 LISTEN 行，再从各字段里找以 :port 结尾的那个（本地地址列位置随平台变）
    HIT="$(printf '%s\n' "$RAW" | grep -i 'LISTEN' | awk -v p=":$port" '{for(i=1;i<=NF;i++) if ($i ~ p"$") {print; exit}}')"
  fi
  if [ "$CAN_CHECK" = "0" ]; then
    # 查不了就如实说「没查」，绝不报「空闲」。
    c_warn "端口 $port（$label）无法检测：ss/netstat 不可用或输出无法解析（Linux 请装 iproute2；本机 Windows 演练可忽略）"
  elif [ -z "${HIT:-}" ]; then
    c_ok "端口 $port（$label）空闲"
  else
    # 已由本项目的容器占用是正常的（重复部署/重启场景）
    if [ "$DOCKER_OK" = "1" ] && docker ps --format '{{.Names}} {{.Ports}}' 2>/dev/null | grep -q "prismhub.*:$port"; then
      c_ok "端口 $port（$label）由 prismhub 容器占用（重复部署属正常）"
    elif [ "$ALLOW_LOCAL" = "1" ]; then
      c_warn "端口 $port（$label）已被占用：$HIT"
    else
      c_bad "端口 $port（$label）已被占用：$HIT（compose up 会 bind 失败，先停掉冲突服务）"
    fi
  fi
}
PORT_WEB="${PRISMHUB_PORT:-18088}"
check_port "$PORT_WEB" "web 入口"
check_port 443 "TLS 反代"
check_port 80 "HTTP / ACME"

# ---------------------------------------------------------------- 5. 网络与镜像源
section 5/9 "镜像源连通性"
if [ "$DOCKER_OK" = "1" ]; then
  # ghcr.io/v2/ 匿名访问返回 401 就说明网络可达（403/401 都是「到了」）
  if command -v curl >/dev/null 2>&1; then
    CODE="$(curl -s -o /dev/null -m 8 -w '%{http_code}' https://ghcr.io/v2/ 2>/dev/null || echo 000)"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -T 8 -O /dev/null https://ghcr.io/v2/ >/dev/null 2>&1
    CODE=$?
    [ "$CODE" = "0" ] && CODE=200 || CODE=000
  else
    CODE=000
  fi
  case "$CODE" in
    200 | 401 | 403) c_ok "可访问 ghcr.io（HTTP $CODE）" ;;
    000) c_bad "连不上 ghcr.io（检查网络/代理/防火墙出口）" ;;
    *) c_warn "ghcr.io 返回 HTTP $CODE，请确认是否能拉镜像" ;;
  esac
  # 私有包需要先登录
  if [ -f "$HOME/.docker/config.json" ] && grep -q 'ghcr.io' "$HOME/.docker/config.json" 2>/dev/null; then
    c_ok "已配置 ghcr.io 登录凭据"
  else
    c_warn "未见 ghcr.io 登录凭据；镜像若是私有包，需先 docker login ghcr.io（PAT 要 read:packages）"
  fi
fi

# ---------------------------------------------------------------- 6. 配置
section 6/9 "部署配置（deploy/.env）"
ENV_FILE="$DEPLOY_DIR/.env"
if [ ! -f "$ENV_FILE" ]; then
  # 本机演练（--allow-local）通常不建 .env：降为 WARN，免得演练被这一条顶成「不可部署」，
  # 真把告警训练成噪音。真实部署没有 .env 就是硬阻塞，必须 FAIL。
  if [ "$ALLOW_LOCAL" = "1" ]; then
    c_warn "缺少 $ENV_FILE（本机演练可忽略；真实部署前必须 cp .env.example .env 并填口令）"
  else
    c_bad "缺少 $ENV_FILE（首次部署必须提供管理员口令等配置；可从 .env.example 复制）"
  fi
else
  c_ok "找到 $ENV_FILE"
  # 只读取，不 source（避免执行任意内容）
  env_get() { grep -E "^[[:space:]]*$1[[:space:]]*=" "$ENV_FILE" 2>/dev/null | tail -1 | sed 's/^[^=]*=//' | sed 's/^["'\'']//; s/["'\'']$//'; }

  ADMIN_PASS="$(env_get PRISMHUB_ADMIN_PASSWORD)"
  if [ -z "$ADMIN_PASS" ]; then
    # 卷已存在时严格播种不会拦，但下面仍提醒一次
    if [ "$DOCKER_OK" = "1" ] && docker volume inspect prismhub_authdata >/dev/null 2>&1; then
      c_warn "未设置 PRISMHUB_ADMIN_PASSWORD（数据卷已存在，沿用卷内口令；确认你知道它）"
    else
      c_bad "未设置 PRISMHUB_ADMIN_PASSWORD，严格播种会拒绝启动（这是故意的 fail-fast）"
    fi
  elif [ "${#ADMIN_PASS}" -lt 8 ]; then
    c_bad "PRISMHUB_ADMIN_PASSWORD 只有 ${#ADMIN_PASS} 位，太短（建议 12 位以上）"
  elif [ "$ADMIN_PASS" = "admin123" ]; then
    c_bad "PRISMHUB_ADMIN_PASSWORD 仍是仓库默认值 admin123，等于后台对全网公开"
  else
    c_ok "PRISMHUB_ADMIN_PASSWORD 已设置（长度 ${#ADMIN_PASS}）"
  fi

  BIND_ADDR="$(env_get PRISMHUB_BIND_ADDR)"
  if [ -z "$BIND_ADDR" ] || [ "$BIND_ADDR" = "127.0.0.1" ]; then
    if command -v nginx >/dev/null 2>&1; then
      c_ok "web 绑回环（${BIND_ADDR:-127.0.0.1}），由宿主机 nginx 做 TLS 反代"
    else
      c_warn "web 绑回环且未检测到宿主机 nginx：对外将无法访问，需自行配 TLS 反代或隧道"
    fi
  elif [ "$BIND_ADDR" = "0.0.0.0" ]; then
    c_warn "PRISMHUB_BIND_ADDR=0.0.0.0：口令与令牌会明文过公网，只能当临时手段"
  else
    c_ok "web 绑定 $BIND_ADDR"
  fi

  REG_OPEN="$(env_get PRISMHUB_REGISTER_OPEN)"
  if [ "$REG_OPEN" = "0" ]; then
    c_ok "自助注册已关闭（账号由运营后台「账号管理」开通）"
  elif [ -z "$REG_OPEN" ] || [ "$REG_OPEN" = "1" ]; then
    c_warn "自助注册开放中（PRISMHUB_REGISTER_OPEN=${REG_OPEN:-默认1}），配合 MAX_ACCOUNTS 与来源限流使用"
  fi

  MAX_ACC="$(env_get PRISMHUB_MAX_ACCOUNTS)"
  if [ -n "$MAX_ACC" ] && [ "$MAX_ACC" -le 0 ] 2>/dev/null; then
    c_warn "PRISMHUB_MAX_ACCOUNTS<=0 表示不限制账号数，被脚本刷号会拖慢授权中心"
  fi

  CORS="$(env_get PRISMHUB_CORS_ORIGINS)"
  if echo "$CORS" | grep -q '\*'; then
    c_warn "PRISMHUB_CORS_ORIGINS 含 '*'，源码会主动忽略该值；请填具体来源或用空（同源）"
  fi
fi

# 编排可解析性（最有力的单项检查：能过 config，说明 !reset/!override 与变量都正常）
if [ "$DOCKER_OK" = "1" ] && [ -f "$DEPLOY_DIR/docker-compose.yml" ]; then
  if (cd "$DEPLOY_DIR" && docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q >/dev/null 2>&1); then
    c_ok "生产编排可解析（docker compose config -q 通过）"
  else
    ERR="$(cd "$DEPLOY_DIR" && docker compose -f docker-compose.yml -f docker-compose.prod.yml config 2>&1 | head -3 | tr '\n' ' ')"
    c_bad "生产编排解析失败：$ERR"
  fi
fi

# ---------------------------------------------------------------- 7. 域名与证书
section 7/9 "域名与 TLS"
# 从示例配置里猜域名：只取真正生效的 server_name 行（行首非 #），
# 否则会匹配到注释里「两处 server_name + 证书路径」这种说明文字，把 "+" 当成域名。
guess_domain() {
  local f="$DEPLOY_DIR/nginx-tls.conf.example"
  [ -r "$f" ] || return 0
  grep -vE '^[[:space:]]*#' "$f" 2>/dev/null \
    | grep -oE 'server_name[[:space:]]+[^;]+' \
    | head -1 | awk '{print $2}'
}
DOMAIN="${PRISMHUB_DOMAIN:-$(guess_domain)}"
# 示例占位域名不算配置：默认给个提示让人自己填，免得拿 example.com 去签证书。
case "${DOMAIN:-}" in
  *example.com | *example.org | *your-domain* | "+" | "-") DOMAIN="" ;;
esac
if [ -z "${DOMAIN:-}" ] || [ "$DOMAIN" = "_" ]; then
  c_warn "未指定域名（PRISMHUB_DOMAIN 未设置，示例配置里也只有占位域名）；纯 IP + HTTP 上线不建议用于含后台的系统"
else
  c_info "域名：$DOMAIN"
  # 只取 IPv4（A 记录）：证书签发与反代走的是 A 记录，AAAA 通不代表能签。
  # 关键坑：nslookup 输出的第一段 Address 是本地 DNS 服务器地址，不是解析结果；
  # 而且不同语言环境下字段名会本地化（英文 Name:/Address:、中文 名称:/Addresses:），
  # 按字段名匹配必然在中文系统上失配。所以这里按「空行分段」取应答段，只认 IPv4 字面量。
  ipv4_only() { grep -oE '([0-9]{1,3}\.){3}[0-9]{1,3}' | sed -n '1p'; }
  resolve_ipv4() {
    local d="$1" ip=""
    # 1) getent：glibc 解析，与系统一致，Linux 上首选
    if command -v getent >/dev/null 2>&1; then
      ip="$(getent ahostsv4 "$d" 2>/dev/null | awk 'NR==1{print $1}' | ipv4_only)"
      [ -z "$ip" ] && ip="$(getent hosts "$d" 2>/dev/null | awk '{print $1}' | ipv4_only)"
    fi
    # 2) dig：直接查 A 记录，输出干净
    if [ -z "$ip" ] && command -v dig >/dev/null 2>&1; then
      ip="$(dig +short A "$d" 2>/dev/null | ipv4_only)"
    fi
    # 3) python：走 libc 解析，输出与语言无关，最小化系统上也常备
    if [ -z "$ip" ] && command -v python3 >/dev/null 2>&1; then
      ip="$(python3 -c 'import socket,sys
try: print(socket.gethostbyname(sys.argv[1]))
except Exception: pass' "$d" 2>/dev/null | ipv4_only)"
    fi
    # 4) nslookup 兜底：丢掉第 1 段（DNS 服务器信息），只在应答段里取 IPv4
    if [ -z "$ip" ] && command -v nslookup >/dev/null 2>&1; then
      ip="$(nslookup -type=A "$d" 2>/dev/null \
        | awk 'BEGIN{RS="";ORS="\n"} NR>1{print}' | ipv4_only)"
    fi
    printf '%s' "$ip"
  }
  RESOLVED="$(resolve_ipv4 "$DOMAIN")"
  if [ -z "${RESOLVED:-}" ]; then
    c_bad "域名 $DOMAIN 无法解析（TLS 证书签发会失败，先配 DNS A 记录）"
  else
    c_info "解析到：$RESOLVED"
    PUBIP="$(curl -s -m 6 https://api.ipify.org 2>/dev/null || true)"
    if [ -n "${PUBIP:-}" ] && [ "$RESOLVED" != "$PUBIP" ]; then
      c_warn "域名解析 $RESOLVED 与本机公网出口 $PUBIP 不一致（用了 CDN/代理可忽略；否则证书校验会失败）"
    else
      c_ok "域名解析正常"
    fi
  fi
  CERT="/etc/letsencrypt/live/$DOMAIN/fullchain.pem"
  if [ -f "$CERT" ]; then
    END="$(openssl x509 -enddate -noout -in "$CERT" 2>/dev/null | cut -d= -f2)"
    if [ -n "${END:-}" ]; then
      END_TS="$(date -d "$END" +%s 2>/dev/null || echo 0)"
      DAYS=$(((END_TS - $(date +%s)) / 86400))
      if [ "$DAYS" -ge 15 ]; then
        c_ok "TLS 证书剩余 ${DAYS} 天（$CERT）"
      elif [ "$DAYS" -gt 0 ]; then
        c_warn "TLS 证书仅剩 ${DAYS} 天，尽快 renew"
      else
        c_bad "TLS 证书已过期（$CERT）"
      fi
    fi
  else
    c_warn "未找到 $CERT（若用其它证书路径或 CDN 终止 TLS，可忽略）"
  fi
fi

# ---------------------------------------------------------------- 8. 运维依赖
section 8/9 "运维依赖"
if command -v curl >/dev/null 2>&1; then
  c_ok "curl"
elif command -v wget >/dev/null 2>&1; then
  c_ok "wget（无 curl，deploy.sh 已兼容）"
else
  c_bad "既没有 curl 也没有 wget，deploy.sh 的健康检查无法执行"
fi
command -v tar >/dev/null 2>&1 && c_ok "tar（备份脚本需要）" || c_bad "缺少 tar，backup-authdata.sh 无法打包"
if command -v crontab >/dev/null 2>&1; then
  if crontab -l 2>/dev/null | grep -q 'backup-authdata'; then
    c_ok "已登记每日备份定时任务"
  else
    c_warn "未在 crontab 里发现 backup-authdata，数据只有单副本（建议 0 3 * * * 每日备份）"
  fi
else
  c_warn "无 crontab，需自行安排定时备份"
fi
# 时间偏移会让 token 有效期与审计时间错乱
if command -v curl >/dev/null 2>&1; then
  NET_DATE="$(curl -sI -m 6 https://www.cloudflare.com 2>/dev/null | awk -F': ' 'tolower($1)=="date"{print $2}' | tr -d '\r' | head -1)"
  if [ -n "${NET_DATE:-}" ]; then
    NET_TS="$(date -d "$NET_DATE" +%s 2>/dev/null || echo 0)"
    SKEW=$((NET_TS - $(date +%s)))
    [ "$SKEW" -lt 0 ] && SKEW=$((-SKEW))
    if [ "$SKEW" -le 120 ]; then
      c_ok "系统时间与网络时间偏差 ${SKEW}s"
    else
      c_warn "系统时间偏差 ${SKEW}s，会影响 token 有效期与审计时间，建议开 chrony/ntp"
    fi
  fi
fi

# ---------------------------------------------------------------- 9. 数据卷
section 9/9 "数据卷现状"
if [ "$DOCKER_OK" = "1" ] && docker volume inspect prismhub_authdata >/dev/null 2>&1; then
  c_ok "数据卷 prismhub_authdata 已存在（存量部署，账号与授权会保留）"
  BACKUP_DIR="$DEPLOY_DIR/backups"
  if [ -d "$BACKUP_DIR" ]; then
    LAST="$(ls -1t "$BACKUP_DIR"/prismhub-authdata-*.tar.gz 2>/dev/null | head -1 || true)"
    if [ -n "${LAST:-}" ]; then
      AGE_H=$((($(date +%s) - $(date -r "$LAST" +%s)) / 3600))
      if [ "$AGE_H" -le 48 ]; then
        c_ok "最近备份 $AGE_H 小时前（$(basename "$LAST")）"
      else
        c_warn "最近备份已是 $AGE_H 小时前，先跑一次 backup-authdata.sh 再升级"
      fi
    else
      c_warn "备份目录存在但没有归档文件"
    fi
  else
    c_warn "尚无 backup 目录：升级前请先 ./backup-authdata.sh 留一份"
  fi
else
  c_ok "数据卷尚不存在（全新部署，将按 .env 里的管理员口令播种）"
fi

# ---------------------------------------------------------------- 汇总
echo
echo "============================================================"
printf ' 通过 %d  警告 %d  失败 %d\n' "$PASS" "$WARN" "$FAIL"
if [ "$FAIL" -gt 0 ]; then
  echo "------------------------------------------------------------"
  echo " 必须修复："
  for m in "${FAIL_MSGS[@]}"; do echo "   - $m"; done
fi
if [ "$WARN" -gt 0 ]; then
  echo "------------------------------------------------------------"
  echo " 建议确认："
  for m in "${WARN_MSGS[@]}"; do echo "   - $m"; done
fi
echo "============================================================"
if [ "$FAIL" -gt 0 ]; then
  echo "结论：暂不可部署，请先修复上面的 FAIL 项。"
  exit 1
fi
echo "结论：可以部署。下一步："
echo "  cd $DEPLOY_DIR"
echo "  ../scripts/deploy.sh v1.0.0          # 拉 GHCR 镜像上线（或 ./deploy.sh --build 本地构建）"
echo "  python3 ../_accept/verify-production.py --base https://<你的域名> --admin-user admin"
exit 0
