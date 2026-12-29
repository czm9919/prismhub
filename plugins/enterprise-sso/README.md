# 企业 SSO（enterprise-sso）

PrismHub 商业插件示例之三：企业单点登录令牌校验与角色组映射。

## 定位

- **SKU 门控**：`prismhub.enterprise`（企业版）。
- **版本**：1.0.2。
- **运行时**：Go 独立进程（`runtime=go`），`entrypoint=enterprise-sso`。
- **权限**：`config_read`、`hook.request`、`storage_read`。

## 令牌格式（简化版 OIDC/SAML）

`payload.sig`，两段以 `.` 分隔：

- `payload`：`base64url(JSON)`，声明含 `uid`、`role`、`groups`、`exp`（Unix 秒）。
- `sig`：`base64url(HMAC-SHA256(payload, secret))`。

密钥默认 `prismhub-demo-sso-secret`，可用环境变量 `PRISM_SSO_SECRET` 覆盖。生产接入时应替换为真实 OIDC/SAML 验签逻辑，通信协议与 manifest 不变。

## 通信协议（逐行 JSON）

请求：

```json
{"op":"verify","token":"<payload>.<sig>"}
{"op":"groups"}
```

响应：

```json
{"op":"verify","valid":true,"user":{"id":"u-1001","role":"admin","groups":["custom","all-models",...]},"reason":"校验通过"}
{"op":"groups","groups":{"admin":["super-admin",...],"member":[...]},"reason":"角色组映射查询成功"}
```

- 校验覆盖：签名不匹配 → 拒绝；令牌过期 → 拒绝；格式错误 → 拒绝。
- `groups` op 返回角色到用户组的映射；`verify` 返回的 `groups` 为令牌自带组与角色映射组的并集（去重）。

## 本地运行

```bash
cd plugins/enterprise-sso
go build ./...
go test -count=1 ./...
echo '{"op":"groups"}' | go run .
PRISM_SSO_SECRET=my-secret go run .
```

## 法务边界

本插件仅通过公开 API（stdio/socket）与网关核心通信，**不 import 核心内部包**，也不与核心编译成同一个二进制。manifest 是核心识别与鉴权的唯一入口，签名与 SKU 门控由 `prism-pack` 与网关侧完成。
