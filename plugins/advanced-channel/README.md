# 高级渠道适配器（advanced-channel）

PrismHub 商业插件示例之一：把三类「高级渠道」统一成一套模型调用入口。

## 定位

- **SKU 门控**：`prismhub.pro`（专业版）。
- **版本**：1.2.0。
- **运行时**：Go 独立进程（`runtime=go`），`entrypoint=advanced-channel`。
- **权限**：`http_outbound`、`config_read`、`model_invoke`。

## 模拟的三类渠道

| ID | 名称 | 协议 | 说明 |
| --- | --- | --- | --- |
| `private-deploy` | 私有部署 | OpenAI 兼容 / 内网 | 客户自建 GPU 集群，数据不出内网 |
| `rare-upstream` | 冷门上游 | 自定义 HTTP | 小众模型供应商，按量计费 |
| `custom-protocol` | 自定义协议 | gRPC / 私有帧 | 经插件内适配层转译的私有协议渠道 |

真实接入时，只需替换 `allChannels()` 与 `selectChannel()` 的实现，不改通信协议与 manifest。

## 通信协议（逐行 JSON）

输入（每行一条）：

```json
{"op":"list_channels"}
{"op":"invoke","model":"private-llama-3"}
```

输出（每行一条）：

```json
{"op":"list_channels","channels":[...]}
{"op":"invoke","model":"private-llama-3","channel":{...},"invoked":true,"message":"..."}
```

- 未设置环境变量 `PRISM_SOCKET` 时使用 **stdio**；设置后作为 Unix socket 地址连接核心，连接失败回退 stdio。
- 未知 `op` 返回 `{"op":"...","error":"未知操作：..."}`。
- 空行被忽略；非法 JSON 返回解析错误而不中断进程。

## 本地运行

```bash
cd plugins/advanced-channel
go build ./...
go test -count=1 ./...
echo '{"op":"list_channels"}' | go run .
```

## 法务边界

本插件仅通过公开 API（stdio/socket）与网关核心通信，**不 import 核心内部包**，也不与核心编译成同一个二进制。manifest 是核心识别与鉴权的唯一入口，签名与 SKU 门控由 `prism-pack` 与网关侧完成。
