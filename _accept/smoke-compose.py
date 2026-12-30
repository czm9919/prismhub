"""容器化部署端到端验收：只打真实 HTTP，断言失败即非零退出。

口径与 _smoke/smoke.py 完全一致（该脚本已在本机进程上验证 47/47 全绿）：
  - /api/admin/skus 返回 {skus,total}
  - /api/license/issue 用 {customer, sku, machine_id}，SKU 码为 pro_bundle / enterprise
  - 设备令牌来自 /api/cloud/device/token，需 nonce + ts
  - requireDevice 四头：Authorization / X-Install-Id / X-Machine-Id / X-Timestamp / X-Nonce
  - 插件清单返回 {sig, kid, payload:{plugins}} 签名信封
  - 下载 URL 需拼 install_id

本脚本的目标不是重复冒烟，而是证明「同一套代码在 docker compose 编排 + nginx 反代
+ 镜像内插件播种」的环境下行为一致，特别是两处越权门控。
"""
import hashlib
import json
import sys
import time
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:18088"
ADMIN_PASS = sys.argv[2] if len(sys.argv) > 2 else "Cxf810606"

ok_count = 0
fail_count = 0


def ok(msg):
    global ok_count
    ok_count += 1
    print("  ok   " + msg)


def bad(msg):
    global fail_count
    fail_count += 1
    print("  FAIL " + msg)


def must(cond, msg):
    ok(msg) if cond else bad(msg)
    return cond


_nonce_seq = [0]


def nonce():
    _nonce_seq[0] += 1
    return "e2e-%d-%d-%d" % (int(time.time() * 1000), _nonce_seq[0], id(_nonce_seq) % 9973)


def call(method, path, body=None, token=None, headers=None):
    """返回 (status, raw_bytes, headers)。不抛异常，非 2xx 也照常返回。"""
    hdrs = {"Content-Type": "application/json"}
    if token:
        hdrs["Authorization"] = "Bearer " + token
    if headers:
        hdrs.update(headers)
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, r.read(), dict(r.headers)
    except urllib.error.HTTPError as e:
        return e.code, e.read(), dict(e.headers)


def jl(raw):
    try:
        return json.loads(raw.decode("utf-8"))
    except Exception:
        return {}


def data_of(resp):
    return jl(resp[1]).get("data") or {}


def dev_headers(tok, install, machine, ts=None):
    return {
        "Authorization": "Bearer " + tok,
        "X-Install-Id": install,
        "X-Machine-Id": machine,
        "X-Timestamp": str(ts if ts is not None else int(time.time())),
        "X-Nonce": nonce(),
    }


print("== 1. 站点与反代（真实用户入口 18088）==")
for path in ("/", "/website/index.html", "/website/pricing.html", "/website/product.html",
             "/console/index.html", "/admin/index.html", "/health", "/api/health",
             "/public-key", "/assets/css/style.css"):
    code, raw, _ = call("GET", path)
    must(code == 200 and len(raw) > 0, "%s -> %d, %d 字节" % (path, code, len(raw)))

print("== 2. /v1 别名层与安全头 ==")
# 协议约定：/v1/health 是 POST + device 鉴权（docs/CLOUD-BRIDGE.md:208 表中「鉴权」列为 device）。
# 因此无设备凭证时 401 才是正确行为；公开健康探针走 /health 与 /api/health（已在第 1 组验证 200）。
code, raw, _ = call("GET", "/v1/health")
must(code == 401, "/v1/health 无设备凭证按协议拒绝 -> %d（期望 401，device 鉴权）" % code)
# 未映射的 /v1 路径必须给 40401 统一响应，不能伪装成已支持接口。
code, raw, _ = call("GET", "/v1/__not_mapped__")
must(code == 404, "/v1 未映射路径统一 404 -> %d" % code)
_, _, hdr = call("GET", "/")
must((hdr.get("X-Content-Type-Options") or "") == "nosniff", "响应头含 X-Content-Type-Options: nosniff")
must((hdr.get("X-Frame-Options") or "") == "SAMEORIGIN", "响应头含 X-Frame-Options: SAMEORIGIN")

print("== 3. 管理员登录 / SKU 目录 / 插件上架 ==")
code, raw, _ = call("POST", "/api/auth/login", {"username": "admin", "password": ADMIN_PASS})
adm = data_of((code, raw, {}))
admin_tok = adm.get("token", "")
must(code == 200 and adm.get("role") == "admin", "管理员登录成功（role=%s）" % adm.get("role"))

code, raw, _ = call("GET", "/api/admin/skus", token=admin_tok)
sk = data_of((code, raw, {}))
codes = [s.get("code") for s in (sk.get("skus") or [])]
must(code == 200 and "pro_bundle" in codes and "enterprise" in codes,
     "SKU 目录 %d 个，含 pro_bundle/enterprise" % len(codes))

code, raw, _ = call("GET", "/api/admin/plugins", token=admin_tok)
items = data_of((code, raw, {})).get("items") or []
must(code == 200 and len(items) >= 3, "镜像内随包插件已上架 %d 个" % len(items))
for p in items:
    must(bool(p.get("sha256")) and bool(p.get("signature")),
         "插件 %s@%s 已就地签发（sku=%s）" % (p.get("name"), p.get("version"), p.get("required_sku")))

print("== 4. 签发 pro 授权并换取设备令牌 ==")
suffix = str(int(time.time()))[-6:]
code, raw, _ = call("POST", "/api/auth/register",
                    {"username": "e2epro" + suffix, "password": "E2ePass12345"})
must(code in (200, 201), "注册测试账号 e2epro%s -> %d" % (suffix, code))

code, raw, _ = call("POST", "/api/license/issue",
                    {"customer": "e2epro" + suffix, "sku": "pro_bundle", "machine_id": "*"},
                    token=admin_tok)
lic = data_of((code, raw, {}))
must(code == 200 and lic.get("lic_id") and lic.get("payload") and lic.get("signature"),
     "签发 pro_bundle 授权（lic=%s，含 payload+signature）" % lic.get("lic_id"))

INSTALL, MACHINE = "e2e-inst-001", "e2e-mach-001"
code, raw, _ = call("POST", "/api/license/activate",
                    {"lic_id": lic.get("lic_id"), "machine_id": MACHINE,
                     "install_id": INSTALL, "nonce": nonce(), "ts": int(time.time())})
act = data_of((code, raw, {}))
device_tok = act.get("device_token", "")
must(code == 200 and act.get("active") is True and bool(device_tok), "激活授权并换取设备令牌")

code, raw, _ = call("POST", "/api/cloud/device/token",
                    {"lic_id": lic.get("lic_id"), "machine_id": MACHINE,
                     "install_id": INSTALL, "nonce": nonce(), "ts": int(time.time())})
d2 = data_of((code, raw, {}))
device_tok = d2.get("device_token") or device_tok
must(code == 200 and bool(d2.get("expires_at")), "专用令牌接口轮换成功（含 expires_at）")

code, raw, _ = call("POST", "/api/cloud/heartbeat",
                    {"install_id": INSTALL, "machine_id": MACHINE,
                     "core_version": "1.0.0", "state": "online"},
                    headers=dev_headers(device_tok, INSTALL, MACHINE))
hb = data_of((code, raw, {}))
must(code == 200 and bool(hb.get("server_time")), "设备心跳（四头齐备）通过")

# /v1 别名层正向验证：同一套设备凭证走 /v1 协议路径必须与 /api 等价（证明重写真的生效，
# 而非「401 = 全部拒掉」的假通过）。
code, raw, _ = call("POST", "/v1/health",
                    {"install_id": INSTALL, "machine_id": MACHINE, "channel": "e2e",
                     "success_rate": 1.0, "sample_count": 1},
                    headers=dev_headers(device_tok, INSTALL, MACHINE))
must(code == 200 and jl(raw).get("success") is True, "/v1/health 携设备凭证走别名层 -> %d" % code)
# /v1 别名必须要求设备凭证：去掉 Authorization 后应被拒，证明不是无条件放行。
code, raw, _ = call("POST", "/v1/health",
                    {"install_id": INSTALL, "machine_id": MACHINE, "channel": "e2e",
                     "success_rate": 1.0, "sample_count": 1})
must(code in (401, 403), "/v1/health 无凭证被拒 -> %d（期望 401/403）" % code)

# 缺 X-Nonce 必须 409，证明空气里真在验，不是无脑放行
h = dev_headers(device_tok, INSTALL, MACHINE)
h.pop("X-Nonce")
code, raw, _ = call("POST", "/api/cloud/heartbeat",
                    {"install_id": INSTALL, "machine_id": MACHINE}, headers=h)
must(code == 409, "缺 X-Nonce 心跳被拒 -> %d（期望 409）" % code)

print("== 5. 插件下发 + 两处越权门控（本轮修复重点）==")
h = dev_headers(device_tok, INSTALL, MACHINE)
code, raw, _ = call("GET", "/api/cloud/plugin/manifest?install_id=%s&core_version=1.0.0&sku=pro_bundle"
                    % INSTALL, headers=h)
env = jl(raw)
names = {x["name"] for x in (env.get("payload") or {}).get("plugins") or []}
must(code == 200 and env.get("sig") and {"advanced-channel", "enterprise-sso"} <= names,
     "清单返回签名信封，含全部随包插件（%d 个）" % len(names))

# 越权①：pro 档设备自报 enterprise 索取企业档插件 -> 403
code, raw, _ = call("GET", "/api/cloud/plugin/manifest?install_id=%s&name=enterprise-sso&sku=prismhub.enterprise"
                    % INSTALL, headers=dev_headers(device_tok, INSTALL, MACHINE))
must(code == 403, "pro 档设备自报 enterprise 索取企业档插件被拒 -> %d（期望 403）" % code)

# 越权②：直连下载企业档插件 -> 403
code, raw, _ = call("GET", "/api/cloud/plugin/download?install_id=%s&name=enterprise-sso&os=linux&arch=amd64"
                    % INSTALL, headers=dev_headers(device_tok, INSTALL, MACHINE))
must(code == 403, "直连下载企业档插件被拒 -> %d（期望 403）" % code)

# 正例：pro 档插件可下载，且 SHA256 与清单一致
h = dev_headers(device_tok, INSTALL, MACHINE)
code, raw, _ = call("GET", "/api/cloud/plugin/manifest?install_id=%s&name=advanced-channel" % INSTALL,
                    headers=h)
rel = ((jl(raw).get("payload") or {}).get("plugins") or [{}])[0]
if rel.get("url"):
    url = rel["url"] + ("&" if "?" in rel["url"] else "?") + "install_id=" + INSTALL
    code, blob, bh = call("GET", url, headers=dev_headers(device_tok, INSTALL, MACHINE))
    got = hashlib.sha256(blob).hexdigest() if code == 200 else ""
    must(code == 200 and got == rel.get("sha256") and len(blob) == rel.get("size"),
         "pro 档插件下载成功，SHA256 与清单一致（%d 字节）" % len(blob))
else:
    bad("清单未返回 advanced-channel 下载地址：%s" % json.dumps(rel, ensure_ascii=False)[:200])

print("== 6. 远程会话（scope 与协议文档一致 + 最小权限收窄）==")
# 文档 docs/REMOTE-SESSION.md §4 规定四个只读 scope；云端早期只认 read_log/diagnose，
# 与网关侧 AllowedScopes（log_read/diagnostics_run）命名不一致，联调必挂。
code, raw, _ = call("POST", "/api/cloud/remote/session",
                    {"scope": "log_read", "requested_by": "e2e"}, token=admin_tok)
sess = data_of((code, raw, {}))
must(code == 200 and sess.get("code") and sess.get("scope") == "log_read",
     "规范 scope log_read 建会话（授权码 %s）" % sess.get("code"))

code, raw, _ = call("POST", "/api/cloud/remote/session",
                    {"scope": "diagnose", "requested_by": "e2e"}, token=admin_tok)
must(code == 200 and data_of((code, raw, {})).get("scope") == "diagnostics_run",
     "旧别名 diagnose 归一化为 diagnostics_run")

for badScope in ("write_config", "install_plugin", "read_secret", "shell_exec"):
    code, raw, _ = call("POST", "/api/cloud/remote/session",
                        {"scope": badScope, "requested_by": "e2e"}, token=admin_tok)
    must(code == 400, "越权 scope %s 被拒 -> %d（期望 400）" % (badScope, code))

# 用户凭授权码确认后会话才 active；未确认前不可用。
rcode = sess.get("code")
code, raw, _ = call("GET", "/api/cloud/remote/session/" + str(rcode))
must(code == 200 and data_of((code, raw, {})).get("status") == "pending",
     "未确认前会话状态为 pending")
code, raw, _ = call("POST", "/api/cloud/remote/confirm", {"code": rcode})
must(code == 200 and data_of((code, raw, {})).get("status") == "active",
     "用户凭码确认后会话转 active")
code, raw, _ = call("POST", "/api/cloud/remote/revoke",
                    {"code": rcode, "reason": "e2e 收尾"}, token=admin_tok)
must(code == 200 and data_of((code, raw, {})).get("status") == "revoked",
     "中断后会话立即 revoked")

print("== 7. 撤销授权后立即失效 ==")
code, raw, _ = call("POST", "/api/admin/licenses/revoke",
                    {"lic_id": lic.get("lic_id"), "reason": "e2e container"}, token=admin_tok)
must(code == 200, "管理员撤销授权 -> %d" % code)
code, raw, _ = call("POST", "/api/cloud/heartbeat",
                    {"install_id": INSTALL, "machine_id": MACHINE},
                    headers=dev_headers(device_tok, INSTALL, MACHINE))
must(code in (401, 403), "撤销后设备令牌失效 -> %d（期望 401/403）" % code)

print("== 8. 账号管理链路（关闭自助注册后的唯一开户通路）==")
# 这一组守的是运营前提：把 PRISMHUB_REGISTER_OPEN 关掉后，运营者仍必须能开通客户账号。
# 因此断言「管理员建号可用 / 上限不卡管理员 / 禁用即刻踢掉旧会话 / 恢复可再用 / 审计留痕」。
acc_suffix = str(int(time.time()))[-6:]
new_user = "acc" + acc_suffix

code, raw, _ = call("GET", "/api/admin/accounts", token=admin_tok)
acct_before = data_of((code, raw, {})).get("count")
must(code == 200 and isinstance(acct_before, int), "账号列表可用（当前 %s 个）" % acct_before)

code, raw, _ = call("POST", "/api/admin/accounts",
                    {"username": new_user, "password": "AccPass12345"}, token=admin_tok)
created = data_of((code, raw, {}))
must(code == 200 and created.get("role") == "customer", "管理员开通客户账号 %s -> %d" % (new_user, code))

code, raw, _ = call("POST", "/api/auth/login", {"username": new_user, "password": "AccPass12345"})
cust_tok = data_of((code, raw, {})).get("token", "")
must(code == 200 and bool(cust_tok), "新开账号可立即登录")

code, raw, _ = call("GET", "/api/admin/accounts", token=cust_tok)
must(code == 403, "客户 token 访问管理接口被拒 -> %d（期望 403）" % code)

# 校验边界：口令下限 8 位（比自助注册的 6 位更严）、角色只能 admin/customer。
code, raw, _ = call("POST", "/api/admin/accounts",
                    {"username": "accshort" + acc_suffix, "password": "1234567"}, token=admin_tok)
must(code == 400 and "至少 8" in (jl(raw).get("message") or ""),
     "管理员建号口令 7 位被拒 -> %d" % code)
code, raw, _ = call("POST", "/api/admin/accounts",
                    {"username": new_user.upper(), "password": "AccPass12345"}, token=admin_tok)
must(code == 409, "重名大小写不敏感被拒 -> %d（期望 409）" % code)

# 禁用 → 旧 token 立刻 401（authenticate 每次请求校验 status/token_version，无需黑名单）
code, raw, _ = call("POST", "/api/admin/accounts/%s/disable" % created.get("id"), {}, token=admin_tok)
must(code == 200, "禁用账号 -> %d" % code)
code, raw, _ = call("GET", "/api/auth/me", token=cust_tok)
must(code == 401, "禁用后旧 token 立即失效 -> %d（期望 401）" % code)
code, raw, _ = call("POST", "/api/auth/login", {"username": new_user, "password": "AccPass12345"})
must(code == 401, "禁用后无法登录 -> %d（期望 401）" % code)

# 恢复必须成对存在：只有禁用没有恢复 = 误禁一个客户就只能改数据文件。
code, raw, _ = call("POST", "/api/admin/accounts/%s/enable" % created.get("id"), {}, token=admin_tok)
must(code == 200 and data_of((code, raw, {})).get("changed") is True, "恢复账号 -> %d" % code)
code, raw, _ = call("POST", "/api/admin/accounts/%s/enable" % created.get("id"), {}, token=admin_tok)
must(code == 200 and data_of((code, raw, {})).get("changed") is False, "重复恢复幂等（changed=false）")
code, raw, _ = call("POST", "/api/auth/login", {"username": new_user, "password": "AccPass12345"})
must(code == 200, "恢复后可重新登录 -> %d" % code)

# 审计留痕三件套：出问题要能查出是谁开的号、谁禁的。
code, raw, _ = call("GET", "/api/audit", token=admin_tok)
acts = set(a.get("action") for a in (data_of((code, raw, {})).get("items") or []))
for kind in ("account.create", "account.disable", "account.enable"):
    must(kind in acts, "审计含 %s" % kind)

print("")
print("通过 %d 项，失败 %d 项" % (ok_count, fail_count))
if fail_count:
    print("容器化部署验收未通过")
    sys.exit(1)
print("容器化部署验收全绿：compose 编排 + nginx 反代 + 镜像内插件播种 + 越权门控 全部成立。")