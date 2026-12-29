# PrismHub 授权激活详解（License Flow v1）

版本：v1 · 依赖：[License v1 规范](../license/LICENSE-v1.md) · 签名算法：Ed25519

> 本文展开授权从签发、激活到撤销的完整生命周期。底层通信遵循 [CLOUD-BRIDGE.md](CLOUD-BRIDGE.md) 的鉴权、信封与错误码约定。核心网关开源免费可离线运行，授权只决定**商业插件与云端增值能力**是否放行，不影响核心转发。

## 1. 角色与密钥

| 角色 | 持有 | 职责 |
|---|---|---|
| 授权中心（云端） | Ed25519 **私钥**（离线冷备）、审计库、撤销表 | 签发、续期、撤销、解绑审批 |
| 网关（本地） | 内置**公钥**、install_id、machine_id、签名 License 缓存 | 本地验签、判定有效期、加载插件 |
| 用户/控制台 | License Key、user token | 购买、自助管理、解绑申请 |

- 私钥**只**在云端，绝不写入代码库或下发到网关。
- 网关出厂内置当前公钥与最近 N 个历史公钥，用 `kid` 选择验证密钥。
- 一个 Key 只是人类可读索引，真正授权内容在签名 payload 中。

## 2. License 文件结构

完整字段定义见 [License v1 §Payload](../license/LICENSE-v1.md#3-payload-结构)。文件由三部分组成：

```json
{
  "payload": {
    "v": 1,
    "lic_id": "PRSM-PROB-7K3M-2Q9X-8F1A",
    "customer": "czm9919",
    "sku": "pro_bundle",
    "node_limit": 3,
    "machine_id": "sha256:9f2c...",
    "plugins": ["advanced-channel", "guard-audit", "alert-plus"],
    "issued_at": 1797850000,
    "expires_at": 1798761600,
    "grace_days": 7,
    "kid": "k1",
    "nonce": "r7d9..."
  },
  "sig": "MEUCIQ...",
  "kid": "k1"
}
```

关键规则：

- 机器码 `machine_id = "sha256:" + hex(SHA256(hw_fingerprint || install_id || salt))`，单向不可逆，不上传原始硬件信息（详见 [License v1 §机器码](../license/LICENSE-v1.md#4-机器码)）。
- 签名对象为 `payload` 的**规范 JSON**（key 字典序、无多余空白、UTF-8）。
- 激活令牌一次性、10 分钟过期；`nonce` + 时间戳防重放，服务端对 `(install_id, nonce)` 去重。

## 3. 在线激活流程

适用于网关可访问 `{CLOUD_BASE}` 的场景。

1. **本地准备**：网关首次启动生成并持久化 `install_id`（UUID）；计算 `machine_id`。
2. **用户输入 Key**：控制台/网关引导页录入 `PRSM-...` License Key。
3. **申请激活令牌**：网关调用 `POST /v1/license/activate`，携带 Key、`install_id`、`machine_id`、`X-Nonce`、`X-Timestamp`。
4. **云端校验**：校验 Key 有效、未绑定或可绑定、`node_limit` 未超、未撤销；签发一次性激活令牌（10 分钟）。
5. **写入绑定**：确认后云端将 `machine_id` 写入 LicenseRecord，标记 `active=true`，记录审计 `license.activate`。
6. **下发签名文件**：返回签名 License（payload + sig + kid）。
7. **本地验签**：网关用 `kid` 对应公钥验签，检查 `v==1`、`machine_id` 匹配、`expires_at + grace_days*86400 > now`，通过后落盘缓存并解锁 `plugins` 列表中的商业插件。

请求示例：

```json
{
  "lic_id": "PRSM-PROB-7K3M-2Q9X-8F1A",
  "install_id": "9b1e...uuid",
  "machine_id": "sha256:9f2c...",
  "nonce": "r7d9...",
  "ts": 1797850000
}
```

响应成功 `data` 即第 2 节的签名文件；失败按 [CLOUD-BRIDGE.md §错误码](CLOUD-BRIDGE.md#8-错误码约定) 返回（如 `40301` SKU 无权、`40901` 重放）。

## 4. 离线激活流程

适用于网关完全隔离外网的场景，仍保持本地验签闭环。

1. **导出请求**：网关生成激活请求文件（可下载为 JSON）：

```json
{
  "v": 1,
  "machine_id": "sha256:9f2c...",
  "install_id": "9b1e...uuid",
  "nonce": "r7d9...",
  "ts": 1797850000
}
```

2. **人工上传**：用户在联网设备打开授权网站，上传该请求文件并输入 License Key。
3. **生成离线激活文件**：授权站签发包含绑定 `machine_id` 的签名 payload，导出文件：

```json
{
  "payload": { "...含 machine_id 与 nonce...": "..." },
  "sig": "MEUCIQ...",
  "kid": "k1"
}
```

4. **导入验签**：用户把文件导入网关，网关本地验签通过后解锁，无需联网。
5. **补记录**：离线激活标记 `offline_activated=true`，待网关恢复联网后首次心跳上报激活结果，云端补审计记录并下发撤销列表。

> 离线激活同样遵守一次性 nonce；授权站对已消费的 nonce 拒绝二次签发（返回 `40901`）。

## 5. 状态机

```
未激活 ──激活成功──▶ 已激活 ──到期(宽限内)──▶ 已过期(只读宽限)
                        │  │                        │
                        │  └──撤销──▶ 已撤销         └──宽限结束──▶ 已失效
                        └──解绑/转移审批通过──▶ 未激活（重新绑定）
```

| 状态 | 判定条件 | 网关行为 |
|---|---|---|
| 未激活 | 无有效签名 License | 核心可用；商业插件禁用并提示激活 |
| 已激活 | 验签通过且在有效期内、机器码匹配 | 商业插件放行 |
| 已过期只读 | `now > expires_at` 且 `now < expires_at + grace_days*86400` | 商业插件只读，数据不删，提示续期 |
| 已撤销 | 命中撤销列表 | 立即禁用商业插件，转降级 |
| 已失效 | 宽限结束或撤销确认 | 同未激活，需重新授权 |

## 6. 撤销列表同步

- 撤销存储在授权中心 `revoked` 表（`lic_id → 撤销时间`）。
- 网关每次心跳响应携带增量撤销列表 `revoked_licenses`（见 [CLOUD-BRIDGE.md §心跳响应](CLOUD-BRIDGE.md#43-响应体)），按 `lic_id` 比对本地缓存。
- 命中后**立即**将状态置为已撤销并降级，无需等待下一次本地校验周期。
- 断网期间无法同步：网关按本地签名有效期继续运行（核心不停），恢复联网后补拉并立即生效。
- 运营撤销接口 `POST /v1/admin/licenses/revoke`，强制记录审计 `license.revoke`。

## 7. 宽限期规则

- 宽限天数来自 payload 的 `grace_days`（默认 7 天）。
- 进入宽限：商业插件转为**只读**（可读配置/数据，禁止写操作与新功能），核心路由不受影响。
- 宽限内续期成功：下发新签名 License（`issued_at`/`expires_at` 更新，`kid` 可能变化），状态回到已激活。
- 宽限结束：转已失效，商业插件禁用，提示中文「许可证已过期，请续期」。
- 断网时以本地 `expires_at + grace_days*86400` 判定，不依赖云端。

## 8. 密钥轮换过渡

- 私钥版本用 `kid` 标识（如 `k1` → `k2`）；授权中心可同时持有多代私钥。
- 网关内置最近 N 个公钥，验签时按 payload 的 `kid` 选择对应公钥。
- 过渡期：新签发用 `k2`，网关同时信任 `k1`/`k2`；旧 `k1` 签发的未到期 License 继续有效。
- 完全切换后，网关可在一次升级中移除过旧的公钥；移除前需确认无有效 License 仍在使用该 `kid`。
- 轮换与续期、灰度发布插件可同时进行，互不阻塞。

## 9. 设备绑定与解绑审批

**绑定**：首次激活把 `machine_id` 写入 LicenseRecord。`node_limit` 限制可绑定节点数，超出则激活失败（`40301`）。

**解绑**用于设备更换或转移，防止一份 License 多处使用：

1. 用户在控制台对目标节点提交解绑：`POST /v1/license/unbind/apply`，说明原因。
2. 授权中心**人工审批**（运营侧），校验申请合理性，记录审计 `license.unbind.apply` / `license.unbind.approve`。
3. 审批通过后清除该 `machine_id` 绑定，`active` 保持不变但需在新设备重新激活。
4. 解绑后旧设备的本地 License 在下一次心跳校验中失效（或被加入撤销列表），商业插件禁用。
5. 审批拒绝时返回中文「解绑申请未通过」，原绑定不变。

> 解绑必须审批，不允许用户自助即时解绑，这是防共享的关键边界。

## 10. 网关校验时序（启动 / 加载插件时）

1. 读本地缓存签名 License，验签（对应 `kid` 公钥）。
2. `v == 1`。
3. `expires_at + grace_days*86400 > now`。
4. `machine_id` 匹配本机或等于 `*`。
5. 待加载插件的 SKU 在 `plugins` 放行列表内。

任一失败：核心功能照常，商业插件禁用并给出具体中文原因。详见 [License v1 §校验规则](../license/LICENSE-v1.md#8-校验规则) 与 [PLUGIN-DISTRIBUTION.md 的 SKU 门控](PLUGIN-DISTRIBUTION.md#4-sku-门控)。
