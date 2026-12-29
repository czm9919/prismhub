# prism-pack · PrismHub 插件签名打包工具

`prism-pack` 是 PrismHub 插件的签名打包命令行工具。它把插件源码目录打成 zip，
对 `manifest.json` 的原始字节做 Ed25519 签名，并生成包文件的 SHA256 校验值。

## 用途与法务边界

- PrismHub **核心**以 AGPL 开源免费提供；**商业插件**以独立进程运行，通过公开 API 与网关通信。
- 插件包必须签名分发，网关验签通过后才加载。**签名是插件能够收费、上架授权中心的前提**：
  没有验签闭环，商业插件无法建立可信的授权边界。
- 本工具只依赖 Go 标准库与本地 `plugin-sdk`，不引入任何外部依赖，也不 import 网关核心内部包。

## 构建

```bash
cd D:/workbuddy/2026-10-12-19-15-15/prismhub/plugin-tools
go build ./...
go test -count=1 ./...
```

`go.mod` 通过 `replace github.com/prismhub/plugin-sdk => ../plugin-sdk` 引用本地 SDK（零外部依赖）。

## 四个子命令

### 1. keygen — 生成 Ed25519 密钥对

```bash
prism-pack keygen -kid k1 -priv priv.key -pub pub.key
```

- 私钥：base64 文本，权限 `0600`；公钥：base64 文本，权限 `0644`。
- 额外写出 `priv.key.kid` / `pub.key.kid` 旁路文件记录 kid，供打包时回显签名密钥版本。
- `kid` 用于密钥轮换标识（网关保存最近 N 个公钥，过渡期都验）。

### 2. pack — 校验 manifest、打包、签名、生成校验值

```bash
prism-pack pack \
  -dir ./demo-plugin \
  -manifest ./demo-plugin/manifest.json \
  -key priv.key \
  -out ./dist/demo-plugin.zip
```

流程：

1. 用 `pluginsdk.LoadManifest` + `pluginsdk.Validate` 校验 manifest（必填 `name`/`version`/`entrypoint`/`runtime`、
   权限白名单、语义版本、`required_sku` 格式、依赖无环）。
2. 把插件目录打成 zip（标准库 `archive/zip`），保持相对路径；排除 `.git` 目录、`*.sig` 文件、输出文件自身及其旁路文件。
   包根强制写入 `manifest.json`，且字节与被签名的 manifest 完全一致。
3. 计算 zip 的 SHA256。
4. 对 **manifest 原始字节** 签名，写 `<输出>.sig`（base64 文本）。
5. 写 `<输出>.sha256`，格式为 `<sha256十六进制>  <文件名>`。

中文输出示例：

```text
打包完成：
  插件名：demo-plugin
  版本：1.0.0
  SKU：prismhub.pro
  签名 kid：k1
  包大小：1234 字节
  SHA256：ac94f...
  输出包：dist/demo-plugin.zip
  签名文件：dist/demo-plugin.zip.sig
  校验文件：dist/demo-plugin.zip.sha256
```

可选 `-kid k2` 覆盖旁路文件中读取的 kid。

### 3. verify — 验签名与校验值

```bash
prism-pack verify \
  -zip ./dist/demo-plugin.zip \
  -manifest ./demo-plugin/manifest.json \
  -sig ./dist/demo-plugin.zip.sig \
  -pub pub.key \
  -sha ./dist/demo-plugin.zip.sha256
```

- 用 `pluginsdk.VerifySignature` 验证 manifest 签名（工具先把 base64 签名解码为原始字节，
  再交给 SDK，签名对象仍是 manifest 原始字节）。
- `-sha` 可选；提供后核对 zip 的实际 SHA256 与校验文件是否一致。
- `-sig` 省略时默认取 `<zip>.sig`。
- 失败时明确提示「签名不匹配」（manifest 被篡改）或「校验值不一致」（zip 内容被篡改）。
- 成功后中文输出插件名、版本、SKU 与校验结论。

### 4. info — 查看插件包清单

```bash
prism-pack info -zip ./dist/demo-plugin.zip
```

列出 zip 内文件名与未压缩大小，并打印文件数量。

## 签名对象说明

| 对象 | 内容 | 产物 | 用途 |
| --- | --- | --- | --- |
| manifest 原始字节 | `manifest.json` 文件的全部字节（未经 JSON 重排或规范化） | `<zip>.sig`（base64 文本） | 证明插件元数据由可信私钥签发 |
| zip 文件 | 完整 zip 二进制 | `<zip>.sha256` | 证明分发包未被替换或篡改 |

注意：签名不覆盖 zip 内容本身；因此分发链路需同时传递 `.sig` 与 `.sha256`，网关/安装器两者都校验。

## 与授权中心插件分发的配合

1. 用 `prism-pack keygen` 生成签名密钥；**私钥离线保管**，公钥下发到网关与授权中心。
2. 用 `prism-pack pack` 产出 `demo-plugin.zip`、`.sig`、`.sha256`。
3. 授权中心的 `PluginPackage`（`name`/`version`/`sku`/`sha256`/`url`）中，`sha256` 填写
   `.sha256` 文件里的十六进制值（当前预置条目的 `pending` 需替换为真实值后再正式分发）。
4. 网关下载插件包后：先按 `sha256` 校验包完整性，再用对应 `kid` 的公钥验 `.sig` 与包内 `manifest.json`，
   最后按 `manifest.required_sku` 做 SKU 门控，通过后以独立进程加载。
5. `verify` 子命令可用于 CI 或安装前的本地预检，与网关使用同一套 SDK 验签逻辑。

## 实测结果

- `go build ./...`：通过。
- `go test -count=1 ./...`：通过（7 个用例）。
- 覆盖：密钥文件权限与 base64 长度、打包三件套产物、zip 排除项、正确签名验过、
  篡改 manifest 报「签名不匹配」、篡改 zip 带 `-sha` 报「校验值不一致」、info 清单、非法权限 manifest 被拒。
- 权限说明：Windows 无 POSIX 权限位（Go 返回 `0666`），测试在 Windows 上改为断言文件可写，
  在非 Windows 平台断言精确 `0600` / `0644`；`keygen` 始终显式调用 `Chmod(0600/0644)`。

## 错误与退出码

所有子命令出错时输出中文 `错误：...` 到 stderr，并以退出码 `1` 结束。
