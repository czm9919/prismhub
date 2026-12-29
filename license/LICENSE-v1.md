# PrismHub License v1 规范

版本：v1 · 状态：草案定稿 · 签名算法：Ed25519

## 1. 设计目标

- 私钥只在授权中心，网关只有公钥，离线可验签
- 授权信息自包含，不依赖联网查询即可判定有效性
- 绑定机器码，防止一份 License 多处使用
- 可撤销、可续期、可升级，支持密钥轮换

## 2. 许可证格式

```
PRSM-<SKU>-<XXXX>-<XXXX>-<XXXX>
```

例：`PRSM-PROB-7K3M-2Q9X-8F1A`

- `PRSM`：固定前缀
- `SKU`：产品标识（COMmunity / PROBndle / ENTerprise）
- 后三段：Base32 编码的随机串，仅作人类可读标识

真正的授权内容在签名的 payload 里，Key 本身只是索引。

## 3. Payload 结构

```json
{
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
}
```

| 字段 | 含义 |
|---|---|
| v | 规范版本，当前 1 |
| lic_id | 许可证唯一编号 |
| customer | 客户标识 |
| sku | 产品 SKU |
| node_limit | 允许节点数 |
| machine_id | 绑定机器码，未绑定时为 `*` |
| plugins | 放行插件 SKU 列表 |
| issued_at / expires_at | Unix 秒 |
| grace_days | 到期后只读宽限天数 |
| kid | 签名密钥 ID，用于轮换 |
| nonce | 随机串，防重放 |

## 4. 机器码

```
machine_id = "sha256:" + hex(SHA256(hw_fingerprint || install_id || salt))
```

- `hw_fingerprint`：机器硬件特征（主机 ID / MAC 等，取值稳定）
- `install_id`：网关首次启动生成的随机 UUID，持久化保存
- `salt`：授权站下发的盐，避免跨站比对

机器码单向不可逆，不上传原始硬件信息。

## 5. 签名

- 算法：Ed25519
- 签名对象：payload 的**规范 JSON**（key 按字典序、无多余空白、UTF-8）
- 公钥内置网关，私钥只在授权中心
- 密钥轮换：`kid` 标识密钥版本，网关保存最近 N 个公钥，过渡期都验

签名文件 `.sig` 为 64 字节原始签名，或 Base64 文本。

## 6. 激活流程

### 在线激活
1. 网关生成本地 `machine_id` 与 `install_id`
2. 用户输入 License Key
3. 网关 POST 授权中心 `/api/license/activate`，携带 Key 与 machine_id
4. 授权中心校验、绑定、返回签名后的 License 文件（payload + sig）
5. 网关验签，通过后解锁 SKU 对应插件

### 离线激活
1. 网关导出激活请求文件：`{machine_id, install_id, nonce}`
2. 用户上传到授权网站
3. 授权站生成离线激活文件：签名 payload（含 machine_id）
4. 用户导入网关，本地验签通过即解锁

## 7. 状态机

```
未激活 → 已激活 → 已过期(只读宽限) → 已失效
              ↓
            已撤销
```

- 已过期：`grace_days` 内插件只读，不删数据
- 已撤销：在线心跳拉取撤销列表后立即降级
- 断网：本地缓存签名 License，继续运行，恢复后补状态

## 8. 校验规则

网关在启动和加载插件时校验：

1. 签名有效（对应 kid 的公钥）
2. `v == 1`
3. `expires_at + grace_days*86400 > now`
4. `machine_id` 匹配本机或等于 `*`
5. 插件 SKU 在 `plugins` 列表内

任一失败：核心功能照常，商业插件禁用并提示原因。

## 9. 安全要求

- 私钥离线冷备，禁止写入代码库
- 激活令牌一次性、10 分钟过期
- nonce + 时间戳防重放
- 签发 / 激活 / 撤销全量审计
- 解绑需授权站审批，防止共享

## 10. 兼容承诺

- v1 payload 增加字段不影响旧网关（忽略未知字段）
- 版本升级通过 `v` 字段区分
- 协议错误保持标准英文，面向用户的提示默认中文
