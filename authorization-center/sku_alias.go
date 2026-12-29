// sku_alias.go —— SKU 命名归一（真缺陷修复）
//
// 背景：插件 manifest 的 required_sku 采用协议文档（PLUGIN-DISTRIBUTION.md /
// MANIFEST-v2.md / 各插件 manifest.json）定义的产品编码，形如 "prismhub.pro"、
// "prismhub.enterprise"；而授权中心骨架的 SKU 目录使用内部编码 "pro_bundle"、
// "enterprise"。两套编码指向同一档套餐，但字符串不相等，导致：
//   - 运营按骨架 SKU 签发授权后，随包发布的商业插件在控制台恒为 allowed=false；
//   - /api/console/plugins install 恒 403「当前套餐不含该插件」；
//   - /api/cloud/plugin/manifest 的 skuAllowsPlugin 同样拒绝。
//
// 修复策略：不改动既有 SKU 编码（避免破坏已签发授权与既有数据），
// 而是在做门控比较时把两侧编码都归一到「产品编码」再比较。
// 归一表覆盖当前全部已发布插件使用的编码，新增编码只需在此登记。

package main

import "strings"

// skuCanonical 把任一别名/内部编码归一为产品编码（协议文档口径）。
// 未登记的编码原样返回（小写化后比较），保持向后兼容。
var skuCanonical = map[string]string{
	// 专业版：骨架内部编码 ↔ 产品编码
	"pro_bundle":   "prismhub.pro",
	"prismhub.pro": "prismhub.pro",
	// 企业版
	"enterprise":          "prismhub.enterprise",
	"prismhub.enterprise": "prismhub.enterprise",
}

// canonicalSKU 返回 SKU 归一后的产品编码。
func canonicalSKU(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if c, ok := skuCanonical[code]; ok {
		return c
	}
	return code
}

// skuGatesMatch 判断「账号已获得的 SKU」是否满足插件要求的 SKU。
// 空要求视为免费插件，恒放行（与 skuAllowsPlugin 的语义一致）。
func skuGatesMatch(granted, required string) bool {
	required = strings.TrimSpace(required)
	if required == "" {
		return true
	}
	return canonicalSKU(granted) == canonicalSKU(required)
}

// skuEntryByCodeLocked 按「内部编码或产品编码」查找 SKU 目录条目。
// 调用方需持有 Store 读锁或写锁。查不到时返回 ok=false。
func (s *Store) skuEntryByCodeLocked(code string) (SKU, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return SKU{}, false
	}
	if entry, ok := s.SKUs[code]; ok {
		return entry, true
	}
	// 精确编码未命中时按归一编码回查，兼容网关侧按产品编码（prismhub.pro）上报。
	want := canonicalSKU(code)
	for k, entry := range s.SKUs {
		if canonicalSKU(k) == want {
			return entry, true
		}
	}
	return SKU{}, false
}
