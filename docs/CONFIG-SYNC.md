# PrismHub 配置同步与漂移检测（Config Sync v1）

版本：v1 · 加密：用户密钥端到端 · 指纹：SHA256(规范化 JSON)

> 云端**只存密文**，明文仅在用户设备与网关存在。用户可完全离线运行，配置以本地为准；联网时通过指纹比对发现「手改」漂移并给出明确处置。通信遵循 [CLOUD-BRIDGE.md](CLOUD-BRIDGE.md)。

## 1. 配置指纹算法

指纹用于判断本地生效配置与云端版本是否一致，**不包含密文本身**：

```
canonical = JSON.stringify( sorted_keys(config), 无空白, UTF-8 )
fingerprint = "sha256:" + hex( SHA256( canonical ) )
```

规则：

- `sorted_keys`：对象所有层级 key 按字典序递归排序；数组保持顺序。
- 无多余空白、无换行；中文按 UTF-8 原样参与哈希。
- 排除易变字段：`updated_at`、`nonce`、`runtime_status` 等不进入指纹。
- 指纹在网关计算后随心跳 `config_fingerprint` 上报（见 [CLOUD-BRIDGE.md §心跳请求](CLOUD-BRIDGE.md#42-请求体)）。

示例：

```json
{
  "config_fingerprint": "sha256:3d21...",
  "config_version": 12,
  "cipher_fingerprint": "sha256:ab77..."
}
```

- `config_fingerprint`：明文规范化指纹（本地计算，用于漂移比对；不上报明文）。
- `cipher_fingerprint`：云端密文指纹，用于确认拉取的密文未被篡改。

## 2. 加密方案

- 用户设置一个配置口令（passphrase）；派生密钥用 Argon2id（salt 随机，参数 `m=64MiB,t=3,p=4`）。
- 对称加密用 AES-256-GCM，每次加密随机 12 字节 IV。
- 云端只保存密文信封，**无口令、无派生密钥、无明文**：

```json
{
  "v": 1,
  "alg": "AES-256-GCM",
  "kdf": { "name": "Argon2id", "salt": "base64...", "m": 65536, "t": 3, "p": 4 },
  "iv": "base64...",
  "ciphertext": "base64...",
  "cipher_fingerprint": "sha256:ab77...",
  "version": 12
}
```

- 口令与派生密钥只在用户设备/网关内存中，不上传、不落云端。
- 丢失口令云端无法帮助恢复（设计取舍，需向用户明示）。
- 下行密文信封由云端签名封装后下发（见 [CLOUD-BRIDGE.md §签名信封](CLOUD-BRIDGE.md#23-下行签名信封)），网关验签后才解密。

## 3. 同步流程

1. **发布**：用户在控制台编辑配置 → 本地用口令加密 → `POST /v1/console/config` 上传密文信封 + 明文指纹（明文指纹可上传，泄露风险低；如用户要求零明文信息可不传，改为网关本地比对）。
2. **下发**：网关心跳收到 `config_apply` 动作或调用 `GET /v1/config/pull` 拉取密文信封。
3. **验签解密**：网关验签信封 → 用本地口令派生密钥解密 → 得到明文配置。
4. **应用**：先写入临时文件，校验通过（结构合法、指纹匹配）后原子替换生效。
5. **回执**：上报 `config_fingerprint` 与 `config_version`，确认应用成功。

断网时不拉取配置，沿用本地生效配置，核心功能不受影响（见 [CLOUD-BRIDGE.md §断网降级](CLOUD-BRIDGE.md#5-断网降级原则)）。

## 4. 漂移检测：五种状态与处置

网关把「本地明文指纹」与「云端记录指纹」比对，得到五种状态：

| 状态 | 含义 | 判定 | 处置提示（中文） |
|---|---|---|---|
| `in_sync` | 一致 | 本地指纹 == 云端指纹 | 无需操作 |
| `local_drift` | 本地被手改 | 本地指纹 ≠ 云端指纹，且本地 `updated_at` 更新 | 「检测到本地改动：恢复云端版本 / 采纳本地变更」 |
| `remote_ahead` | 云端更新未拉取 | 本地版本 < 云端版本，本地指纹未变 | 「云端有更新，正在同步」 |
| `conflict` | 双向冲突 | 本地与云端指纹都相对上次变化 | 「本地与云端均有改动：恢复云端版本 / 采纳本地变更」 |
| `corrupt` | 密文/密钥异常 | 验签失败或解密失败 | 「配置无法解密，请检查口令，暂沿用本地配置」 |

处置原则：

- `local_drift` / `conflict`：提示用户在「恢复云端版本」与「采纳本地变更」间二选一，不自动覆盖。
- 选择「采纳本地变更」：本地重新加密上传，成为新版本。
- 选择「恢复云端版本」：拉取密文覆盖本地。
- `corrupt`：绝不覆盖本地生效配置，避免口令错误导致配置丢失（核心继续运行）。

上报示例（`POST /v1/config/fingerprint`）：

```json
{
  "install_id": "9b1e...uuid",
  "config_version": 12,
  "config_fingerprint": "sha256:3d21...",
  "drift_state": "local_drift",
  "detected_at": 1797850000
}
```

## 5. 灰度发布

运营/用户在控制台发布配置时指定灰度范围，与插件灰度机制一致（见 [PLUGIN-DISTRIBUTION.md §按节点标签灰度](PLUGIN-DISTRIBUTION.md#52-按节点标签灰度)）：

- `mode=tag`：命中节点标签的配置更新。
- `mode=percent`：按 `crc32(install_id) % 100` 稳定分桶放量。
- 未命中节点保持当前版本；可先在小范围验证再全量。
- 灰度期间 `remote_ahead` 状态只在命中节点出现。

## 6. 回滚

- 云端保留最近 3 个配置密文版本（`version` 递减）。
- 用户可在控制台选择历史版本回滚：`POST /v1/console/config/rollback` 携带目标 `version`。
- 网关拉取目标版本密文 → 验签解密 → 原子替换生效 → 上报新指纹。
- 回滚同样是一次「发布」，生成新的最高版本号，历史版本窗口滚动。
- 口令变更导致旧版本无法解密时，回滚会返回 `corrupt`，提示用户确认口令。

> 回滚只替换配置，不删除用户数据，不影响网关核心运行。
