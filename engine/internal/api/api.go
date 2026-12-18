// Package api 提供只监听回环地址的本地 HTTP API。
//
// 安全边界：
//   - 除 /healthz 外全部要求 Bearer 令牌；令牌只在内存中比较，不写日志。
//   - 只接受 127.0.0.1 / localhost / ::1 且端口与监听端口一致的 Host，防 DNS rebinding。
//   - CORS 只放行 app://ipcheck 与开发态 Vite 地址。
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// Options 是引擎 API 的装配参数。
type Options struct {
	Token              string
	Version            string
	Dev                bool
	StartedAt          time.Time
	Addr               string
	DataDir            string
	LogLevel           string
	MaxNodeConcurrency int
	Shutdown           func(context.Context)
	Logger             *slog.Logger
	// Store 为 nil 时订阅/节点接口返回 503，而不是假装成功。
	Store *store.Store
	// SubscriptionClient / SubscriptionTimeout 便于测试注入夹具客户端与短超时。
	SubscriptionClient  *http.Client
	SubscriptionTimeout time.Duration
	// SubscriptionPrivateAllowlist 是订阅 URL 的私网/回环白名单（精确主机名或
	// IP 字面量）。空白名单 = 一律拒绝回环/私网目标（生产默认）；测试注入
	// "127.0.0.1" 以便回环夹具照常工作。重定向目标同样受白名单约束（Task 9）。
	SubscriptionPrivateAllowlist []string
	// ProxyResolver 是阶段 A 的系统代理解析能力通道（Electron 桥注入）。
	// nil = 无桥接能力：networkMode=system 时显式返回
	// SUB_NETWORK_CAPABILITY_UNAVAILABLE，绝不静默降级成直连。
	ProxyResolver subscription.ProxyResolver
	// SubscriptionDownloader 仅供测试注入完整下载器；nil 时 New() 按其余
	// 选项构造生产下载器（含 SubscriptionClient 夹具兼容）。
	SubscriptionDownloader *subscription.Downloader
	// NetworkProbe 是本机联网状态探针（PRD 5.1.1（1）② 离线确认的唯一依据）。
	// nil 时用 LocalNetworkProbe：只枚举本机接口，不修改系统网络设置、不发外部
	// 请求。测试注入固定结果，避免真实网络差异影响断言。
	NetworkProbe NetworkProbe
	// Runs 是单任务检查队列；为 nil 时 /api/v1/runs 返回 503。
	Runs *check.Runner
	// NodeRefs 把节点 id 解析成检查用的最小信息（不含凭据）。
	NodeRefs func(ctx context.Context, ids []string) ([]check.NodeRef, error)
	// ExportsDir 是导出文件目录；为空时用 DataDir/exports。
	ExportsDir string
	// Distribution 是带令牌的本地分发服务；为 nil 时相关接口返回 503。
	Distribution *distribute.Service
	// Scheduler 是 M5 的定时检查服务；为 nil 时设置/调度接口返回 503。
	Scheduler *scheduler.Service
}

// Server 实现 http.Handler。
type Server struct {
	opts         Options
	logger       *slog.Logger
	handler      http.Handler
	port         string
	startedAt    time.Time
	store        *store.Store
	runs         *check.Runner
	nodeRefs     func(ctx context.Context, ids []string) ([]check.NodeRef, error)
	distribution *distribute.Service
	sched        *scheduler.Service
	// downloader 是阶段 A 的统一下载器：URL 导入、手动刷新、定时刷新共用。
	downloader *subscription.Downloader

	// scheduleEditBarrier 仅由测试注入：在 PATCH 读快照与条件写回之间提供
	// 确定性交错点（PATCH↔PATCH 屏障回归）。生产路径恒为 nil，无任何行为差异。
	scheduleEditBarrier func(id string)

	// bootSettings 是进程启动时读到的设置。保存后与它对比才能如实回答
	// 「哪些项要重启引擎才生效」（见 m5.go 的 pendingRestart）。
	bootSettings settings.Settings

	// 真实凭据分发授权只存在内存里：不落库、不写日志，引擎重启后自动消失。
	// 见 m4.go 的 distributionGrant / evaluateDistributionGrant。
	distAuthMu sync.Mutex
	distAuth   *distributionGrant

	// lanApplyError 记录最近一次「局域网监听切换失败」的原因（attempt3）：
	// 设置保存成功但切换失败时，设置视图必须如实带出，成功应用后清除（nil）。
	lanApplyMu    sync.Mutex
	lanApplyError error

	// 只读降级（PRD 5.3.2(2)④）：内核校验未通过时，写入类接口一律拒绝，
	// 读取与退出照常——用户不能在被篡改的内核上继续产生新数据，但仍要能看历史。
	// 由装配层在启动自检后调用 SetReadonly 置位，运行期不再回退（重启才重新自检）。
	readonlyMu     sync.RWMutex
	readonly       bool
	readonlyCause  string
	readonlyReason string
}

const (
	tokenHeaderPrefix = "Bearer "
	maxRequestIDLen   = 32
)

// New 装配路由与中间件。
func New(opts Options) (*Server, error) {
	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("api: token is required")
	}
	host, port, err := net.SplitHostPort(opts.Addr)
	if err != nil {
		return nil, fmt.Errorf("api: invalid listen address: %w", err)
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("api: address %q is not loopback", opts.Addr)
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.StartedAt.IsZero() {
		opts.StartedAt = time.Now()
	}
	if opts.Shutdown == nil {
		opts.Shutdown = func(context.Context) {}
	}
	if opts.MaxNodeConcurrency <= 0 {
		opts.MaxNodeConcurrency = 4
	}

	s := &Server{
		opts:         opts,
		logger:       opts.Logger,
		port:         port,
		startedAt:    opts.StartedAt,
		store:        opts.Store,
		runs:         opts.Runs,
		nodeRefs:     opts.NodeRefs,
		distribution: opts.Distribution,
		sched:        opts.Scheduler,
	}

	// 阶段 A：统一下载器装配。测试可注入完整下载器；否则按选项构造，
	// SubscriptionClient 夹具继续以注入语义生效（跳过代理/DNS 守卫）。
	if opts.SubscriptionDownloader != nil {
		s.downloader = opts.SubscriptionDownloader
	} else {
		downloader := subscription.NewDownloader(opts.Version, opts.SubscriptionPrivateAllowlist, opts.ProxyResolver)
		if opts.SubscriptionTimeout > 0 {
			downloader.Timeout = opts.SubscriptionTimeout
		}
		if opts.SubscriptionClient != nil {
			downloader.InjectedClient = opts.SubscriptionClient
		}
		s.downloader = downloader
	}

	// 启动时把设置读进内存：一是算 pendingRestart 的基线，二是给「立即运行」
	// 提供 SpeedTest 口径。读失败就退回 PRD 默认值，不让启动失败。
	if s.store != nil {
		loadCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if effective, _, err := settings.Load(loadCtx, s.store); err == nil {
			s.bootSettings = effective
			// Task 9：局域网访问跨重启生效——启动时就按已保存的开关装配分发服务。
			s.applyDistributionSecurity(effective.Security.LANAccess)
		} else {
			s.bootSettings = settings.Default()
			s.logger.Warn("读取已保存设置失败，本次运行使用默认值", "error", err)
		}
		cancel()
	} else {
		s.bootSettings = settings.Default()
	}

	router := chi.NewRouter()
	router.Use(s.recoverer)
	router.Use(s.requestLogger)
	router.Use(s.securityHeaders)
	router.Use(s.hostGuard)
	router.Use(s.cors)

	router.Get("/healthz", s.handleHealthz)
	router.Group(func(r chi.Router) {
		r.Use(s.authenticate)
		// 只读降级（PRD 5.3.2(2)④）：内核校验未通过时写入一律 403 readonly_mode。
		// 放在鉴权之后：未授权请求仍按 401 处理，不能靠只读态绕过鉴权。
		r.Use(s.requireWritable)
		r.Get("/api/v1/meta", s.handleMeta)
		r.Post("/internal/shutdown", s.handleShutdown)
		// 本机联网状态（PRD 5.1.1（1）②）：只读、无副作用，只用于发起检查前的
		// 离线确认判断，不参与检查判定，也不改任何系统网络设置。
		r.Get("/api/v1/network/status", s.handleNetworkStatus)

		// 检查任务：单任务队列 + SSE 进度 + 取消。队列未接线时 503，不假装能跑。
		r.Route("/api/v1/runs", func(r chi.Router) {
			r.Use(s.requireRuns)
			r.Get("/", s.handleListRuns)
			r.Post("/", s.handleCreateRun)
			r.Get("/{id}", s.handleGetRun)
			r.Post("/{id}/cancel", s.handleCancelRun)
			r.Post("/{id}/retry", s.handleRetryRun)
			r.Get("/{id}/events", s.handleRunEvents)
		})

		// 订阅与节点：数据库未就绪时统一 503，不假装成功。
		r.Group(func(r chi.Router) {
			r.Use(s.requireStore)
			r.Route("/api/v1/subscriptions", func(r chi.Router) {
				r.Get("/", s.handleListSubscriptions)
				r.Post("/", s.handleCreateSubscription)
				r.Get("/{id}", s.handleGetSubscription)
				r.Get("/{id}/source-url", s.handleGetSubscriptionSourceURL)
				r.Patch("/{id}", s.handleUpdateSubscription)
				r.Delete("/{id}", s.handleDeleteSubscription)
				r.Post("/{id}/refresh", s.handleRefreshSubscription)
			})
			r.Get("/api/v1/nodes", s.handleListNodes)
			// 按节点聚合最近一次有结果的检查（Word 表7 八类信息列的数据源）。
			r.Get("/api/v1/nodes/latest-results", s.handleNodesLatestResults)
			r.Get("/api/v1/nodes/{id}", s.handleGetNode)
			// 出口漂移基线（Word 表7 / 5.2.2④）：最近两次已完成检查的出口对比。
			r.Get("/api/v1/nodes/{id}/exit-history", s.handleNodeExitHistory)

			// M4：推荐、门槛、导出草稿/预览/历史、本地分发服务。
			r.Get("/api/v1/recommendations", s.handleRecommendations)
			r.Get("/api/v1/settings/thresholds", s.handleGetThresholds)
			r.Put("/api/v1/settings/thresholds", s.handlePutThresholds)
			r.Get("/api/v1/exports/draft", s.handleGetDraft)
			r.Put("/api/v1/exports/draft", s.handlePutDraft)
			r.Get("/api/v1/exports", s.handleListExports)
			r.Post("/api/v1/exports/preview", s.handlePreviewExport)
			r.Post("/api/v1/exports/save", s.handleSaveExport)
			r.Post("/api/v1/exports", s.handleCreateExport)
			r.Get("/api/v1/exports/{id}", s.handleGetExport)
			r.Get("/api/v1/distribution", s.handleDistributionStatus)
			r.Post("/api/v1/distribution/start", s.handleDistributionStart)
			r.Post("/api/v1/distribution/stop", s.handleDistributionStop)
			r.Post("/api/v1/distribution/token/reset", s.handleDistributionResetToken)
			r.Post("/api/v1/distribution/authorize", s.handleDistributionAuthorize)
			r.Post("/api/v1/distribution/revoke", s.handleDistributionRevoke)
			r.Get("/api/v1/distribution/pulls", s.handleDistributionPulls)

			// M5：五组设置、定时任务、备份恢复。
			r.Get("/api/v1/settings", s.handleGetSettings)
			r.Put("/api/v1/settings", s.handlePutSettings)
			// 表35：清理 IP 画像缓存（危险操作，界面二次确认后调用）。
			r.Post("/api/v1/settings/cache/clear-profiles", s.handleClearProfiles)
			r.Route("/api/v1/schedules", func(r chi.Router) {
				r.Get("/", s.handleListSchedules)
				r.Post("/", s.handleCreateSchedule)
				r.Patch("/{id}", s.handleUpdateSchedule)
				r.Delete("/{id}", s.handleDeleteSchedule)
				r.Post("/{id}/run", s.handleRunSchedule)
			})
			r.Get("/api/v1/backup", s.handleGetBackup)
			r.Post("/api/v1/backup/save", s.handleSaveBackup)
			r.Post("/api/v1/backup/restore", s.handleRestoreBackup)
		})
	})

	router.NotFound(s.handleNotFound)
	router.MethodNotAllowed(s.handleMethodNotAllowed)

	s.handler = router
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered",
					"request_id", requestID(r),
					"method", r.Method,
					"path", r.URL.Path,
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)
				s.writeError(w, http.StatusInternalServerError, "INTERNAL", "引擎内部错误", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(payload []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	written, err := w.ResponseWriter.Write(payload)
	w.bytes += written
	return written, err
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := &statusWriter{ResponseWriter: w}
		rid := newRequestID()
		wrapped.Header().Set("X-Request-Id", rid)
		r = r.WithContext(withRequestID(r.Context(), rid))

		next.ServeHTTP(wrapped, r)

		status := wrapped.status
		if status == 0 {
			status = http.StatusOK
		}
		level := slog.LevelInfo
		if r.URL.Path == "/healthz" {
			level = slog.LevelDebug
		}
		s.logger.Log(r.Context(), level, "http request",
			"request_id", rid,
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"bytes", wrapped.bytes,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(r.Host)
		if err != nil || port != s.port || !isLoopbackHost(host) {
			s.writeError(w, http.StatusForbidden, "FORBIDDEN_HOST", "只接受本机回环地址访问", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, Last-Event-ID")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/internal/") {
			next.ServeHTTP(w, r)
			return
		}
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, tokenHeaderPrefix) {
			s.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "缺少访问令牌", nil)
			return
		}
		provided := strings.TrimSpace(strings.TrimPrefix(header, tokenHeaderPrefix))
		if !tokenEqual(provided, s.opts.Token) {
			s.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "访问令牌无效", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) originAllowed(origin string) bool {
	switch origin {
	case "app://ipcheck":
		return true
	}
	if s.opts.Dev {
		return origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173"
	}
	return false
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"version":  s.opts.Version,
		"uptimeMs": time.Since(s.startedAt).Milliseconds(),
	})
}

type capabilities struct {
	Subscriptions   bool `json:"subscriptions"`
	Checks          bool `json:"checks"`
	Trends          bool `json:"trends"`
	Recommendations bool `json:"recommendations"`
	Exports         bool `json:"exports"`
	Scheduler       bool `json:"scheduler"`
	Distribution    bool `json:"distribution"`
}

type counts struct {
	Subscriptions int `json:"subscriptions"`
	Nodes         int `json:"nodes"`
	Runs          int `json:"runs"`
}

type thresholds struct {
	AIMinAvailable int     `json:"aiMinAvailable"`
	AITotal        int     `json:"aiTotal"`
	MaxLatencyMS   int     `json:"maxLatencyMs"`
	MinPurity      int     `json:"minPurity"`
	MinSpeedMbps   float64 `json:"minSpeedMbps"`
}

type runtimeInfo struct {
	DataDir            string `json:"dataDir"`
	LogLevel           string `json:"logLevel"`
	MaxNodeConcurrency int    `json:"maxNodeConcurrency"`
}

type metaResponse struct {
	Version      string       `json:"version"`
	APIVersion   string       `json:"apiVersion"`
	Platform     string       `json:"platform"`
	Arch         string       `json:"arch"`
	GoVersion    string       `json:"goVersion"`
	Dev          bool         `json:"dev"`
	StartedAt    time.Time    `json:"startedAt"`
	UptimeMS     int64        `json:"uptimeMs"`
	State        string       `json:"state"`
	Capabilities capabilities `json:"capabilities"`
	Counts       counts       `json:"counts"`
	Thresholds   thresholds   `json:"thresholds"`
	Runtime      runtimeInfo  `json:"runtime"`
	// 只读降级（PRD 5.3.2(2)④）：界面据此显示「内核校验未通过，当前为只读模式」，
	// 并把写入入口置灰——而不是等用户点下去才收到 403。
	Readonly       bool   `json:"readonly"`
	ReadonlyCause  string `json:"readonlyCause,omitempty"`
	ReadonlyReason string `json:"readonlyReason,omitempty"`
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	// 计数优先取真实值；取不到就保持 0，不拿估算值冒充。
	countValues := counts{}
	subscriptionsReady := s.store != nil
	if subscriptionsReady {
		if value, err := s.store.CountSubscriptions(r.Context()); err == nil {
			countValues.Subscriptions = value
		}
		if value, err := s.store.CountNodes(r.Context()); err == nil {
			countValues.Nodes = value
		}
	}
	// checks 能力只在检查队列真的装配好时为 true；没有队列就没有「发起检查」入口。
	// 计数与 /runs 列表同口径：内存任务 + 落库的历史终态任务（重启后不再是 0）。
	checksReady := s.runs != nil
	if checksReady {
		seen := make(map[string]bool)
		for _, job := range s.runs.List() {
			seen[job.ID] = true
		}
		total := len(seen)
		persistedJobs, persistErr := s.persistedJobs(r.Context())
		if persistErr != nil {
			// 历史读取失败，健康检查不能冒充「全在内存」。
			s.writeError(w, http.StatusInternalServerError, "HISTORY_UNAVAILABLE", "检查历史读取失败", nil)
			return
		}
		for _, job := range persistedJobs {
			if !seen[job.ID] {
				seen[job.ID] = true
				total++
			}
		}
		countValues.Runs = total
	}
	// 门槛以「设置 · 评分与推荐」里保存的为准，未保存时用 PRD 默认值。
	effective := s.effectiveThresholds(r.Context())
	readonly, readonlyCause, readonlyReason := s.ReadonlyState()
	s.writeJSON(w, http.StatusOK, metaResponse{
		Version:    s.opts.Version,
		APIVersion: "v1",
		Platform:   runtime.GOOS,
		Arch:       runtime.GOARCH,
		GoVersion:  runtime.Version(),
		Dev:        s.opts.Dev,
		StartedAt:  s.startedAt,
		UptimeMS:   time.Since(s.startedAt).Milliseconds(),
		State:      "ready",
		Capabilities: capabilities{
			Subscriptions: subscriptionsReady,
			Checks:        checksReady,
			Trends:        false,
			// 推荐要有队列（真实结果）+ 数据库（门槛）；导出只需要数据库。
			Recommendations: checksReady && subscriptionsReady,
			Exports:         subscriptionsReady,
			Scheduler:       s.sched != nil,
			Distribution:    s.distribution != nil,
		},
		Counts: countValues,
		Thresholds: thresholds{
			AIMinAvailable: effective.AIMinAvailable,
			AITotal:        effective.AITotal,
			MaxLatencyMS:   effective.MaxLatencyMS,
			MinPurity:      effective.MinPurity,
			MinSpeedMbps:   effective.MinSpeedMbps,
		},
		Runtime: runtimeInfo{
			DataDir:            s.opts.DataDir,
			LogLevel:           s.opts.LogLevel,
			MaxNodeConcurrency: s.opts.MaxNodeConcurrency,
		},
		Readonly:       readonly,
		ReadonlyCause:  readonlyCause,
		ReadonlyReason: readonlyReason,
	})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	// 响应写出后再触发退出，避免壳层收到连接被重置。
	go s.opts.Shutdown(context.Background())
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, http.StatusNotFound, "NOT_FOUND", "接口不存在", map[string]any{"path": r.URL.Path})
}

func (s *Server) handleMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "请求方法不受支持", map[string]any{
		"method": r.Method,
		"path":   r.URL.Path,
	})
}

type errorEnvelope struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// PrdCode 是 PRD 5.4 的契约码值（run_busy / parse_failed …）。边缘码没有这一项。
	PrdCode string `json:"prdCode,omitempty"`
	// Advice 是 PRD 四段结构里的「下一步」：界面直接显示，不用自己拼文案。
	Advice  string         `json:"advice,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

func (s *Server) writeError(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	prdCode, advice := prdMappingFor(code)
	s.writeJSON(w, status, errorEnvelope{Error: errorDetail{
		Code:    code,
		Message: message,
		PrdCode: prdCode,
		Advice:  advice,
		Details: details,
	}})
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("write response", "error", err)
	}
}

func tokenEqual(provided, expected string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedHash[:], expectedHash[:]) == 1
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

type requestIDKey struct{}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func requestID(r *http.Request) string {
	if id, ok := r.Context().Value(requestIDKey{}).(string); ok {
		return id
	}
	return ""
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// RequestID 供后续 SSE / 测试读取。
func RequestID(r *http.Request) string {
	id := requestID(r)
	if len(id) > maxRequestIDLen {
		return id[:maxRequestIDLen]
	}
	return id
}
