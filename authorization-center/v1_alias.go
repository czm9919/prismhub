// v1_alias.go —— CLOUD-BRIDGE.md §7 的 /v1 网关协议路径兼容层。
//
// 现状：网关客户端与既有集成统一使用 /api/...；协议文档定义的对外路径为 /v1/...。
// 为平滑过渡，本文件把文档中已有对应实现的 /v1 路径映射到现有 /api 处理器：
//   - 旧 /api/... 保持完全不变；
//   - 新 /v1/... 复用处理器、统一响应包、request_id 与 CORS；协议标注为 device 的路径在重写前执行设备鉴权；
//   - 未映射的 /v1 路径返回统一 40401 响应，避免误以为是已支持接口。
package main

import (
	"net/http"
	"strings"
)

// v1AliasTable 为 /v1 协议路径 → 现有 /api 路径映射（仅映射已实现的接口）。
var v1AliasTable = map[string]string{
	// 设备通道（CLOUD-BRIDGE §3/§4）
	"/v1/heartbeat":        "/api/cloud/heartbeat",
	"/v1/usage":            "/api/cloud/usage",
	"/v1/health":           "/api/cloud/health/report",
	"/v1/logs":             "/api/cloud/logs",
	"/v1/diagnostics":      "/api/cloud/diagnostics",
	"/v1/license/activate": "/api/license/activate",
	// 离线请求沿用既有签名授权 handler；保留旧 /api/license/offline-activate 语义。
	"/v1/license/offline-request": "/api/license/offline-activate",
	"/v1/license/revoke-list":     "/api/license/revoke-list",
	"/v1/license/unbind/apply":    "/api/cloud/license/unbind/apply",
	// config/pull 是设备拉取配置模板的 v1 规范名称，复用同一签名信封响应。
	"/v1/config/pull":             "/api/cloud/config/template",
	"/v1/config/fingerprint":      "/api/cloud/config/fingerprint",
	"/v1/plugin/manifest":         "/api/cloud/plugin/manifest",
	"/v1/plugin/download":         "/api/cloud/plugin/download",
	"/v1/policy/pull":             "/api/cloud/policy/pull",
	"/v1/prices":                  "/api/cloud/prices",
	"/v1/upgrade/check":           "/api/cloud/upgrade/check",
	"/v1/remote-session/verify":   "/api/cloud/remote-session/verify",
	"/v1/remote-session/commands": "/api/cloud/remote-session/commands",
	"/v1/telemetry/report":        "/api/cloud/telemetry/report",
	// 运营/用户常用接口（CLOUD-BRIDGE §7 清单中已有实现的部分）
	"/v1/admin/licenses/issue":  "/api/license/issue",
	"/v1/admin/licenses/revoke": "/api/admin/licenses/revoke",
	"/v1/admin/skus":            "/api/admin/skus",
	"/v1/admin/plugins":         "/api/admin/plugins",
	"/v1/admin/plugins/publish": "/api/admin/plugins/publish",
	"/v1/admin/audit":           "/api/audit",
	"/v1/console/licenses":      "/api/me/licenses",
	"/v1/console/nodes":         "/api/me/devices",
	"/v1/console/plugins":       "/api/console/plugins",
	"/v1/console/config":        "/api/console/config",
	"/v1/console/usage":         "/api/console/usage",
	"/v1/console/alerts":        "/api/console/alerts",
}

// v1DeviceAuthPaths 是 CLOUD-BRIDGE.md §7 明确标为 device 鉴权的协议路径。
// 只在 /v1 入口执行，避免改变被旧客户端/控制台使用的 /api 兼容行为。
var v1DeviceAuthPaths = map[string]bool{
	"/v1/usage":                   true,
	"/v1/health":                  true,
	"/v1/license/offline-request": true,
	"/v1/license/revoke-list":     true,
	"/v1/config/pull":             true,
	"/v1/telemetry/report":        true,
}

// withV1Alias 在进入 ServeMux 前把已映射的 /v1 路径重写为 /api 路径；
// 未映射的 /v1 路径直接返回 404 统一响应包，保留方法/查询串/请求体/上下文（含 request_id）。
func (s *Server) withV1Alias(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" {
			target, ok := v1AliasTable[r.URL.Path]
			if !ok {
				bad(w, http.StatusNotFound, "接口不存在：该 /v1 路径尚未映射，请使用 /api 兼容路径或查阅 CLOUD-BRIDGE.md §7")
				return
			}
			if v1DeviceAuthPaths[r.URL.Path] {
				deviceHandler := s.requireDevice(func(w http.ResponseWriter, r *http.Request) {
					r2 := r.Clone(r.Context())
					r2.URL.Path = target
					r2.URL.RawPath = ""
					mux.ServeHTTP(w, r2)
				})
				deviceHandler.ServeHTTP(w, r)
				return
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = target
			r2.URL.RawPath = ""
			mux.ServeHTTP(w, r2)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
