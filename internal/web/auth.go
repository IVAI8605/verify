// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

// 本文件是 v3.0.0 从 server.go 抽出的登录节流逻辑（设计文档 §1.3）。
// 独立成文件是为了让「登录安全」这一块和路由/业务 handler 分开看，
// 逻辑本身未改动。

import (
	"time"

	"verify/internal/applog"
)

// loginFail 单个来源 IP 的失败窗口。
type loginFail struct {
	count     int
	windowAt  time.Time // 首次失败时间，超过 loginWindow 视为一轮
	lockedTil time.Time // 非零表示锁定截止时间
}

const (
	loginMaxFails = 5
	loginWindow   = time.Minute
	loginLockout  = 5 * time.Minute
	// basicMaxFails 是业务接口 Basic 认证（verifyctl/脚本）的独立阈值：
	// 旧的实现与登录页共用计数，脚本轮询旧口令 5 次就把登录页锁死 5 分钟。
	basicMaxFails = 30
	basicLockout  = 2 * time.Minute
)

// loginThrottleCheck 返回当前是否处于锁定状态（true=拒绝登录尝试）。
func (s *Server) loginThrottleCheck(ip string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	f, ok := s.loginFails[ip]
	if !ok {
		return false
	}
	now := time.Now()
	if !f.lockedTil.IsZero() {
		if now.Before(f.lockedTil) {
			return true
		}
		delete(s.loginFails, ip) // 锁定期结束，重新计数
		return false
	}
	if now.Sub(f.windowAt) > loginWindow {
		delete(s.loginFails, ip)
	}
	return false
}

// loginThrottleFail 记录一次失败；达到阈值则锁定。
func (s *Server) loginThrottleFail(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginFails == nil {
		s.loginFails = map[string]*loginFail{}
	}
	// 防御性清理：条目过多时整体重置（正常局域网场景远达不到）
	if len(s.loginFails) > 1000 {
		s.loginFails = map[string]*loginFail{}
	}
	now := time.Now()
	f, ok := s.loginFails[ip]
	if !ok || now.Sub(f.windowAt) > loginWindow {
		s.loginFails[ip] = &loginFail{count: 1, windowAt: now}
		return
	}
	f.count++
	if f.count >= loginMaxFails {
		f.lockedTil = now.Add(loginLockout)
		applog.Warn("登录失败过多（%s），锁定 %d 分钟", ip, int(loginLockout.Minutes()))
	}
}

// loginThrottleReset 登录成功后清零该 IP 的失败记录。
func (s *Server) loginThrottleReset(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	delete(s.loginFails, ip)
	delete(s.basicFails, ip)
}

// basicThrottleCheck/Fail/Reset 是业务接口 Basic 认证的独立节流：
// 失败只挡 Basic 路径本身（401），不连带锁登录页。
func (s *Server) basicThrottleCheck(ip string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	f, ok := s.basicFails[ip]
	if !ok {
		return false
	}
	now := time.Now()
	if !f.lockedTil.IsZero() {
		if now.Before(f.lockedTil) {
			return true
		}
		delete(s.basicFails, ip)
		return false
	}
	if now.Sub(f.windowAt) > loginWindow {
		delete(s.basicFails, ip)
	}
	return false
}

func (s *Server) basicThrottleFail(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.basicFails == nil {
		s.basicFails = map[string]*loginFail{}
	}
	if len(s.basicFails) > 1000 {
		s.basicFails = map[string]*loginFail{}
	}
	now := time.Now()
	f, ok := s.basicFails[ip]
	if !ok || now.Sub(f.windowAt) > loginWindow {
		s.basicFails[ip] = &loginFail{count: 1, windowAt: now}
		return
	}
	f.count++
	if f.count >= basicMaxFails {
		f.lockedTil = now.Add(basicLockout)
		applog.Warn("接口 Basic 认证失败过多（%s），该路径锁定 %d 分钟", ip, int(basicLockout.Minutes()))
	}
}
