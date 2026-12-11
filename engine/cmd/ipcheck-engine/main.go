// ipcheck-engine 是 IPCheck 本地引擎 sidecar。
//
// M0 只提供：回环 HTTP、Bearer 鉴权、Host 校验、/healthz、/api/v1/meta、
// /internal/shutdown、启动握手与父进程看护。SQLite、mihomo 与检查流水线在后续阶段接入。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ipcheck/engine/internal/api"
	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/handshake"
	"ipcheck/engine/internal/ippic"
	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/logsafe"
	"ipcheck/engine/internal/platform"
	"ipcheck/engine/internal/purity"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// version 由构建脚本通过 -ldflags "-X main.version=..." 注入。
var version = "0.1.0-dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "ipcheck-engine: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		dev                  = flag.Bool("dev", false, "development mode: allow dev CORS and a development token")
		port                 = flag.Int("port", 0, "listen port on 127.0.0.1; 0 = auto")
		dataDirFlag          = flag.String("data-dir", "", "data directory")
		showVersion          = flag.Bool("version", false, "print version and exit")
		cleanupOrphanPID     = flag.Int("cleanup-orphan-pid", 0, "cleanup orphan engine process (Windows only)")
		cleanupOrphanPath    = flag.String("cleanup-orphan-path", "", "expected executable path for cleanup")
		cleanupOrphanStarted = flag.String("cleanup-orphan-started", "", "expected start time (RFC3339) for cleanup")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return nil
	}

	// cleanup-orphan 子命令：独立模式，不启动引擎
	if *cleanupOrphanPID > 0 {
		if *cleanupOrphanPath == "" || *cleanupOrphanStarted == "" {
			return errors.New("cleanup-orphan requires --cleanup-orphan-path and --cleanup-orphan-started")
		}
		startedAt, err := time.Parse(time.RFC3339, *cleanupOrphanStarted)
		if err != nil {
			return fmt.Errorf("parse cleanup-orphan-started: %w", err)
		}
		if err := cleanupOrphan(*cleanupOrphanPID, *cleanupOrphanPath, startedAt); err != nil {
			return fmt.Errorf("cleanup-orphan: %w", err)
		}
		fmt.Fprintf(os.Stderr, "cleanup-orphan: completed for PID %d\n", *cleanupOrphanPID)
		return nil
	}

	logLevel := envString("IPCHECK_LOG_LEVEL", "info")
	logger := newLogger(logLevel)

	// C1 生产启动闸门：正式模式必须使用完整、可验证、且覆盖当前平台的版本锁。
	// 空摘要 / 非官方下载前缀 / 未登记平台都在这里失败，绝不"先起来再说"。
	// 开发模式不拦（夹具仅限 -dev + IPCHECK_TEST_KERNEL），但也绝不放宽安装校验。
	defaultKernelLock := kernel.DefaultLock()
	if err := productionKernelLockGate(defaultKernelLock, *dev, runtime.GOOS, runtime.GOARCH); err != nil {
		return err
	}

	token := os.Getenv("IPCHECK_TOKEN")
	if token == "" {
		if !*dev {
			return errors.New("IPCHECK_TOKEN is required outside development mode")
		}
		token = "dev-token"
		logger.Warn("using development token; never use this outside local development")
	}

	if *port == 0 {
		if raw := os.Getenv("IPCHECK_PORT"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 || parsed > 65535 {
				return fmt.Errorf("invalid IPCHECK_PORT %q", raw)
			}
			*port = parsed
		}
	}

	dataDir := *dataDirFlag
	if dataDir == "" {
		dataDir = os.Getenv("IPCHECK_DATA_DIR")
	}
	if dataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("resolve user config dir: %w", err)
		}
		dataDir = filepath.Join(base, "IPCheck")
	}
	absDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("resolve data dir: %w", err)
	}
	// Create data directory with secure ACL. On Windows, this uses
	// CreateDirectoryW + SECURITY_ATTRIBUTES to ensure no time window
	// where the directory could inherit a宽 ACL from parent.
	// On Unix, 0700 permissions are applied (MkdirAll already does this).
	if err := createSecureDataDir(absDataDir); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = listener.Close() }()
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return errors.New("listen: unexpected address type")
	}

	startedAt := time.Now()
	// 应用级父上下文：任务级 ctx 都从它派生。SIGTERM / /internal/shutdown /
	// 父进程退出三条路径都会取消它，让活动检查（含内核进程组）能被真正打断。
	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()
	var shutdownOnce sync.Once
	shutdownCh := make(chan struct{})
	requestShutdown := func() {
		shutdownOnce.Do(func() {
			appCancel()
			close(shutdownCh)
		})
	}

	// 本地数据库：与握手文件同在 dataDir，权限 0600。迁移在 Open 内幂等执行。
	// 启动即打开（而不是首次请求才打开），保证 /api/v1/meta 的计数一开始就是真实值。
	startupCtx, startupCancel := context.WithTimeout(context.Background(), 10*time.Second)
	subscriptionStore, storeErr := store.Open(startupCtx, filepath.Join(absDataDir, "ipcheck.db"))
	if storeErr != nil {
		startupCancel()
		return fmt.Errorf("open store: %w", storeErr)
	}
	defer func() { _ = subscriptionStore.Close() }()

	// 强退对账：上一次进程没走完退出清理时，check_runs 里会留下 queued/running
	// 的幽灵运行。启动时统一改成 interrupted（已完成的结果保留），否则界面会
	// 永远显示「运行中」。只改状态，不动 run/recovery 计数与任何历史记录。
	reconcileCtx, reconcileCancel := context.WithTimeout(context.Background(), 5*time.Second)
	reconcileInterruptedRuns(reconcileCtx, subscriptionStore, logger)
	reconcileCancel()

	// M5 设置：运行参数与检查端点在**进程启动时**注入执行器，所以在这里读一次。
	// 读失败就退回 PRD 默认值并告警——启动不因为设置文件坏了而失败，
	// 但界面上的 pendingRestart 会把差异如实列出来。
	bootSettings, _, settingsErr := settings.Load(startupCtx, subscriptionStore)
	startupCancel()
	if settingsErr != nil {
		logger.Warn("读取已保存设置失败，本次使用 PRD 默认值", "error", settingsErr)
		bootSettings = settings.Default()
	}

	// 分发服务：令牌持久化在 settings 里，重启后订阅地址不变（PRD 5.1.6（2））。
	// 只监听 127.0.0.1，不对外暴露；每次拉取都落一条记录（30 天淘汰）。
	tokenCtx, tokenCancel := context.WithTimeout(context.Background(), 3*time.Second)
	distributionToken, tokenErr := subscriptionStore.GetSetting(tokenCtx, "distribution.token")
	if tokenErr != nil || strings.TrimSpace(distributionToken) == "" {
		generated, genErr := distribute.NewToken()
		if genErr != nil {
			// 令牌是唯一门禁：生成失败绝不降级到可预测来源（attempt3）。
			logger.Error("生成分发令牌失败，分发服务将无法启动", "error", genErr)
		}
		distributionToken = generated
		if err := subscriptionStore.SetSetting(tokenCtx, "distribution.token", distributionToken); err != nil {
			logger.Warn("保存分发令牌失败（重启后地址会变）", "error", err)
		}
	}
	tokenCancel()
	distributionService := distribute.New(distributionToken)
	distributionService.SetRecord(func(pull distribute.Pull) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := subscriptionStore.AddPullRecord(ctx, store.PullRecord{
			At: pull.At, Client: pull.Client, IP: pull.IP,
			Template: pull.Template, Status: pull.Status, Note: pull.Note,
		}); err != nil {
			logger.Warn("记录分发拉取失败", "error", err)
		}
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = distributionService.Stop(ctx)
	}()

	// 检查队列：单任务、SSE 进度、可取消。
	//
	// 内核走真实装配：按版本锁校验下载 → 为每个节点生成独立配置 → 独立进程组启动 →
	// 等就绪 → 交回回环端点。本机没有安装内核时，EnsureBinary 会按版本锁下载并校验
	// 安装；下载、摘要或就绪失败都原样落到节点结果里，绝不伪造结论。
	kernelBinary := envString("IPCHECK_MIHOMO_BINARY", "")
	if kernelBinary == "" {
		// 设置里填的是「外部内核路径」：只有文件真的存在才用，
		// 否则回落到内置受校验内核，避免把「填错路径」变成「所有节点都失败」。
		if candidate := strings.TrimSpace(bootSettings.Run.MihomoPath); candidate != "" {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				kernelBinary = candidate
			}
		}
	}
	if kernelBinary == "" {
		name := "mihomo"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		kernelBinary = filepath.Join(absDataDir, "bin", name)
	}
	// 夹具覆盖必须显式开启且只能与 -dev 同时使用：即使 IPCHECK_MIHOMO_BINARY
	// 指向一个已存在的文件，EnsureBinary 仍会校验安装清单、版本与文件摘要。
	allowTestKernel := *dev && envBool("IPCHECK_TEST_KERNEL")
	if allowTestKernel {
		logger.Warn("测试夹具内核模式已显式开启；仅用于本地取证，绝不可用于真实检查")
	}
	kernelManager := &kernel.Manager{
		BinaryPath:       kernelBinary,
		WorkDir:          filepath.Join(absDataDir, "runtime"),
		Lock:             defaultKernelLock,
		Client:           &http.Client{Timeout: 90 * time.Second},
		LogPath:          filepath.Join(absDataDir, "logs", "kernel.log"),
		AllowTestFixture: allowTestKernel,
	}
	// 端口池起点与测试实例端口来自设置，并且按 PRD「下一次任务开始时生效」执行：
	// 每次任务开始前重建端口池，而不是只在引擎启动时读一次。
	kernelManager.SetPortPool(kernel.NewPortPoolAt(
		bootSettings.Run.ListenPortStart, bootSettings.Run.TestPort,
	))
	// runSettings 读当前设置；读不到就返回启动时的那份，
	// 绝不能拿零值/默认值覆盖用户已保存的端点与端口。
	runSettings := func() settings.Settings {
		current, _, err := settings.Load(appCtx, subscriptionStore)
		if err != nil {
			logger.Warn("读取运行参数失败，沿用启动时的值", "error", err)
			return bootSettings
		}
		return current
	}
	kernelListener := check.KernelListener{
		Manager: kernelManager,
		Secrets: subscriptionStore,
		// 规范运行配置接线（订阅兼容设计 §7.2）：canonical 节点的完整执行
		// 参数（WS/TLS、REALITY/Vision、Hysteria2 ports 等）经统一生成器进
		// 内核；损坏或不一致 fail closed，legacy/incomplete/缺失按既有兼容
		// 语义回退旧摘要路径，不伪造参数。实现见 runtime_provider.go。
		Runtimes: storeRuntimeProvider{store: subscriptionStore},
		RebuildPorts: func() {
			current := runSettings()
			kernelManager.SetPortPool(kernel.NewPortPoolAt(
				current.Run.ListenPortStart, current.Run.TestPort,
			))
		},
	}
	executor := check.NewExecutor(
		kernelListener,
		applyEndpoints(check.DefaultTargets(), bootSettings),
	)
	// 端点与超时同样在任务开始时重装：设置页保存后下一次检查就用新目标，
	// 界面因此不必再让用户「重启应用」才看到效果。
	executor.Configure = func(prev check.Targets) (check.Targets, error) {
		current, _, err := settings.Load(appCtx, subscriptionStore)
		if err != nil {
			return prev, err
		}
		return applyEndpoints(check.DefaultTargets(), current), nil
	}
	// IP 画像（attempt2/rework1）：ipCacheDays / torListHours 的运行时消费点。
	// 名单缓存文件放数据目录（0600），刷新周期与画像复用窗口都读**当前设置**——
	// 设置页保存后，下一次检查就按新周期/新窗口执行，与端点同一条「立即生效」口径。
	// 名单经官方 torbulkexitlist 直连拉取（不读环境代理），拉取失败沿用旧名单并如实降级。
	ipPicService := ippic.New(
		ippic.HTTPFetcher(ippic.DefaultTorListURL, nil),
		filepath.Join(absDataDir, "tor-exit-list.json"),
	)
	executor.IPProfile = ipProfileAdapter{
		svc:  ipPicService,
		st:   subscriptionStore,
		load: func() settings.Settings { return runSettings() },
	}
	// 六维纯净度的四个外部数据源（Word 表9：机房 ASN / DNSBL / 滥用投诉 / 注册国一致性）。
	// 只装配「怎么查」，不装配「怎么算分」——扣分口径只在 purity 包一处。
	executor.PuritySources = puritySourcesFromEnv()
	// 节点并发上限取「设置页 · 节点并发」（默认 12，1–32），保留 IPCHECK_MAX_NODE_CONCURRENCY
	// 覆盖。Task 161：环境值统一经 resolveNodeConcurrency 规范化到 1–32 后，把
	// **同一个有效值**传给 Runner（真实并发）与 api.Options.MaxNodeConcurrency
	// （API/meta 显示）——单一变量保证两个消费端永远一致。
	maxNodeConcurrency := resolveNodeConcurrency(bootSettings.Run.NodeConcurrency)
	runner := check.NewRunnerWithContext(appCtx, executor)
	runner.SetMaxNodeConcurrency(maxNodeConcurrency)
	// 状态持久化（托盘专项 + 检查运行语义返工）：
	// 终态（done / failed / canceled）与**中间态**（排队、位置前移、开跑）都落库。
	// 只写终态会让「排队位置」永远读不回来——终态时 position 已归零。
	// 钩子在 Runner 锁外回调；写库失败只记日志，不影响检查任务本身。
	attachRunPersistence(runner, subscriptionStore, logger)
	// 出口漂移基线与离线重算缓存都落在 SQLite：
	//   - 漂移要与「上一次已完成检查」比，重启后也必须还有基线；
	//   - 离线重算只消费本地缓存，没有缓存就如实 unknown。
	runner.SetExitHistory(exitHistoryStore{st: subscriptionStore})
	runner.SetOfflineCache(offlineCache{st: subscriptionStore, runs: runner})

	nodeRefs := func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
		refs, err := subscriptionStore.NodeRefs(ctx, ids)
		if err != nil {
			return nil, err
		}
		items := make([]check.NodeRef, 0, len(refs))
		for _, ref := range refs {
			items = append(items, check.NodeRef{
				ID:       ref.ID,
				Name:     ref.Name,
				Protocol: ref.Protocol,
				Host:     ref.Host,
				Port:     ref.Port,
			})
		}
		return items, nil
	}

	// 阶段 A 返工：系统代理解析能力桥。Electron 托管启动（IPCHECK_PROXY_BRIDGE=1）
	// 时经继承管道 fd 3/4 把 resolveProxy 能力交给统一下载器——正常产品
	// system 模式不再因未装配桥接而 503。独立引擎（无标志）无桥：
	// system 模式显式返回 SUB_NETWORK_CAPABILITY_UNAVAILABLE，绝不静默直连。
	var proxyResolver subscription.ProxyResolver
	if os.Getenv("IPCHECK_PROXY_BRIDGE") == "1" {
		resolver, bridgeErr := subscription.NewFDProxyResolver()
		if bridgeErr != nil {
			logger.Warn("系统代理解析桥接入失败，system 模式将显式不可用", "error", bridgeErr)
		} else {
			resolver.Start()
			proxyResolver = resolver.ResolveProxy
			logger.Info("系统代理解析桥已接入（继承管道 fd 3/4）")
		}
	}

	// M5 定时检查：状态全部落库，触发走真实检查队列。
	// 调度器只负责「到点触发 + 回写状态」，不自己造检查结论；
	// 队列忙时留在队列里等下一个 tick（PRD：运行中的触发自动排队），不丢弃也不并发跑。
	schedulerService := scheduler.New(subscriptionStore, nil)

	engineAPI, err := api.New(api.Options{
		Token:              token,
		Version:            version,
		Dev:                *dev,
		StartedAt:          startedAt,
		Addr:               listener.Addr().String(),
		DataDir:            absDataDir,
		LogLevel:           logLevel,
		MaxNodeConcurrency: maxNodeConcurrency,
		Shutdown:           func(context.Context) { requestShutdown() },
		Logger:             logger,
		Store:              subscriptionStore,
		Runs:               runner,
		NodeRefs:           nodeRefs,
		ProxyResolver:      proxyResolver,
		ExportsDir:         filepath.Join(absDataDir, "exports"),
		Distribution:       distributionService,
		Scheduler:          schedulerService,
	})
	if err != nil {
		return err
	}

	// 启动自检（PRD 5.3.2(2)④）：内核校验未通过时进入只读降级。
	//
	// 不联网、不下载、不启动内核，只核对**已安装**文件的版本 / 来源 / 摘要。
	// 自检失败不阻止引擎启动：用户仍要能看到历史与设置，只是写不进去——
	// 在不可信的内核上继续产生新数据，比暂时不能写入更糟。
	if err := kernelManager.SelfCheck(); err != nil {
		logger.Error("内核自检未通过，本次运行进入只读模式", "error", err)
		engineAPI.SetReadonly("kernel_invalid", err.Error())
	}

	// 装配顺序：调度器要先建（API 需要它算状态），但真正的触发逻辑在 API 里
	// （节点解析、范围收窄、队列忙的排队语义都在那儿）。所以建完 API 再补挂，
	// 补挂之后才启动后台循环——不会出现「已启动但还没有执行器」的空窗。
	schedulerService.SetStart(engineAPI.StartScheduledCheck)
	// 表30 订阅更新队列：到点自动拉取，与检查队列共用同一份调度状态。
	schedulerService.SetRefresh(engineAPI.RefreshSubscription)
	// 只读降级时不启动调度器后台循环：触发本身不写库，但执行体（自动刷新 /
	// 定时检查）是写路径。入口守卫已经挡住它们，这里连循环都不起——只读期间
	// 不留任何可能写数据的后台活动（防御纵深，两处缺一不可）。
	if readonly, cause, reason := engineAPI.ReadonlyState(); readonly {
		logger.Warn("只读模式下调度器不启动", "cause", cause, "reason", reason)
	} else {
		schedulerService.Start()
	}
	defer schedulerService.Stop()

	processCreatedAt, err := platform.CurrentProcessCreationTime()
	if err != nil {
		return fmt.Errorf("get process creation time: %w", err)
	}

	info := handshake.Info{
		PID:              os.Getpid(),
		Port:             tcpAddr.Port,
		StartedAt:        startedAt,
		ProcessCreatedAt: processCreatedAt,
		Version:          version,
		BaseURL:          fmt.Sprintf("http://127.0.0.1:%d", tcpAddr.Port),
	}
	if err := handshake.Write(absDataDir, info); err != nil {
		return err
	}
	defer func() {
		if err := handshake.Remove(absDataDir); err != nil {
			logger.Warn("remove handshake file failed", "error", err)
		}
	}()

	server := &http.Server{
		Handler:           engineAPI,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case sig := <-sigCh:
			logger.Info("signal received", "signal", sig.String())
			requestShutdown()
		case <-shutdownCh:
		}
	}()

	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	go platform.WatchParent(watchCtx, 2*time.Second, func(parentErr error) {
		if parentErr != nil {
			logger.Warn("parent process monitor failed; shutting down", "error", parentErr)
		} else {
			logger.Warn("parent process exited; shutting down")
		}
		requestShutdown()
	})

	logger.Info("engine listening",
		"addr", listener.Addr().String(),
		"pid", os.Getpid(),
		"dev", *dev,
		"dataDir", absDataDir,
		"version", version,
	)

	select {
	case err := <-serveErr:
		// 服务自己挂了也要把活动检查收干净，不能留下独立进程组的内核。
		if shutdownErr := stopActiveRuns(runner, logger); shutdownErr != nil {
			logger.Warn("关闭协调未完成", "error", shutdownErr)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	case <-shutdownCh:
	}

	logger.Info("shutting down")
	// 先取消并等待活动检查退出：executor 的 defer 会整组回收内核、删含凭据配置、
	// 归还端口。等不到就如实告警并强制取消父上下文，绝不假装清理完成。
	if err := stopActiveRuns(runner, logger); err != nil {
		logger.Warn("关闭协调未完成", "error", err)
		appCancel()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful shutdown failed", "error", err)
		_ = server.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}
	case <-time.After(2 * time.Second):
		logger.Warn("server did not stop within 2s")
	}
	return nil
}

func newLogger(levelName string) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(levelName) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	handler := slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
		// 按名 + 按值双重脱敏：M1 的红样本已经证明只按名挡不住
		// 「把带令牌的 URL 记在 url 键下」这种误加日志。
		ReplaceAttr: logsafe.RedactAttr,
	})
	return slog.New(handler)
}

func envString(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// stopActiveRuns 是引擎退出前的关闭协调：取消活动任务并等它真正跑完清理。
// 8 秒上限只用于避免退出流程被卡死；超时会返回错误，由调用方如实记录。
func stopActiveRuns(runner *check.Runner, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := runner.Shutdown(ctx); err != nil {
		return err
	}
	logger.Info("活动检查任务已退出，内核进程组清理完成")
	return nil
}

// reconcileInterruptedRuns 在启动时把上次退出遗留的非终态运行改成 interrupted。
//
// 失败只告警不阻断启动：一条坏记录不该让引擎起不来，但也不能静默——
// 对账失败意味着界面可能还会显示幽灵「运行中」，必须留在日志里。
func reconcileInterruptedRuns(ctx context.Context, st *store.Store, logger *slog.Logger) {
	if st == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	changed, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		logger.Warn("对账中断运行失败（界面可能仍显示运行中）", "error", err)
		return
	}
	if changed > 0 {
		logger.Info("已把上次退出时未结束的运行对账为 interrupted", "count", changed)
	}
}

// createSecureDataDir creates the data directory with secure permissions.
// On Windows, this uses os.MkdirAll followed by Store.Open to apply
// owner-only inheritable DACL. On Unix, MkdirAll with 0700 is sufficient.
func createSecureDataDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	// On Windows, Store.Open will detect and fix the directory ACL to be
	// owner-only with inheritance via ensureSecureDBDir. This is done lazily
	// to avoid a direct dependency from main.go to the Windows-only ACL functions.
	// The directory will be secured when the store opens the database.
	return nil
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// clampTo1to32 是 check.Runner.SetMaxNodeConcurrency 钳制语义的镜像：
// 1–32 恒等，低于 1 夹回 1，高于 32 夹回 32。两处语义必须保持一致——
// Runner 对经 resolveNodeConcurrency 规范化后的值必须是恒等映射，
// API/meta 显示值与 Runner 真实并发才可能完全一致（Task 161）。
func clampTo1to32(value int) int {
	switch {
	case value < 1:
		return 1
	case value > 32:
		return 32
	default:
		return value
	}
}

// resolveNodeConcurrency 把节点并发的「设置值 + IPCHECK_MAX_NODE_CONCURRENCY
// 覆盖」统一规范化到 1–32：
//   - 环境值非法或非正 → 回退设置值；
//   - 设置值也非法（理论不可能：settings 校验兜底）→ 回退默认 12；
//   - 超过上限 → 钳为 32；
//   - 结果必落在 1–32，装配点把它同时传给 Runner 与 api.Options（单一变量）。
func resolveNodeConcurrency(settingValue int) int {
	value := envInt("IPCHECK_MAX_NODE_CONCURRENCY", settingValue)
	if value < 1 {
		value = 12
	}
	return clampTo1to32(value)
}

// productionKernelLockGate 是正式启动前的内核版本锁闸门。
//
// 开发模式直接放行：本地夹具只在 -dev + IPCHECK_TEST_KERNEL 下可用，且每次
// 使用都要过安装清单/来源校验。正式模式则要求锁完整、下载前缀是官方地址、
// 当前平台有锁定资产——任何一条不满足都拒绝启动，而不是等第一次检查才失败。
func productionKernelLockGate(lock kernel.Lock, dev bool, goos, goarch string) error {
	if dev {
		return nil
	}
	if err := lock.ValidateProductionFor(goos, goarch); err != nil {
		return fmt.Errorf("内核版本锁未通过生产启动闸门（拒绝以未校验内核启动）: %w", err)
	}
	return nil
}

// ipProfileAdapter 把当前设置里的 ipCacheDays / torListHours 接到画像服务上：
// 每次判定都读「当前设置」，设置保存后下一次检查即生效（与端点同口径）。
type ipProfileAdapter struct {
	svc  *ippic.Service
	st   *store.Store
	load func() settings.Settings
}

// ProfileFor 实现 check.IPProfiler。
//
// 任务 tor-freshness（保守口径）：画像结论只保留 fresh hit/miss 与 unknown
// 三种事实——名单超过 torListHours 未成功刷新时 Tor 维度必须 unknown
// （ippic.Profile 直接报错，映射到 TorUnknown），直到刷新成功；不得用旧名单
// 或缓存画像给出确定结论。推荐层对 unknown 保持「未测量、不扣分」。
func (a ipProfileAdapter) ProfileFor(ctx context.Context, exitIP string) check.TorVerdict {
	return a.profile(ctx, exitIP, false)
}

// ProfileForMode 实现 check.IPProfileRefresher：「全量刷新」时强制刷新名单并
// 绕过 ipCacheDays 的画像缓存（Word 表14 的三种运行模式必须真的不同）。
func (a ipProfileAdapter) ProfileForMode(ctx context.Context, exitIP string, forceRefresh bool) check.TorVerdict {
	return a.profile(ctx, exitIP, forceRefresh)
}

func (a ipProfileAdapter) profile(ctx context.Context, exitIP string, forceRefresh bool) check.TorVerdict {
	current := a.load()
	profile, err := a.svc.ProfileMode(ctx, a.st, exitIP,
		time.Duration(current.Data.IPCacheDays)*24*time.Hour,
		time.Duration(current.Data.TorListHours)*time.Hour, forceRefresh)
	if err != nil {
		return check.TorVerdict{Status: check.TorUnknown,
			Detail: "Tor 名单未成功刷新，画像不可用: " + err.Error()}
	}
	if profile.TorExit {
		return check.TorVerdict{Status: check.TorHit,
			Detail: "出口 IP 命中 Tor 出口名单"}
	}
	return check.TorVerdict{Status: check.TorMiss,
		Detail: "出口 IP 未命中 Tor 出口名单"}
}

// applyEndpoints 用「设置 · 检查端点」覆盖默认探测目标。
// 只换 URL，判定规则（Markers / OKBodyAll / RejectBody）仍由代码保证：
// 端点可以配置，判定口径不能被用户改松，否则「可用」就失去了意义。
func applyEndpoints(targets check.Targets, s settings.Settings) check.Targets {
	setAI := func(key, url string) {
		endpoint, ok := targets.AI[key]
		if !ok || strings.TrimSpace(url) == "" {
			return
		}
		endpoint.URL = strings.TrimSpace(url)
		targets.AI[key] = endpoint
	}
	setAI("chatgpt", s.Endpoints.ChatGPT)
	setAI("claude", s.Endpoints.Claude)
	setAI("gemini", s.Endpoints.Gemini)
	if url := strings.TrimSpace(s.Endpoints.Google); url != "" {
		targets.Latency.URL = url
	}
	if url := strings.TrimSpace(s.Endpoints.SpeedTest); url != "" {
		targets.Speed = url
	}
	if s.Run.RequestTimeout > 0 {
		targets.Timeout = time.Duration(s.Run.RequestTimeout) * time.Second
	}
	if s.Run.ConnectTimeout > 0 {
		targets.DialTimeout = time.Duration(s.Run.ConnectTimeout) * time.Second
	}
	return targets
}

// puritySourcesFromEnv 装配六维纯净度的四个外部数据源。
//
// 接口约定（本地 fake 服务、自建名单服务、静态 JSON 服务都适用）：
//
//	GET {URL}?ip={出口IP} → 200 application/json
//	{"status":"hit"|"miss"|"unknown","count":N,"detail":"..."}
//
// DNSBL 与滥用投诉是**逐条计数**维度：hit 必须带 count ≥ 1，否则按未测量处理
// （判不出扣多少分就不能虚扣，也不能当成 0 条未命中）。
//
// 为什么是环境变量而不是设置页：这四项是「外部数据供给」，不是 PRD 5.1.7 五个
// 设置 Tab 里的用户选项；把地址写进设置文档还会跟着备份一起导出。
// 未配置即 unknown —— 对应 Word「维度来源缺失时不计入扣分而不是记 0 分」，
// 评分结果的 unmeasured 会原样列出缺哪几维，界面显示「未测量」而不是满分。
// 这条 fail-closed 闸门在 purity.Sources 里统一实现，装配层不做任何降级。
func puritySourcesFromEnv() purity.Sources {
	source := func(key string, dimension purity.Dimension) purity.Source {
		return purity.NewHTTPSource(purity.HTTPSourceConfig{
			URL:       envString(key, ""),
			Dimension: dimension,
		})
	}
	return purity.Sources{
		DatacenterASN: source("IPCHECK_PURITY_ASN_URL", purity.DimDatacenterASN),
		DNSBL:         source("IPCHECK_PURITY_DNSBL_URL", purity.DimDNSBL),
		Abuse:         source("IPCHECK_PURITY_ABUSE_URL", purity.DimAbuse),
		RegCountry:    source("IPCHECK_PURITY_REGCOUNTRY_URL", purity.DimRegCountry),
	}
}

// exitHistoryStore 把出口历史落到 SQLite（漂移基线）。
type exitHistoryStore struct {
	st *store.Store
}

// LastExit 实现 check.ExitHistory。
func (h exitHistoryStore) LastExit(ctx context.Context, nodeID string) (check.ExitRecord, bool) {
	if h.st == nil {
		return check.ExitRecord{}, false
	}
	last, err := h.st.LastNodeExit(ctx, nodeID)
	if err != nil {
		return check.ExitRecord{}, false
	}
	return check.ExitRecord{
		NodeID: last.NodeID, RunID: last.RunID, ExitIP: last.ExitIP, CheckedAt: last.CheckedAt,
	}, true
}

// RecordExit 实现 check.ExitHistory。
func (h exitHistoryStore) RecordExit(ctx context.Context, record check.ExitRecord) error {
	if h.st == nil {
		return nil
	}
	return h.st.RecordNodeExit(ctx, store.NodeExit{
		NodeID: record.NodeID, RunID: record.RunID, ExitIP: record.ExitIP, CheckedAt: record.CheckedAt,
	})
}

// offlineCache 是「离线重算」的唯一数据来源：同一节点上一次已完成检查的结果。
//
// 先查内存（最新、最快），再查落库历史（重启后仍然可用）。两条路径都只认
// done 状态的任务：取消/失败的半截结果不能当缓存，也不能当漂移基线。
type offlineCache struct {
	st   *store.Store
	runs *check.Runner
}

// CachedResult 实现 check.OfflineCache。
func (c offlineCache) CachedResult(ctx context.Context, nodeID string) (check.NodeResult, string, bool) {
	if c.runs != nil {
		for _, job := range c.runs.List() {
			if job.Status != check.StatusDone {
				continue
			}
			for _, result := range job.Results {
				if result.NodeID == nodeID && result.ExitIP != nil && result.ExitIP.IP != "" {
					return result, job.ID, true
				}
			}
		}
	}
	if c.st == nil {
		return check.NodeResult{}, "", false
	}
	// Qoder v4 第4项：缓存查找同样不设 200 条上限——否则第 201 条之后的历史
	// 节点在离线重算里查不到缓存，会被误判成「无缓存」。limit=0 取全量。
	records, err := c.st.ListCheckRuns(ctx, 0)
	if err != nil {
		return check.NodeResult{}, "", false
	}
	for _, record := range records {
		var job check.Job
		if err := json.Unmarshal(record.Payload, &job); err != nil || job.ID == "" {
			continue
		}
		if job.Status != check.StatusDone {
			continue
		}
		for _, result := range job.Results {
			if result.NodeID == nodeID && result.ExitIP != nil && result.ExitIP.IP != "" {
				return result, job.ID, true
			}
		}
	}
	return check.NodeResult{}, "", false
}

// attachRunPersistence 把检查任务的每一次状态变化写进 check_runs（完整 Job JSON）。
//
// 为什么中间态也要写：排队位置只在排队时存在。只写终态的话，重启或另一个实例
// 既看不到「还有哪些任务在排队」，也读不到它们最后已知的位置。
// 这里不承诺重启后自动续跑：记录是历史快照，不是可恢复的运行时状态。
//
// F-01 修订：钩子返回错误，终态持久化失败将阻止对外宣称完成。
func attachRunPersistence(runner *check.Runner, st *store.Store, logger *slog.Logger) {
	if runner == nil || st == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	p := newCheckRunPersistence(st, logger)
	// 中间态（排队 / 位置前移 / 开跑 / 排队取消）与终态都走同一个写入器：
	// 两条路径的分工只在于触发时机，落库格式必须完全一致。running 期间的
	// 逐节点结果再走 UpdateCheckRunProgress 检查点，进程被杀时已完成节点不丢。
	runner.SetOnStateChange(p.save)
	runner.SetOnFinished(p.save)
	runner.SetOnProgress(p.progress)
}

// checkRunProgressState 是单个任务的检查点写者状态：lastPayload 是我们确认
// 已落库的完整 Job JSON（CAS 的 oldPayload），disabled 在终态/冲突不可恢复后置位，
// 避免对已结束任务继续空转写检查点。
type checkRunProgressState struct {
	mu          sync.Mutex
	lastPayload []byte
	disabled    bool
}

// checkRunPersistence 把 Runner 的状态/终态快照与 running 检查点接到 store。
// save 负责 SaveCheckRun（状态迁移与终态覆盖），progress 负责
// UpdateCheckRunProgress（只推进 running 载荷）。两者共用 lastPayload 作为 CAS 旧版本。
type checkRunPersistence struct {
	st     *store.Store
	logger *slog.Logger
	mu     sync.Mutex
	states map[string]*checkRunProgressState
}

func newCheckRunPersistence(st *store.Store, logger *slog.Logger) *checkRunPersistence {
	return &checkRunPersistence{st: st, logger: logger, states: make(map[string]*checkRunProgressState)}
}

func (p *checkRunPersistence) state(id string) *checkRunProgressState {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.states[id]
	if state == nil {
		state = &checkRunProgressState{}
		p.states[id] = state
	}
	return state
}

func (p *checkRunPersistence) forget(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, id)
}

func isTerminalRunStatus(status check.Status) bool {
	switch status {
	case check.StatusDone, check.StatusCanceled, check.StatusFailed, check.StatusInterrupted:
		return true
	default:
		return false
	}
}

func (p *checkRunPersistence) readRun(id string) (store.CheckRun, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.st.GetCheckRun(ctx, id)
}

// save 是 SetOnStateChange / SetOnFinished 共用的落库器。成功后把 payload 记为
// 该任务的最新已提交版本；终态成功则丢弃检查点状态（任务已结束，不再需要 CAS 旧版）。
func (p *checkRunPersistence) save(job check.Job) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	payload, err := json.Marshal(job)
	if err != nil {
		p.logger.Error("marshal check run failed", "run_id", job.ID, "status", string(job.Status), "error", err)
		return fmt.Errorf("序列化检查任务失败: %w", err)
	}
	if err := p.st.SaveCheckRun(ctx, store.CheckRun{
		ID:              job.ID,
		ClientRequestID: job.ClientRequestID,
		Status:          string(job.Status),
		CreatedAt:       job.CreatedAt,
		Payload:         payload,
	}); err != nil {
		p.logger.Error("persist check run failed", "run_id", job.ID, "status", string(job.Status), "error", err)
		return fmt.Errorf("持久化检查任务失败: %w", err)
	}
	if isTerminalRunStatus(job.Status) {
		p.forget(job.ID)
		return nil
	}
	state := p.state(job.ID)
	state.mu.Lock()
	state.lastPayload = payload
	state.disabled = false
	state.mu.Unlock()
	return nil
}

// progress 是 SetOnProgress 的落库器：把 running 任务的逐节点结果按完整旧载荷 CAS
// 推进。并发节点完成顺序不定，因此同一任务的检查点在 state.mu 内串行；冲突时重读
// 当前载荷再试——更新的快照已包含旧结果时直接丢弃本快照，落后的快照按新旧版补写。
// 任何失败都只记日志：进度检查点是尽力而为，终态仍由 save 保证完整落库。
func (p *checkRunPersistence) progress(job check.Job) error {
	if p == nil || p.st == nil || job.Status != check.StatusRunning || job.Completed <= 0 {
		return nil
	}
	candidate, err := json.Marshal(job)
	if err != nil {
		p.logger.Error("marshal check run progress failed", "run_id", job.ID, "error", err)
		return nil
	}
	state := p.state(job.ID)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.disabled {
		return nil
	}
	oldPayload := state.lastPayload
	for attempt := 0; attempt < 5; attempt++ {
		if len(oldPayload) == 0 {
			current, readErr := p.readRun(job.ID)
			if readErr != nil {
				p.logger.Warn("read check run before progress checkpoint failed", "run_id", job.ID, "error", readErr)
				return nil
			}
			if current.Status != string(check.StatusRunning) {
				state.disabled = true
				return nil
			}
			if bytes.Equal(current.Payload, candidate) {
				state.lastPayload = candidate
				return nil
			}
			oldPayload = current.Payload
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = p.st.UpdateCheckRunProgress(ctx, job.ID, oldPayload, job.Completed, candidate)
		cancel()
		switch {
		case err == nil:
			state.lastPayload = candidate
			state.disabled = false
			return nil
		case errors.Is(err, store.ErrCheckRunAlreadyApplied):
			state.lastPayload = candidate
			return nil
		case errors.Is(err, store.ErrCheckRunConflict):
			current, readErr := p.readRun(job.ID)
			if readErr != nil {
				p.logger.Warn("read check run after progress conflict failed", "run_id", job.ID, "error", readErr)
				return nil
			}
			if current.Status != string(check.StatusRunning) {
				state.disabled = true
				return nil
			}
			if bytes.Equal(current.Payload, candidate) {
				state.lastPayload = candidate
				return nil
			}
			var currentProgress struct {
				Completed int `json:"completed"`
			}
			if unmarshalErr := json.Unmarshal(current.Payload, &currentProgress); unmarshalErr == nil && currentProgress.Completed >= job.Completed {
				// 更新的检查点已包含本快照的全部结果；旧快照不再回写。
				state.lastPayload = current.Payload
				return nil
			}
			oldPayload = current.Payload
		default:
			p.logger.Warn("persist check run progress failed", "run_id", job.ID, "completed", job.Completed, "error", err)
			return nil
		}
	}
	p.logger.Warn("persist check run progress exhausted retries", "run_id", job.ID, "completed", job.Completed)
	return nil
}
