package main

import "testing"

// TestForceLoopback 锁定网关模式的本机端口收敛：绝不允许 0.0.0.0 / 空 host 泄漏成对外监听。
func TestForceLoopback(t *testing.T) {
	cases := []struct{ in, want string }{
		{":18898", "127.0.0.1:18898"},
		{"0.0.0.0:18898", "127.0.0.1:18898"},
		{"[::]:18898", "127.0.0.1:18898"},
		{"127.0.0.1:18898", "127.0.0.1:18898"},
		{"203.0.113.5:18898", "203.0.113.5:18898"}, // 显式地址保留（网关模式由 cmd/main 传 127.0.0.1）
		{"garbage", "127.0.0.1:18898"},
	}
	for _, c := range cases {
		if got := forceLoopback(c.in); got != c.want {
			t.Errorf("forceLoopback(%q)=%q，期望 %q", c.in, got, c.want)
		}
	}
}
