// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package watch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"verify/internal/applog"
	"verify/internal/config"
	"verify/internal/engine"

	"github.com/fsnotify/fsnotify"
)

// Watcher 递归监控所有存储卷，实时更新查重索引。
type Watcher struct {
	e   *engine.Engine
	cfg *config.Manager
	fw  *fsnotify.Watcher

	// add 是底层 inotify Add 的注入点（默认 w.fw.Add）。抽出来便于回归测试
	// 模拟「删除后同名目录重建」需要重新 Add 的行为。
	add func(string) error

	mu       sync.Mutex
	roots    map[string]bool
	pending  map[string]time.Time
	pollOnly bool
	// pollWarned 降级告警只发一次（v4.6.28）。
	pollWarned bool
	closed     bool
	// wg 跟踪 New 起的后台协程，Close 等它们退出（v4.6.28）。
	wg sync.WaitGroup
	// stop 关闭信号：Close 时 close(stop)，让所有「只等定时器」的循环立刻醒来退出。
	// v4.9.6：periodicLoop 的 select 只等 ticker（最短 60s、最长 10min），
	// Close 里的 wg.Wait 会一直卡到下一次 tick —— 实测进程收到 SIGTERM 后
	// 40 秒不退，飞牛应用中心等满 40s 后 SIGKILL，卸载「卡很久」。
	stop chan struct{}
	// watchSpawns 统计目录创建风暴时在飞的 watchRoot 挂载数（v4.6.35）。
	watchSpawns atomic.Int64
	// lastAddWarn 按 root 限制「目录添加失败」日志的频率，避免权限问题刷屏。
	lastAddWarn map[string]time.Time
	// dirtyAll 表示有事件被丢弃（待处理表溢出或 inotify 队列溢出），
	// 明细已不可得，只能靠一次全量扫描补回；只有补偿扫描真正启动后才清除。
	dirtyAll bool
	// lastCompWarn 限制补偿失败日志的频率，避免扫描长期不可用刷屏。
	lastCompWarn time.Time
}

// maxWatchDirs 限制单卷初始递归监控的目录数量；超过后改用轮询兜底，
// 避免在超大容量卷上耗尽 inotify 配额。
const maxWatchDirs = 200000

func New(e *engine.Engine, cfg *config.Manager) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		e:           e,
		cfg:         cfg,
		fw:          fw,
		roots:       map[string]bool{},
		pending:     map[string]time.Time{},
		lastAddWarn: map[string]time.Time{},
		stop:        make(chan struct{}),
	}
	w.add = fw.Add
	// 初始递归挂载可能耗时数分钟甚至更久（大容量卷目录数量巨大），
	// 必须放到后台，否则会阻塞 Web UI 启动。
	// v4.6.28：四个协程登记进 wg，Close 等它们退出——否则 Close 之后
	// debounceLoop/periodicLoop 仍可能 StartScan/UpdatePath 写库（关闭期竞态）。
	w.wg.Add(4)
	go func() { defer w.wg.Done(); w.watchInitialRoots() }()
	go func() { defer w.wg.Done(); w.loop() }()
	go func() { defer w.wg.Done(); w.debounceLoop() }()
	go func() { defer w.wg.Done(); w.periodicLoop() }()
	return w, nil
}

func (w *Watcher) watchInitialRoots() {
	// 关闭监控时不做递归挂载；之后用户重新启用时由 periodicLoop 补挂。
	if !w.cfg.Get().Watch {
		return
	}
	for _, vol := range w.e.Volumes() {
		if w.isClosed() {
			return
		}
		w.watchRoot(vol)
	}
}

func (w *Watcher) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *Watcher) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		// 已关闭也要等协程退出（可能别的调用方先 Close 但还没退完）。
		w.wg.Wait()
		return
	}
	w.closed = true
	close(w.stop)
	w.mu.Unlock()
	// inotify 句柄关闭失败无可补救动作，只影响退出时的资源释放。
	_ = w.fw.Close()
	// v4.6.28：等后台协程真正退出，避免关闭后仍写库。
	w.wg.Wait()
}

func (w *Watcher) isExcluded(path string) bool {
	return w.e.IsExcludedPath(path)
}

func (w *Watcher) watchRoot(root string) bool {
	w.mu.Lock()
	// 关闭后不再新增监控：此时 fw 已关闭，Add 会一直失败并空跑整棵目录树。
	if w.closed {
		w.mu.Unlock()
		return false
	}
	if w.roots[root] {
		w.mu.Unlock()
		return true
	}
	w.roots[root] = true
	w.mu.Unlock()

	count := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		// v4.6.29：大卷遍历分钟级，Close 必须能在秒级返回——遍历途中
		// 检查关闭，命中即整棵跳过（Close 后不再写库）。
		if w.isClosed() {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && w.isExcluded(path) {
			return filepath.SkipDir
		}
		// 边遍历边检查上限：inotify 配额通常在遍历完成前就会耗尽。
		if count >= maxWatchDirs {
			w.setPollOnly()
			return filepath.SkipAll
		}
		if err := w.add(path); err == nil {
			count++
		} else if errors.Is(err, syscall.ENOSPC) {
			w.setPollOnly()
			return filepath.SkipAll
		} else {
			// 非 ENOSPC 的失败（权限、路径消失等）不能静默：以前直接忽略，
			// 出问题时完全看不到线索。按 root 限流，避免整棵树的失败刷屏。
			w.warnAddFail(root, path, err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		// 递归中部分目录无法访问（权限）属预期，逐条记录但不中断整卷挂载
		applog.Warn("监控递归跳过不可访问目录（%s 下）：%v", root, err)
	}
	return true
}

func (w *Watcher) setPollOnly() {
	w.mu.Lock()
	w.pollOnly = true
	w.mu.Unlock()
}

// setPollOnly 切换到兜底轮询模式（目录过多或 inotify 配额耗尽）。
// 调用方应在降级瞬间发告警（pollWarned 只保证「只发一次」）。

// warnAddFail 按 root 限流（30 秒一次）地记录「目录添加失败」。
func (w *Watcher) warnAddFail(root, path string, err error) {
	w.mu.Lock()
	if w.lastAddWarn == nil {
		w.lastAddWarn = map[string]time.Time{}
	}
	warn := time.Since(w.lastAddWarn[root]) >= 30*time.Second
	if warn {
		w.lastAddWarn[root] = time.Now()
	}
	w.mu.Unlock()
	if warn {
		applog.Warn("监控目录添加失败（%s）：%v", path, err)
	}
}

// forgetPath 在目录被删除/重命名时同步清掉它的监控登记（含所有子目录前缀）。
// 不清的话，同名目录在卷轮询（60s/10min）之前重建时，watchRoot 会因 roots 命中
// 而直接返回；但 inotify 已经随旧目录删除被移除，这个子树再也不进索引。
// markDirty 标记「有事件被丢弃」，让 debounceLoop 触发补偿全量扫描兜底。
func (w *Watcher) markDirty() {
	w.mu.Lock()
	w.dirtyAll = true
	w.mu.Unlock()
}

func (w *Watcher) forgetPath(p string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.roots, p)
	prefix := p + "/"
	for r := range w.roots {
		if strings.HasPrefix(r, prefix) {
			delete(w.roots, r)
		}
	}
}

func (w *Watcher) loop() {
	for {
		select {
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			// 关闭监控时持续排空事件队列，避免 fsnotify 缓冲积压；
			// 配置无需重建 watcher 即可动态生效。
			if !w.cfg.Get().Watch {
				continue
			}
			if w.isExcluded(ev.Name) {
				continue
			}
			switch ev.Op {
			case fsnotify.Create:
				if fi, err := os.Lstat(ev.Name); err == nil && fi.IsDir() {
					// v4.6.35：目录创建风暴（解压/rsync）下 watchRoot 无上限并发 spawn，
					// 每个都对整棵子树 WalkDir + inotify Add——加在飞上限，超限交给补偿扫描。
					if w.watchSpawns.Load() >= 8 {
						applog.Warn("目录创建事件过多，%d 个在飞挂载已达上限，跳过 %s（交给补偿扫描）", w.watchSpawns.Load(), ev.Name)
						w.markDirty()
					} else {
						w.watchSpawns.Add(1)
						// 递归挂载一棵新目录可能要遍历很久，放后台避免阻塞事件循环：
						// 同步执行期间所有卷的事件都堵在 fsnotify 缓冲里，容易直接溢出。
						go func() {
							defer w.watchSpawns.Add(-1)
							w.watchRoot(ev.Name)
						}()
					}
					// v4.6.12：新建目录里已有文件（watchRoot 完成前写入）不会逐个报事件，
					// 补一次定向重扫；失败必须置 dirtyAll 让 debounceLoop 触发补偿全扫，
					// 否则事件已消费、索引未补、无任何告警。
					// v4.6.13：重扫要对每个文件做 Lstat + 预哈希，大目录要跑几分钟，必须放后台——
					// 事件循环是单 goroutine，同步执行会让所有卷的事件堵在缓冲里并溢出。
					go func(p string) {
						if rerr := w.e.ReindexSubtree(p); rerr != nil {
							w.markDirty()
						}
					}(ev.Name)
				}
				w.queue(ev.Name)
			case fsnotify.Write:
				w.queue(ev.Name)
			case fsnotify.Rename, fsnotify.Remove:
				// 目录被删/改名后 inotify 会把该路径的监控摘掉，必须同步清掉 roots
				// 登记，否则同名目录重建时 watchRoot 会误以为已监控而跳过（I1）。
				w.forgetPath(ev.Name)
				// v4.6.11：目录改名/删除时 inotify 只报目录事件，UpdatePath 对目录只能
				// 精确删一行；按前缀清掉整棵子树的索引与健康结论，避免旧路径幽灵行。
				w.e.DeleteIndexUnderPrefix(ev.Name)
				// v4.6.13：不再对 ev.Name 重扫——Rename 事件的 Name 是旧路径，
				// 新路径由随后的 Create 事件处理（上面那个分支），对旧路径 walk 只会空跑。
				w.queue(ev.Name)
			}
		case err, ok := <-w.fw.Errors:
			if !ok {
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				// inotify 内核队列溢出意味着有事件根本没送到这里，
				// 只能整库补扫；不能像以前那样只把错误丢掉。
				applog.Warn("目录监控事件队列溢出，将补一次全量扫描：%v", err)
				w.mu.Lock()
				w.dirtyAll = true
				w.mu.Unlock()
				continue
			}
			applog.Warn("目录监控出错（继续运行）：%v", err)
		}
	}
}

// maxPending 限制待处理事件数量，超出后改为触发一次全量扫描，避免事件风暴积压。
const maxPending = 3000

func (w *Watcher) queue(path string) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if len(w.pending) >= maxPending {
		// 明细丢弃换取内存有界，但必须记下「有事件被丢」：
		// 否则溢出期间的增删改永远不会进索引（P1-3）。
		w.pending = map[string]time.Time{}
		w.dirtyAll = true
		w.mu.Unlock()
		return
	}
	w.pending[path] = time.Now().Add(1500 * time.Millisecond)
	w.mu.Unlock()
}

func (w *Watcher) debounceLoop() {
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		dirty := w.dirtyAll
		var due []string
		now := time.Now()
		for p, at := range w.pending {
			if now.After(at) {
				due = append(due, p)
			}
		}
		for _, p := range due {
			delete(w.pending, p)
		}
		w.mu.Unlock()
		if dirty {
			w.compensate()
		}
		for _, p := range due {
			w.e.UpdatePath(p)
		}
	}
}

// compensate 在事件被丢弃后补一次全量扫描。
// 扫描正在跑时不重复触发——那一次扫描读的是当前磁盘状态，已经涵盖被丢的事件；
// 启动失败则保留 dirtyAll，等下一轮 tick 重试，不能像旧代码那样一次失败就永久丢失。
func (w *Watcher) compensate() {
	if !w.cfg.Get().Watch {
		// 用户已关闭实时监控，补偿扫描也失去意义。
		w.mu.Lock()
		w.dirtyAll = false
		w.mu.Unlock()
		return
	}
	// 用 IsRunning 而不是 DuringScan：State.Phase 的零值是空串而非 "idle"，
	// 进程刚启动、还没扫过任何一次时 DuringScan 会误判为「扫描中」，补偿永远不触发。
	if w.e.IsRunning() {
		return
	}
	// v4.6.48：补偿扫描必须过两道用户门禁——静默时段（AutoScanAllowed，同文件
	// 轮询兜底分支 :488 已过）与用户手动暂停（IsPaused）。此前补偿绕过两者：
	// 半夜被全量扫描唤醒磁盘、暂停期间事件风暴仍触发全量扫描，暂停形同虚设。
	// 门禁期间保留 dirtyAll——不能像 StartScan 失败那样丢弃，窗口开启后由
	// 下一轮 tick 补扫。
	if !w.cfg.Get().AutoScanAllowed(time.Now()) || w.e.IsPaused() {
		return
	}
	if err := w.e.StartScan(); err != nil {
		w.mu.Lock()
		warn := time.Since(w.lastCompWarn) >= 30*time.Second
		if warn {
			w.lastCompWarn = time.Now()
		}
		w.mu.Unlock()
		if warn {
			applog.Warn("监控事件丢失后的补扫启动失败，稍后重试：%v", err)
		}
		return
	}
	w.mu.Lock()
	w.dirtyAll = false
	w.mu.Unlock()
	applog.Info("监控事件曾被丢弃，已补一次全量扫描")
}

func (w *Watcher) periodicLoop() {
	// v4.6.12：间隔按当前配置现算，配置变更（PollMinutes / 休眠友好）后重建 ticker；
	// 旧实现 ticker 只在启动时建一次，改设置不生效只能重启。
	var volTicker, pollTicker *time.Ticker
	lastVol, lastPoll := time.Duration(0), time.Duration(0)
	// v4.9.6：退出时停掉 ticker，避免 Close 返回后定时器还在空转。
	defer func() {
		if volTicker != nil {
			volTicker.Stop()
		}
		if pollTicker != nil {
			pollTicker.Stop()
		}
	}()
	for {
		cfg := w.cfg.Get()
		volEvery := 60 * time.Second
		if cfg.SleepFriendly && !w.e.DuringScan() {
			volEvery = 10 * time.Minute
		}
		// v4.6.35：pollEvery<=0 表示用户关闭兜底轮询——此前回落成 10 分钟，
		// 与设置页「0 关闭」的承诺相反。
		pollEvery := time.Duration(cfg.PollMinutes) * time.Minute
		if pollEvery < 0 {
			pollEvery = 10 * time.Minute // 负值按默认兜底
		}
		if volTicker == nil || lastVol != volEvery || lastPoll != pollEvery {
			if volTicker != nil {
				volTicker.Stop()
			}
			if pollTicker != nil {
				pollTicker.Stop()
			}
			volTicker = time.NewTicker(volEvery)
			if pollEvery > 0 {
				if pollTicker != nil {
					pollTicker.Stop()
				}
				pollTicker = time.NewTicker(pollEvery)
			} else if pollTicker != nil {
				pollTicker.Stop()
				pollTicker = nil
			}
			lastVol, lastPoll = volEvery, pollEvery
		}
		// pollEvery==0（用户关闭兜底）时 pollC 为 nil channel，select 收到
		// nil channel 会永久阻塞——等价于该 case 不存在，不会 panic。
		var pollC <-chan time.Time
		if pollTicker != nil {
			pollC = pollTicker.C
		}
		select {
		case <-w.stop:
			// v4.9.6：没有这个分支时 Close 会卡到下一次 tick（最长 10 分钟）。
			return
		case <-volTicker.C:
			if w.isClosed() {
				return
			}
			if !w.cfg.Get().Watch {
				continue
			}
			vols := w.e.Volumes()
			// 卷卸载后把根从已挂载集合里移除，重新挂载时才会再走一遍递归 Add；
			// 只在卷列表非空时清理，避免 Volumes() 临时取空把全部根清掉。
			if len(vols) > 0 {
				live := make(map[string]bool, len(vols))
				for _, v := range vols {
					live[v] = true
				}
				w.mu.Lock()
				for r := range w.roots {
					if !live[r] {
						delete(w.roots, r)
					}
				}
				w.mu.Unlock()
			}
			for _, v := range vols {
				w.mu.Lock()
				known := w.roots[v]
				w.mu.Unlock()
				if !known {
					w.watchRoot(v)
					// 休眠友好/静默时段不主动扫描（v1.18 修复②，照 pollTicker 门禁写法）
					if cfg := w.cfg.Get(); cfg.AutoScanAllowed(time.Now()) {
						_ = w.e.StartScan()
					} else {
						applog.Info("新挂载卷跳过扫描：休眠友好模式或处于静默时段")
					}
				}
			}
		case <-pollC:
			if w.isClosed() {
				return
			}
			// v4.6.28：pollOnly 之前成了死代码（setPollOnly 写了没人读）——
			// inotify 失效后兜底轮询是唯一覆盖，静默时段内不扫是用户显式选择，
			// 但必须留下降级痕迹，否则「监控丢了」无人知晓。
			w.mu.Lock()
			pollOnly := w.pollOnly
			warned := w.pollWarned
			if pollOnly && !warned {
				w.pollWarned = true
			}
			w.mu.Unlock()
			if pollOnly && !warned {
				applog.Warn("inotify 监控已失效（目录过多或配额耗尽），退化为兜底轮询（间隔 %s）", pollEvery)
			}
			// v4.6.13：恢复静默时段/休眠友好门禁，避免半夜被补偿扫描唤醒磁盘
			// （与上面 volTicker 分支同口径）。
			// v4.6.35：兜底轮询只在 inotify 真正降级时补偿——此前无条件
			// compensate，inotify 健康时每 pollEvery（默认 10 分钟）就全量扫一遍，
			// 与「仅监控失效时兜底」的语义相反。
			if !pollOnly {
				continue
			}
			if !w.cfg.Get().AutoScanAllowed(time.Now()) {
				continue
			}
			w.compensate()
		}
	}
}
