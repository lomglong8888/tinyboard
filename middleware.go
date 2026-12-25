package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
)

// statusWriter 记录响应状态码与字节数，同时通过 Unwrap 暴露底层 ResponseWriter，
// 使 http.ResponseController 仍可设置写超时和刷新缓冲。
type statusWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// wrapMiddleware 组合访问日志、安全响应头与 panic 恢复。
func (a *App) wrapMiddleware(next http.Handler) http.Handler {
	return a.accessLog(a.securityHeaders(a.recoverer(next)))
}

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		// KaTeX 需要本地脚本与字体；其渲染结果使用行内 style 属性，因此单独放开 style-src-attr。
		// 管理页无刷新删除通过同源 fetch 调用 DELETE /api/messages/{id}，因此放开 connect-src 'self'。
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'; script-src 'self'; connect-src 'self'; font-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (a *App) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			// ErrAbortHandler 用于主动中止被截断的流式响应，交给 net/http 静默处理。
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			a.logger.Error("panic recovered",
				"panic", fmt.Sprint(rec),
				"method", r.Method,
				"path", r.URL.Path,
				"stack", string(debug.Stack()),
			)
			if sw, ok := w.(*statusWriter); ok && sw.wroteHeader {
				// 响应已开始写出，无法再改成 500；中止连接避免客户端误认为内容完整。
				panic(http.ErrAbortHandler)
			}
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}()
		next.ServeHTTP(w, r)
	})
}

// accessLog 只记录方法、路径、状态码、字节数与耗时；
// 不记录留言正文、查询字符串、完整 IP、管理 Token。
func (a *App) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		// 普通请求使用 30 秒写超时；流式接口会在每批数据写出前重置为 60 秒。
		if err := http.NewResponseController(sw).SetWriteDeadline(time.Now().Add(normalWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			a.logger.Debug("set request write deadline failed", "error", err)
		}
		defer func() {
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelInfo
			path := r.URL.Path
			if path == "/healthz" || path == "/readyz" || path == "/favicon.ico" || strings.HasPrefix(path, "/static/") {
				level = slog.LevelDebug
			}
			a.logger.Log(r.Context(), level, "request",
				"method", r.Method,
				"path", path,
				"status", status,
				"bytes", sw.bytes,
				"duration_ms", float64(time.Since(start).Microseconds())/1000,
			)
		}()
		next.ServeHTTP(sw, r)
	})
}

// clientIP 返回用于限流的客户端 IP。
// 只有直连对端属于可信代理时才解析 X-Forwarded-For，并从右向左跳过可信代理，
// 因此客户端伪造的左侧 XFF 条目不会被采信。
func (a *App) clientIP(r *http.Request) string {
	return clientIP(r, a.cfg.TrustedProxies)
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	peer, err := parseIP(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if !ipTrusted(peer, trusted) {
		return peer.String()
	}

	var hops []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(header, ",")...)
	}
	if len(hops) == 0 {
		return peer.String()
	}
	for i := len(hops) - 1; i >= 0; i-- {
		part := strings.TrimSpace(hops[i])
		if part == "" {
			continue
		}
		ip, parseErr := netip.ParseAddr(strings.Trim(part, "[]"))
		if parseErr != nil {
			// 链中存在畸形条目时不再向左信任，退回直连对端。
			return peer.String()
		}
		ip = ip.Unmap()
		if ipTrusted(ip, trusted) {
			continue
		}
		return ip.String()
	}
	return peer.String()
}

// parseIP 解析 RemoteAddr 形式（host:port 或裸 IP）的地址，支持 IPv4 与 IPv6。
func parseIP(raw string) (netip.Addr, error) {
	s := strings.TrimSpace(raw)
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, err
	}
	return addr.Unmap(), nil
}

func ipTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// isCrossSiteRequest 防止跨站表单滥用：
// 浏览器发起的跨站 POST 会携带 Origin（或 Referer / Sec-Fetch-Site），
// 只要来源主机与当前 Host 不一致就拒绝；curl 等命令行客户端不带这些头部，可正常使用。
func isCrossSiteRequest(r *http.Request) bool {
	fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if fetchSite == "cross-site" {
		return true
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			// 某些浏览器（例如配合 no-referrer 等隐私策略）对同源表单 POST 也会发送 Origin: null；
			// 仅在浏览器 Fetch Metadata 明确声明 same-origin 时放行。
			return fetchSite != "same-origin"
		}
		return !originMatchesHost(origin, r.Host)
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return !refererMatchesHost(referer, r.Host)
	}
	return false
}

func originMatchesHost(rawURL, reqHost string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	// Origin 头部按规范只有 scheme + host + port，不接受路径或用户信息等变体。
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	return hostMatchesRequest(u.Host, reqHost)
}

// refererMatchesHost 与 originMatchesHost 类似，但 Referer 是完整页面 URL，允许路径与查询参数。
func refererMatchesHost(rawURL, reqHost string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	return hostMatchesRequest(u.Host, reqHost)
}

func hostMatchesRequest(rawHost, reqHost string) bool {
	originHost, originPort, ok := canonicalHostPort(rawHost)
	if !ok {
		return false
	}
	reqName, reqPort, ok := canonicalHostPort(reqHost)
	if !ok {
		return false
	}
	return originHost == reqName && originPort == reqPort
}

// canonicalHostPort 统一主机名大小写，并忽略默认的 80/443 端口，
// 因为反向代理终止 TLS 后应用看到的请求 scheme 可能不同于浏览器的 Origin scheme。
func canonicalHostPort(hostport string) (host, port string, ok bool) {
	u, err := url.Parse("http://" + hostport)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" {
		return "", "", false
	}
	host = strings.ToLower(u.Hostname())
	port = u.Port()
	if port == "80" || port == "443" {
		port = ""
	}
	return host, port, true
}
