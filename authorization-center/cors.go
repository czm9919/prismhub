package main

// cors.go —— 跨域与统一响应包中间件（CLOUD-BRIDGE.md §2.4、§8）
//
// 保留既有 {success,data,message} 契约过渡，同时按方案为所有 JSON 响应补齐
// code 与 request_id，并回写 X-Request-Id 响应头；签名信封在签发前已注入
// code/request_id，中间件不再改动，保证验签始终通过。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

type requestIDKey struct{}
type serverKey struct{}

// withCORS 为全部响应附加跨域头，并让 OPTIONS 预检直接以 204 返回，不进入业务路由。
//
// 跨源策略（生产硬要求）：默认 **不** 回 Access-Control-Allow-Origin，即只允许同源访问。
// 需要跨源的场景（控制台独立域名、网关管理页等）通过 -cors-origins 显式白名单放开，
// 逗号分隔，例：-cors-origins https://console.example.com,https://admin.example.com
// 只有在白名单命中时才回显该 Origin 并按需补 Vary: Origin（避免 CDN 缓存串源）。
// 早期版本无条件下发 "*"，等于把带凭证的接口开放给任意站点，已废弃。
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Vary 必须始终带上 Origin：即便本次不回 CORS 头，缓存也不能复用别的源的响应。
		h.Add("Vary", "Origin")
		// 白名单在请求时读取，而不是构建 Handler 时快照，否则运行期注入不生效。
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && s.corsAllows(origin) {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-Id, X-Install-Id, X-Machine-Id, X-Nonce, X-Timestamp, X-Device-Token")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Expose-Headers", "X-Request-Id, X-Kid, X-Plugin-SHA256, X-Plugin-Sig")
			h.Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			// 预检一律 204：是否放行由浏览器依据上面的 ACA-* 头自行判断。
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// parseCORSOrigins 把 -cors-origins 的逗号分隔串解析成集合。
// 空串表示不开放任何跨源（仅同源可用），这是默认值。
func parseCORSOrigins(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		// 拒绝 "*"：无来源限制＝把接口交给任意站点，与「白名单」语义矛盾。
		if v == "" || v == "*" {
			continue
		}
		out[strings.TrimRight(v, "/")] = true
	}
	return out
}

// businessCode 按 CLOUD-BRIDGE §8 将 HTTP 状态与中文提示映射为业务码。
func businessCode(status int, message string) int {
	switch status {
	case http.StatusOK:
		return 0
	case http.StatusBadRequest:
		return 40001
	case http.StatusUnauthorized:
		return 40101
	case http.StatusForbidden:
		if strings.Contains(message, "过期") {
			return 40303
		}
		if strings.Contains(message, "撤销") {
			return 40302
		}
		return 40301
	case http.StatusNotFound:
		return 40401
	case http.StatusConflict, http.StatusTooManyRequests:
		switch {
		case strings.Contains(message, "40901"), strings.Contains(message, "重放"), strings.Contains(message, "重复"), strings.Contains(message, "nonce"), strings.Contains(message, "时间戳"), strings.Contains(message, "频繁"):
			return 40901
		case strings.Contains(message, "40903"), strings.Contains(message, "签名"):
			return 40903
		default:
			return 40902
		}
	default:
		if status >= 500 {
			return 50001
		}
		return 40001
	}
}

// envelopeWriter 缓冲单次 JSON 响应，在写出前注入 code 与 request_id。
type envelopeWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
	wrote  bool
}

func (w *envelopeWriter) WriteHeader(status int) { w.status = status }
func (w *envelopeWriter) Write(b []byte) (int, error) {
	return w.buf.Write(b)
}

func (s *Server) flush(w *envelopeWriter) {
	if w.wrote {
		return
	}
	w.wrote = true
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	if strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		var obj map[string]any
		if err := json.Unmarshal(w.buf.Bytes(), &obj); err == nil && obj != nil {
			// 签名信封的 payload 已由 okEnvelope 在签发前注入 code/request_id，此处不再改动。
			_, signed := obj["sig"]
			_, hasPayload := obj["payload"]
			if !signed || !hasPayload {
				msg, _ := obj["message"].(string)
				if _, ok := obj["code"]; !ok {
					obj["code"] = businessCode(status, msg)
				}
				if _, ok := obj["request_id"]; !ok || obj["request_id"] == "" {
					obj["request_id"] = w.Header().Get("X-Request-Id")
				}
				if b, err := json.Marshal(obj); err == nil {
					w.buf.Reset()
					_, _ = w.buf.Write(b)
					_ = w.buf.WriteByte(0x0a)
				}
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
	_, _ = w.ResponseWriter.Write(w.buf.Bytes())
}

// withRequestID 为每个请求分配/透传 X-Request-Id，并包裹统一响应包中间件。
func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if rid == "" || len(rid) > 64 {
			rid = randomHex(16)
		}
		ew := &envelopeWriter{ResponseWriter: w}
		ew.Header().Set("X-Request-Id", rid)
		next.ServeHTTP(ew, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, rid)))
		s.flush(ew)
	})
}

// requestID 从上下文读取当前请求 ID。
func requestID(r *http.Request) string {
	v, _ := r.Context().Value(requestIDKey{}).(string)
	return v
}
