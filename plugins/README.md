# PrismHub 商业插件示例（plugins/）

> **2026-12-26 更新（生产跨平台包）**：三个插件已升级为 **advanced-channel 1.2.1 / guard-audit 1.1.4 / enterprise-sso 1.0.3**，
> `manifest.json` 的 `entrypoint` 统一改为 `bin/<name>`；目录改为 `bin/<name>`（Linux amd64 ELF）与 `bin/<name>.exe`（Windows amd64），
> 由 `plugin-host` 按平台自动选择。新版本已发布到授权中心（稳定通道），旧版 1.2.0 / 1.1.3 / 1.0.2 仍保留可回滚。
> 下文版本号与根目录 `.exe` 路径为历史记录，以本说明与各插件 `manifest.json` 为准。


本目录包含三个**可运行的商业插件示例**。它们是独立项目示例，不关联任何外部项目。

## 一、插件索引与 SKU 门控

| 目录 | 名称 | 版本 | SKU 门控 | 权限 | 能力 |
| --- | --- | --- | --- | --- | --- |
| `advanced-channel/` | 高级渠道适配器 | 1.2.0 | `prismhub.pro` | `http_outbound`, `config_read`, `model_invoke` | 私有部署 / 冷门上游 / 自定义协议三类渠道的列表与选择调用 |
| `guard-audit/` | 风控与内容审计 | 1.1.3 | `prismhub.pro` | `hook.request`, `hook.response`, `log_write`, `metrics_write` | 请求/响应敏感词检测、风险分级与审计建议，词表可配置 |
| `enterprise-sso/` | 企业 SSO | 1.0.2 | `prismhub.enterprise` | `config_read`, `hook.request`, `storage_read` | HMAC 令牌校验（OIDC/SAML 简化版）与角色组映射 |

- 三个插件的 `required_sku` 均非空，属于商业插件，核心需命中对应 SKU 才允许加载。
- 每个插件都遵循 manifest v2：必填 `name`/`version`/`entrypoint`/`runtime`，权限取自白名单，依赖为空。
- 通信协议统一为**逐行 JSON**：未设置 `PRISM_SOCKET` 走 stdio，设置后作为 Unix socket 地址连接核心（连接失败回退 stdio）。

## 二、目录结构

```
plugins/
├── README.md                    # 本文件
├── advanced-channel/
│   ├── manifest.json
│   ├── go.mod                   # module github.com/prismhub/plugins/advanced-channel, go 1.22
│   ├── main.go                  # 独立进程入口 + 请求处理
│   ├── main_test.go             # 请求处理单测
│   ├── README.md                # 中文说明
│   └── advanced-channel.exe     # go build ./... 产物（可运行）
├── guard-audit/                 # 同上（guard-audit.exe）
└── enterprise-sso/              # 同上（enterprise-sso.exe）
```

所有插件仅用 Go 标准库，零外部依赖；所有 `.go` 文件已 `gofmt` 格式化。

## 三、本地构建与测试

```bash
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugins/advanced-channel && go build ./... && go test -count=1 ./...
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugins/guard-audit      && go build ./... && go test -count=1 ./...
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugins/enterprise-sso   && go build ./... && go test -count=1 ./...
```

运行示例（stdio）：

```bash
echo '{"op":"list_channels"}'                  | plugins/advanced-channel/advanced-channel.exe
echo '{"op":"audit","content":"如何赌博"}'       | plugins/guard-audit/guard-audit.exe
echo '{"op":"groups"}'                         | plugins/enterprise-sso/enterprise-sso.exe
```

## 四、用 prism-pack 打包签名（确切命令）

在 `D:/workbuddy/2026-10-12-19-15-15/prismhub` 目录下执行：

```bash
# 1) 构建打包工具
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugin-tools
go build -o /tmp/prism-pack .
cd D:/workbuddy/2026-10-12-19-15-15/prismhub

# 2) 生成 Ed25519 签名密钥对（kid=k1）
/tmp/prism-pack keygen -kid k1 -priv /tmp/k.pri -pub /tmp/k.pub

# 3) 打包三个插件（每个产出 .zip + .zip.sig + .zip.sha256）
/tmp/prism-pack pack -dir plugins/advanced-channel -manifest plugins/advanced-channel/manifest.json -key /tmp/k.pri -out /tmp/advanced-channel.zip
/tmp/prism-pack pack -dir plugins/guard-audit      -manifest plugins/guard-audit/manifest.json      -key /tmp/k.pri -out /tmp/guard-audit.zip
/tmp/prism-pack pack -dir plugins/enterprise-sso   -manifest plugins/enterprise-sso/manifest.json   -key /tmp/k.pri -out /tmp/enterprise-sso.zip

# 4) 验签与查看包清单（以 advanced-channel 为例）
/tmp/prism-pack verify -zip /tmp/advanced-channel.zip -manifest plugins/advanced-channel/manifest.json -sig /tmp/advanced-channel.zip.sig -pub /tmp/k.pub -sha /tmp/advanced-channel.zip.sha256
/tmp/prism-pack info   -zip /tmp/advanced-channel.zip
```

> `pack` 会对 **manifest 原始字节** 做 Ed25519 签名，并把同一份字节写进 zip 根目录的 `manifest.json`；
> `.zip.sha256` 校验 zip 完整性。分发时 `.sig` 与 `.sha256` 必须与 zip 一同传递。

## 五、实测验证结果（2026-12-22）

### 构建 / 单测

| 插件 | `go build ./...` | `go test -count=1 ./...` |
| --- | --- | --- |
| advanced-channel | 通过 | `ok github.com/prismhub/plugins/advanced-channel`（4 用例） |
| guard-audit | 通过 | `ok github.com/prismhub/plugins/guard-audit`（7 用例） |
| enterprise-sso | 通过 | `ok github.com/prismhub/plugins/enterprise-sso`（5 用例） |

### manifest 校验

三个 `manifest.json` 均通过 `python json.load` 解析，字段值：

- `advanced-channel`：name=advanced-channel, version=1.2.0, sku=prismhub.pro, runtime=go, perms=http_outbound/config_read/model_invoke
- `guard-audit`：name=guard-audit, version=1.1.3, sku=prismhub.pro, runtime=go, perms=hook.request/hook.response/log_write/metrics_write
- `enterprise-sso`：name=enterprise-sso, version=1.0.2, sku=prismhub.enterprise, runtime=go, perms=config_read/hook.request/storage_read

同时通过 `prism-pack pack` 内部的 `pluginsdk.LoadManifest` + `pluginsdk.Validate`（必填字段、权限白名单、语义版本、SKU 格式、依赖无环）。

### prism-pack 打包（zip + sig 均产出）

| 插件 | zip 大小 | SHA256 | 签名 kid |
| --- | --- | --- | --- |
| advanced-channel | 2923336 字节 | `c433eb9d8cb10654fbc590bc42d26846ba51cb647c979cd93abac21363f56076` | k1 |
| guard-audit | 2924384 字节 | `dcd752a6e6391545787c4a8fba3f3729813c0c9a23d5a08ce5f0589963971af9` | k1 |
| enterprise-sso | 3031847 字节 | `29bee21cdd451078dadebc415e2bc43526e0c94cd5605a1b3c932f49d49cc2f2` | k1 |

三个包均产出 `.zip`、`.zip.sig`（base64 文本，89 字节）、`.zip.sha256`。

### 验签与运行

- `prism-pack verify`（三个包）全部通过：`验证通过：manifest 签名有效，插件=…，版本=…，SKU=…，zip 校验值一致`。
- `prism-pack info -zip /tmp/advanced-channel.zip`：文件数量 6（README.md、advanced-channel.exe、go.mod、main.go、main_test.go、manifest.json）。
- 二进制 stdio 冒烟测试：三个插件均输出符合约定的单行 JSON 响应。

## 六、法务边界

- PrismHub 核心以 **AGPL-3.0** 开源免费；上述商业插件以**独立进程**运行，仅通过公开 API（stdio/socket）与核心通信。
- 插件**不 import 核心内部包**，也不与核心编译成同一个二进制；`manifest.json` 是核心识别、验签、SKU 门控与加载的唯一可信入口。
- 私钥离线保管，公钥下发到网关/授权中心；网关按 `sha256` → `.sig` → `required_sku` 顺序校验，全部通过才以独立进程加载。
