package main

// 第二轮修 bug 的回归用例：全局 --timeout（M2）。
// 旧实现把 60s 写死在 NewClient 里，导出几 GB 的 zip/CSV、或从慢盘读 /api/raw
// 都会被 60 秒腰斩，而调用方无从调整；二进制结果恰恰是最需要长超时的场景。

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestResolveTimeout 验证超时解析规则：
// 显式 --timeout 一律生效（0=不限）；未显式给时二进制/导出类不限、其余 60s。
func TestResolveTimeout(t *testing.T) {
	normal := Command{Name: "status", Path: "/api/status", Method: "GET"}
	binary := Command{Name: "raw", Path: "/api/raw", Method: "GET"}
	exportCmd := Command{Name: "export", Path: "/api/export", Method: "POST"}

	cases := []struct {
		name     string
		cmd      Command
		seconds  int
		explicit bool
		want     time.Duration
	}{
		{"普通命令用默认60s", normal, 60, false, 60 * time.Second},
		{"二进制命令默认不限", binary, 60, false, 0},
		{"导出命令默认不限", exportCmd, 60, false, 0},
		{"显式超时对二进制也生效", binary, 5, true, 5 * time.Second},
		{"显式0表示不限", normal, 0, true, 0},
		{"显式300s", normal, 300, true, 300 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveTimeout(tc.cmd, tc.seconds, tc.explicit); got != tc.want {
				t.Errorf("resolveTimeout = %v，期望 %v", got, tc.want)
			}
		})
	}
}

// TestSetTimeoutAppliesToClient 验证 SetTimeout 真的写到了 http.Client 上。
func TestSetTimeoutAppliesToClient(t *testing.T) {
	c := NewClient("http://127.0.0.1:18898", "t")
	c.SetTimeout(7 * time.Second)
	if c.HTTP == nil || c.HTTP.Timeout != 7*time.Second {
		t.Fatalf("SetTimeout 未生效：%+v", c.HTTP)
	}
	// 0 表示不限，必须原样保留（不能被当成「用默认值」）。
	c.SetTimeout(0)
	if c.HTTP.Timeout != 0 {
		t.Fatalf("0 应表示不限，实际 %v", c.HTTP.Timeout)
	}
}

// TestTimeoutFlagCutsSlowRequest 端到端：--timeout 1 让慢接口按连接失败退出（码 4），
// 而不是无限等下去；错误文案要说明是请求失败，便于脚本判断。
func TestTimeoutFlagCutsSlowRequest(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(3 * time.Second):
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	var buf bytes.Buffer
	start := time.Now()
	code := run([]string{"--url", srv.URL, "--timeout", "1", "status"}, &buf)
	elapsed := time.Since(start)

	if code != 4 {
		t.Fatalf("超时应映射到退出码 4（连接失败），实际 %d；输出=%q", code, buf.String())
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("--timeout 1 应在 1 秒左右返回，实际耗时 %v", elapsed)
	}
	if !strings.Contains(buf.String(), "/api/status") {
		t.Errorf("错误信封应指明失败的请求路径，实际=%q", buf.String())
	}
}

// TestNegativeTimeoutRejected 负数超时是用法错误，退出码 2，且不发请求。
func TestNegativeTimeoutRejected(t *testing.T) {
	var buf bytes.Buffer
	code := run([]string{"--timeout", "-5", "status"}, &buf)
	if code != 2 {
		t.Fatalf("负数 --timeout 应返回退出码 2，实际 %d；输出=%q", code, buf.String())
	}
	if !strings.Contains(buf.String(), "timeout") {
		t.Errorf("提示应提到 --timeout，实际=%q", buf.String())
	}
}

// TestTimeoutGlobalFlagAccepted 确认 --timeout 已被注册为全局参数（--help 能列出），
// 避免以后重构 flag 集合时被悄悄删掉。
func TestTimeoutGlobalFlagAccepted(t *testing.T) {
	var buf bytes.Buffer
	if code := run([]string{"--help"}, &buf); code != 0 {
		t.Fatalf("--help 退出码=%d", code)
	}
	if !strings.Contains(buf.String(), "timeout") {
		t.Fatalf("--help 应列出 --timeout，实际=%q", buf.String())
	}
}
