// Package scheduler 实现 M5 的定时检查：按五段式 Cron 触发真实检查任务。
//
// 口径来自 PRD 5.1.7（2）与 5.2.1「并发量」：
//   - 执行频率是 Cron（分 时 日 月 周），下一次时间按**系统时区**计算；
//   - 所有定时任务与手动检查共用同一个全局串行队列：运行中的触发**排队**，
//     不是丢弃，也不是并发跑；
//   - 休眠错过的多次触发在唤醒后**合并为一次**执行，绝不重复轰炸探测端点
//     （合并口径 MisfireGraceTime = 3600s，跳过次数落库可查）；
//   - 调度状态全部落库（next_run_at / last_*），重启后继续按落库时间跑。
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/store"
)

// ErrBusy 表示检查队列正被占用：调用方应把它当作「排队」而不是失败。
var ErrBusy = errors.New("scheduler: 检查队列忙")

// MisfireGraceTime 是休眠恢复的合并窗口（PRD 状态行口径 3600s）。
const MisfireGraceTime = time.Hour

// maxMergedOccurrences 限制单次唤醒最多统计多少条被合并的触发，
// 避免把「几年的历史」当成可枚举的列表。
const maxMergedOccurrences = 512

// RefreshFunc 拉取并刷新一条订阅（订阅更新队列的执行体）。
type RefreshFunc func(ctx context.Context, subscriptionID string) error

// StartFunc 触发一次真实检查，返回任务 id。
// 队列忙时必须返回包装了 ErrBusy 的错误，调度器据此把它留在队列里。
type StartFunc func(ctx context.Context, job Job) (string, error)

// Job 是一次触发携带的任务口径。
type Job struct {
	ScheduleID string   `json:"scheduleId"`
	Name       string   `json:"name"`
	CheckItems []string `json:"checkItems"`
	Scope      string   `json:"scope"`
}

// Result 是一次触发的结果记录，便于测试与界面展示。
type Result struct {
	ScheduleID string    `json:"scheduleId"`
	Name       string    `json:"name"`
	RunID      string    `json:"runId,omitempty"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	Merged     int       `json:"merged,omitempty"`
	At         time.Time `json:"at"`
}

// Status 取值。
const (
	StatusStarted = "started"
	StatusQueued  = "queued"
	StatusError   = "error"
	// StatusSkipped 表示这次触发的读快照已被并发停用/编辑/删除作废：
	// 调度器丢弃过期结果，不复活、不覆盖、不报错。
	StatusSkipped = "skipped"
)

// State 是给托盘与设置页看的调度概况。
type State struct {
	Total     int        `json:"total"`
	Enabled   int        `json:"enabled"`
	Queued    int        `json:"queued"`
	Running   bool       `json:"running"`
	NextRunAt *time.Time `json:"nextRunAt,omitempty"`
	Timezone  string     `json:"timezone"`
	// 订阅更新队列（表30 两队列定位）：计数与最近一次下次更新时间。
	SubscriptionTotal     int        `json:"subscriptionTotal"`
	SubscriptionEnabled   int        `json:"subscriptionEnabled"`
	SubscriptionNextRunAt *time.Time `json:"subscriptionNextRunAt,omitempty"`
	MisfireGraceSecs      int        `json:"misfireGraceSeconds"`
	LastResult            string     `json:"lastResult,omitempty"`
}

// Service 是调度器。
type Service struct {
	store   *store.Store
	start   StartFunc
	refresh RefreshFunc
	loc     *time.Location
	now     func() time.Time
	tick    time.Duration

	mu      sync.Mutex
	once    sync.Once
	stop    chan struct{}
	done    chan struct{}
	running bool
	last    string
}

// New 构造调度器；tick<=0 时默认 15 秒，时区默认取系统时区。
func New(st *store.Store, start StartFunc) *Service {
	return &Service{
		store: st,
		start: start,
		loc:   time.Local,
		now:   time.Now,
		tick:  15 * time.Second,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

// SetStart 在装配顺序受限时补挂执行器（引擎先建调度器、后建 API）。
func (s *Service) SetStart(start StartFunc) {
	s.mu.Lock()
	s.start = start
	s.mu.Unlock()
}

// SetRefresh 补挂订阅刷新执行体（订阅更新队列）。
func (s *Service) SetRefresh(refresh RefreshFunc) {
	s.mu.Lock()
	s.refresh = refresh
	s.mu.Unlock()
}

// SetClock 注入时钟（测试用）；loc 为 nil 时保留系统时区。
func (s *Service) SetClock(now func() time.Time, tick time.Duration, loc *time.Location) {
	s.now = now
	if tick > 0 {
		s.tick = tick
	}
	if loc != nil {
		s.loc = loc
	}
}

// Location 返回当前执行时区（界面显示「当前按系统时区执行: {时区}」用）。
func (s *Service) Location() *time.Location {
	if s.loc == nil {
		return time.Local
	}
	return s.loc
}

// Start 启动后台循环；重复调用无副作用。
func (s *Service) Start() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(s.tick)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
				_, _ = s.Tick(context.Background())
			}
		}
	}()
}

// Stop 停止后台循环（幂等）。
func (s *Service) Stop() {
	s.once.Do(func() { close(s.stop) })
	s.mu.Lock()
	started := s.running
	s.running = false
	s.mu.Unlock()
	if started {
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
	}
}

// Tick 执行一次扫描：把到点任务落成「欠一次执行」，再把欠缺的触发尽力交给检查队列。
//
// 两步都走数据库：待执行状态写在 schedules.pending_run_at 上，不在进程内存里。
// 上一次实现把队列放在内存、却在排队前就把 next_run_at 推进落库了——队列忙时重启，
// 那次触发既不在内存队列里、也不会再被算作到期，等于凭空消失。
func (s *Service) Tick(ctx context.Context) ([]Result, error) {
	if s.store == nil {
		return nil, errors.New("scheduler: 缺少存储")
	}
	now := s.now()
	due, err := s.store.DueSchedules(ctx, now)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(due))
	for _, item := range due {
		result, err := s.advance(ctx, item, now)
		if err != nil {
			return results, err
		}
		results = append(results, result)
	}
	drained, err := s.drain(ctx)
	if err != nil {
		return results, err
	}
	if err := s.tickSubscriptions(ctx, now); err != nil {
		return results, err
	}
	return append(results, drained...), nil
}

// tickSubscriptions 处理订阅更新队列：到点拉取一次，并把下次时间推进。
//
// 与检查共用同一个全局串行通道（P1-001）：刷新会整体替换节点快照与运行配置，
// 执行体在检查运行或排队时返回包装了 check.ErrBusy 的错误。
//
// next_update_at 的推进口径：
//   - 忙：保留原值并 continue，订阅保持到期，下一个 tick（或重启后）再试——这次更新
//     还欠着，不能因为队列暂时被检查占用就算作已执行；
//   - 普通失败：与原先的 Cron 行为一致，照常推进到下一个 Cron 时刻。失败原因已由
//     执行体写进 last_error、并记入 LastResult；不推进的话，一个持续失败的订阅源
//     会在每个 tick（15 秒）被无限重试，等于对订阅服务器做固定频率的重试轰炸；
//   - 成功：推进到下一个 Cron 时刻。
//
// ENG-02 修复：刷新成功或失败都会递增 revision，所以刷新完成后必须重新读取订阅快照
// 才能推进 next_update_at。推进时传递刷新后快照（enabled、update_cron、next_update_at、revision），
// Store 以 CAS 保护只在条件匹配时推进；若期间被编辑/停用则静默丢弃推进。
// 刷新后必须基于新快照重新计算 next，以反映可能的 Cron 修改。
//
// 欠账落在数据库里，进程重启后同样会补拉。
// 「合并」沿用检查口径——休眠错过的多次触发只拉一次，不重复轰炸订阅服务器。
func (s *Service) tickSubscriptions(ctx context.Context, now time.Time) error {
	if s.store == nil {
		return nil
	}
	due, err := s.store.DueSubscriptions(ctx, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	refresh := s.refresh
	s.mu.Unlock()
	for _, sub := range due {
		if refresh != nil {
			if refreshErr := refresh(ctx, sub.ID); isRefreshBusy(refreshErr) {
				// 忙不是失败：保留原 next_update_at，下一个 tick（或重启后）再试。
				s.setLast("订阅更新排队中：" + sub.Name + "（等待当前检查结束）")
				continue
			} else if refreshErr != nil {
				// CAS stale：刷新期间订阅已被编辑，旧结果已丢弃，不推进 next_update_at
				if errors.Is(refreshErr, store.ErrSubscriptionStale) {
					s.setLast("订阅更新期间被修改，旧刷新结果已丢弃：" + sub.Name)
					continue
				}
				// 普通失败照常推进到下一个 Cron 时刻（原因已落 last_error），不在每个 tick 重试。
				s.setLast("订阅更新失败：" + sub.Name + "（" + refreshErr.Error() + "）")
			} else {
				s.setLast("已自动更新订阅：" + sub.Name + "（" + now.Format("15:04") + "）")
			}
			// ENG-02 修复：刷新完成后重新读取订阅快照（刷新成功或失败都会递增 revision）
			afterRefresh, readErr := s.store.GetSubscription(ctx, sub.ID)
			if readErr != nil {
				// 刷新期间订阅被删除，跳过推进
				s.setLast("订阅已被删除，跳过推进：" + sub.Name)
				continue
			}
			// 基于刷新后快照重新计算 next（反映可能的 Cron 修改）
			spec, parseErr := cron.Parse(afterRefresh.UpdateCron)
			if parseErr != nil {
				s.setLast("订阅更新频率无法解析：" + afterRefresh.Name)
				continue
			}
			next := time.Time{}
			if afterRefresh.NextUpdateAt != nil {
				next, _ = nextOccurrence(spec, *afterRefresh.NextUpdateAt, now, s.Location())
			}
			if next.IsZero() {
				next, _ = spec.Next(now, s.Location())
			}
			// 使用刷新后的快照推进；若期间被编辑/停用则 CAS 失败，静默丢弃
			if !next.IsZero() {
				if err := s.store.SetSubscriptionNextUpdate(ctx, sub.ID, next, afterRefresh); err != nil {
					return err
				}
			}
		} else {
			// 无 refresh 回调（测试场景），直接用原快照推进
			spec, parseErr := cron.Parse(sub.UpdateCron)
			if parseErr != nil {
				s.setLast("订阅更新频率无法解析：" + sub.Name)
				continue
			}
			next := time.Time{}
			if sub.NextUpdateAt != nil {
				next, _ = nextOccurrence(spec, *sub.NextUpdateAt, now, s.Location())
			}
			if next.IsZero() {
				next, _ = spec.Next(now, s.Location())
			}
			if !next.IsZero() {
				if err := s.store.SetSubscriptionNextUpdate(ctx, sub.ID, next, sub); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// isRefreshBusy 判定刷新是否因串行通道被检查占用而未执行。
// check.ErrExclusiveBusy 包装了 check.ErrBusy，这里两者都认，外加本包的 ErrBusy。
func isRefreshBusy(err error) bool {
	return errors.Is(err, check.ErrBusy) || errors.Is(err, check.ErrExclusiveBusy) || errors.Is(err, ErrBusy)
}

// advance 把一个到点任务推进到下一个周期，并把它标成「欠一次执行」。
//
// 这里刻意**不再**把整份旧对象交给 UpdateSchedule 全字段写回：那会在并发
// 停用后把 enabled 复活成 1、把并发改名/改范围盖回旧值、把并发删除变成一次
// not found。现在只用带 CAS 条件的字段级更新写回调度器自己拥有的状态列，
// 条件落空就丢弃这次过期快照（StatusSkipped）。
func (s *Service) advance(ctx context.Context, item store.Schedule, now time.Time) (Result, error) {
	result := Result{ScheduleID: item.ID, Name: item.Name, At: now}
	guard := store.ScheduleGuard{
		ID: item.ID, NextRunAt: item.NextRunAt, Cron: item.Cron, PendingAt: item.PendingAt,
	}

	spec, err := cron.Parse(item.Cron)
	if err != nil {
		// Cron 坏掉（例如手改过数据库）不能静默：记为失败并停用，避免每个 tick 反复报错。
		reason := "Cron 无法解析：" + err.Error()
		applied, updateErr := s.store.DisableBrokenSchedule(ctx, guard, StatusError, reason)
		if updateErr != nil {
			return result, fmt.Errorf("scheduler: 停用坏任务失败: %w", updateErr)
		}
		return s.brokenResult(result, reason, applied), nil
	}

	next, merged := nextOccurrence(spec, item.NextRunAt, now, s.Location())
	if next.IsZero() {
		reason := "Cron 没有可执行时间：" + item.Cron
		applied, updateErr := s.store.DisableBrokenSchedule(ctx, guard, StatusError, reason)
		if updateErr != nil {
			return result, fmt.Errorf("scheduler: 停用坏任务失败: %w", updateErr)
		}
		return s.brokenResult(result, reason, applied), nil
	}

	// 已经欠着就保留最早的欠下时间（队列先进先出），避免忙的时候反复把它推到队尾。
	pendingAt := now
	if item.PendingAt != nil && !item.PendingAt.IsZero() {
		pendingAt = *item.PendingAt
	}
	applied, err := s.store.AdvanceSchedule(ctx, guard, next, pendingAt, merged)
	if err != nil {
		return result, fmt.Errorf("scheduler: 推进下次执行时间失败: %w", err)
	}
	if !applied {
		result.Status = StatusSkipped
		result.Error = "并发停用/编辑/删除，已丢弃过期快照"
		s.setLast("任务已被并发修改，跳过这次触发：" + item.Name)
		return result, nil
	}

	s.setLast(fmt.Sprintf("已排队：%s（%s）", item.Name, now.Format("15:04")))
	result.Status = StatusQueued
	result.Merged = merged
	return result, nil
}

func (s *Service) brokenResult(result Result, reason string, applied bool) Result {
	if !applied {
		result.Status = StatusSkipped
		result.Error = "并发修改，已丢弃过期快照"
		return result
	}
	result.Status = StatusError
	result.Error = reason
	return result
}

// drain 按「欠下时间」先进先出把待执行触发尽量交给检查队列；
// 遇到 ErrBusy 就停手，剩下的继续留在库里，等下一个 tick。
func (s *Service) drain(ctx context.Context) ([]Result, error) {
	results := make([]Result, 0)
	items, err := s.store.PendingSchedules(ctx)
	if err != nil {
		return results, err
	}
	for _, item := range items {
		s.mu.Lock()
		starter := s.start
		s.mu.Unlock()
		if starter == nil {
			return results, nil
		}
		job := Job{
			ScheduleID: item.ID, Name: item.Name,
			CheckItems: item.CheckItems, Scope: item.Scope,
		}
		runID, startErr := starter(ctx, job)
		if startErr != nil && errors.Is(startErr, ErrBusy) {
			// 队列忙：欠账不销，不记失败、不推进任何状态。
			s.setLast("检查队列忙，等待排队：" + item.Name)
			return results, nil
		}
		now := s.now()
		lastStatus, lastError, lastRunID := StatusStarted, "", runID
		result := Result{ScheduleID: item.ID, Name: item.Name, At: now}
		if startErr != nil {
			lastStatus = StatusError
			lastError = startErr.Error()
			lastRunID = ""
			result.Status = StatusError
			result.Error = lastError
		} else {
			result.Status = StatusStarted
			result.RunID = runID
		}
		// 只回写调度器拥有的状态列，并带上「欠账没被并发清掉」的条件。
		// 并发停用 / 编辑 / 删除后，过期快照不再决定库里的最终值。
		guard := store.ScheduleGuard{
			ID: item.ID, NextRunAt: item.NextRunAt, Cron: item.Cron, PendingAt: item.PendingAt,
		}
		applied, err := s.store.RecordScheduleTrigger(ctx, guard, now,
			lastRunID, lastStatus, lastError)
		if err != nil {
			return results, fmt.Errorf("scheduler: 回写任务状态失败: %w", err)
		}
		if !applied {
			s.setLast("任务已被并发修改，丢弃过期触发结果：" + item.Name)
			continue
		}
		if startErr != nil {
			s.setLast("上次触发失败：" + item.Name + "（" + startErr.Error() + "）")
		} else {
			s.setLast("上次触发：" + item.Name + "（" + now.Format("15:04") + "）")
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *Service) setLast(message string) {
	s.mu.Lock()
	s.last = message
	s.mu.Unlock()
}

// nextOccurrence 计算下次执行时间，并统计被合并掉的错过次数。
//
// 语义：无论错过多少次，唤醒后只执行一次；跳过的次数如实累加，
// 供界面显示「已合并 N 次错过的触发」。
//
// 上限处理：合并计数到达 maxMergedOccurrences 后**必须**把下次时间夹到 now 之后。
// 旧实现到达上限就返回一个仍在过去的 cursor，于是每个 tick 都判定「又到点了」，
// 结果是反复补跑，正好违背它自己要实现的「合并为一次」。
func nextOccurrence(spec cron.Spec, scheduled, now time.Time, loc *time.Location) (time.Time, int) {
	if scheduled.IsZero() {
		next, err := spec.Next(now, loc)
		if err != nil {
			return time.Time{}, 0
		}
		return next, 0
	}
	cursor := scheduled
	merged := 0
	for !cursor.After(now) && merged < maxMergedOccurrences {
		next, err := spec.Next(cursor, loc)
		if err != nil {
			return time.Time{}, merged
		}
		cursor = next
		merged++
	}
	// 第一次不算「错过」：它就是本次要执行的那个点。
	if merged > 0 {
		merged--
	}
	if !cursor.After(now) {
		// 合并计数已满而时间还在过去：从 now 重新起算，绝不把过去的时刻当下次执行时间。
		next, err := spec.Next(now, loc)
		if err != nil {
			return time.Time{}, merged
		}
		cursor = next
		merged = maxMergedOccurrences
	}
	return cursor, merged
}

// State 汇总调度概况（托盘与设置页共用）。
func (s *Service) State(ctx context.Context) State {
	state := State{
		Timezone:         s.Location().String(),
		MisfireGraceSecs: int(MisfireGraceTime / time.Second),
	}
	if s.store == nil {
		return state
	}
	items, err := s.store.ListSchedules(ctx)
	if err != nil {
		return state
	}
	state.Total = len(items)
	for _, item := range items {
		if !item.Enabled {
			continue
		}
		state.Enabled++
		next := item.NextRunAt
		if state.NextRunAt == nil || next.Before(*state.NextRunAt) {
			value := next
			state.NextRunAt = &value
		}
	}
	s.mu.Lock()
	state.Running = s.running
	state.LastResult = s.last
	s.mu.Unlock()
	// 队列长度问数据库：待执行触发是持久化的欠账，不是内存里的一条记录。
	if pending, err := s.store.CountPending(ctx); err == nil {
		state.Queued = pending
	}
	// 订阅更新队列（表30）：计数与最近的下次更新时间。
	if subs, err := s.store.ListSubscriptions(ctx); err == nil {
		state.SubscriptionTotal = len(subs)
		for _, sub := range subs {
			if !sub.Enabled || sub.UpdateCron == "" {
				continue
			}
			state.SubscriptionEnabled++
			if sub.NextUpdateAt == nil {
				continue
			}
			if state.SubscriptionNextRunAt == nil || sub.NextUpdateAt.Before(*state.SubscriptionNextRunAt) {
				value := *sub.NextUpdateAt
				state.SubscriptionNextRunAt = &value
			}
		}
	}
	return state
}
