# PrismHub 云-端联动协议文档索引

PrismHub（棱镜网关）· 标语：**一个请求，多条路径** · AI MODEL GATEWAY

本目录收录网关与云端之间的联动协议规范。所有文档面向实现，给出字段、路径、状态码与处置规则。

> PrismHub 本地网关核心**基于开源项目深度定制，AGPL 归属保留**，开源免费且可完全离线运行。云端能力全部可选：云端挂了，网关不能停。协议坚持「密钥不出本地、下行必验签、遥测默认关闭、远程须授权」的安全边界。

## 文档清单

| 文档 | 一句话摘要 |
|---|---|
| [CLOUD-BRIDGE.md](CLOUD-BRIDGE.md) | 云-端联动总规范：双向通道、心跳退避、断网降级、安全边界、API 清单、错误码与网关状态机。 |
| [LICENSE-FLOW.md](LICENSE-FLOW.md) | 授权激活详解：在线/离线激活步骤、状态机、宽限期、撤销同步、密钥轮换与设备解绑审批。 |
| [PLUGIN-DISTRIBUTION.md](PLUGIN-DISTRIBUTION.md) | 插件分发规范：zip + .sig 验签包、在线/离线双通道、SKU 门控、灰度与 A/B、依赖解析与回滚。 |
| [CONFIG-SYNC.md](CONFIG-SYNC.md) | 配置同步与漂移检测：规范化 JSON 指纹、端到端加密（云端只存密文）、五种漂移状态与回滚。 |
| [REMOTE-SESSION.md](REMOTE-SESSION.md) | 远程会话规范：一次性授权码、用户确认、只读权限、可中断、会话过期与全程审计。 |
| [TELEMETRY.md](TELEMETRY.md) | 可选遥测：默认关闭、用户主动开启、字段白名单、渠道健康众包聚合与隐私保护。 |

外部依赖规范：[License v1 规范](../license/LICENSE-v1.md) · [插件 manifest v2 示例](../plugin-sdk/manifest.example.json) · [SDK 结构体](../plugin-sdk/sdk.go) · [授权中心 store](../authorization-center/store.go)。

## 建议阅读顺序

1. **CLOUD-BRIDGE.md** — 先掌握统一通信约定（鉴权、签名信封、错误码、心跳、状态机），其余文档都依赖它。
2. **LICENSE-FLOW.md** — 理解授权如何决定能力放行，结合 [License v1](../license/LICENSE-v1.md)。
3. **PLUGIN-DISTRIBUTION.md** — 商业插件如何签名、门控、灰度与回滚，结合 [manifest v2](../plugin-sdk/manifest.example.json)。
4. **CONFIG-SYNC.md** — 配置的加密同步与本地手改漂移处置。
5. **REMOTE-SESSION.md** — 高敏感的远程排障通道，明确了授权与禁止事项。
6. **TELEMETRY.md** — 可选遥测的隐私边界与聚合思路。

## 与三层产品的关系

| 产品层 | 消费哪些协议 | 说明 |
|---|---|---|
| 官网公开层 | `GET /v1/prices` 等公开 API | 展示、获客、文档、市场、定价，无需鉴权 |
| 账户控制台 | LICENSE / CONFIG / PLUGIN / REMOTE / TELEMETRY 的 user 接口 | 用户自助管理 License、节点、插件、配置、用量、告警与遥测开关 |
| 授权中心后台 | 全套 admin 接口 + 审计 | 签发/撤销 License、SKU 与支付、插件发布与灰度、审计追溯 |
| 本地网关 | CLOUD-BRIDGE 全部 device 接口 | 心跳、用量、拉取授权/配置/插件/策略，核心离线自治 |

所有层共享同一套底层 Cloud API（`/v1`），云端只承载可选增值能力，网关核心始终可离线自治运行。
