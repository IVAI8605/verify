package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGatewayUserOnlyOnGatewayConn 锁定安全边界：X-Trim-* 头只在网关 Socket 连接
// （ConnContext 注入 WithGatewayConn）上可信；普通 TCP 请求即使带全这些头也不当身份，
// 防止有人直连 127.0.0.1 端口伪造 X-Trim-Isadmin=true 冒充管理员。
func TestGatewayUserOnlyOnGatewayConn(t *testing.T) {
	mk := func(gateway bool) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.Header.Set("X-Trim-Userid", "1000")
		r.Header.Set("X-Trim-Isadmin", "true")
		r.Header.Set("X-Trim-Username", "admin")
		if gateway {
			r = r.WithContext(WithGatewayConn(r.Context()))
		}
		return r
	}

	// TCP 直连（无网关标记）：不可信
	if IsGatewayConn(mk(false)) {
		t.Fatal("TCP 请求不应被判定为网关连接")
	}
	if u, ok := GatewayUserFrom(mk(false)); ok {
		t.Fatalf("TCP 直连伪造的 X-Trim 头不应被信任，却返回了 %+v", u)
	}

	// 网关 Socket 连接：可信，且解析正确
	if !IsGatewayConn(mk(true)) {
		t.Fatal("网关连接应被判定为网关")
	}
	u, ok := GatewayUserFrom(mk(true))
	if !ok {
		t.Fatal("网关连接应返回可信用户上下文")
	}
	if u.UID != "1000" || !u.IsAdmin || u.Username != "admin" {
		t.Fatalf("用户头解析错误：%+v", u)
	}
}
