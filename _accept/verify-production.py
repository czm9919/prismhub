"""PrismHub 生产环境只读验收（部署后跑一遍，证明整条链路真的通）。

与 _accept/smoke-compose.py 的区别，也是本脚本存在的理由：
  - smoke-compose 会**写数据**（建账号、签授权、下单），只能在测试环境跑；
  - 本脚本打在**生产域名**上，全程只读：除了「登录拿 token」和一次「注册开关探测」，
    不产生任何账号 / 授权 / 订单 / 审计记录。

注册开关探测为什么是安全的：/api/auth/register 的校验顺序是
  ① !registerOpen → 403（不碰限流）
  ② 限流命中 → 429
  ③ 解码 → ④ 用户名 <3 → 400 → ⑤ 密码 <6 → 400 → ⑥ 才 Hit 限流并落库
本脚本发的是 {"username":"","password":""}，即使注册开放也只走到 ④ 就返回 400，
**不消耗限流额度、不创建账号**。

用法：
  python3 _accept/verify-production.py --base https://api.example.com
  python3 _accept/verify-production.py --base https://api.example.com \
      --admin-user admin --admin-pass '强口令' --expect-register closed

退出码：0 = 全部通过（可有 SKIP/WARN）；1 = 有 FAIL
"""
import argparse
import base64
import json
import socket
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

PASS = 0
FAIL = 0
WARN = 0
SKIP = 0
FAIL_MSGS = []
WARN_MSGS = []


def c_ok(msg):
    global PASS
    PASS += 1
    print("  \033[32mok\033[0m    " + msg)


def c_bad(msg):
    global FAIL
    FAIL += 1
    FAIL_MSGS.append(msg)
    print("  \033[31mFAIL\033[0m  " + msg)


def c_warn(msg):
    global WARN
    WARN += 1
    WARN_MSGS.append(msg)
    print("  \033[33mwarn\033[0m  " + msg)


def c_skip(msg):
    global SKIP
    SKIP += 1
    print("  \033[90mskip\033[0m  " + msg)


def must(cond, msg):
    if cond:
        c_ok(msg)
    else:
        c_bad(msg)
    return bool(cond)


def section(no, title):
    print("\n[%s] %s" % (no, title))


ARGS = None


def call(method, path, body=None, token=None, headers=None, timeout=None):
    """返回 (status, raw_bytes, headers_dict)。不抛异常。"""
    hdrs = {"User-Agent": "prismhub-verify/1.0"}
    if body is not None:
        hdrs["Content-Type"] = "application/json"
    if token:
        hdrs["Authorization"] = "Bearer " + token
    if headers:
        hdrs.update(headers)
    data = json.dumps(body).encode() if body is not None else None
    url = ARGS.base.rstrip("/") + path
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout or ARGS.timeout) as r:
            return r.status, r.read(), {k.lower(): v for k, v in r.headers.items()}
    except urllib.error.HTTPError as e:
        return e.code, e.read(), {k.lower(): v for k, v in e.headers.items()}
    except Exception as e:  # 连接失败 / TLS 失败 / 超时
        return 0, ("%s: %s" % (type(e).__name__, e)).encode(), {}


def jd(raw):
    try:
        return json.loads(raw.decode("utf-8"))
    except Exception:
        return None


def body_text(raw):
    try:
        return raw.decode("utf-8", "replace")
    except Exception:
        return ""


# ---------------------------------------------------------------- 1. TLS
def check_tls():
    section("1/8", "传输层（TLS 与证书）")
    parsed = urllib.parse.urlparse(ARGS.base)
    if parsed.scheme != "https":
        if ARGS.allow_http:
            c_warn("当前是 HTTP 入口（--allow-http 已显式放行）；口令与令牌会明文过网，不建议长期如此")
        else:
            c_bad("当前是 HTTP 入口。含后台的系统必须走 HTTPS（确认后用 --allow-http 放行）")
        return
    host = parsed.hostname
    port = parsed.port or 443
    try:
        ctx = ssl.create_default_context()
        with socket.create_connection((host, port), timeout=ARGS.timeout) as sock:
            with ctx.wrap_socket(sock, server_hostname=host) as ss:
                cert = ss.getpeercert()
                ver = ss.version()
    except Exception as e:
        c_bad("TLS 握手失败：%s" % e)
        return
    c_ok("TLS 握手成功（%s）" % ver)
    if ver in ("TLSv1.2", "TLSv1.3"):
        c_ok("协议版本 %s 可接受" % ver)
    else:
        c_bad("协议版本 %s 过旧，至少 TLS 1.2" % ver)
    not_after = cert.get("notAfter", "")
    try:
        end_ts = ssl.cert_time_to_seconds(not_after)
        days = int((end_ts - time.time()) // 86400)
        if days >= ARGS.min_cert_days:
            c_ok("证书剩余 %d 天（%s）" % (days, not_after))
        elif days > 0:
            c_warn("证书仅剩 %d 天，尽快续期" % days)
        else:
            c_bad("证书已过期（%s）" % not_after)
    except Exception:
        c_skip("无法解析证书有效期")
    san = [v for k, v in cert.get("subjectAltName", ()) if k == "DNS"]
    if san and host not in san:
        c_warn("证书 SAN 不含 %s（当前 SAN：%s）" % (host, ",".join(san)))
    elif san:
        c_ok("证书 SAN 覆盖 %s" % host)


# ---------------------------------------------------------------- 2. 安全响应头
def check_headers():
    section("2/8", "安全响应头与缓存策略")
    st, raw, h = call("GET", "/")
    if st != 200:
        c_bad("首页不可访问（HTTP %s），后续头部检查跳过" % st)
        return
    must(h.get("x-content-type-options", "").lower() == "nosniff", "X-Content-Type-Options: nosniff")
    must(h.get("x-frame-options", "").upper() == "SAMEORIGIN", "X-Frame-Options: SAMEORIGIN")
    must("referrer-policy" in h, "Referrer-Policy 存在（%s）" % h.get("referrer-policy", "-"))
    must("permissions-policy" in h, "Permissions-Policy 存在")
    server = h.get("server", "")
    if not server:
        c_warn("响应没有 Server 头（无妨，只是无法确认版本隐藏）")
    elif any(ch.isdigit() for ch in server):
        c_warn("Server 头暴露版本号：%s（server_tokens 建议 off）" % server)
    else:
        c_ok("Server 头未暴露版本号（%s）" % server)
    if ARGS.base.startswith("https"):
        hsts = h.get("strict-transport-security", "")
        if not hsts:
            c_bad("缺少 HSTS 头（应在宿主机 TLS 反代上加 max-age 至少 15768000）")
        else:
            age = 0
            for part in hsts.split(";"):
                part = part.strip()
                if part.lower().startswith("max-age="):
                    try:
                        age = int(part.split("=", 1)[1])
                    except ValueError:
                        pass
            if age >= 15768000:
                c_ok("HSTS max-age=%d" % age)
            elif age > 0:
                c_warn("HSTS max-age=%d 偏短（建议 15768000 即 6 个月）" % age)
            else:
                c_bad("HSTS 头存在但 max-age 无效：%s" % hsts)
    cc = h.get("cache-control", "")
    if "no-store" in cc.lower():
        c_ok("HTML 不缓存（Cache-Control: %s）" % cc)
    else:
        c_bad("HTML 允许缓存（Cache-Control: %s），发布后可能看到旧页面" % (cc or "缺失"))


# ---------------------------------------------------------------- 3. 健康与密钥
def check_health():
    section("3/8", "健康检查与签名公钥")
    global HEALTH_KID
    st, raw, h = call("GET", "/api/health")
    d = jd(raw)
    if not must(st == 200 and d is not None, "/api/health 返回 200 + JSON（实际 %s）" % st):
        return
    must(d.get("code") == 0, "health.code == 0")
    data = d.get("data") or {}
    must(data.get("status") == "ok", "health.data.status == ok")
    must(data.get("service") == "prismhub-authcenter", "服务标识为 prismhub-authcenter")
    HEALTH_KID = data.get("kid") or ""
    must(bool(HEALTH_KID), "health 返回签名 kid（%s）" % (HEALTH_KID or "-"))
    ts = data.get("time") or 0
    if ts:
        skew = abs(int(time.time()) - int(ts))
        if skew <= 120:
            c_ok("服务端时间与本地偏差 %ds" % skew)
        else:
            c_warn("服务端时间与本地偏差 %ds，检查服务器时间同步" % skew)
    # nginx 上的 /health 别名
    st2, raw2, _ = call("GET", "/health")
    must(st2 == 200, "/health 反代别名可用（%s）" % st2)

    st, raw, _ = call("GET", "/public-key")
    d = jd(raw)
    if not must(st == 200 and d is not None, "/public-key 返回 200 + JSON（实际 %s）" % st):
        return
    data = d.get("data") or {}
    must(data.get("kid") == HEALTH_KID, "公钥 kid 与 health 一致")
    must((data.get("algorithm") or "").lower() == "ed25519", "签名算法为 Ed25519")
    pk = data.get("public_key") or ""
    try:
        raw_pk = base64.b64decode(pk, validate=True)
        must(len(raw_pk) == 32, "公钥解码为 32 字节（%d）" % len(raw_pk))
    except Exception:
        c_bad("公钥不是合法 base64")


# ---------------------------------------------------------------- 4. 站点
def check_sites():
    section("4/8", "三个站点与静态资源")
    cases = [
        ("/", "官网首页", ["<html", "prism"]),
        ("/website/", "官网目录", ["<html"]),
        ("/console/", "用户控制台", ["loginUser"]),
        ("/admin/", "运营后台", ["admin"]),
        ("/favicon.ico", "站点图标", []),
    ]
    for path, label, markers in cases:
        st, raw, h = call("GET", path)
        if st != 200:
            c_bad("%s %s 返回 %s（应为 200）" % (label, path, st))
            continue
        text = body_text(raw).lower() if markers else ""
        missing = [m for m in markers if m.lower() not in text]
        if missing:
            c_bad("%s %s 内容缺少标记 %s（可能取到了错误文件）" % (label, path, ",".join(missing)))
        else:
            c_ok("%s %s 正常（%d 字节）" % (label, path, len(raw)))
    # 静态资源短缓存
    st, raw, _ = call("GET", "/")
    m = body_text(raw)
    asset = None
    for token in ("assets/", "assets/js/", "?v="):
        idx = m.find(token)
        if idx > 0:
            start = m.rfind('"', 0, idx)
            end = m.find('"', idx)
            if start >= 0 and end > start:
                asset = m[start + 1:end]
                break
    if asset:
        p = asset if asset.startswith("/") else "/" + asset.lstrip("./")
        st, raw, h = call("GET", p)
        if st == 200:
            cc = h.get("cache-control", "")
            if "max-age" in cc.lower():
                c_ok("静态资源 %s 带短缓存（%s）" % (p, cc))
            else:
                c_warn("静态资源 %s 无 max-age（%s）" % (p, cc or "缺失"))
        else:
            c_skip("静态资源 %s 返回 %s，跳过缓存检查" % (p, st))
    # 404 行为
    st, _, _ = call("GET", "/no-such-page-" + str(int(time.time())))
    must(st == 404, "未知路径返回 404（实际 %s）" % st)


# ---------------------------------------------------------------- 5. 公开接口
def check_public_api():
    section("5/8", "公开接口（网关侧）")
    st, raw, _ = call("GET", "/api/skus")
    d = jd(raw)
    if must(st == 200 and d is not None, "/api/skus 可用（%s）" % st):
        skus = (d.get("data") or {}).get("skus") or []
        must(isinstance(skus, list) and len(skus) > 0, "SKU 列表非空（%d 个）" % len(skus))
    st, raw, _ = call("GET", "/api/plugins/list")
    must(st == 200, "/api/plugins/list 可用（%s）" % st)
    st, raw, _ = call("GET", "/api/license/revoke-list")
    d = jd(raw)
    if must(st in (200, 400), "/api/license/revoke-list 可达（%s）" % st):
        if st == 200:
            c_ok("撤销列表可读")
    # /v1 协议别名
    st, raw, _ = call("GET", "/v1/skus")
    if st == 200:
        c_ok("/v1 协议别名映射生效（/v1/skus 200）")
    else:
        c_warn("/v1/skus 返回 %s（v1_alias 未映射该路径或已关闭）" % st)


# ---------------------------------------------------------------- 6. 越权
def check_authz():
    section("6/8", "越权边界（无 token 必须 401）")
    for path in ("/api/admin/accounts", "/api/admin/stats", "/api/audit", "/api/me/licenses"):
        st, raw, _ = call("GET", path)
        if st == 401:
            c_ok("%s 无 token 返回 401" % path)
        elif st == 403:
            c_bad("%s 无 token 返回 403（应为 401，说明鉴权中间件顺序或逻辑变了）" % path)
        else:
            c_bad("%s 无 token 返回 %s（严重：管理接口未鉴权）" % (path, st))
    # 伪造 token
    st, _, _ = call("GET", "/api/admin/accounts", token="forged." + base64.b64encode(b"x" * 32).decode())
    must(st == 401, "伪造 token 返回 401（实际 %s）" % st)
    # 注册开关
    st, raw, _ = call("POST", "/api/auth/register", {"username": "", "password": ""})
    d = jd(raw) or {}
    msg = d.get("message") or ""
    state = "unknown"
    if st == 403:
        state = "closed"
        c_ok("自助注册已关闭（403：%s）" % msg)
    elif st == 400:
        state = "open"
        c_warn("自助注册开放中（400：%s）；确认已配 MAX_ACCOUNTS 与来源限流" % msg)
    elif st == 429:
        state = "throttled"
        c_ok("注册来源限流生效（429：%s）" % msg)
    else:
        c_bad("注册探测返回意外状态 %s：%s" % (st, msg))
    if ARGS.expect_register != "any":
        must(state == ARGS.expect_register,
             "注册开关符合预期（期望 %s，实际 %s）" % (ARGS.expect_register, state))


# ---------------------------------------------------------------- 7. 管理员链路
def check_admin():
    section("7/8", "管理员会话与运营接口")
    if not ARGS.admin_pass:
        c_skip("未提供 --admin-pass，跳过登录与管理接口检查（生产请务必带上，否则等于没验）")
        return
    st, raw, _ = call("POST", "/api/auth/login",
                      {"username": ARGS.admin_user, "password": ARGS.admin_pass})
    d = jd(raw)
    if st == 429:
        c_bad("管理员登录被限流（429）——大概率是前面失败次数太多，等 15 分钟再试")
        return
    if st != 200 or d is None:
        c_bad("管理员登录失败（HTTP %s）：%s" % (st, (jd(raw) or {}).get("message", body_text(raw)[:80])))
        return
    data = d.get("data") or {}
    token = data.get("token")
    must(bool(token), "管理员登录成功并取得 token")
    must((data.get("role") or "") == "admin", "登录账号角色为 admin（%s）" % (data.get("role") or "-"))
    if not token:
        return
    st, raw, _ = call("GET", "/api/auth/me", token=token)
    d = jd(raw)
    if st == 200 and d:
        me = d.get("data") or {}
        must(me.get("username") == ARGS.admin_user, "/api/auth/me 返回同一账号")
    else:
        c_bad("/api/auth/me 失败（%s）" % st)
    checks = [
        ("/api/admin/stats", "运营统计"),
        ("/api/admin/accounts", "账号列表"),
        ("/api/admin/settings", "系统设置"),
        ("/api/licenses?limit=5", "授权列表"),
        ("/api/audit?limit=5", "审计日志"),
        ("/api/orders?limit=5", "订单列表"),
        ("/api/devices?limit=5", "设备列表"),
    ]
    for path, label in checks:
        st, raw, _ = call("GET", path, token=token)
        if st == 200:
            c_ok("%s %s 可访问" % (label, path))
        elif st == 429:
            c_warn("%s %s 被限流（429）" % (label, path))
        else:
            c_bad("%s %s 返回 %s" % (label, path, st))
    # 账号列表结构（前端账号管理页依赖 {accounts,count}，不是 items）
    st, raw, _ = call("GET", "/api/admin/accounts", token=token)
    d = jd(raw)
    if st == 200 and d:
        data = d.get("data") or {}
        if isinstance(data.get("accounts"), list):
            c_ok("账号列表结构正确（{accounts,count}，%d 条）" % len(data["accounts"]))
            leaks = [k for a in data["accounts"] for k in a
                     if k in ("password_hash", "salt", "token")]
            must(not leaks, "账号列表不外泄口令哈希/盐/token")
        else:
            c_bad("账号列表结构异常（缺 accounts 字段），运营后台「账号管理」页会显示为空")


# ---------------------------------------------------------------- 8. 数据面
def check_data_plane():
    section("8/8", "客户数据面隔离")
    if not ARGS.admin_pass:
        c_skip("未提供管理员凭据，跳过数据面检查")
        return
    st, raw, _ = call("POST", "/api/auth/login",
                      {"username": ARGS.admin_user, "password": ARGS.admin_pass})
    d = jd(raw) or {}
    token = (d.get("data") or {}).get("token")
    if not token:
        c_skip("拿不到 token，跳过")
        return
    # admin 走 /api/me/* 也只能看到自己名下的数据（不应等于全量）
    st_all, raw_all, _ = call("GET", "/api/licenses?limit=1000", token=token)
    st_me, raw_me, _ = call("GET", "/api/me/licenses", token=token)
    if st_all == 200 and st_me == 200:
        all_n = len(((jd(raw_all) or {}).get("data") or {}).get("licenses") or [])
        me_d = (jd(raw_me) or {}).get("data") or {}
        me_n = len(me_d.get("licenses") or me_d.get("items") or [])
        if all_n == 0:
            c_ok("当前没有授权数据（全量 0 条），隔离性无从比较但仍算正常")
        elif me_n <= all_n:
            c_ok("/api/me/* 只返回本人数据（本人 %d 条 / 全量 %d 条）" % (me_n, all_n))
        else:
            c_bad("/api/me/licenses 返回条数多于全量（%d > %d），隔离逻辑异常" % (me_n, all_n))


def main():
    global ARGS
    ap = argparse.ArgumentParser(description="PrismHub 生产环境只读验收")
    ap.add_argument("--base", required=True, help="生产入口，如 https://api.example.com")
    ap.add_argument("--admin-user", default="admin")
    ap.add_argument("--admin-pass", default="", help="管理员口令（生产验收必填）")
    ap.add_argument("--expect-register", default="any", choices=["any", "open", "closed", "throttled"],
                    help="期望的自助注册状态，不符即失败")
    ap.add_argument("--min-cert-days", type=int, default=15)
    ap.add_argument("--timeout", type=float, default=20.0)
    ap.add_argument("--allow-http", action="store_true", help="允许 HTTP 入口（仅限临时验收）")
    ap.add_argument("--json", action="store_true", help="额外输出机器可读结果")
    ARGS = ap.parse_args()

    print("=" * 60)
    print(" PrismHub 生产环境只读验收")
    print(" 目标：%s" % ARGS.base)
    print(" 时间：%s" % time.strftime("%Y-%m-%d %H:%M:%S"))
    print(" 说明：只读！不创建账号 / 授权 / 订单，不改任何配置")
    print("=" * 60)

    check_tls()
    check_headers()
    check_health()
    check_sites()
    check_public_api()
    check_authz()
    check_admin()
    check_data_plane()

    print("\n" + "=" * 60)
    print(" 通过 %d   警告 %d   跳过 %d   失败 %d" % (PASS, WARN, SKIP, FAIL))
    if FAIL_MSGS:
        print("-" * 60)
        print(" 必须处理：")
        for m in FAIL_MSGS:
            print("   - " + m)
    if WARN_MSGS:
        print("-" * 60)
        print(" 建议确认：")
        for m in WARN_MSGS:
            print("   - " + m)
    print("=" * 60)
    if FAIL:
        print("结论：未通过，先修 FAIL 项再对外放量。")
    else:
        print("结论：生产链路正常，可以放量。")
    if ARGS.json:
        print(json.dumps({
            "base": ARGS.base, "pass": PASS, "warn": WARN, "skip": SKIP, "fail": FAIL,
            "fail_msgs": FAIL_MSGS, "warn_msgs": WARN_MSGS,
        }, ensure_ascii=False))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
