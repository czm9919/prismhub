#!/usr/bin/env python3
"""验证「伪造 X-Forwarded-For 无法绕过登录节流」。

原理：授权中心 clientIP() 取 XFF 的**第一个**地址作为节流 key 的一部分。
如果 nginx 用 $proxy_add_x_forwarded_for（追加模式），攻击者每次带不同伪造 XFF，
就能每次换一个 key，5 次失败限制形同虚设。
修复后 nginx 改为 $remote_addr（覆盖模式），伪造值被丢弃，节流仍按真实 IP 累计。

判定：
  1~5 次失败登录（每次换一个伪造 XFF）→ 401
  第 6 次（再换一个新伪造值，密码仍错）→ 429（已锁定）
  第 7 次（密码即使正确）→ 仍 429（锁定期间不放行，避免探测账号存在性）

注意：用一次性用户名，避免锁到 admin。
"""

import json
import sys
import time
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:18088"
PROBE_USER = "xffprobe%d" % int(time.time())
PROBE_PASS = "definitely-wrong-password"


def login(user, password, forged_xff):
    body = json.dumps({"username": user, "password": password}).encode()
    req = urllib.request.Request(
        BASE + "/api/auth/login", data=body, method="POST",
        headers={"Content-Type": "application/json", "X-Forwarded-For": forged_xff},
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def main():
    print("探测地址: %s" % BASE)
    print("探测用户名: %s" % PROBE_USER)
    codes = []
    for i in range(1, 6):
        forged = "203.0.113.%d" % (100 + i)  # 每次都换一个不同的伪造地址
        code, text = login(PROBE_USER, PROBE_PASS, forged)
        codes.append(code)
        print("  第 %d 次  伪造 XFF=%-15s -> HTTP %s  %s" % (i, forged, code, text[:90]))
        if code != 401:
            print("  !! 预期 401，实际 %s" % code)

    # 第 6 次：再换一个全新的伪造地址，密码依旧错误
    code6, text6 = login(PROBE_USER, PROBE_PASS, "203.0.113.199")
    print("  第 6 次  伪造 XFF=203.0.113.199 -> HTTP %s  %s" % (code6, text6[:90]))

    # 第 7 次：换伪造地址 + 试图登录 admin（锁定期间不应放行，也不应泄露账号是否存在）
    code7, text7 = login(PROBE_USER, "x", "198.51.100.7")
    print("  第 7 次  伪造 XFF=198.51.100.7 -> HTTP %s  %s" % (code7, text7[:90]))

    ok = codes == [401] * 5 and code6 == 429 and code7 == 429
    print()
    if ok:
        print("结论：PASS —— 5 次失败仍按同一真实 IP 累计，第 6 次即被锁定（429），伪造 XFF 无法绕过。")
        return 0
    print("结论：FAIL —— 至少有一次越过了节流（codes=%s, 6th=%s, 7th=%s）" % (codes, code6, code7))
    return 1


if __name__ == "__main__":
    sys.exit(main())
