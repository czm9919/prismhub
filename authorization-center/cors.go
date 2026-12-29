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
// 开发期开放 Access-Control-Allow-Origin: *；生产环境应收窄为控制台域名白名单并仅经 HTTPS 暴露。
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-Id, X-Install-Id, X-Machine-Id, X-Nonce, X-Timestamp, X-Device-Token")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		h.Set("Access-Control-Expose-Headers", "X-Request-Id, X-Kid, X-Plugin-SHA256, X-Plugin-Sig")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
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
