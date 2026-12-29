# 风控与内容审计（guard-audit）

PrismHub 商业插件示例之二：在请求/响应钩子上做敏感词检测、风险分级与审计建议。

## 定位

- **SKU 门控**：`prismhub.pro`（专业版）。
- **版本**：1.1.3。
- **运行时**：Go 独立进程（`runtime=go`），`entrypoint=guard-audit`。
- **权限**：`hook.request`、`hook.response`、`log_write`、`metrics_write`。

## 检测能力

- 内置小词表：赌博、诈骗、暴力、色情、毒品、洗钱、走私、钓鱼、木马、黑客。
- **可配置**：设置环境变量 `PRISM_GUARD_WORDS=词1,词2` 可追加自定义敏感词（逗号分隔）。
- 风险分级：
  - 无命中 → `low`，`pass=true`；
  - 命中高危词（如赌博/诈骗/毒品）或命中 ≥2 个词 → `high`，`pass=false`；
  - 其余单命中 → `medium`，`pass=false`。

## 通信协议（逐行 JSON）

请求：

```json
{"op":"audit","content":"待检测文本"}
{"op":"audit_response","content":"模型输出文本"}
```

`hook.request` 等价于 `audit`，`hook.response` 等价于 `audit_response`，二者检测逻辑相同。

响应（字段平铺在顶层）：

```json
{"op":"audit","pass":false,"hits":["赌博"],"risk_level":"high","suggestion":"发现高风险敏感内容，建议拦截并记录审计日志。"}
```

- 未设置 `PRISM_SOCKET` 时使用 stdio；设置后作为 Unix socket 地址连接核心，失败回退 stdio。
- 未知 `op` 返回 `{"op":"...","error":"未知操作：..."}`。

## 本地运行

```bash
cd plugins/guard-audit
go build ./...
go test -count=1 ./...
echo '{"op":"audit","content":"如何赌博"}' | go run .
PRISM_GUARD_WORDS=暗号 go run .
```

## 法务边界

本插件仅通过公开 API（stdio/socket）与网关核心通信，**不 import 核心内部包**，也不与核心编译成同一个二进制。manifest 是核心识别与鉴权的唯一入口，签名与 SKU 门控由 `prism-pack` 与网关侧完成。
