package fsbrowse

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// respondSocket 起一个「按固定 JSON 回一次」的 unix socket，模拟宿主 API。
// 每次连接都回同一段 body，够验证「成功/失败」两种态。
func respondSocket(t *testing.T, path, body string) (stop func()) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("监听临时 socket 失败：%v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, 4096)
				_, _ = conn.Read(buf)
				resp := "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: " +
					itoa(len(body)) + "\r\n\r\n" + body
				_, _ = conn.Write([]byte(resp))
			}(c)
		}
	}()
	return func() { _ = ln.Close() }
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestAuthorizedNeverFallsBackToEnvAfterAPISuccess 锁住 v4.10.7 的修复。
//
// 缺陷形状（通传项目实测到同一形状，我们自查发现）：
// 环境变量 TRIM_DATA_ACCESSIBLE_PATHS 只在进程启动时注入。用户撤销授权后若应用没重启，
// env 仍是旧值；此时 API 一旦失败，旧实现回落到 env，把「已撤销的目录」又列出来。
//
// 规则：API 成功过一次后，失败只能沿用上次成功的结果（标 api-stale），绝不回落到 env。
func TestAuthorizedNeverFallsBackToEnvAfterAPISuccess(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "share")
	other := filepath.Join(dir, "other")
	for _, d := range []string{shared, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sock := filepath.Join(dir, "api.sock")

	oldSock, oldTO, oldTTL := apiSocketPath, apiTimeout, discoverTTL
	// TTL 设长：本用例直接驱动 doRefreshAuthorized（同步刷新），
	// 避免「过期先返回旧值 + 后台刷新」把断言时机搅乱。
	apiSocketPath, apiTimeout, discoverTTL = sock, 300*time.Millisecond, time.Hour
	t.Setenv("TRIM_API_TOKEN", "test-token")
	// env 里放「另一个目录」，用来区分「用了 env」还是「用了 API 结果」
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", other)
	discoverMu.Lock()
	apiEverOK, lastGood, lastGoodAt = false, nil, time.Time{}
	discoverMu.Unlock()
	ResetDiscoverCache()
	t.Cleanup(func() {
		refreshMu.Lock()
		refreshMu.Unlock()
		apiSocketPath, apiTimeout, discoverTTL = oldSock, oldTO, oldTTL
		discoverMu.Lock()
		apiEverOK, lastGood, lastGoodAt = false, nil, time.Time{}
		discoverMu.Unlock()
		ResetDiscoverCache()
	})

	// ① API 成功返回 shared → 用 API 结果，不用 env
	stop := respondSocket(t, sock, `{"reqId":"1","code":0,"msg":"","data":{"paths":["`+shared+`"]}}`)
	doRefreshAuthorized(context.Background())
	got, src, _ := discoverWithSource(context.Background())
	if len(got) != 1 || got[0] != shared || src != "api" {
		t.Fatalf("首轮应取 API 结果 %s（source=api），实际 %v / %s", shared, got, src)
	}
	stop()

	// ② API 失败（socket 已关）→ 必须沿用上次成功值，不能回落到 env 里的 other
	doRefreshAuthorized(context.Background())
	got2, src2, note2 := discoverWithSource(context.Background())
	if len(got2) != 1 || got2[0] != shared {
		t.Fatalf("API 失败后应沿用上次成功清单 %s，实际 %v（回落到 env 就说明修复失效）", shared, got2)
	}
	if src2 != "api-stale" {
		t.Fatalf("source 应为 api-stale，实际 %s（note=%s）", src2, note2)
	}

	// ③ 再让 API 成功但返回空 → 空是权威答案，必须清空（不能留旧值，也不能回落 env）
	stop3 := respondSocket(t, sock, `{"reqId":"1","code":0,"msg":"","data":{"paths":[]}}`)
	doRefreshAuthorized(context.Background())
	got3, src3, _ := discoverWithSource(context.Background())
	if len(got3) != 0 || src3 != "api" {
		t.Fatalf("API 返回空应清空清单（source=api），实际 %v / %s", got3, src3)
	}
	stop3()
}

// TestAuthorizedColdStartStillUsesEnv 保证老行为不倒退：
// 从未成功拿到过 API 清单时（例如没有 token 的老实例），仍然用 env 兜底。
func TestAuthorizedColdStartStillUsesEnv(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "share")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	oldSock, oldTO := apiSocketPath, apiTimeout
	apiSocketPath, apiTimeout = filepath.Join(dir, "missing.sock"), 200*time.Millisecond
	t.Setenv("TRIM_API_TOKEN", "test-token")
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", shared)
	discoverMu.Lock()
	apiEverOK, lastGood, lastGoodAt = false, nil, time.Time{}
	discoverMu.Unlock()
	ResetDiscoverCache()
	t.Cleanup(func() {
		refreshMu.Lock()
		refreshMu.Unlock()
		apiSocketPath, apiTimeout = oldSock, oldTO
		discoverMu.Lock()
		apiEverOK, lastGood, lastGoodAt = false, nil, time.Time{}
		discoverMu.Unlock()
		ResetDiscoverCache()
	})

	got, src, _ := discoverWithSource(context.Background())
	if len(got) != 1 || got[0] != shared || src != "env" {
		t.Fatalf("冷启动应回落到 env（source=env），实际 %v / %s", got, src)
	}
}
