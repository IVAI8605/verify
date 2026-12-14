package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"verify/internal/config"
	"verify/internal/store"
)

// TestCSRFGuardGatewayConn 锁定上架审核打回的那条：经统一网关的写请求必须放行。
//
// 背景（2026-12-12 审核驳回）：网关反代会改写 Host，应用侧看到的是 localhost/socket 名，
// 而 Origin 是 NAS 访问地址（https://nas:5666）。旧实现拿 Origin.host == r.Host 判同源，
// 这条链路上永远不相等 → 添加扫描目录、设密码、启动扫描全部 403「跨站写请求已被拒绝」。
func TestCSRFGuardGatewayConn(t *testing.T) {
	dir := t.TempDir()
	m, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatalf("打开测试库失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &Server{cfg: m, st: st} // recordDenied 会写审计，st 不能为空
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := s.csrfGuard(next)

	// 每个用例一个独立源 IP：recordDenied 按 IP 做 1 分钟节流，
	// 共用默认 IP 会把别的用例（TestCSRFDeniedRecorded）的留痕窗口吃掉。
	n := 0
	mk := func(gateway bool, origin, secFetch, xrw string) *http.Request {
		n++
		r := httptest.NewRequest(http.MethodPost, "/api/scan", nil)
		r.RemoteAddr = fmt.Sprintf("10.99.0.%d:34567", n)
		r.Host = "localhost" // 网关改写后的 Host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if secFetch != "" {
			r.Header.Set("Sec-Fetch-Site", secFetch)
		}
		if xrw != "" {
			r.Header.Set("X-Requested-With", xrw)
		}
		if gateway {
			r = r.WithContext(WithGatewayConn(r.Context()))
		}
		return r
	}

	cases := []struct {
		name string
		req  *http.Request
		want int
	}{
		// 网关连接 + NAS Origin（与 Host 不同）+ 应用自定义头 → 必须放行
		{"网关连接正常写请求", mk(true, "https://nas.example:5666", "", "verify"), http.StatusOK},
		// 网关连接但缺自定义头 → 挡（跨站表单设不了这个头）
		{"网关连接缺 X-Requested-With", mk(true, "https://nas.example:5666", "", ""), http.StatusForbidden},
		// 明确的跨站来源 → 一律挡，网关连接也不例外
		{"网关连接但来源 cross-site", mk(true, "https://evil.example", "cross-site", "verify"), http.StatusForbidden},
		{"网关连接但来源 same-site", mk(true, "https://nas.example:8080", "same-site", "verify"), http.StatusForbidden},
		// TCP 直连（无网关标记）仍走老的 Origin/Host 比对：不一致就挡
		{"TCP 直连跨源", mk(false, "https://nas.example:5666", "", "verify"), http.StatusForbidden},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, c.req)
		if w.Code != c.want {
			t.Errorf("%s：期望 %d，实际 %d（body=%s）", c.name, c.want, w.Code, w.Body.String())
		}
	}
}
