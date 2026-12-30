#!/usr/bin/env python3
"""验证「开放注册接口的来源限流真的生效」。

背景：/api/auth/register 不需要鉴权，每次调用都要跑一遍 PBKDF2（10 万次迭代）并整体
重写 authcenter.json，且重名检查是线性扫描。完全不限流时，脚本可以在几分钟内把账号表
刷到几千条，把授权中心拖慢（自我 DoS）。修复后按「来源 IP」限流：10 分钟 10 次，
超限锁定 10 分钟。

判定（必须穿 nginx 访问，即默认的 http://127.0.0.1:18088，不要直连容器内网）：
  1~10 次注册（每次都带不同的伪造 XFF）→ 200，说明伪造 XFF 不能自行分裂配额
  第 11 次（换新伪造 XFF + 新用户名）→ 429，且提示含「频繁」
  第 12 次（再换一个伪造 XFF）→ 仍 429（锁定期间不放行）

注意：本探针会在数据文件里留下 10 个以 _probe_reg_ 开头的测试账号。
      它们没有任何授权，可保留（用于验证限流）或按需清理。
"""

import json
import sys
import time
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:18088"
STAMP = int(time.time())
PREFIX = "_probe_reg_%d_" % STAMP
LIMIT = 10  # 必须与 authorization-center/rate_guard.go 的 registerLimit 保持一致
PASSWORD = "probe-secret-123"


def register(username, forged_xff):
    body = json.dumps({"username": username, "password": PASSWORD}).encode()
    req = urllib.request.Request(
        BASE + "/api/auth/register", data=body, method="POST",
        headers={"Content-Type": "application/json", "X-Forwarded-For": forged_xff},
    )
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def main():
    print("探测地址: %s" % BASE)
    print("用户名前缀: %s（本次会创建 %d 个测试账号）" % (PREFIX, LIMIT))
    codes = []
    for i in range(1, LIMIT + 1):
        forged = "203.0.113.%d" % (20 + i)  # 每次都换一个不同的伪造来源
        code, text = register("%s%d" % (PREFIX, i), forged)
        codes.append(code)
        print("  第 %2d 次  伪造 XFF=%-15s -> HTTP %s  %s" % (i, forged, code, text[:90]))

    code_overflow, text_overflow = register("%soverflow" % PREFIX, "203.0.113.200")
    print("  第 %2d 次  伪造 XFF=203.0.113.200 -> HTTP %s  %s"
          % (LIMIT + 1, code_overflow, text_overflow[:120]))

    code_again, text_again = register("%sagain" % PREFIX, "198.51.100.9")
    print("  第 %2d 次  伪造 XFF=198.51.100.9 -> HTTP %s  %s"
          % (LIMIT + 2, code_again, text_again[:120]))

    all_ok = codes == [200] * LIMIT
    if not all_ok:
        print("  !! 前 %d 次应全部 200，实际 %s" % (LIMIT, codes))
    hint_ok = "频繁" in text_overflow
    ok = all_ok and code_overflow == 429 and code_again == 429 and hint_ok

    print()
    if ok:
        print("结论：PASS —— 注册按来源限流生效（%d 次后 429，锁定期间持续拒绝），"
              "伪造 XFF 无法绕过。" % LIMIT)
        print("      本次遗留测试账号：%s1 .. %s%d" % (PREFIX, PREFIX, LIMIT))
        return 0
    print("结论：FAIL —— 限流未按预期生效（codes=%s, overflow=%s, again=%s, hint=%s）"
          % (codes, code_overflow, code_again, hint_ok))
    return 1


if __name__ == "__main__":
    sys.exit(main())
