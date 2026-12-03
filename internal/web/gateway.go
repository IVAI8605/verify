package web

import (
	"context"
	"net/http"
)

// gatewayCtxKey 标记「这条请求来自统一网关的 Unix Socket 连接」。
// 只有 main.go 在 Unix listener 的 http.Server.ConnContext 回调里注入它；
// TCP listener 不注入，因此 TCP 直连（哪怕伪造 X-Trim-* 头）永远拿不到可信身份。
// 用连接级标记而不是「remoteAddress 为空」之类隐式判据，避免环境/内核行为差异误判。
type gatewayCtxKey struct{}

// WithGatewayConn 在 request context 上标记该连接来自网关 Unix Socket。
func WithGatewayConn(ctx context.Context) context.Context {
	return context.WithValue(ctx, gatewayCtxKey{}, true)
}

// IsGatewayConn 判断当前请求是否来自网关 Socket 连接。
func IsGatewayConn(r *http.Request) bool {
	v, _ := r.Context().Value(gatewayCtxKey{}).(bool)
	return v
}

// GatewayUser 是统一网关转发的可信用户上下文。
type GatewayUser struct {
	UID      string
	IsAdmin  bool
	Username string
}

// IsGatewayAdmin 判断请求是否来自统一网关且携带 NAS 管理员身份（v4.8.5 分层鉴权）。
// 只有网关 Socket 连接（ConnContext 标记）才采信 X-Trim-Isadmin——TCP 直连
// 即使伪造该头也永远拿不到管理员身份（防端口直连绕过应用密码）。
func IsGatewayAdmin(r *http.Request) bool {
	u, ok := GatewayUserFrom(r)
	return ok && u.IsAdmin
}

// GatewayUserFrom 仅当请求来自网关 Socket 连接时返回网关转发的用户头，第二返回值为 false
// 表示「不是网关连接、头不可信」。当前应用保留自身密码鉴权，本函数作为读取点备用，
// 默认不参与鉴权判定（单用户 NAS 工具，令牌即管理凭据，不引入多用户 Header 鉴权）。
func GatewayUserFrom(r *http.Request) (GatewayUser, bool) {
	if !IsGatewayConn(r) {
		return GatewayUser{}, false
	}
	return GatewayUser{
		UID:      r.Header.Get("X-Trim-Userid"),
		IsAdmin:  r.Header.Get("X-Trim-Isadmin") == "true",
		Username: r.Header.Get("X-Trim-Username"),
	}, true
}
