package web

// CSRF 防线（v3.10.6 SEC-1 建立，v4.9.16 修统一网关 403）。
// 从 server.go 拆出来：server.go 已过 2000 行，写请求守卫属于独立关注点。

import (
	"net/http"
	"net/url"
	"strings"
)

// sameSiteRequest 判断写请求是否来自同源页面（v3.10.6 SEC-1）。
// 优先用 Sec-Fetch-Site（浏览器强制写入、脚本无法伪造）；缺失时回退 Origin/Referer 与 Host 比对。
// 三者都没有说明不是浏览器发起的（curl、本机脚本），按放行处理。
func sameSiteRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "":
		// 继续走 Origin/Referer 回退判断
	case "same-origin", "none":
		return true
	default:
		// same-site / cross-site：同站不同端口也算 same-site，正是要挡的场景
		return false
	}
	ref := r.Header.Get("Origin")
	if ref == "" {
		ref = r.Header.Get("Referer")
	}
	if ref == "" {
		return true
	}
	u, err := url.Parse(ref)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// csrfGuard 是全站写请求的 CSRF 防线（v3.10.6 SEC-1）。
// 之前只有 SameSite=Lax：同一台 NAS 上另一个端口的服务（Jellyfin、下载器）发起的
// 表单 POST 仍会带上 Cookie，用 text/plain 发送即属简单请求、不触发预检。
// 这里两道判定：来源必须是同源页面；Cookie 会话还必须带自定义头 X-Requested-With
// （跨站表单设不了自定义头）。Bearer / ?token= 客户端不受影响。
func (s *Server) csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w)
		if !stateChangingMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		// 明确的跨站/同站跨端口来源，网关连接也一律拒（兜底，不依赖下面分支）。
		switch r.Header.Get("Sec-Fetch-Site") {
		case "cross-site", "same-site":
			s.recordDenied(r, "跨站写请求被拒")
			writeJSON(w, http.StatusForbidden, errorResponse{Error: "跨站写请求已被拒绝"})
			return
		}
		if ok, why := gatewayWriteAllowed(r); ok {
			next.ServeHTTP(w, r)
			return
		} else if why != "" {
			s.recordDenied(r, why)
			writeJSON(w, http.StatusForbidden, errorResponse{Error: "缺少请求标记，跨站写请求已被拒绝"})
			return
		}
		if !sameSiteRequest(r) {
			// v3.17.4（F-21）：403 也留档，写清是跨站来源还是缺请求标记。
			s.recordDenied(r, "跨站写请求被拒")
			writeJSON(w, http.StatusForbidden, errorResponse{Error: "跨站写请求已被拒绝"})
			return
		}
		if s.cookieAuthed(r) && r.Header.Get("X-Requested-With") != "verify" {
			s.recordDenied(r, "写请求缺少 X-Requested-With 标记")
			writeJSON(w, http.StatusForbidden, errorResponse{Error: "缺少请求标记，跨站写请求已被拒绝"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
