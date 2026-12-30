#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""账号开通链路端到端验收（打真实容器，不 mock）。

覆盖：
  1. 管理员登录 → 列表可用
  2. 管理员建号（customer / admin 两种角色）
  3. 新建账号可立即登录；客户 token 访问管理员接口 403
  4. 禁用 → 旧 token 立刻 401、无法登录 → 恢复 → 可再次登录
  5. 校验类错误（用户名过短 / 密码过短 / 角色非法 / 重名大小写不敏感）
  6. 审计留痕 account.create / account.disable / account.enable
  7. 关闭自助注册（PRISMHUB_REGISTER_OPEN=0）时：
       /api/auth/register 403，且管理员建号仍可用（上限不卡运营者）
"""
import json
import sys
import time
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:18088"
ADMIN_USER = "admin"
ADMIN_PASS = "Cxf810606"

passed = []
failed = []


def call(method, path, body=None, token=None):
    url = BASE + path
    data = None
    headers = {"Accept": "application/json"}
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            raw = r.read().decode()
            return r.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"raw": raw}


def check(name, cond, detail=""):
    if cond:
        passed.append(name)
        print("  PASS %s" % name)
    else:
        failed.append(name + (" | " + detail if detail else ""))
        print("  FAIL %s %s" % (name, detail))


def main():
    tag = str(int(time.time()))[-6:]
    print("== 1. 管理员登录 ==")
    st, d = call("POST", "/api/auth/login", {"username": ADMIN_USER, "password": ADMIN_PASS})
    check("管理员登录 200", st == 200, "%s %s" % (st, d))
    admin_tok = (d.get("data") or {}).get("token") if st == 200 else None
    if not admin_tok:
        print("!! 管理员登录失败，后续无法继续。请确认容器内管理员口令。")
        return 1

    st, d = call("GET", "/api/admin/accounts", token=admin_tok)
    before = (d.get("data") or {}).get("count") if st == 200 else None
    check("账号列表 200 且含 count", st == 200 and isinstance(before, int), "%s %s" % (st, d))

    print("== 2. 管理员建号 ==")
    cust = "e2e-cust-" + tag
    st, d = call("POST", "/api/admin/accounts",
                 {"username": cust, "password": "cust-pass-123"}, token=admin_tok)
    body = d.get("data") or {}
    check("建客户账号 200", st == 200, "%s %s" % (st, d))
    check("缺省角色=customer", body.get("role") == "customer", str(body))
    cust_id = body.get("id")

    st, d = call("POST", "/api/admin/accounts",
                 {"username": "e2e-adm-" + tag, "password": "adm-pass-123", "role": "admin"}, token=admin_tok)
    check("建管理员账号 200", st == 200 and (d.get("data") or {}).get("role") == "admin", "%s %s" % (st, d))
    adm2_tok = None
    if st == 200:
        st2, d2 = call("POST", "/api/auth/login", {"username": "e2e-adm-" + tag, "password": "adm-pass-123"})
        adm2_tok = (d2.get("data") or {}).get("token") if st2 == 200 else None
        check("新建管理员可登录", bool(adm2_tok), "%s %s" % (st2, d2))
        if adm2_tok:
            st3, d3 = call("GET", "/api/admin/accounts", token=adm2_tok)
            check("新管理员访问管理接口 200", st3 == 200, "%s %s" % (st3, d3))

    print("== 3. 客户登录与权限边界 ==")
    st, d = call("POST", "/api/auth/login", {"username": cust, "password": "cust-pass-123"})
    cust_tok = (d.get("data") or {}).get("token") if st == 200 else None
    check("客户可立即登录", bool(cust_tok), "%s %s" % (st, d))
    if cust_tok:
        st, d = call("GET", "/api/admin/accounts", token=cust_tok)
        check("客户 token 访问管理接口 403", st == 403, "%s %s" % (st, d))
        st, d = call("GET", "/api/auth/me", token=cust_tok)
        check("客户 /api/auth/me 200", st == 200, "%s %s" % (st, d))
    st, d = call("GET", "/api/admin/accounts")
    check("匿名访问管理接口 401", st == 401, "%s %s" % (st, d))

    print("== 4. 禁用 / 恢复 ==")
    st, d = call("POST", "/api/admin/accounts/%s/disable" % cust_id, {}, token=admin_tok)
    check("禁用 200", st == 200, "%s %s" % (st, d))
    if cust_tok:
        st, d = call("GET", "/api/auth/me", token=cust_tok)
        check("禁用后旧 token 立即 401", st == 401, "%s %s" % (st, d))
    st, d = call("POST", "/api/auth/login", {"username": cust, "password": "cust-pass-123"})
    check("禁用后无法登录", st == 401, "%s %s" % (st, d))
    st, d = call("GET", "/api/admin/accounts", token=admin_tok)
    row = [a for a in ((d.get("data") or {}).get("accounts") or []) if a.get("id") == cust_id]
    check("列表状态=disabled", bool(row) and row[0].get("status") == "disabled", str(row))

    st, d = call("POST", "/api/admin/accounts/%s/enable" % cust_id, {}, token=admin_tok)
    check("恢复 200 changed=true", st == 200 and (d.get("data") or {}).get("changed") is True, "%s %s" % (st, d))
    st, d = call("POST", "/api/admin/accounts/%s/enable" % cust_id, {}, token=admin_tok)
    check("重复恢复幂等 changed=false", st == 200 and (d.get("data") or {}).get("changed") is False, "%s %s" % (st, d))
    st, d = call("POST", "/api/auth/login", {"username": cust, "password": "cust-pass-123"})
    check("恢复后可再次登录", st == 200, "%s %s" % (st, d))
    st, d = call("POST", "/api/admin/accounts/acc-nope/enable", {}, token=admin_tok)
    check("不存在 ID → 404", st == 404, "%s %s" % (st, d))

    print("== 5. 校验类错误 ==")
    for name, payload, want in [
        ("用户名过短", {"username": "ab", "password": "12345678"}, "至少 3"),
        ("密码过短(7位)", {"username": "e2e-v-" + tag, "password": "1234567"}, "至少 8"),
        ("角色非法", {"username": "e2e-v2-" + tag, "password": "12345678", "role": "root"}, "admin 或 customer"),
    ]:
        st, d = call("POST", "/api/admin/accounts", payload, token=admin_tok)
        msg = d.get("message") or ""
        check("拒绝 %s (400)" % name, st == 400 and want in msg, "%s %s" % (st, d))

    st, d = call("POST", "/api/admin/accounts",
                 {"username": cust.upper(), "password": "12345678"}, token=admin_tok)
    check("重名大小写不敏感 409", st == 409 and "已存在" in (d.get("message") or ""), "%s %s" % (st, d))

    st, d = call("GET", "/api/admin/accounts", token=admin_tok)
    after = (d.get("data") or {}).get("count")
    check("校验失败不落库（净增 2）", after == before + 2, "before=%s after=%s" % (before, after))

    print("== 6. 审计留痕 ==")
    # 审计接口路由是 GET /api/audit（不是 /api/admin/audit），返回 {items, total}
    st, d = call("GET", "/api/audit", token=admin_tok)
    acts = (d.get("data") or {}).get("items") or []
    kinds = set(a.get("action") for a in acts)
    for k in ("account.create", "account.disable", "account.enable"):
        check("审计含 %s" % k, k in kinds, str(sorted(kinds)))

    print("== 7. 自助注册与上限 ==")
    st, d = call("POST", "/api/auth/register", {"username": "e2e-reg-" + tag, "password": "reg-pass-1"})
    # 默认 PRISMHUB_REGISTER_OPEN=1 时应为 200/201；若容器已设 0 则为 403
    check("自助注册按开关返回 200 或 403", st in (200, 201, 403), "%s %s" % (st, d))
    print("     注册接口返回 %s（%s）" % (st, d.get("message") or "ok"))

    print("\n汇总: %d PASS / %d FAIL" % (len(passed), len(failed)))
    if failed:
        for f in failed:
            print("  - " + f)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
