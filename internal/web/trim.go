// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"verify/internal/engine"
	"verify/internal/store"
)

// probeMemberSig 成员集合的稳定签名（排序后哈希），用于探测缓存键——
// 成员被替换/重编码后旧边界不能继续命中（v4.6.26）。
func probeMemberSig(paths []string) string {
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// probeMemberContentSig 成员内容的稳定签名（排序后 size+mtime 哈希，v4.6.36）。
// 路径与时长都相同的「原地替换」只有内容签名能区分。
func probeMemberContentSig(paths []string) string {
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	parts := make([]string, 0, len(sorted))
	for _, p := range sorted {
		fi, err := os.Stat(p)
		if err != nil {
			parts = append(parts, p+"|-")
			continue
		}
		parts = append(parts, p+"|"+strconv.FormatInt(fi.Size(), 10)+"|"+strconv.FormatInt(fi.ModTime().UnixNano(), 10))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// probeMemberSigFmt 时长集合的稳定签名（排序后哈希）。
func probeMemberSigFmt(vals []float64) string {
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	parts := make([]string, len(sorted))
	for i, v := range sorted {
		parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// handleTrim 批量剪除片头（v1.16）：POST /api/trim {jobs:[{path,group_key,offset,mode,replace,duration}]}。
func (s *Server) handleTrim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	// v3.10.8（P1-1）：剪除会生成新文件并隔离原文件，扫描进行中执行会让索引与磁盘错位
	if s.scanBusy(w) {
		return
	}
	var body struct {
		Jobs []engine.TrimJob `json:"jobs"`
		// AllowHardlink 为 true 时本次剪除放行硬链接文件（v4.6.0），默认跳过。
		AllowHardlink bool `json:"allow_hardlink"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, errorResponse{Error: friendlyDecodeError(err)})
		return
	}
	if len(body.Jobs) == 0 {
		writeJSON(w, 400, errorResponse{Error: "缺少任务"})
		return
	}
	for i := range body.Jobs {
		if body.Jobs[i].Mode != "precise" {
			body.Jobs[i].Mode = "fast"
		}
	}
	var opts []engine.OpOption
	if body.AllowHardlink {
		opts = append(opts, engine.WithAllowHardlink())
	}
	writeJSON(w, 200, toTrimResultResp(s.e.TrimIntros(r.Context(), body.Jobs, opts...)))
}

// handleTrimLog 剪除记录：GET /api/trim/log?limit=100。
func (s *Server) handleTrimLog(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	log, err := s.st.ListTrimLog(r.Context(), limit)
	if err != nil {
		writeJSON(w, 500, errorResponse{Error: err.Error()})
		return
	}
	if log == nil {
		log = []store.TrimLogEntry{}
	}
	writeJSON(w, 200, trimLogResponse{Log: log})
}

// handleTrimProbe 边界探测（v1.16 引入 16.6）：POST /api/trim/probe {group_key, paths, durations, threshold}。
// 结果按组缓存，重复打开面板不重算。
func (s *Server) handleTrimProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	var body struct {
		GroupKey  string    `json:"group_key"`
		Paths     []string  `json:"paths"`
		Durations []float64 `json:"durations"`
		Threshold float64   `json:"threshold"`
		Force     bool      `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, errorResponse{Error: friendlyDecodeError(err)})
		return
	}
	if body.GroupKey == "" || len(body.Paths) < 2 {
		writeJSON(w, 400, errorResponse{Error: "缺少分组或成员不足"})
		return
	}
	// v4.6.13：探测会把路径直接交给 ffmpeg 读，必须走与 trim 相同的三步防线，
	// 否则卷外路径/软链逃逸可让 ffmpeg 去读受管卷外的文件。缓存命中放在校验之后。
	for _, p := range body.Paths {
		if !s.e.ValidPath(p) {
			writeJSON(w, 400, errorResponse{Error: "成员路径不在受管卷内或无法解析：" + p})
			return
		}
	}
	if body.Threshold <= 0 {
		body.Threshold = s.cfg.Get().AudioThreshold
	}
	// v4.6.26：缓存键必须含阈值与成员集合——旧键只有 group_key，改了片头秒数/成员
	// 被替换后旧边界被当成新参数的结果回填，用户点「确认替换」就把片头切错位置。
	// durations 也进键：TrimProbeBoundary 用它选基准成员、算上界，
	// 重编码不改路径只改时长，签名不变仍会命中旧边界（v4.6.26 补）。
	// v4.6.36：再补成员内容签名（size+mtime）——同路径文件被原地替换（重编码、
	// 剪掉片头的新版本）时路径与时长都可能不变，旧边界仍会命中，用户按错位置剪。
	cacheKey := body.GroupKey + "|" + strconv.FormatFloat(body.Threshold, 'f', -1, 64) +
		"|" + probeMemberSig(body.Paths) + "|" + probeMemberSigFmt(body.Durations) +
		"|" + probeMemberContentSig(body.Paths)
	if !body.Force {
		if sec, st, ok := s.st.GetTrimProbe(r.Context(), cacheKey); ok && st == "ok" {
			writeJSON(w, 200, trimProbeResponse{Boundary: sec, Status: st, Cached: true})
			return
		}
	}
	sec, st := s.e.TrimProbeBoundary(r.Context(), body.Paths, body.Durations, body.Threshold)
	_ = s.st.SaveTrimProbe(r.Context(), cacheKey, sec, st)
	writeJSON(w, 200, trimProbeResponse{Boundary: sec, Status: st, Cached: false})
}
