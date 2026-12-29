# gateway-license · PrismHub 网关侧 License 验签模块

> 一个请求，多条路径 —— 网关的授权判定必须能在授权中心不可用时继续工作。

## 用途

本模块是 PrismHub AI 模型网关的 License 验签内核。它加载授权中心签发的
License v1（Ed25519 签名），在网关进程内**本地验签**、计算授权状态、判定插件权限，
并把已验签的结果保存为快照以支持断网持久化。

核心承诺：**云端挂了，网关不能停**。验签只依赖内置公钥，不依赖授权中心在线。

## 法务边界

- **私钥只存在于授权中心**，网关代码、配置、镜像里绝不出现、也绝不需要私钥。
- 网关只内置**公钥**（`kid -> ed25519.PublicKey`）。公钥可公开分发，泄露不影响签名安全。
- 网关侧仅做「验签 + 状态计算」，不参与签发、不伪造 License。撤销列表由授权中心下发，网关被动同步。
- 这是独立模块，与任何外部项目无关；只依赖本地 `../license/go` 与 Go 标准库，零外部依赖。

## 获取公钥

授权中心提供只读公钥接口：

```bash
curl http://<授权中心地址>/public-key
```

响应（外层由 `ok()` 包装为 `data` 字段）：

```json
{
  "data": {
    "kid": "k1",
    "algorithm": "Ed25519",
    "version": 1,
    "public_key": "<base64 编码的 32 字节 Ed25519 公钥>"
  }
}
```

接入时把 `public_key` 做 base64 解码，以响应里的 `kid` 为键放入 `PublicKeys`。
公钥通常在**部署/启动时固化进网关配置**（一次获取、长期离线使用），而不是每次请求都去拉取。
轮换密钥时向 `PublicKeys` 增加新的 `kid -> 公钥` 即可，旧 License 仍可验。

## 接入网关伪代码

```go
// 1) 启动时构造 Manager（公钥来自授权中心 /public-key，机器码由本机生成）
pub, _ := base64.StdEncoding.DecodeString(os.Getenv("LICENSE_PUB_K1"))
mgr, err := gatewaylicense.NewManager(gatewaylicense.Config{
    PublicKeys: map[string]ed25519.PublicKey{"k1": pub},
    MachineID:  gatewaylicense.GenerateMachineID(hwFingerprint, installID, salt),
})

// 2) 启动时优先从磁盘恢复上次快照（断网可用）
if snap, e := os.ReadFile("license.snapshot"); e == nil {
    _ = mgr.Restore(snap)
}

// 3) 收到授权中心下发的 License（payload JSON + 签名）时验签并加载
if err := mgr.LoadLicense(payloadJSON, sig); err != nil {
    log.Printf("License 加载失败: %v", err)
}

// 4) 定时同步撤销列表（网络可用时）
if ids, e := fetchRevokedIDs(); e == nil {
    _ = mgr.SyncRevocations(ids)
}

// 5) 状态变更后持久化快照，供下次断网启动恢复
if snap, e := mgr.Snapshot(); e == nil {
    _ = os.WriteFile("license.snapshot", snap, 0600)
}

// 6) 请求鉴权：只有 Active / Grace 才放行插件
if !mgr.PluginAllowed("advanced-channel") {
    http.Error(w, "插件未授权", 403)
    return
}
```

## 断网降级原理

1. **验签离线**：公钥已内置，`LoadLicense` 完全本地完成，不访问授权中心。
2. **状态离线**：`Status()` 依据载荷里的 `expires_at` / `grace_days` 与本地时钟实时计算，
   不联网即可得出 Active / Grace / Expired。
3. **重启离线**：`Snapshot()` 把「已验签载荷 + 签名 + 状态」落盘；网关重启或断网时用
   `Restore()` 直接恢复。快照此前已验签通过，恢复时**不重新验签**，因此无需网络。
4. **宽限期**：授权到期后 `grace_days` 天内仍为 Grace，插件继续放行；超过宽限自动转 Expired 并禁用。
5. **撤销下发**：`SyncRevocations` 网络可用时同步；命中当前 `lic_id` 立即降级为 Revoked。
   断网期间沿用最近一次已知状态，不会误放行已到期 License。
6. **可选 `GraceFallback`**：设为 true 时，验签仅因「超过宽限期」失败的 License 仍可加载为
   Expired 状态（便于持续跟踪），默认 false 严格拒绝。

## API 速查

| API | 说明 |
| --- | --- |
| `NewManager(cfg Config) (*Manager, error)` | 构造管理器；至少需一个公钥，否则报错 |
| `LoadLicense(payloadJSON, sig []byte) error` | 反序列化 + 本地验签 + 缓存载荷/签名并更新状态 |
| `Status() Status` | 按当前时钟计算状态：Active / Grace / Expired / Revoked / Unknown |
| `PluginAllowed(plugin string) bool` | 仅 Active/Grace 时校验插件白名单 |
| `SyncRevocations(ids []string) error` | 覆盖撤销列表；命中当前 License 立即降级 Revoked |
| `Snapshot() ([]byte, error)` | 导出「载荷+签名+状态」JSON 快照 |
| `Restore(snapshot []byte) error` | 从快照恢复，断网不重新验签 |
| `GenerateMachineID(hw, install, salt string) string` | 生成稳定的单向机器码 |

`Status.String()` 返回中文：`有效` / `宽限期` / `已过期` / `已撤销` / `未知`。
所有对外错误均为中文（底层 license 包的英文错误会作为 `原因` 附在中文前缀之后）。

## 实测结果

在 Go 1.27.1 环境执行：

```bash
cd prismhub/gateway-license
gofmt -w client.go client_test.go
go build ./...        # 通过
go test -count=1 ./... # ok  github.com/prismhub/gateway-license  0.16s
```

10 个用例全部通过，覆盖：正常验签放行、payload/签名篡改拒绝、宽限期内放行、
超宽限禁用、机器码不匹配拒绝、通配符绑定、撤销命中降级与解除、快照恢复与断网续用、
未知 kid 报错、无公钥拒绝构造、机器码生成稳定性。
