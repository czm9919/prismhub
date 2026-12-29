#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""从运行中的授权中心取一份「真实下发」的插件包 + 签名 + 公钥，供 plugin-host 联调用。

为什么要这一步：plugin-host 的 TestLiveOfficialPlugin 要验证的是「授权中心签发的包
能被宿主验签、安装、拉起子进程并实际调用」，而单元测试里的包是测试自造的自签包，
证明不了生产链路。smoke-compose 已经走过这条下载链路，但它只断言状态码，不保留产物。

用法：
    python _accept/fetch-live-plugin.py <base> <admin_pw> <name> [version] [-o 输出目录]

退出码非 0 表示链路不成立（下载被拒 / SHA256 对不上 / 缺签名），不要拿这样的产物去
跑联调，否则失败原因是环境不是代码。
"""
import hashlib
import json
import os
import sys
import time
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:18088"
ADMIN_PW = sys.argv[2] if len(sys.argv) > 2 else ""
PLUGIN = sys.argv[3] if len(sys.argv) > 3 else "guard-audit"
VERSION = sys.argv[4] if len(sys.argv) > 4 and not sys.argv[4].startswith("-") else ""
OUT = "."
if "-o" in sys.argv:
    OUT = sys.argv[sys.argv.index("-o") + 1]

INSTALL, MACHINE = "fetch-inst-001", "fetch-mach-001"


def call(method, path, body=None, token=None, headers=None):
    hdrs = {"Content-Type": "application/json"}
    if token:
        hdrs["Authorization"] = "Bearer " + token
    if headers:
        hdrs.update(headers)
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()


def jl(raw):
    try:
        return json.loads(raw.decode("utf-8"))
    except Exception:
        return {}


def nonce():
    return "%d-%d" % (int(time.time() * 1000), os.getpid())


def dev_headers(tok):
    return {
        "Authorization": "Bearer " + tok,
        "X-Install-Id": INSTALL,
        "X-Machine-Id": MACHINE,
        "X-Timestamp": str(int(time.time())),
        "X-Nonce": nonce(),
    }


def die(msg):
    print("失败：" + msg, file=sys.stderr)
    sys.exit(1)


# 1) 管理员登录 -> 签发 pro 授权
code, raw = call("POST", "/api/auth/login", {"username": "admin", "password": ADMIN_PW})
tok = (jl(raw).get("data") or {}).get("token")
if code != 200 or not tok:
    die("管理员登录失败（%d）：%s" % (code, raw[:200]))
print("管理员登录 OK")

code, raw = call("POST", "/api/license/issue",
                 {"customer": "live-fetch@prismhub", "sku": "pro_bundle", "machine_id": "*"},
                 token=tok)
lic = jl(raw).get("data") or {}
if code != 200 or not lic.get("lic_id"):
    die("签发授权失败（%d）：%s" % (code, raw[:300]))
if not lic.get("payload") or not lic.get("signature"):
    die("签发结果缺 payload/signature，网关无法离线验签：%s" % json.dumps(lic, ensure_ascii=False)[:300])
print("已签发 %s" % lic["lic_id"])

# 2) 激活换设备令牌（清单/下载/签名都要求 device 鉴权）
code, raw = call("POST", "/api/license/activate",
                 {"lic_id": lic["lic_id"], "machine_id": MACHINE,
                  "install_id": INSTALL, "nonce": nonce(), "ts": int(time.time())})
act = jl(raw).get("data") or {}
device_tok = act.get("device_token", "")
if code != 200 or not device_tok:
    die("激活失败（%d）：%s" % (code, raw[:300]))
print("设备令牌已获取")

# 3) 从清单取该插件的下载地址与版本（版本必须现取，不能硬编码）
q = "/api/cloud/plugin/manifest?install_id=%s&name=%s" % (INSTALL, PLUGIN)
if VERSION:
    q += "&version=" + VERSION
code, raw = call("GET", q, headers=dev_headers(device_tok))
env = jl(raw)
items = ((env.get("payload") or {}).get("plugins") or []) if code == 200 else []
if not items:
    die("清单未下发 %s（%d）：%s" % (PLUGIN, code, json.dumps(env, ensure_ascii=False)[:300]))
rel = items[0]
print("清单下发 %s@%s（sku=%s，%d 字节）" % (rel.get("name"), rel.get("version"),
                                            rel.get("required_sku") or "-", rel.get("size") or 0))

# 4) 下载 zip，并按清单 SHA256 校验（对不上就别往下走）
url = rel.get("url") or ""
if not url:
    die("清单未给下载地址：%s" % json.dumps(rel, ensure_ascii=False)[:300])
sep = "&" if "?" in url else "?"
# 相对地址（清单里就是 "/api/cloud/plugin/download?..."）直接拼在 BASE 后；
# 不能在这里再动 BASE 前缀，否则会拼出 "http://x/api/..." 之外的畸形绝对地址。
url = (BASE + url if url.startswith("/") else url) + sep + "install_id=" + INSTALL
code, blob = call("GET", url.replace(BASE, ""), headers=dev_headers(device_tok))
if code != 200 or not blob:
    die("插件下载失败（%d）" % code)
got = hashlib.sha256(blob).hexdigest()
if got != rel.get("sha256"):
    die("SHA256 与清单不一致：清单 %s，实得 %s" % (rel.get("sha256"), got))

# 5) 取签名信封（宿主验签用）
code, raw = call("GET", "/api/cloud/plugin/signature?install_id=%s&name=%s&version=%s"
                 % (INSTALL, PLUGIN, rel.get("version")), headers=dev_headers(device_tok))
sig_env = jl(raw).get("data") or {}
sig = (sig_env.get("signature") or sig_env.get("sig") or rel.get("signature") or "")
if code != 200 or not sig:
    die("取签名失败（%d）：%s" % (code, raw[:300]))

# 6) 取公钥（离线验签只需公钥）
code, raw = call("GET", "/public-key")
pub = jl(raw)
pub_b64 = pub.get("public_key") or pub.get("pub") or (pub.get("data") or {}).get("public_key")
if code != 200 or not pub_b64:
    die("取公钥失败（%d）：%s" % (code, raw[:200]))

os.makedirs(OUT, exist_ok=True)
zip_path = os.path.join(OUT, "%s.zip" % PLUGIN)
with open(zip_path, "wb") as f:
    f.write(blob)
meta = {
    "name": rel.get("name"), "version": rel.get("version"),
    "signature": sig, "public_key": pub_b64, "kid": rel.get("kid") or sig_env.get("kid") or "k1",
    "sha256": got, "size": len(blob),
}
with open(os.path.join(OUT, "live-plugin.json"), "w", encoding="utf-8") as f:
    json.dump(meta, f, ensure_ascii=False, indent=2)

print("已落盘：%s（%d 字节，sha256=%s）" % (zip_path, len(blob), got[:16]))
print("元数据：%s/live-plugin.json" % OUT)
print("")
print("接下来跑真实进程联调：")
print("  cd plugin-host && PRISMHUB_LIVE_ZIP=%s \\" % os.path.abspath(zip_path))
print("    PRISMHUB_LIVE_SIG='%s' \\" % meta["signature"])
print("    PRISMHUB_LIVE_PUBKEY='%s' \\" % meta["public_key"])
print("    go test -run TestLiveOfficialPlugin -v -count=1")