// M5 接口：五组设置、定时任务（Cron）、备份恢复。
//
// 三条边界写在最前面：
//   - 设置是**全量覆盖**写（PUT 一次发整份），不做「只改一个字段」的合并语义，
//     避免前后端各存一半、备份恢复时对不上；
//   - 定时任务的状态（next_run_at / last_* / misfire_merged）全部来自数据库，
//     接口不维护内存影子状态；Cron 的下一次时间按**系统时区**计算；
//   - 备份只带元数据，恢复前必须整体校验通过，不做部分恢复。
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ipcheck/engine/internal/backup"
	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/export"
	"ipcheck/engine/internal/recommend"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

const (
	maxSchedules = 100
	// maxScheduleEditAttempts 是 PATCH 的 updated_at CAS 重试上限：每次落空
	// 都基于最新行重放，8 次冲突在实际负载下不可能全部连续发生。
	maxScheduleEditAttempts = 8
	// 备份带全量目录元数据，独立于普通 API 请求的 1 MiB 上限。
	maxBackupDocumentBytes = 16 << 20
)

// settingsView 是 GET/PUT /api/v1/settings 的响应。
//
// pendingRestart 如实列出「已保存但要下次启动引擎才生效」的字段（内核路径、并发上限）。
// 端口池起点、测试实例端口、端点与超时**不在其中**：它们在每次任务开始时重新装配，
// 保存后下一次检查就用新值，因此不会被说成「需要重启」。
// recordedOnly 列出「当前构建只记录、还没有消费方」的字段，同样不假装生效。
type settingsView struct {
	Settings       settings.Settings `json:"settings"`
	Defaults       settings.Settings `json:"defaults"`
	UpdatedAt      *time.Time        `json:"updatedAt,omitempty"`
	PendingRestart []string          `json:"pendingRestart"`
	RecordedOnly   []string          `json:"recordedOnly"`
	Scheduler      scheduler.State   `json:"scheduler"`
	Security       securityView      `json:"security"`
	Stats          statsView         `json:"stats"`
}

// securityView 是安全 Tab 需要的只读事实 + 唯一可写偏好。
type securityView struct {
	ListenAddr  string `json:"listenAddr"`
	TokenMasked string `json:"tokenMasked"`
	// LANAccessSaved：设置里已保存的偏好（lanAccess=true）。
	LANAccessSaved bool `json:"lanAccessSaved"`
	// LANAccessApplied：分发服务当前**真实**监听 LAN（running 且 listenScope=lan）。
	// 服务未启动或切换失败时必须是 false——不把「偏好已保存」冒充「已生效」（attempt3）。
	LANAccessApplied bool `json:"lanAccessApplied"`
	// DistributionRunning：分发服务当前是否在运行。未运行 + 已保存偏好 =
	// 界面显示「已保存，下次启动生效」。
	DistributionRunning bool `json:"distributionRunning"`
	// LANApplyError：最近一次切换监听范围的失败原因；成功应用后清除。
	LANApplyError string `json:"lanApplyError,omitempty"`
	TokenNote     string `json:"tokenNote"`
}

// statsView 是「缓存与数据」统计卡的数据来源。
type statsView struct {
	Nodes         int   `json:"nodes"`
	Subscriptions int   `json:"subscriptions"`
	Runs          int   `json:"runs"`
	Schedules     int   `json:"schedules"`
	DBBytes       int64 `json:"dbBytes"`
	// IPProfiles 是 ip_profiles 表条数（表35 四卡之一：IP 画像缓存）。
	IPProfiles int `json:"ipProfiles"`
}

func (s *Server) schedulerLocation() *time.Location {
	if s.sched == nil {
		return time.Local
	}
	return s.sched.Location()
}

func (s *Server) schedulerState(ctx context.Context) scheduler.State {
	if s.sched == nil {
		return scheduler.State{
			Timezone:         localZoneName(),
			MisfireGraceSecs: int(scheduler.MisfireGraceTime / time.Second),
		}
	}
	state := s.sched.State(ctx)
	// Go 没显式指定时区时把名字报成 "Local"，界面上「当前按系统时区执行: Local」
	// 对用户没有信息量，这里还原成 IANA 名（例如 Asia/Shanghai）。
	if state.Timezone == "" || state.Timezone == "Local" {
		state.Timezone = localZoneName()
	}
	return state
}

// localZoneName 取一个可读的系统时区名：TZ → /etc/localtime 指向的 zoneinfo 路径。
func localZoneName() string {
	if name := time.Local.String(); name != "" && name != "Local" {
		return name
	}
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		return tz
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if index := strings.LastIndex(target, "zoneinfo/"); index >= 0 {
			return target[index+len("zoneinfo/"):]
		}
	}
	return "Local"
}

func (s *Server) loadSettings(ctx context.Context) (settings.Settings, time.Time, error) {
	if s.store == nil {
		return settings.Default(), time.Time{}, nil
	}
	return settings.Load(ctx, s.store)
}

// effectiveWeights 把「评分与推荐」里的权重交给推荐引擎。
// 读不到设置就用 PRD 默认口径，绝不用一份来路不明的权重算分。
func (s *Server) effectiveWeights(ctx context.Context) recommend.Weights {
	effective, _, err := s.loadSettings(ctx)
	if err != nil {
		return recommend.DefaultWeights()
	}
	return recommend.Weights{
		AI:      float64(effective.Scoring.AIMax),
		Latency: float64(effective.Scoring.LatencyMax),
		Purity:  float64(effective.Scoring.PurityMax),
		Speed:   float64(effective.Scoring.SpeedMax),
	}
}

func (s *Server) buildSettingsView(ctx context.Context) settingsView {
	view := settingsView{
		Defaults:  settings.Default(),
		Scheduler: s.schedulerState(ctx),
		Security: securityView{
			ListenAddr:  s.opts.Addr,
			TokenMasked: maskToken(s.opts.Token),
			// attempt3：running/applied 从分发服务真实状态派生（不只看偏好）；
			// lanAccessSaved 在下方读到已保存设置后填充。
			TokenNote: "令牌由引擎每次启动随机生成，只存内存、不落库、不进备份；需要更换请重启应用。",
		},
	}
	effective, updatedAt, err := s.loadSettings(ctx)
	if err != nil {
		// 读不出来就退回默认值，但把原因写在 pendingRestart 里让界面看得见，
		// 不假装「默认值就是已保存值」。
		view.Settings = settings.Default()
		view.PendingRestart = []string{"读取已保存设置失败：" + err.Error()}
		view.Stats = s.collectStats(ctx)
		return view
	}
	view.Settings = effective
	if !updatedAt.IsZero() {
		value := updatedAt
		view.UpdatedAt = &value
	}
	view.PendingRestart = pendingRestart(s.bootSettings, effective)
	// attempt3：安全视图的真实状态填充——偏好来自已保存设置，
	// running/listenScope 来自分发服务实时状态，二者分开上报。
	view.Security.LANAccessSaved = effective.Security.LANAccess
	if s.distribution != nil {
		status := s.distribution.Status()
		view.Security.DistributionRunning = status.Running
		view.Security.LANAccessApplied = status.Running && status.ListenScope == distribute.ListenScopeLAN
	}
	view.Security.LANApplyError = s.lanApplyErrorMessage()
	// attempt2/rework1：ipCacheDays / torListHours 已接入运行时消费
	// （internal/ippic：torListHours=Tor 名单刷新周期；ipCacheDays=出口 IP 画像
	// 复用窗口，画像落库跨重启生效），不再属于「仅记录」。
	view.RecordedOnly = nil
	view.Stats = s.collectStats(ctx)
	return view
}

func (s *Server) collectStats(ctx context.Context) statsView {
	stats := statsView{}
	if s.store == nil {
		return stats
	}
	if value, err := s.store.CountNodes(ctx); err == nil {
		stats.Nodes = value
	}
	if value, err := s.store.CountSubscriptions(ctx); err == nil {
		stats.Subscriptions = value
	}
	if items, err := s.store.ListSchedules(ctx); err == nil {
		stats.Schedules = len(items)
	}
	if s.runs != nil {
		stats.Runs = len(s.runs.List())
	}
	if value, err := s.store.CountIPProfiles(ctx); err == nil {
		stats.IPProfiles = value
	}
	if info, err := os.Stat(filepath.Join(s.opts.DataDir, "ipcheck.db")); err == nil {
		stats.DBBytes = info.Size()
	}
	return stats
}

// handleClearProfiles 清空 IP 画像缓存（表35「清理 IP 画像」，界面二次确认）。
// 返回删除条数，供界面如实提示「清了多少」而不是只能说“已清理”。
func (s *Server) handleClearProfiles(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	deleted, err := s.store.ClearIPProfiles(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "清理 IP 画像缓存失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}

// maskToken 只留末四位，其余一律打码：界面能认出「是哪一枚」，但拿不到原文。
func maskToken(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "—"
	}
	if len(trimmed) <= 4 {
		return "••••"
	}
	return "••••" + trimmed[len(trimmed)-4:]
}

// pendingRestart 比较启动时与当前值，列出只有重启引擎才生效的字段。
//
// 端口两项（run.testPort / run.listenPortStart）与端点、超时**不在这里**：
// 它们在每次任务开始时由执行器重新装配，保存后下一次检查就生效（PRD 5.1.7（3））。
// 列进来会让界面谎称「需要重启」，而实际上不重启也已经生效。
func pendingRestart(boot, current settings.Settings) []string {
	keys := make([]string, 0, 12)
	add := func(changed bool, key string) {
		if changed {
			keys = append(keys, key)
		}
	}
	add(boot.Run.MihomoPath != current.Run.MihomoPath, "run.mihomoPath")
	// 并发上限在引擎启动时进 meta（供界面显示真实装配值），改它仍需重启才反映。
	add(boot.Run.NodeConcurrency != current.Run.NodeConcurrency, "run.nodeConcurrency")
	return keys
}

// GET /api/v1/settings
// handleGetSettings 返回设置视图。
//
// GET /api/v1/settings
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, s.buildSettingsView(r.Context()))
}

// PUT /api/v1/settings —— 全量覆盖；任一项不合法就整体拒绝，不写半份。
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var payload settings.Settings
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	if err := payload.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_SETTINGS", err.Error(), nil)
		return
	}
	updatedAt, err := settings.Save(r.Context(), s.store, payload)
	if err != nil {
		// 取值已在上面校验过，这里只剩「存储出错」，别把数据库故障说成用户填错。
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "保存设置失败", nil)
		return
	}
	// Task 9：局域网访问即时生效——保存成功就切换分发服务监听范围。
	// attempt3：切换失败不再被日志吞掉——错误记入状态并在视图（含本次响应）
	// 里如实带出；设置本身已保存，返回 200 但 lanApplyError 让失败可见。
	if err := s.applyDistributionSecurity(payload.Security.LANAccess); err != nil {
		s.logger.Error("应用局域网访问设置失败", "error", err)
	}
	view := s.buildSettingsView(r.Context())
	view.UpdatedAt = &updatedAt
	s.writeJSON(w, http.StatusOK, view)
}

// applyDistributionSecurity 把「局域网访问」开关应用到分发服务（Task 9）：
// 未装配分发服务时是空操作，装配了就即时切换监听范围。
// 失败原因记入服务器状态（buildSettingsView 读取），成功后清除；同时返回给调用方。
func (s *Server) applyDistributionSecurity(lanAccess bool) error {
	if s.distribution == nil {
		return nil
	}
	if err := s.distribution.ApplyLANAccess(lanAccess); err != nil {
		s.recordLANApplyError(err)
		return err
	}
	s.recordLANApplyError(nil)
	return nil
}

// recordLANApplyError 记录/清除最近一次局域网监听切换的失败原因。
func (s *Server) recordLANApplyError(err error) {
	s.lanApplyMu.Lock()
	defer s.lanApplyMu.Unlock()
	s.lanApplyError = err
}

func (s *Server) lanApplyErrorMessage() string {
	s.lanApplyMu.Lock()
	defer s.lanApplyMu.Unlock()
	if s.lanApplyError == nil {
		return ""
	}
	return s.lanApplyError.Error()
}

type scheduleRequest struct {
	Name       string   `json:"name"`
	Enabled    *bool    `json:"enabled"`
	Cron       string   `json:"cron"`
	CheckItems []string `json:"checkItems"`
	Scope      string   `json:"scope"`
}

// normalizeSchedule 校验并归一化请求；返回的错误直接给界面用。
// 规则在 backup.NormalizeSchedule 中统一实现，避免备份恢复绕过合法性检查。
func normalizeSchedule(req scheduleRequest) (scheduleRequest, error) {
	item, err := backup.NormalizeSchedule(backup.ScheduleMeta{
		Name: req.Name, Cron: req.Cron,
		CheckItems: req.CheckItems, Scope: req.Scope,
	})
	if err != nil {
		return req, err
	}
	return scheduleRequest{
		Name: item.Name, Enabled: req.Enabled, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	}, nil
}

// nextRunAfter 按系统时区算出下次执行时间；Cron 无解时如实报错。
func (s *Server) nextRunAfter(expr string, after time.Time) (time.Time, error) {
	spec, err := cron.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	return spec.Next(after, s.schedulerLocation())
}

// GET /api/v1/schedules
func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListSchedules(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取定时任务失败", nil)
		return
	}
	// 表30 任务行的「范围 + 覆盖数」：按当前节点与最新检查结果实时算，
	// 「仅 AI 可用节点」不再是固定占位符。
	if all, listErr := s.store.ListAllNodes(r.Context()); listErr == nil {
		ids := make([]string, 0, len(all))
		for _, node := range all {
			ids = append(ids, node.ID)
		}
		aiAvailable, _ := s.aiAvailability(r.Context(), ids)
		for index := range items {
			if items[index].Scope == store.ScopeAIAvailable {
				items[index].Coverage = len(aiAvailable)
			} else {
				items[index].Coverage = len(ids)
			}
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     len(items),
		"scheduler": s.schedulerState(r.Context()),
	})
}

// POST /api/v1/schedules
func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var req scheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	normalized, err := normalizeSchedule(req)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCHEDULE", err.Error(), nil)
		return
	}
	existing, err := s.store.ListSchedules(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取定时任务失败", nil)
		return
	}
	if len(existing) >= maxSchedules {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCHEDULE", "定时任务最多 100 个", nil)
		return
	}
	nextAt, err := s.nextRunAfter(normalized.Cron, time.Now())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCHEDULE", "Cron 无法计算出下次执行时间："+err.Error(), nil)
		return
	}
	enabled := true
	if normalized.Enabled != nil {
		enabled = *normalized.Enabled
	}
	created, err := s.store.CreateSchedule(r.Context(), store.Schedule{
		Name: normalized.Name, Enabled: enabled, Cron: normalized.Cron,
		CheckItems: normalized.CheckItems, Scope: normalized.Scope, NextRunAt: nextAt,
	})
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "创建定时任务失败", nil)
		return
	}
	s.writeJSON(w, http.StatusCreated, created)
}

// PATCH /api/v1/schedules/{id} —— 未提交的字段保持原值。
func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req scheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	// PATCH↔PATCH 并发防线（官方 v2 review 返工项）：读最新行 → 只合并请求
	// 明确提交的字段（空串/空 slice/nil 表示未提交，永远取最新行的值）→
	// updated_at CAS 写回。CAS 落空说明并发 PATCH（或删除）已发生：重读最新
	// 行重放，绝不以过期快照覆盖。B 后提交的字段不会被 A 的重放改回旧值。
	var updated store.Schedule
	appliedEdit := false
	for attempt := 0; attempt < maxScheduleEditAttempts && !appliedEdit; attempt++ {
		existing, err := s.store.GetSchedule(r.Context(), id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.writeError(w, http.StatusNotFound, "NOT_FOUND", "定时任务不存在", nil)
				return
			}
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取定时任务失败", nil)
			return
		}
		enabled := existing.Enabled
		merged := scheduleRequest{
			Name:       existing.Name,
			Enabled:    &enabled,
			Cron:       existing.Cron,
			CheckItems: existing.CheckItems,
			Scope:      existing.Scope,
		}
		if strings.TrimSpace(req.Name) != "" {
			merged.Name = req.Name
		}
		if strings.TrimSpace(req.Cron) != "" {
			merged.Cron = req.Cron
		}
		if len(req.CheckItems) > 0 {
			merged.CheckItems = req.CheckItems
		}
		if strings.TrimSpace(req.Scope) != "" {
			merged.Scope = req.Scope
		}
		if req.Enabled != nil {
			merged.Enabled = req.Enabled
		}
		normalized, err := normalizeSchedule(merged)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_SCHEDULE", err.Error(), nil)
			return
		}
		willEnable := *normalized.Enabled
		reEnabling := !existing.Enabled && willEnable
		cronChanged := normalized.Cron != existing.Cron

		edit := store.ScheduleEdit{
			Name:       normalized.Name,
			Enabled:    willEnable,
			Cron:       normalized.Cron,
			CheckItems: normalized.CheckItems,
			Scope:      normalized.Scope,
		}
		// 停用、改频率、重新启用都清掉欠账：停用的任务不该在重新启用时突然补跑。
		edit.ClearPending = !willEnable || reEnabling || cronChanged

		// misfire 策略（本任务明确并落文档；Word 5.1.7 只给状态行口径，
		// 未逐字定义「停用后重新启用」）：
		//   - 停用期间错过的周期一律不补跑。重新启用时按**当前时刻**用 Cron 计算
		//     下一个有效周期，绝不沿用停用前早已过期的 next_run_at；
		//   - 只有「保持启用时因休眠/进程停止错过触发」才走调度器的合并为一次逻辑
		//     （界面状态行「休眠恢复合并策略: MisfireGraceTime = 3600s」）；
		//   - 改频率也按新 Cron 重排；仅改名 / 改范围时 next_run_at 保持不动，
		//     避免把并发 Tick 刚推进的值覆盖回去。
		if reEnabling || cronChanged || existing.NextRunAt.IsZero() {
			nextAt, err := s.nextRunAfter(edit.Cron, time.Now())
			if err != nil {
				s.writeError(w, http.StatusBadRequest, "INVALID_SCHEDULE", "Cron 无法计算出下次执行时间："+err.Error(), nil)
				return
			}
			edit.NextRunAt = &nextAt
		}
		// 测试钩子：生产恒为 nil。在「读快照/合并」与「条件写回」之间提供
		// 确定性交错点，供 PATCH↔PATCH 屏障回归使用。
		if s.scheduleEditBarrier != nil {
			s.scheduleEditBarrier(id)
		}
		// 条件写回：updated_at 为 CAS 凭据；落空则重读最新行、只重放明确字段。
		applied, updatedRow, err := s.store.ApplyScheduleEditCAS(r.Context(), id, existing.Version, edit)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "更新定时任务失败", nil)
			return
		}
		if applied {
			updated = updatedRow
			appliedEdit = true
		}
	}
	if !appliedEdit {
		s.writeError(w, http.StatusConflict, "SCHEDULE_CONFLICT", "任务正被并发修改，请重试", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, updated)
}

// DELETE /api/v1/schedules/{id}
func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteSchedule(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "NOT_FOUND", "定时任务不存在", nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "删除定时任务失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// checkOptions 把任务里勾选的检查项翻成执行器的真实开关。
//
// v1 审查抓到的缺陷：这里以前只把 speed 传下去，AI / 流媒体 / 纯净度三个勾选
// 完全不影响执行——用户以为「只测 AI」，实际仍然把四类探针全打了一遍。
func checkOptions(items []string) check.Options {
	return check.Options{
		AI:        containsItem(items, store.ItemAI),
		Streaming: containsItem(items, store.ItemStreaming),
		Purity:    containsItem(items, store.ItemPurity),
		SpeedTest: containsItem(items, store.ItemSpeed),
	}
}

// startScheduledCheck 是调度器与「立即执行」共用的真实触发入口。
//
// 队列忙时返回 scheduler.ErrBusy：调度器据此排队，手动「立即执行」据此给 409。
// 只读态下直接拒绝：调度器到点触发走这条内部直调路径，绕过 HTTP 的
// requireWritable 中间件——只读语义是「无任何内部写路径」，入队也是写。
func (s *Server) startScheduledCheck(ctx context.Context, job scheduler.Job) (string, error) {
	if err := s.readonlyGuard(); err != nil {
		return "", err
	}
	if s.runs == nil {
		return "", errors.New("检查队列未就绪")
	}
	if s.nodeRefs == nil {
		return "", errors.New("本地数据库未就绪")
	}
	normalized, err := backup.NormalizeScheduleFields(backup.ScheduleMeta{
		Name: job.Name, Enabled: true,
		CheckItems: job.CheckItems, Scope: job.Scope,
	})
	if err != nil {
		return "", fmt.Errorf("定时任务不合法: %w", err)
	}
	nodeIDs := []string{}
	if s.store != nil {
		// 任务没指定节点时按「全部节点」跑：范围语义在任务里，节点清单在库里。
		// 全量读取（设置调度与备份专项）：ListNodes 是 UI 分页口径（钳到 200），
		// 「全部节点」的定时检查曾因此漏掉第 201 个及以后的节点。
		all, err := s.store.ListAllNodes(ctx)
		if err != nil {
			return "", errors.New("读取节点失败")
		}
		for _, node := range all {
			nodeIDs = append(nodeIDs, node.ID)
		}
	}
	if normalized.Scope == store.ScopeAIAvailable {
		// 「仅 AI 可用节点」筛出空集时**不能**退回全部节点：
		// 那等于把用户明确收窄的范围又悄悄放宽，跑出来的结论跟配置不符。
		narrowed, found := s.aiAvailability(ctx, nodeIDs)
		if !found {
			return "", errors.New("检查范围是「仅 AI 可用节点」，但还没有包含 AI 结果的已完成检查，没有 AI 全通的节点可跑")
		}
		if len(narrowed) == 0 {
			return "", errors.New("检查范围是「仅 AI 可用节点」，但最近一次 AI 检查里没有 AI 全通的节点")
		}
		nodeIDs = narrowed
	}
	nodes, err := s.nodeRefs(ctx, nodeIDs)
	if err != nil {
		return "", errors.New("读取节点失败")
	}
	if len(nodes) == 0 {
		return "", errors.New("没有可检查的节点")
	}
	started, err := s.runs.StartSpec(check.Spec{
		Nodes:   nodes,
		Options: checkOptions(normalized.CheckItems),
		// 定时任务的范围口径只有 all / ai-available：收窄过就是一份确定的节点清单，
		// 如实记成「手动选择（也就是这份清单）」，不冒充「全部节点」。
		Scope:          scheduledScope(normalized.Scope, nodeIDs),
		CheckItems:     normalized.CheckItems,
		SpeedVolumeMB:  check.SpeedVolumeDefaultMB,
		QueuedBy:       "schedule",
		ResolveAtStart: s.resolveSpecNodesAtStart,
	})
	if err != nil {
		// 队列满也算「这次没排上」：留在库里等下一个 tick，不丢触发。
		if errors.Is(err, check.ErrBusy) || errors.Is(err, check.ErrQueueFull) {
			return "", scheduler.ErrBusy
		}
		return "", err
	}
	return started.ID, nil
}

// scheduledScope 把定时任务的范围口径翻译成任务落库的范围描述。
func scheduledScope(scope string, nodeIDs []string) check.Scope {
	if scope == store.ScopeAIAvailable {
		return check.Scope{Kind: check.ScopeManual, NodeIDs: nodeIDs}
	}
	return check.DefaultScope()
}

// StartScheduledCheck 让调度器复用同一套节点解析与队列语义（含范围收窄）。
func (s *Server) StartScheduledCheck(ctx context.Context, job scheduler.Job) (string, error) {
	return s.startScheduledCheck(ctx, job)
}

func containsItem(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// aiAvailability 在「仅 AI 可用节点」范围下取「最近一次已完成且包含 AI 结果」
// 的运行里 AI 全通的节点。
//
// 不能直接拿 runs.List()[0]：那可能是还在排队/运行的任务（没有结果），也可能是
// 一次没勾 AI 的检查（AI 证据为空）。两种情况都会算出空集合，把「还没有合格
// 样本」误报成「没有 AI 全通的节点」。这里按创建时间倒序找第一个合格运行；
// 内存任务与落库历史一起看，重启后也能回看到真正的最近一次 AI 检查。
//
// found=false 表示没有合格样本；found=true 且 ids 为空表示样本说「一个都不达标」。
func (s *Server) aiAvailability(ctx context.Context, candidates []string) ([]string, bool) {
	thresholds := s.effectiveThresholds(ctx)
	allowed := make(map[string]bool, len(candidates))
	for _, id := range candidates {
		allowed[id] = true
	}
	for _, job := range s.aiScopeJobs(ctx) {
		if job.Status != check.StatusDone || len(job.Results) == 0 {
			continue
		}
		if !jobHasAIEvidence(job) {
			continue
		}
		ids := make([]string, 0, len(job.Results))
		for _, result := range job.Results {
			if len(allowed) > 0 && !allowed[result.NodeID] {
				continue
			}
			available := 0
			for _, evidence := range result.AI {
				if evidence != nil && evidence.Status == "ok" {
					available++
				}
			}
			if available >= thresholds.AIMinAvailable {
				ids = append(ids, result.NodeID)
			}
		}
		return ids, true
	}
	return nil, false
}

// aiScopeJobs 合并内存任务与落库历史，按创建时间倒序（最新在前）。
// 只排序不裁剪：调用方自己决定要回看到哪一条。
// 读库失败时返回空列表，调用方应检查是否需要报错。
func (s *Server) aiScopeJobs(ctx context.Context) []check.Job {
	jobs := make([]check.Job, 0, 32)
	if s.runs != nil {
		jobs = append(jobs, s.runs.List()...)
	}
	known := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		known[job.ID] = true
	}
	persistedJobs, persistErr := s.persistedJobs(ctx)
	if persistErr != nil {
		// 读库失败，返回内存中的任务（不能冒充有历史）。
		// 调用方若需明确报错应在上层处理。
		return jobs
	}
	for _, job := range persistedJobs {
		if !known[job.ID] {
			jobs = append(jobs, job)
			known[job.ID] = true
		}
	}
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].CreatedAt.After(jobs[j].CreatedAt) })
	return jobs
}

// jobHasAIEvidence 判断一次运行是否真的采到了 AI 结果（勾了 AI 但全失败也算采到）。
func jobHasAIEvidence(job check.Job) bool {
	for _, result := range job.Results {
		if len(result.AI) > 0 {
			return true
		}
	}
	return false
}

// POST /api/v1/schedules/{id}/run —— 不等下一个周期，现在就跑一次。
func (s *Server) handleRunSchedule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	item, err := s.store.GetSchedule(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "NOT_FOUND", "定时任务不存在", nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取定时任务失败", nil)
		return
	}
	runID, startErr := s.startScheduledCheck(r.Context(), scheduler.Job{
		ScheduleID: item.ID, Name: item.Name,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	now := time.Now()
	var nextAt *time.Time
	if computed, err := s.nextRunAfter(item.Cron, now); err == nil {
		nextAt = &computed
	}
	status := http.StatusAccepted
	lastStatus, lastError, lastRunID := scheduler.StatusStarted, "", runID
	if startErr != nil {
		lastStatus = scheduler.StatusError
		lastError = startErr.Error()
		lastRunID = ""
		status = http.StatusConflict
		if errors.Is(startErr, scheduler.ErrBusy) {
			lastError = "已有检查任务在运行，请等待或取消"
		}
	}
	// 只回写 last_* 与 next_run_at：手动运行的旧对象不得覆盖并发的
	// 名称/范围/启停编辑，也不得复活被并发停用的任务。nextRunAt 是按读取时
	// 的 item.Cron 算的，把该 Cron 作为并发凭据传入：执行窗口内并发改频后
	// 旧 Cron 算出的 next 不落库，避免覆盖 PATCH 刚写入的新 next_run_at。
	updated, updateErr := s.store.RecordManualScheduleRun(r.Context(), id, now,
		nextAt, item.Cron, lastRunID, lastStatus, lastError)
	if updateErr != nil {
		if errors.Is(updateErr, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "NOT_FOUND", "定时任务不存在", nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "回写任务状态失败", nil)
		return
	}
	if startErr != nil {
		s.writeError(w, status, "SCHEDULE_RUN_FAILED", "本次触发未启动："+lastError, map[string]any{"schedule": updated})
		return
	}
	s.writeJSON(w, http.StatusAccepted, map[string]any{"runId": runID, "schedule": updated})
}

// GET /api/v1/backup —— 导出一份不含凭据与导出正文的备份。
func (s *Server) handleGetBackup(w http.ResponseWriter, r *http.Request) {
	body, ok := s.buildBackupDocument(w, r.Context(), "")
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if _, err := w.Write(body); err != nil {
		s.logger.Error("write backup response", "error", err)
	}
}

// POST /api/v1/backup/save —— 把同一份备份落到数据目录下的 backups/。
//
// 为什么不让渲染层自己写文件：M4 已把「导出落盘」收敛到引擎的可信路径
// （目录 0700、文件 0600、先写临时文件再改名），备份沿用同一条路径，
// 渲染层因此始终不需要文件写权限，备份也不会出现在用户随手挑的目录里。
func (s *Server) handleSaveBackup(w http.ResponseWriter, r *http.Request) {
	body, ok := s.buildBackupDocument(w, r.Context(), "  ")
	if !ok {
		return
	}
	now := time.Now().UTC()
	name := "ipcheck-backup-" + now.Format("20060102-150405") + ".json"
	dir := filepath.Join(s.opts.DataDir, "backups")
	savedPath, err := export.WriteFile(dir, name, string(body))
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "BACKUP_WRITE_FAILED", err.Error(), nil)
		return
	}
	// 从 savedPath 派生 dir，确保路径一致性（都是绝对或都是相对）
	dir = filepath.Dir(savedPath)
	// WriteFile 返回的 savedPath 包含随机后缀，提取实际文件名。
	actualFileName := filepath.Base(savedPath)
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"path":      savedPath,
		"fileName":  actualFileName,
		"dir":       dir,
		"bytes":     len(body),
		"createdAt": now,
	})
}

func (s *Server) buildBackupDocument(w http.ResponseWriter, ctx context.Context, indent string) ([]byte, bool) {
	payload, err := backup.BuildSnapshot(ctx, s.store)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "生成备份失败", nil)
		return nil, false
	}
	body, err := json.MarshalIndent(payload, "", indent)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "序列化备份失败", nil)
		return nil, false
	}
	// 两种备份出口都遵守恢复入口的文档上限，避免生成无法恢复的文件。
	if len(body)+1 > maxBackupDocumentBytes {
		s.writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "备份超过 16 MiB，无法生成可恢复的文件", nil)
		return nil, false
	}
	return append(body, '\n'), true
}

// POST /api/v1/backup/restore —— 校验通过才恢复；任何一项不合法都整体拒绝。
func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxBackupDocumentBytes {
		s.writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "备份文件不能超过 16 MiB", nil)
		return
	}
	var payload backup.Payload
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBackupDocumentBytes))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&payload)
	if err == nil {
		// 只接受一份完整 JSON。继续读取到 EOF 也能检查分块请求的实际总大小。
		_, tailErr := decoder.Token()
		if !errors.Is(tailErr, io.EOF) {
			err = tailErr
			if err == nil {
				err = errors.New("backup: JSON 后有多余内容")
			}
		}
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "备份文件不能超过 16 MiB", nil)
			return
		}
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "备份文件不是合法 JSON", nil)
		return
	}
	if err := backup.Validate(payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BACKUP", err.Error(), nil)
		return
	}
	result, err := backup.Apply(r.Context(), s.store, payload, func(expr string, after time.Time) (time.Time, error) {
		return s.nextRunAfter(expr, after)
	})
	if err != nil {
		// 恢复是单事务「全有或全无」：走到这里的失败必然整体回滚，
		// 文案必须如实告诉用户原数据未动，而不是让用户猜现在是什么状态。
		s.writeError(w, http.StatusInternalServerError, "RESTORE_FAILED", "恢复失败，未改动任何数据："+err.Error(), nil)
		return
	}

	// ENG-03 修复：恢复成功后读取最终设置并同步应用 LAN 访问状态到运行中的分发服务
	// 若 LAN 应用失败，不能仅记日志，必须向 UI 返回明确状态，防止误以为已开放
	finalSettings, _, loadErr := s.loadSettings(r.Context())
	if loadErr != nil {
		s.logger.Error("恢复后读取最终设置失败", "error", loadErr)
		// 读取失败，记录到 LAN 错误状态
		s.recordLANApplyError(fmt.Errorf("读取恢复后设置失败: %w", loadErr))
	} else {
		if applyErr := s.applyDistributionSecurity(finalSettings.Security.LANAccess); applyErr != nil {
			s.logger.Error("恢复后应用局域网访问设置失败", "error", applyErr)
			// applyDistributionSecurity 已经记录了错误，这里不重复记录
		}
	}

	// 返回包含 LAN 应用状态的完整视图
	s.writeJSON(w, http.StatusOK, map[string]any{"result": result, "settings": s.buildSettingsView(r.Context())})
}
