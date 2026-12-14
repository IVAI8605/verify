// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package fsbrowse

// 实时查询「应用共享授权目录」——官方开放 API。
//
// 为什么不用环境变量 TRIM_DATA_ACCESSIBLE_PATHS 当唯一真源：它只在进程启动时注入，
// 用户刚在「系统设置 → 应用 → 查重助手 → 可访问文件」里加的目录，不改环境变量就看不到，
// 只能靠重启应用刷新——而飞牛上其它应用是不需要重启的（授权是内核 ACL，立即生效）。
// 2026-12-14 用户指出这一点，实测确认：
//   - socket /var/run/trim_open_gateway_apiscope.socket 存在；
//   - 应用用户连不上（Permission denied），因为应用包没声明 api-scope；
//   - root 能连，但没 token 返回 401。
// 所以在 config/resource 声明 trim.file.sharedAccess 后，平台会放行 socket 并注入
// TRIM_API_TOKEN，本文件即用它在每次刷新时实时取清单；取不到再退回环境变量。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	apiEndpoint = "/api/v1/trimapp"
	apiReqName  = "trim.file.getSharedAccessibleFolders"
	apiAppName  = "verify"
)

// 这两个是变量而不是常量：单测要指向临时 socket、把超时压到毫秒级，
// 否则测一次要真等 3 秒。
var (
	apiSocketPath = "/var/run/trim_open_gateway_apiscope.socket"
	apiTimeout    = 3 * time.Second
)

// sharedAccessResp 是 trim.file.getSharedAccessibleFolders 的响应体。
// 官方文档：成功时 code=0，data.paths 为授权目录列表。
type sharedAccessResp struct {
	ReqID string `json:"reqId"`
	Code  int    `json:"code"`
	Msg   string `json:"msg"`
	Data  struct {
		Paths []string `json:"paths"`
	} `json:"data"`
}

// querySharedAccessibleFolders 走宿主开放 API 实时取授权目录。
// 返回 error 表示这条路当前不可用（未声明 scope / 未注入 token / socket 不通 / 非 0 业务码），
// 由调用方决定是否退回环境变量。
func querySharedAccessibleFolders(ctx context.Context) ([]string, error) {
	token := strings.TrimSpace(os.Getenv("TRIM_API_TOKEN"))
	if token == "" {
		return nil, fmt.Errorf("没有 TRIM_API_TOKEN（应用包未声明 api-scope 或不在飞牛环境）")
	}
	if _, err := os.Stat(apiSocketPath); err != nil {
		return nil, fmt.Errorf("宿主 API socket 不可用：%v", err)
	}

	body, err := json.Marshal(map[string]any{
		"reqId":   fmt.Sprintf("%d", time.Now().UnixNano()),
		"req":     apiReqName,
		"appName": apiAppName,
		"data":    map[string]any{},
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()

	// 只连本地 unix socket，不走任何网络
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", apiSocketPath)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: apiTimeout}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+apiEndpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用宿主 API 失败：%v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out sharedAccessResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("宿主 API 响应解析失败（HTTP %d）：%v", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		return nil, fmt.Errorf("宿主 API 拒绝（HTTP %d / code %d）：%s", resp.StatusCode, out.Code, out.Msg)
	}
	return out.Data.Paths, nil
}
