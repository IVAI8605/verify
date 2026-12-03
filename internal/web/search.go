// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package web

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"verify/internal/applog"
	"verify/internal/search"
	"verify/internal/store"
)

// searchQuery 把 URL 参数转成 search.Query（v2.10.0）。
func searchQuery(r *http.Request) search.Query {
	q := r.URL.Query()
	qp := search.Query{
		Text:          strings.TrimSpace(q.Get("q")),
		Mode:          strings.TrimSpace(q.Get("mode")),
		CaseSensitive: boolParam(r, "case", false),
		MinSize:       intParam(r, "min_size", 0, 0, 1<<50),
		MaxSize:       intParam(r, "max_size", 0, 0, 1<<50),
		Dir:           strings.TrimSpace(q.Get("dir")),
		Sort:          strings.TrimSpace(q.Get("sort")),
		Order:         strings.TrimSpace(q.Get("order")),
		Offset:        int(intParam(r, "offset", 0, 0, 100000000)),
		Limit:         int(intParam(r, "limit", 200, 1, 2000)),
		// v3.20.0：滚动加载用 keyset 游标；count_only 只要总数。
		Cursor:    strings.TrimSpace(q.Get("cursor")),
		CountOnly: boolParam(r, "count_only", false),
	}
	// 时间参数用毫秒（与其它接口一致），内部转纳秒
	qp.Since = intParam(r, "since_ms", 0, 0, 1<<40) * int64(time.Millisecond)
	qp.Until = intParam(r, "until_ms", 0, 0, 1<<40) * int64(time.Millisecond)
	// v4.6.26：空 mode 是默认子串语义（buildMatcher 的 default 分支），
	// 必须归一化——此前只认字面量 "substring"，脚本/curl 不传 mode 时被 400 挡下。
	if qp.Mode == "" {
		qp.Mode = "substring"
	}
	// 目录限定统一 Clean + 去尾斜杠，索引路径与 SQL 降级路径口径一致（I2）。
	if qp.Dir != "" {
		qp.Dir = filepath.Clean(qp.Dir)
	}
	for _, e := range strings.Split(q.Get("ext"), ",") {
		if e = strings.TrimSpace(e); e != "" {
			qp.Exts = append(qp.Exts, e)
		}
	}
	if qp.Sort == "" {
		qp.Sort = "name"
	}
	if qp.Order == "" {
		qp.Order = "asc"
	}
	return qp
}

// handleFileSearch GET /api/search — 文件名/路径搜索（v2.10.0）。
// 索引就绪时走内存索引；未就绪或超上限降级时回退 SQL LIKE，并在响应里标注。
func (s *Server) handleFileSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	qp := searchQuery(r)
	if qp.Text == "" {
		// 空关键词也必须回同一个 struct：此前回的是只有 total/items/ready 的
		// searchItemsResponse，于是「打开搜索页的默认请求」拿不到 files/next_cursor，
		// 按 /api/search 取 files 的外部脚本会读到 undefined。
		writeJSON(w, 200, searchSQLResponse{Total: 0, Items: []search.Item{}, Files: []search.Item{}, Ready: s.searchIndex.Ready()})
		return
	}
	// 目录限定必须是受管扫描目录，避免拿搜索接口探测任意路径
	if qp.Dir != "" {
		cfg := s.cfg.Get()
		if !pathUnderRoots(qp.Dir, cfg.Volumes) {
			writeJSON(w, 400, errorResponse{Error: "目录不在扫描范围内"})
			return
		}
	}
	// 扫描后数据可能变化，这里做一次轻量检查，必要时重建（旧索引继续服务）。
	// v4.6.23：重建放后台——此前在请求里同步跑全表 SELECT + 百万级排序，搜索会挂十几秒。
	// v4.6.26：ctx 必须脱离请求生命周期——r.Context() 在 handler 返回瞬间被取消，
	// 后台重建第一行 COUNT 就失败，「改名后搜索命中旧路径」依旧存在。
	go s.searchIndex.RebuildIfStale(context.WithoutCancel(r.Context()), s.st.DB(), s.st.DataVersion())

	res := s.searchIndex.Query(qp)
	notice := ""
	// v4.6.23：先把编译错误抛出去，再考虑回退——回退会覆盖 res，
	// 非法正则/通配符被吞成「子串搜索」返回 0 条，与 v4.6.14 的 400 承诺相反。
	if res.Err != nil {
		writeJSON(w, 400, errorResponse{Error: "搜索模式无效：" + res.Err.Error()})
		return
	}
	// v4.6.26：降级看「真的超出内存上限」或「索引还没有任何条目」（启动构建窗口，
	// 旧实现按 Ready() 会走 SQL 回退返回真实结果；只看 Degraded() 会让这个窗口
	// 查空索引返回假空结果）。
	if s.searchIndex.Degraded() || s.searchIndex.Empty() {
		// 正则/通配符在降级下无法等价实现，直接回 400 而不是静默按子串处理。
		if qp.Mode != "substring" {
			writeJSON(w, 400, errorResponse{Error: "索引未就绪（库较大），暂只支持子串搜索"})
			return
		}
		res = s.searchSQLFallback(r.Context(), qp)
		// v4.6.45：写明降级分支的排序口径（写死 ORDER BY name），
		// 否则用户按体积/时间排序时拿到按名称排的还以为排序坏了。
		notice = "索引超出内存上限，已回退数据库模糊匹配（排序按名称，仅支持子串）"
	}
	// v4.6.10：正则/通配符编译失败时 search.Result.Items 为 nil，直接写进响应会
	// 变成 "items":null，前端 st.items.length 会抛 TypeError 崩掉搜索页。
	// 统一兜成空数组。
	if res.Items == nil {
		res.Items = []search.Item{}
	}
	// v4.6.14：正则/通配符编译失败回 400，带中文原因，不再伪装成降级空结果。
	if res.Err != nil {
		writeJSON(w, 400, errorResponse{Error: "搜索模式无效：" + res.Err.Error()})
		return
	}

	writeJSON(w, 200, searchSQLResponse{
		Total:     res.Total,
		TookMs:    res.Took.Milliseconds(),
		Truncated: res.Truncated,
		Degraded:  res.Degraded || notice != "",
		Ready:     s.searchIndex.Ready(),
		Items:     res.Items,
		// v3.20.0：下一页游标；空串表示已经到底。
		NextCursor: res.NextCursor,
		// files 保留旧 /api/search 的字段名，兼容已有脚本调用
		Files:  res.Items,
		Notice: notice,
	})
}

// searchSQLFallback 在索引不可用时直接查 files 表（只支持子串）。
func (s *Server) searchSQLFallback(ctx context.Context, qp search.Query) search.Result {
	start := time.Now()
	kw := "%" + store.EscapeLike(strings.ToLower(qp.Text)) + "%"
	// v3.17.4（F-12）：关键字里的 % 与 _ 是普通字符，转义后再当子串匹配。
	where := `status='active' AND (lower(name) LIKE ? ESCAPE '\' OR lower(path) LIKE ? ESCAPE '\')`
	args := []any{kw, kw}
	if len(qp.Exts) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(qp.Exts)), ",")
		where += ` AND lower(ext) IN (` + ph + `)`
		for _, e := range qp.Exts {
			args = append(args, strings.ToLower(strings.TrimPrefix(e, ".")))
		}
	}
	// v4.6.x（I2-b）：降级 SQL 路径此前完全没拼 dir 条件，按目录搜索会混入全库文件。
	// 用「等于目录本身 / 以 "目录/" 为前缀」限定边界。
	// 不用 LIKE：SQLite 的 LIKE 对 ASCII 大小写不敏感，会把 /v/A/ 算进 dir=/v/a，
	// 与索引路径的 strings.HasPrefix（区分大小写）口径不一致（Minor M2）。
	// substr 前缀比较逐字符、区分大小写，与 HasPrefix(path, dir+"/") 完全等价。
	if qp.Dir != "" {
		d := filepath.Clean(qp.Dir)
		prefix := d + "/"
		where += ` AND (path = ? OR substr(path,1,length(?)) = ?)`
		args = append(args, d, prefix, prefix)
	}
	if qp.MinSize > 0 {
		where += ` AND size>=?`
		args = append(args, qp.MinSize)
	}
	if qp.MaxSize > 0 {
		where += ` AND size<=?`
		args = append(args, qp.MaxSize)
	}
	if qp.Since > 0 {
		where += ` AND mtime>=?`
		args = append(args, qp.Since)
	}
	if qp.Until > 0 {
		where += ` AND mtime<?`
		args = append(args, qp.Until)
	}

	var total int
	if err := s.st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE `+where, args...).Scan(&total); err != nil {
		return search.Result{Degraded: true, Took: time.Since(start)}
	}
	if qp.CountOnly {
		return search.Result{Total: total, Degraded: true, Took: time.Since(start)}
	}
	// 降级模式没有内存排序，游标用 "o:<offset>" 表示下次从哪里继续（v3.20.0）。
	off := qp.Offset
	if strings.HasPrefix(qp.Cursor, "o:") {
		if n, err := strconv.Atoi(strings.TrimPrefix(qp.Cursor, "o:")); err == nil && n >= 0 {
			off = n
		}
	}
	// #nosec G202 -- WHERE 子串只由固定片段与占位符拼接，值全部走参数绑定
	rows, err := s.st.DB().QueryContext(ctx, `SELECT id, name, path, ext, size, mtime, volume FROM files WHERE `+where+
		` ORDER BY name LIMIT ? OFFSET ?`, append(args, qp.Limit, off)...)
	if err != nil {
		return search.Result{Degraded: true, Took: time.Since(start)}
	}
	defer func() { _ = rows.Close() }()
	items := make([]search.Item, 0, qp.Limit)
	for rows.Next() {
		var it search.Item
		if err := rows.Scan(&it.ID, &it.Name, &it.Path, &it.Ext, &it.Size, &it.Mtime, &it.Volume); err != nil {
			return search.Result{Degraded: true, Took: time.Since(start)}
		}
		items = append(items, it)
	}
	more := total > off+len(items)
	next := ""
	if more {
		next = "o:" + strconv.Itoa(off+len(items))
	}
	return search.Result{
		Total:      total,
		Items:      items,
		Degraded:   true,
		Truncated:  more,
		NextCursor: next,
		Took:       time.Since(start),
	}
}

// handleSearchStatus GET /api/search/status — 索引条目数、构建状态、降级标记。
func (s *Server) handleSearchStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	st := s.searchIndex.Status()
	writeJSON(w, 200, searchStatusResponse{
		Entries: st.Entries, BuiltAt: st.BuiltAt, Building: st.Building,
		Degraded: st.Degraded, EstBytes: st.EstBytes, MaxEntries: st.MaxEntries,
		Ready: s.searchIndex.Ready(),
	})
}

// handleSearchRebuild POST /api/search/rebuild — 手动重建索引（后台执行）。
func (s *Server) handleSearchRebuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "请求方法不支持"})
		return
	}
	go func() {
		if _, err := s.searchIndex.Build(context.Background(), s.st.DB()); err != nil {
			applog.Warn("文件搜索索引重建失败：%s", err.Error())
		}
	}()
	writeJSON(w, 200, okResponse{OK: true})
}
