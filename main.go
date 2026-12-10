// Copyright (c) 2024-2026 IVAI8605. 查重助手 verify — 飞牛 NAS 重复文件清理工具。
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"verify/internal/applog"
	"verify/internal/config"
	"verify/internal/engine"
	"verify/internal/hashx"
	"verify/internal/oplog"
	"verify/internal/perm"
	"verify/internal/store"
	"verify/internal/video"
	"verify/internal/watch"
	"verify/internal/web"
)

func defaultDataDir() string {
	if v := os.Getenv("TRIM_PKGVAR"); v != "" {
		return filepath.Join(v, "data")
	}
	if v := os.Getenv("VERIFY_DATA"); v != "" {
		return v
	}
	if runtime.GOOS == "linux" {
		return "/var/lib/verify"
	}
	return "./data"
}

func defaultAppDest() string {
	if v := os.Getenv("TRIM_APPDEST"); v != "" {
		return v
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// migrateLegacyDataDir 项目改名（dupclean→verify，v1.19）一次性数据迁移：
// 旧数据目录存在且新目录不存在时整体 mv（同卷原子）；db/log 文件名一并改；
// 失败仅日志报错绝不静默删数据；新目录已存在则跳过防覆盖。
func migrateLegacyDataDir(newDir string) {
	appdataFolder := filepath.Dir(newDir)
	legacyDir := filepath.Join(filepath.Dir(appdataFolder), "dupclean", "data")
	if legacyDir == newDir {
		return
	}
	if _, err := os.Stat(newDir); err == nil && !newDirUninitialized(newDir) {
		// 新目录已有**初始化过**的数据（用户配过卷/用过）：跳过防覆盖。
		// v1.20.1/1.20.2 实测：cmd/main 预建目录 + 首次启动生成的空库/默认配置
		// 都不算「已初始化」，应允许接管。
		return
	}
	if _, err := os.Stat(legacyDir); err != nil {
		return
	}
	// v4.6.32（数据安全）：先搬迁、全部成功后再清残留壳。旧实现先删新目录的
	// db/logs/cache 再逐项 rename，任一项失败就留下「DB 已空、旧数据还没搬完」
	// 的状态——隔离区的恢复线索只在 DB 里，丢了就救不回。
	entries, rerr := os.ReadDir(legacyDir)
	if rerr != nil {
		log.Printf("读取旧数据目录失败：%v", rerr)
		return
	}
	for _, en := range entries {
		from := filepath.Join(legacyDir, en.Name())
		to := filepath.Join(newDir, en.Name())
		if err := os.Rename(from, to); err != nil {
			// 新目录里的同名占位（未初始化的空库/空目录）先清掉再重试一次。
			// 仅在判定「未初始化」后才走到这里，清的是空壳，不是用户数据。
			_ = os.Remove(to)
			_ = os.RemoveAll(to)
			if err2 := os.Rename(from, to); err2 != nil {
				log.Printf("迁移 %s 失败（保留旧目录，请手动核对）：%v", en.Name(), err2)
				return // 中止：不清理任何东西，旧数据保持原样
			}
		}
	}
	_ = os.Remove(legacyDir) // 移空后删壳（非空则保留供排查）
	oldDB := filepath.Join(newDir, "dupclean.db")
	if _, err := os.Stat(oldDB); err == nil {
		_ = os.Rename(oldDB, filepath.Join(newDir, "verify.db"))
	}
	oldLog := filepath.Join(newDir, "logs", "dupclean.log")
	if _, err := os.Stat(oldLog); err == nil {
		_ = os.Rename(oldLog, filepath.Join(newDir, "logs", "verify.log"))
	}
	log.Printf("已从 %s 迁移数据目录到 %s", legacyDir, newDir)
}

// migratedTrashVols 记录本次启动实际迁移过的隔离区卷（v4.6.44）：
// 目录 mv 成功后 DB 里的 trash_path 必须同步 UPDATE——否则行仍指旧路径，
// 恢复接口按旧路径取文件必失败，条目永久显示「已丢失」。
var migratedTrashVols []string

// trashMigrateBudget 同步迁移的总时间预算（v4.6.46）。
// 迁移必须是同步的（否则 DB 改写会跑在迁移之前，v4.6.45 的假修复），
// 但网络挂载（NFS/CIFS）断连时 Stat/Rename 会卡几十秒，不能让它无限拖住启动：
// 超预算就跳过剩余卷，留日志让用户手动 mv。
const trashMigrateBudget = 20 * time.Second

// migrateLegacyTrashDirs 用户卷隔离区一次性迁移：.dupclean-trash → .verify-trash
// （已确认决策）。只迁移当前已配置扫描根所在卷；未引用卷由文档提示手动 mv。
func migrateLegacyTrashDirs(roots []string) {
	deadline := time.Now().Add(trashMigrateBudget)
	for _, root := range roots {
		if time.Now().After(deadline) {
			log.Printf("隔离区迁移超出 %s 预算，剩余卷跳过（可手动 mv）：%v", trashMigrateBudget, roots)
			return
		}
		vol := filepath.VolumeName(root)
		if vol == "" {
			// Linux 绝对路径：取根前缀段
			if parts := strings.SplitN(strings.TrimPrefix(root, "/"), "/", 2); len(parts) > 0 && parts[0] != "" {
				vol = "/" + parts[0]
			} else {
				continue
			}
		}
		oldTrash := filepath.Join(vol, ".dupclean-trash")
		newTrash := filepath.Join(vol, ".verify-trash")
		if _, err := os.Stat(oldTrash); err != nil {
			continue
		}
		if _, err := os.Stat(newTrash); err == nil {
			continue
		}
		if err := os.Rename(oldTrash, newTrash); err != nil {
			log.Printf("隔离区迁移失败（%s -> %s）：%v", oldTrash, newTrash, err)
			continue
		}
		log.Printf("隔离区已迁移：%s -> %s", oldTrash, newTrash)
		migratedTrashVols = append(migratedTrashVols, oldTrash)
	}
}

// rewriteMigratedTrashPaths 迁移后同步 DB 行（v4.6.44）：目录已 mv 成
// .verify-trash 但行仍指 .dupclean-trash/... —— 恢复接口按旧路径取文件必失败。
func rewriteMigratedTrashPaths(st *store.Store) {
	for _, old := range migratedTrashVols {
		new := strings.Replace(old, ".dupclean-trash", ".verify-trash", 1)
		// v4.6.46：用 substr 精确前缀判断，不用 LIKE——LIKE 里 `_` 是通配符，
		// 卷路径含下划线（/vol_1）时会多匹配无关行、把别人的路径也改写掉。
		// 长度必须让 SQLite 自己算（length(?)）：Go 的 len() 是字节数，
		// SQLite substr 按字符数截取——中文卷名（/vol1/媒体）会截错、比较必失败。
		if _, err := st.DB().Exec(`UPDATE quarantine SET trash_path = REPLACE(trash_path, ?, ?) WHERE substr(trash_path, 1, length(?)) = ?`,
			old+"/", new+"/", old+"/", old+"/"); err != nil {
			log.Printf("隔离区迁移后路径改写失败（%s）：%v，请手动核对", old, err)
		}
	}
}

// newDirUninitialized 判断新数据目录是否从未被用户初始化：
// config.json 不存在，或其中 volumes 为空数组（用户尚未配置任何扫描根）。
func newDirUninitialized(newDir string) bool {
	// v4.6.20：判据必须同时看 verify.db——只有 config.json 缺失就判定「未初始化」
	// 时，一旦旧目录有残留、用户又误删了 config.json，接管流程会把新目录里真实的
	// verify.db（索引 + 隔离区唯一恢复线索）删掉，属不可逆数据丢失。
	// 但 cmd/main 预建的空库（几 KB 的占位/刚建 schema）仍属「未初始化」，按大小区分：
	// 有真实数据（索引/隔离记录）的库远大于 16KB。
	if fi, err := os.Stat(filepath.Join(newDir, "verify.db")); err == nil && fi.Size() > 16*1024 {
		return false
	}
	b, err := os.ReadFile(filepath.Join(newDir, "config.json")) // #nosec G304 -- 固定文件名，目录来自启动参数而非请求
	if err != nil {
		return true
	}
	var cfg struct {
		Volumes []string `json:"volumes"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return false
	}
	return len(cfg.Volumes) == 0
}

func main() {
	dataDir := flag.String("data", defaultDataDir(), "数据目录")
	addr := flag.String("addr", "", "监听地址，如 :18898")
	unixSocket := flag.String("unix", "", "统一网关 Unix Socket 路径（可选；设置后额外监听该 socket，TCP 仍作为本机 CLI 通道）")
	appDest := flag.String("app-dest", defaultAppDest(), "应用安装目录（用于查找 ffmpeg）")
	flag.Parse()

	// v4.6.44：MkdirAll 必须在迁移之前——迁移的 os.Rename 要求新目录的父级
	// 已存在，直接跑二进制（不经 cmd/main 预建目录）时新目录不存在，rename 必 ENOENT，
	// 迁移中止；首启空配跑起来后用户保存过设置，第二次启动 newDirUninitialized
	// 判「已初始化」永久跳过迁移，旧数据永久滞留。
	if err := os.MkdirAll(*dataDir, 0o750); err != nil {
		// v1.23 run-as=package：存量安装的数据目录属主是 root，应用用户（verify）
		// 无法写入时给出精确修复指引，而不是让用户面对晦涩的 Permission denied。
		log.Fatalf("无法创建数据目录 %s: %v。\n"+
			"若为 v1.23 权限切换后的首次启动，请在 NAS 终端以 root 执行一次：\n"+
			"  chown -R verify:verify %s && setfacl -R -m u:verify:rwX %s\n"+
			"然后重启应用即可（数据不会丢失）。", *dataDir, err, *dataDir, *dataDir)
	}

	// 改名迁移（v1.19）：旧 dupclean 数据目录存在且新目录不存在时整体接管
	migrateLegacyDataDir(*dataDir)
	// MkdirAll 不会修改已存在的目录：升级上来的安装仍是旧的 0755，必须显式收紧。
	perm.Tighten(*dataDir, 0o750)

	cfgMgr, err := config.Load(*dataDir)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	// 日志在读取配置后才初始化，这样用户自定义目录能立即生效。
	if err := applog.Init(applog.DefaultDir(*dataDir), cfgMgr.Get().LogDir); err != nil {
		log.Printf("初始化日志文件失败: %v（仅输出到标准输出）", err)
	}
	log.SetFlags(0)
	log.SetOutput(applog.Out())
	defer func() { _ = applog.Close() }()
	applog.Info("查重助手 Verify %s 启动，数据目录 %s，日志文件 %s", web.Version, *dataDir, applog.Path())
	applog.Info("哈希算法：%s（%s 加速），预哈希取头尾各 4KB", hashx.DisplayName, hashx.Level())

	// v4.5.4：Web 登录改为首次启动设置访问密码，不再自动生成访问令牌。
	// 已有 access_token 的旧配置保留，作为脚本/API 凭据与升级期登录兜底。

	if *addr != "" {
		// v4.6.2：只覆盖内存里的监听地址，不落盘。
		// 旧实现 `_ = cfgMgr.Replace(c)` 有两个问题：一是把向导传来的端口写进
		// config.json（下次换端口时残留成与实际监听不一致的旧值），二是 `_ =` 把
		// 写盘错误吞掉，端口非法时用户只看到「启动成功但连不上」。
		// 地址非法属于启动参数错误，直接退出并给出明确提示，不要带病启动。
		if err := cfgMgr.SetAddr(*addr); err != nil {
			// v4.6.3（I2 回归）：不能再用 log.Fatalf。log 输出此时已接到 applog.Out()，
			// 后者是攒批写入（32 行 / 2 秒），log.Fatalf 里的 os.Exit(1) 会跳过
			// defer applog.Close()，错误行留在 pending 缓冲里被一起丢掉——
			// 实测三处输出全空、只剩 exit 1。改走 applog.Error + 显式 Flush 再退出。
			os.Exit(fatalStartup("监听地址非法：%v", err))
		}
	}

	st, err := store.Open(context.Background(), *dataDir)
	if err != nil {
		// v3.10.9：先写日志再退出，且日志要走 applog 并显式 Flush。
		// 此前用 log.Fatalf：它写入 applog 的缓冲后立刻 os.Exit，那行原因会被丢掉。
		applog.Error("打开数据库失败: %v", err)
		applog.Flush()
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()
	if reset, err := st.EnsureHashAlgo(context.Background(), hashx.AlgoVersion); err != nil {
		applog.Error("检查哈希算法版本失败：%v", err)
	} else if reset {
		applog.Warn("哈希算法已切换为 BLAKE3（预哈希头尾各 4KB），旧哈希缓存已清空，本次扫描将重新计算")
	}

	bus := engine.NewBus()
	eng := engine.New(st, cfgMgr, bus, *appDest)
	defer eng.Close()
	// v4.0.1（安全审查 问题3）：GET 路径不再写库，幽灵隔离行改到启动时在写锁内清理一次。
	eng.StartTrashMaintenance()

	if r := eng.RunnerSnapshot(); !r.Available() {
		applog.Warn("未找到系统 ffmpeg/ffprobe，视频相似检测不可用")
	} else if r.GPUBackend != "" {
		applog.Info("视频分析使用 %s，%s 硬解（%s）", r.FFmpeg, video.BackendName(r.GPUBackend), r.RenderNode)
	} else {
		applog.Info("视频分析使用 %s，软件解码（%s）", r.FFmpeg, r.GPUNote)
	}

	// 始终创建 watcher，让设置页的监控开关无需重启即可生效；
	// 关闭监控时 watcher 自身不挂载目录并丢弃事件。
	w, werr := watch.New(eng, cfgMgr)
	if werr != nil {
		applog.Warn("启动实时监控失败：%v（将依赖定时扫描）", werr)
	} else {
		defer w.Close()
	}

	// 隔离区一次性迁移（v1.19 已确认决策 .verify-trash）。
	// v4.6.45：必须同步执行并在其后立刻改写 DB 行——上一版把迁移放 goroutine、
	// 却把 rewrite 放在更早的位置，切片恒为空，UPDATE 从未执行（假修复）。
	migrateLegacyTrashDirs(cfgMgr.Get().Volumes)
	rewriteMigratedTrashPaths(st)

	go eng.ScheduleFullRescan(context.Background())
	go eng.StartAutoProbe(eng.BaseContext())
	go eng.StartFreshnessLoop(context.Background())
	// v3.2.0：预设清理计划调度器，与保鲜循环共享同一套暂停/让路语义。
	go eng.StartCleanupLoop(context.Background())
	go eng.StartupScanIfAllowed()

	srv := web.New(eng, st, cfgMgr, *dataDir)
	handler := srv.Handler()

	// v4.8.0：双监听——TCP（仅本机 CLI 通道，绑 127.0.0.1）与统一网关 Unix Socket 并存。
	// 两个 *http.Server 共享同一个 handler（同一实例不能重复 listen，须各建一个 Server）。
	newSrv := func() *http.Server {
		return &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 15 * time.Second,
			// v3.10.9：补 ReadTimeout，防止慢速/半截请求长期占用连接。
			// 只限读：报告生成、导出与 SSE 都是长时间写，不能设 WriteTimeout。
			ReadTimeout: 60 * time.Second,
			IdleTimeout: 120 * time.Second,
		}
	}

	tcpSrv := newSrv()
	// v4.8.0：网关模式下本机 TCP 通道必须只绑 loopback。老版本 config.Addr 可能是
	// ":18898"（=0.0.0.0）或 "0.0.0.0:18898"，升级后若不收敛，带病启动会把端口
	// 暴露到所有网卡，绕过统一网关直接访问——必须强制收敛到 127.0.0.1。
	bindAddr := cfgMgr.Get().Addr
	if *unixSocket != "" {
		bindAddr = forceLoopback(bindAddr)
		if bindAddr != cfgMgr.Get().Addr {
			applog.Info("网关模式：TCP 本机通道地址 %s 收敛为 %s（不对外监听）", cfgMgr.Get().Addr, bindAddr)
		}
	}
	tcpLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		applog.Error("TCP 监听 %s 失败: %v", bindAddr, err)
		applog.Flush()
		os.Exit(1)
	}
	go func() {
		applog.Info("Web UI 监听 TCP %s", bindAddr)
		if err := tcpSrv.Serve(tcpLn); err != nil && err != http.ErrServerClosed {
			// v3.10.9：同数据库失败路径，先落盘日志再退出，避免原因随缓冲一起丢失。
			applog.Error("HTTP 服务失败: %v", err)
			applog.Flush()
			os.Exit(1)
		}
	}()

	// 统一网关 Unix Socket：请求经网关校验登录态后转发到此处。ConnContext 给每个连接
	// 打「来自网关 socket」标记，web 层据此才信任 X-Trim-* 头；TCP 连接没有该标记，
	// 即便伪造头也不当身份（防端口直连绕过网关）。
	var unixSrv *http.Server
	if *unixSocket != "" {
		_ = os.Remove(*unixSocket) // 清理崩溃残留的陈旧 socket
		uln, uerr := net.Listen("unix", *unixSocket)
		if uerr != nil {
			applog.Error("Unix Socket 监听 %s 失败: %v（网关入口将不可用，TCP 本机通道仍可用）", *unixSocket, uerr)
		} else {
			// socket 权限 0770：应用用户 bind，同组/网关（root 除外也）可连。避免默认 0755
			// 让非同组进程连不上（网关通常 root 不受影响，但 0770 更保险、与 niudao 同口径）。
			_ = os.Chmod(*unixSocket, 0o770)
			unixSrv = newSrv()
			// v4.8.0：网关转发的是带前缀的完整路径（/app/verify/...），应用需自己剥掉
			// gatewayPrefix（官方 HelloFnos 示例同口径）。TCP listener 保持根路径不变。
			unixSrv.Handler = gatewayHandler("/app/verify", handler)
			unixSrv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
				return web.WithGatewayConn(ctx)
			}
			go func() {
				applog.Info("Web UI 监听 Unix Socket %s（统一网关）", *unixSocket)
				if err := unixSrv.Serve(uln); err != nil && err != http.ErrServerClosed {
					applog.Error("网关 Socket 服务失败: %v", err)
				}
			}()
		}
	}

	// v3.7.0：操作记录保留期清理，启动跑一次，之后每 24 小时跑一次。
	retentionCtx, stopRetention := context.WithCancel(context.Background())
	defer stopRetention()
	startOpLogRetention(retentionCtx, st, cfgMgr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	applog.Info("收到退出信号，正在关闭服务")
	eng.StopScan()
	// v4.6.45：顺序必须是「先 Shutdown 止血新请求，再等在飞写」——反过来时
	// 等完「空闲」那一刻 HTTP 还在收新请求，新批量操作可在等待后才起步，
	// Shutdown 5 秒超时后照常关库，批量操作照样半途而废。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = tcpSrv.Shutdown(ctx)
	if unixSrv != nil {
		_ = unixSrv.Shutdown(ctx)
	}
	if *unixSocket != "" {
		_ = os.Remove(*unixSocket)
	}
	eng.WaitWritesIdle(30 * time.Second)
}

// fatalStartup 记录一条启动期致命错误并立即落盘，返回进程退出码。
// 之所以不直接用 log.Fatalf：main 里 log 已接到 applog.Out()（攒批 32 行 / 2 秒），
// os.Exit 会跳过 defer applog.Close()，错误行留在 pending 缓冲里被丢掉（I2 回归）。
// 抽成独立函数是为了在测试里能拿到返回值、并直接读日志文件断言消息真的落盘，
// 而不必真的 os.Exit 掉测试进程。
func fatalStartup(format string, args ...any) int {
	applog.Error(format, args...)
	applog.Flush()
	return 1
}

// startOpLogRetention 按配置定期清理过期操作记录；0 表示永久保留。
// 清理动作本身也留一条记录，避免「谁把记录清了」查不到。
func startOpLogRetention(ctx context.Context, st *store.Store, cfg *config.Manager) {
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			days := cfg.Get().OpLogRetentionDays
			if days > 0 {
				before := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
				if n, err := st.PurgeOpsBefore(ctx, before); err != nil {
					applog.Warn("清理过期操作记录失败：%v", err)
				} else if n > 0 {
					applog.Info("清理过期操作记录 %d 条（保留 %d 天）", n, days)
					e := oplog.New("retention_purge")
					e.Source = oplog.SourceSystem
					e.Summary = fmt.Sprintf("自动清理 %d 条过期操作记录（保留 %d 天）", n, days)
					if err := st.InsertOp(ctx, e, 0); err != nil {
						applog.Warn("写入保留期清理记录失败：%v", err)
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// forceLoopback 把监听地址收敛到 loopback：空 host / 0.0.0.0 / :: 一律改成 127.0.0.1，
// 保留端口；解析失败时回退 127.0.0.1:18898。用于网关模式下确保本机 CLI 端口不对外。
func forceLoopback(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "127.0.0.1:18898"
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// gatewayHandler 把统一网关转发来的 /app/verify 前缀请求剥掉再交给主 handler。
// 网关转发的路径带 gatewayPrefix（官方 HelloFnos 示例：应用自己 strip），若直接交给
// mux 会 404。纯 /app/verify（无尾斜杠）重定向到 /app/verify/，让相对资源路径解析正确。
func gatewayHandler(prefix string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == prefix {
			http.Redirect(w, r, prefix+"/", http.StatusFound)
			return
		}
		if strings.HasPrefix(p, prefix+"/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, prefix)
			h.ServeHTTP(w, r2)
			return
		}
		http.NotFound(w, r)
	})
}
