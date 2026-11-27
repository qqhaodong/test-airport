package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

const schedulePath = "/api/v1/schedules"

func newSettingsServer(t *testing.T, st *store.Store) *Server {
	t.Helper()
	return newTestServer(t, func(options *Options) { options.Store = st })
}

func openSettingsStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func settingsBody(t *testing.T, mutate func(*settings.Settings)) string {
	t.Helper()
	value := settings.Default()
	if mutate != nil {
		mutate(&value)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("序列化设置失败: %v", err)
	}
	return string(raw)
}

func TestSettingsEndpointPersistsAcrossRestart(t *testing.T) {
	st := openSettingsStore(t)
	server := newSettingsServer(t, st)

	recorder := doRequest(server, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取设置应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	initial := decodeBody[settingsView](t, recorder)
	if initial.Settings.Run.NodeConcurrency != 12 || initial.Settings.Scoring.Total() != 100 {
		t.Fatalf("未保存时应返回 PRD 默认值，实际 %+v", initial.Settings)
	}
	if initial.UpdatedAt != nil {
		t.Fatalf("从未保存过时 updatedAt 应为空，实际 %v", initial.UpdatedAt)
	}
	if initial.Security.TokenMasked == "" || strings.Contains(initial.Security.TokenMasked, testToken) {
		t.Fatalf("令牌必须以脱敏形式返回，实际 %q", initial.Security.TokenMasked)
	}

	recorder = jsonRequest(server, http.MethodPut, "/api/v1/settings", settingsBody(t, func(value *settings.Settings) {
		value.Run.NodeConcurrency = 4
		value.Run.RequestTimeout = 15
		// 同时改端口与端点：它们在下一次任务开始时生效，不该进待重启列表。
		value.Run.TestPort = 17891
		value.Run.ListenPortStart = 21001
		value.Endpoints.Google = "https://www.gstatic.com/generate_204?probe=1"
		value.Scoring = settings.Scoring{AIMax: 60, LatencyMax: 10, PurityMax: 20, SpeedMax: 10}
	}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存设置应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	saved := decodeBody[settingsView](t, recorder)
	if saved.Settings.Run.NodeConcurrency != 4 || saved.Settings.Scoring.AIMax != 60 {
		t.Fatalf("保存后应回读新值，实际 %+v", saved.Settings)
	}
	if saved.UpdatedAt == nil {
		t.Fatal("保存后应给出保存时间")
	}
	// 并发上限进的是引擎启动时的 meta，改完仍是「重启后生效」，必须如实提示。
	if !containsKey(saved.PendingRestart, "run.nodeConcurrency") {
		t.Fatalf("并发上限改动应提示重启生效，实际 %v", saved.PendingRestart)
	}
	// 端口、超时与端点在每次任务开始时重新装配（PRD 5.1.7（3）），
	// 保存后下一次检查就生效，不能再谎称「需要重启」（v1 审查问题 5）。
	for _, key := range []string{"run.requestTimeout", "run.testPort", "run.listenPortStart", "endpoints.google"} {
		if containsKey(saved.PendingRestart, key) {
			t.Fatalf("%s 在下一次任务开始时生效，不应出现在待重启列表里：%v", key, saved.PendingRestart)
		}
	}
	// 权重是每次推荐时现读的，不该出现在待重启列表里。
	if containsKey(saved.PendingRestart, "scoring") {
		t.Fatalf("权重即时生效，不应要求重启，实际 %v", saved.PendingRestart)
	}
	// attempt2/rework1：ipCacheDays / torListHours 已接入运行时消费
	//（internal/ippic：torListHours=Tor 名单刷新周期；ipCacheDays=出口 IP 画像
	// 复用窗口，画像落库跨重启生效），不再属于「仅记录」——列表必须为空，
	// 界面不得再宣称这两项只是存档。
	if len(saved.RecordedOnly) != 0 {
		t.Fatalf("所有设置项都应有运行时消费，仍被标注只记录的: %v", saved.RecordedOnly)
	}

	// 换一个进程（新 Server 读同一个库）验证真持久化。
	restarted := newSettingsServer(t, st)
	recorder = doRequest(restarted, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重启后读取设置应 200，实际 %d", recorder.Code)
	}
	reloaded := decodeBody[settingsView](t, recorder)
	if reloaded.Settings.Run.NodeConcurrency != 4 || reloaded.Settings.Scoring.AIMax != 60 {
		t.Fatalf("重启后应仍是保存的值，实际 %+v", reloaded.Settings)
	}
	if reloaded.UpdatedAt == nil {
		t.Fatal("重启后应保留保存时间")
	}
	if len(reloaded.PendingRestart) != 0 {
		t.Fatalf("重启后基线已更新，不应再有待重启项，实际 %v", reloaded.PendingRestart)
	}
}

func TestSettingsEndpointRejectsInvalidValuesWithoutPartialWrite(t *testing.T) {
	st := openSettingsStore(t)
	server := newSettingsServer(t, st)

	cases := []struct {
		name   string
		mutate func(*settings.Settings)
		want   string
	}{
		// Task 9：lanAccess 不再被整体拒绝——它现在是真实生效的开关，
		// 行为由 TestPutSettingsAppliesLANAccess 锁定。
		{"并发越界", func(value *settings.Settings) { value.Run.NodeConcurrency = 33 }, "节点并发"},
		{"权重合计不为 100", func(value *settings.Settings) { value.Scoring.AIMax = 39 }, "合计必须为 100"},
		{"端点非法", func(value *settings.Settings) { value.Endpoints.Claude = "ftp://x" }, "Claude 端点"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := jsonRequest(server, http.MethodPut, "/api/v1/settings", settingsBody(t, testCase.mutate))
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("非法设置应 400，实际 %d（%s）", recorder.Code, recorder.Body.String())
			}
			envelope := decodeError(t, recorder)
			if envelope.Error.Code != "INVALID_SETTINGS" {
				t.Fatalf("错误码应为 INVALID_SETTINGS，实际 %q", envelope.Error.Code)
			}
			if !strings.Contains(envelope.Error.Message, testCase.want) {
				t.Fatalf("错误信息应提到 %q，实际 %q", testCase.want, envelope.Error.Message)
			}
		})
	}

	// 三次都失败后，库里的值必须还是默认值。
	recorder := doRequest(server, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	current := decodeBody[settingsView](t, recorder)
	if current.Settings.Run.NodeConcurrency != 12 || current.UpdatedAt != nil {
		t.Fatalf("非法请求不能写入半份设置，实际 %+v", current.Settings)
	}
}

func TestScheduleEndpointsUseCronAndRunNow(t *testing.T) {
	fixture := newM4Fixture(t)
	service := scheduler.New(fixture.store, func(ctx context.Context, job scheduler.Job) (string, error) {
		return fixture.server.StartScheduledCheck(ctx, job)
	})
	fixture.server.sched = service
	t.Cleanup(service.Stop)

	body := `{"name":"每天九点","cron":"0 9 * * *","checkItems":["ai","purity"],"scope":"all"}`
	recorder := jsonRequest(fixture.server, http.MethodPost, schedulePath, body)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建任务应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	created := decodeBody[store.Schedule](t, recorder)
	if created.ID == "" || created.Cron != "0 9 * * *" || len(created.CheckItems) != 2 {
		t.Fatalf("创建结果不符: %+v", created)
	}
	if created.NextRunAt.IsZero() {
		t.Fatal("创建任务必须算出下次执行时间")
	}
	// 下次执行必须落在系统时区的 09:00，而不是 UTC 或其他时区。
	if hour := created.NextRunAt.In(time.Local).Hour(); hour != 9 {
		t.Fatalf("下次执行应落在本地 09:00，实际 %d 点（%s）", hour, created.NextRunAt)
	}

	recorder = doRequest(fixture.server, http.MethodGet, schedulePath, "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("列表应 200，实际 %d", recorder.Code)
	}
	listed := decodeBody[struct {
		Items     []store.Schedule `json:"items"`
		Total     int              `json:"total"`
		Scheduler scheduler.State  `json:"scheduler"`
	}](t, recorder)
	if listed.Total != 1 || len(listed.Items) != 1 {
		t.Fatalf("应列出 1 个任务，实际 %d", listed.Total)
	}
	if listed.Scheduler.Timezone == "" || listed.Scheduler.MisfireGraceSecs != 3600 {
		t.Fatalf("调度状态应带时区与合并窗口，实际 %+v", listed.Scheduler)
	}

	// 立即执行：真实启动检查队列，并把状态回写到任务上。
	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath+"/"+created.ID+"/run", "")
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("立即执行应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	ran := decodeBody[struct {
		RunID    string         `json:"runId"`
		Schedule store.Schedule `json:"schedule"`
	}](t, recorder)
	if !strings.HasPrefix(ran.RunID, "run_") {
		t.Fatalf("应立即返回真实任务 id，实际 %q", ran.RunID)
	}
	if ran.Schedule.LastStatus != "started" || ran.Schedule.LastRunID != ran.RunID {
		t.Fatalf("任务状态应回写: %+v", ran.Schedule)
	}

	// 只改名不该打乱节奏：下次执行时间保持原来的。
	previous := ran.Schedule.NextRunAt
	recorder = jsonRequest(fixture.server, http.MethodPatch, schedulePath+"/"+created.ID, `{"name":"改名后"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("更新应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	updated := decodeBody[store.Schedule](t, recorder)
	if updated.Name != "改名后" || updated.Cron != "0 9 * * *" {
		t.Fatalf("更新未生效: %+v", updated)
	}
	if !updated.NextRunAt.Equal(previous) {
		t.Fatalf("只改名不应改变下次执行时间，原 %s 现 %s", previous, updated.NextRunAt)
	}

	// 改 Cron 就要重算。
	recorder = jsonRequest(fixture.server, http.MethodPatch, schedulePath+"/"+created.ID, `{"cron":"0 10 * * 1"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("改 Cron 应 200，实际 %d", recorder.Code)
	}
	moved := decodeBody[store.Schedule](t, recorder)
	if moved.NextRunAt.In(time.Local).Weekday() != time.Monday || moved.NextRunAt.In(time.Local).Hour() != 10 {
		t.Fatalf("改 Cron 后应重算到周一 10:00，实际 %s", moved.NextRunAt.In(time.Local))
	}

	recorder = jsonRequest(fixture.server, http.MethodDelete, schedulePath+"/"+created.ID, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("删除应 200，实际 %d", recorder.Code)
	}
	recorder = jsonRequest(fixture.server, http.MethodDelete, schedulePath+"/"+created.ID, "")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", recorder.Code)
	}
}

func TestScheduleRejectsInvalidCronAndItems(t *testing.T) {
	fixture := newM4Fixture(t)

	cases := []struct {
		name string
		body string
		want string
	}{
		{"名称为空", `{"name":"  ","cron":"0 9 * * *","checkItems":["ai"]}`, "请输入任务名称"},
		{"Cron 不是五段", `{"name":"任务","cron":"每 6 小时","checkItems":["ai"]}`, "5 个字段"},
		{"Cron 越界", `{"name":"任务","cron":"0 24 * * *","checkItems":["ai"]}`, "小时字段"},
		{"没有检查项", `{"name":"任务","cron":"0 9 * * *","checkItems":[]}`, "至少选择一个检查项"},
		{"检查项不认识", `{"name":"任务","cron":"0 9 * * *","checkItems":["dns"]}`, "不认识"},
		{"范围不认识", `{"name":"任务","cron":"0 9 * * *","checkItems":["ai"],"scope":"some"}`, "检查范围"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := jsonRequest(fixture.server, http.MethodPost, schedulePath, testCase.body)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实际 %d（%s）", recorder.Code, recorder.Body.String())
			}
			envelope := decodeError(t, recorder)
			if envelope.Error.Code != "INVALID_SCHEDULE" {
				t.Fatalf("错误码应为 INVALID_SCHEDULE，实际 %q", envelope.Error.Code)
			}
			if !strings.Contains(envelope.Error.Message, testCase.want) {
				t.Fatalf("错误信息应提到 %q，实际 %q", testCase.want, envelope.Error.Message)
			}
		})
	}
}

func TestBackupEndpointHidesSecretsAndRestoresSchedules(t *testing.T) {
	fixture := newM4Fixture(t)
	ctx := context.Background()

	const subscriptionSecret = "secret-token-31ab"
	if _, err := fixture.store.CreateSubscription(ctx, store.Subscription{
		Name: "带令牌订阅", Kind: "url", Enabled: true,
		URL: "https://example.com/sub?token=" + subscriptionSecret,
	}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, err := fixture.store.CreateSchedule(ctx, store.Schedule{
		Name: "备份里的任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	recorder := doRequest(fixture.server, http.MethodGet, "/api/v1/backup", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("导出备份应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for label, secret := range map[string]string{
		"订阅令牌": subscriptionSecret,
		"节点凭据": "aes-256-gcm:pass-1",
		"导出正文": "proxies:",
	} {
		if strings.Contains(body, secret) {
			t.Fatalf("备份响应里出现了%s：%s", label, secret)
		}
	}

	backupBody := body
	if err := fixture.store.DeleteSchedule(ctx, mustScheduleID(t, fixture.store)); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}

	recorder = jsonRequest(fixture.server, http.MethodPost, "/api/v1/backup/restore", backupBody)
	if recorder.Code != http.StatusOK {
		t.Fatalf("恢复应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	restored := decodeBody[struct {
		Result struct {
			SettingsApplied   bool `json:"settingsApplied"`
			SchedulesRestored int  `json:"schedulesRestored"`
		} `json:"result"`
	}](t, recorder)
	if !restored.Result.SettingsApplied || restored.Result.SchedulesRestored != 1 {
		t.Fatalf("恢复结果不符: %+v", restored.Result)
	}

	items, err := fixture.store.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "备份里的任务" || items[0].Cron != "0 9 * * *" {
		t.Fatalf("恢复后任务应回来，实际 %+v", items)
	}

	// 版本不认识的备份必须整体拒绝。
	recorder = jsonRequest(fixture.server, http.MethodPost, "/api/v1/backup/restore", `{"version":99,"settings":{}}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("版本不一致应 400，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	if code := decodeError(t, recorder).Error.Code; code != "INVALID_BACKUP" {
		t.Fatalf("错误码应为 INVALID_BACKUP，实际 %q", code)
	}
}

// 权重必须真的参与算分：改权重后同一份检查结果的综合分要跟着变。
func TestScoringWeightsChangeRecommendationTotal(t *testing.T) {
	fixture := newM4Fixture(t)
	fixture.runCheck(t)

	readTotal := func() float64 {
		t.Helper()
		recorder := doRequest(fixture.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
		if recorder.Code != http.StatusOK {
			t.Fatalf("读取推荐应 200，实际 %d", recorder.Code)
		}
		body := decodeBody[struct {
			Report struct {
				Candidates []struct {
					Total float64 `json:"total"`
				} `json:"candidates"`
			} `json:"report"`
		}](t, recorder)
		if len(body.Report.Candidates) == 0 {
			t.Fatal("应有候选节点")
		}
		return body.Report.Candidates[0].Total
	}

	// 默认 40/25/25/10：AI 40 + 延迟 20 + 纯净 25 + 速度 2 = 87。
	if total := readTotal(); total != 87 {
		t.Fatalf("默认权重下综合分应为 87，实际 %v", total)
	}

	recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/settings", settingsBody(t, func(value *settings.Settings) {
		value.Scoring = settings.Scoring{AIMax: 60, LatencyMax: 10, PurityMax: 20, SpeedMax: 10}
	}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存权重应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	// 60/10/20/10：AI 60 + 延迟 8 + 纯净 20 + 速度 2 = 90。
	if total := readTotal(); total != 90 {
		t.Fatalf("改权重后综合分应为 90，实际 %v", total)
	}
}

func mustScheduleID(t *testing.T, st *store.Store) string {
	t.Helper()
	items, err := st.ListSchedules(context.Background())
	if err != nil || len(items) == 0 {
		t.Fatalf("读取任务失败: %v (%d)", err, len(items))
	}
	return items[0].ID
}

func containsKey(keys []string, want string) bool {
	for _, key := range keys {
		if key == want {
			return true
		}
	}
	return false
}

// 没有调度器时必须如实报 false，而不是给个永远不触发的「已启用」。
func TestMetaSchedulerCapabilityFollowsWiring(t *testing.T) {
	st := openSettingsStore(t)
	withoutScheduler := newSettingsServer(t, st)
	recorder := doRequest(withoutScheduler, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	meta := decodeBody[metaResponse](t, recorder)
	if meta.Capabilities.Scheduler {
		t.Fatal("未装配调度器时 scheduler 能力必须为 false")
	}

	withScheduler := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Scheduler = scheduler.New(st, nil)
	})
	recorder = doRequest(withScheduler, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	meta = decodeBody[metaResponse](t, recorder)
	if !meta.Capabilities.Scheduler {
		t.Fatal("装配调度器后 scheduler 能力应为 true")
	}
	if !meta.Capabilities.Exports {
		t.Fatal("有数据库时导出能力应为 true")
	}
}

// 「备份数据库」必须真的落盘，且落盘口径与导出同一条可信路径：
// 目录 0700、文件 0600，内容与 GET /api/v1/backup 一致，仍不含订阅令牌。
func TestSaveBackupWritesTrustedFile(t *testing.T) {
	fixture := newM4Fixture(t)
	ctx := context.Background()

	const subscriptionSecret = "secret-token-77c1"
	if _, err := fixture.store.CreateSubscription(ctx, store.Subscription{
		Name: "带令牌订阅", Kind: "url", Enabled: true,
		URL: "https://example.com/sub?token=" + subscriptionSecret,
	}); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, err := fixture.store.CreateSchedule(ctx, store.Schedule{
		Name: "每日体检", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI, store.ItemPurity}, Scope: store.ScopeAllNodes,
		NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	recorder := doRequest(fixture.server, http.MethodPost, "/api/v1/backup/save", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("保存备份应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	var saved struct {
		Path     string `json:"path"`
		FileName string `json:"fileName"`
		Dir      string `json:"dir"`
		Bytes    int    `json:"bytes"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &saved); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if !strings.HasSuffix(saved.FileName, ".json") || !strings.HasPrefix(saved.FileName, "ipcheck-backup-") {
		t.Fatalf("备份文件名不符合约定: %q", saved.FileName)
	}
	if !strings.HasPrefix(saved.Path, fixture.server.opts.DataDir) {
		t.Fatalf("备份应写进数据目录，实际 %q", saved.Path)
	}

	info, err := os.Stat(saved.Path)
	if err != nil {
		t.Fatalf("备份文件不存在: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("备份文件权限应为 0600，实际 %o", perm)
	}
	if info.Size() != int64(saved.Bytes) {
		t.Fatalf("响应字节数 %d 与实际大小 %d 不一致", saved.Bytes, info.Size())
	}
	dirInfo, err := os.Stat(saved.Dir)
	if err != nil {
		t.Fatalf("备份目录不存在: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("备份目录权限应为 0700，实际 %o", perm)
	}

	raw, err := os.ReadFile(saved.Path)
	if err != nil {
		t.Fatalf("读取备份失败: %v", err)
	}
	body := string(raw)
	if strings.Contains(body, subscriptionSecret) {
		t.Fatal("备份里不能出现订阅令牌")
	}
	var payload struct {
		Schedules []struct {
			Name string `json:"name"`
			Cron string `json:"cron"`
		} `json:"schedules"`
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("备份不是合法 JSON: %v", err)
	}
	if len(payload.Schedules) != 1 || payload.Schedules[0].Cron != "0 9 * * *" {
		t.Fatalf("备份里的任务与库里不一致: %+v", payload.Schedules)
	}
	if len(payload.Settings) == 0 {
		t.Fatal("备份必须带设置，空设置应在生成阶段就被拒绝")
	}
}

// 勾选的检查项必须真的决定跑哪些探针（v1 审查问题 2）。
//
// 旧实现只把 speed 传下去：用户勾了「仅 AI」，AI / 流媒体 / 纯净度三个开关
// 根本没进执行器，跑的仍是四类探针全打一遍。
func TestScheduleCheckItemsMapToRealProbes(t *testing.T) {
	fixture := newM4Fixture(t)
	service := scheduler.New(fixture.store, func(ctx context.Context, job scheduler.Job) (string, error) {
		return fixture.server.StartScheduledCheck(ctx, job)
	})
	fixture.server.sched = service
	t.Cleanup(service.Stop)

	recorder := jsonRequest(fixture.server, http.MethodPost, schedulePath,
		`{"name":"只测 AI","cron":"0 9 * * *","checkItems":["ai"],"scope":"all"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建任务应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	created := decodeBody[store.Schedule](t, recorder)

	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath+"/"+created.ID+"/run", "")
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("立即执行应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("任务列表应 200，实际 %d", recorder.Code)
	}
	listed := decodeBody[struct {
		Items []check.Job `json:"items"`
	}](t, recorder)
	if len(listed.Items) == 0 {
		t.Fatal("立即执行后应能看到任务")
	}
	options := listed.Items[0].Options
	if !options.AI || options.Streaming || options.Purity || options.SpeedTest {
		t.Fatalf("勾选只测 AI 时执行器只能开 AI，实际 %+v", options)
	}

	// 再建一个四类全勾的任务：开关必须全开，证明映射不是「写死只跑 AI」。
	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath,
		`{"name":"全测","cron":"0 10 * * *","checkItems":["ai","streaming","purity","speed"],"scope":"all"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建任务应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	all := decodeBody[store.Schedule](t, recorder)
	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath+"/"+all.ID+"/run", "")
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("立即执行应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	listed = decodeBody[struct {
		Items []check.Job `json:"items"`
	}](t, recorder)
	options = listed.Items[0].Options
	if !options.AI || !options.Streaming || !options.Purity || !options.SpeedTest {
		t.Fatalf("四类全勾时开关必须全开，实际 %+v", options)
	}
}

// 「仅 AI 可用节点」筛出空集时不得退回全部节点（v1 审查问题 2 后半）。
func TestAIAvailableScopeWithNoHistoryDoesNotFallBack(t *testing.T) {
	fixture := newM4Fixture(t)
	service := scheduler.New(fixture.store, func(ctx context.Context, job scheduler.Job) (string, error) {
		return fixture.server.StartScheduledCheck(ctx, job)
	})
	fixture.server.sched = service
	t.Cleanup(service.Stop)

	// 库里没有任何检查历史：AI 可用集合为空。
	recorder := jsonRequest(fixture.server, http.MethodPost, schedulePath,
		`{"name":"仅 AI","cron":"0 9 * * *","checkItems":["ai"],"scope":"ai-available"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建任务应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	created := decodeBody[store.Schedule](t, recorder)

	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath+"/"+created.ID+"/run", "")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("空集时应拒绝而不是悄悄跑全部节点，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	envelope := decodeError(t, recorder)
	if !strings.Contains(envelope.Error.Message, "没有 AI 全通的节点") {
		t.Fatalf("拒绝原因要说明范围为空，实际 %q", envelope.Error.Message)
	}

	// 确认真的没有启动任何任务：不能"报错但已在后台跑了一遍全部节点"。
	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	listed := decodeBody[struct {
		Items []check.Job `json:"items"`
	}](t, recorder)
	if len(listed.Items) != 0 {
		t.Fatalf("拒绝后不应有任务在跑，实际 %d 个", len(listed.Items))
	}
}

// 设置调度与备份专项：全节点定时检查不得被 UI 分页钳制截断。
// 独立复现：ListNodes(Limit:100000) 被钳到 200，「全部节点」检查只拿到前 200 个，
// 第 201 个及以后的节点被静默漏掉。夹具自带 2 个节点，再补 201 个，总量 203 越过钳制线。
func TestScheduledAllNodesNotTruncatedByPageLimit(t *testing.T) {
	fixture := newM4Fixture(t)
	service := scheduler.New(fixture.store, func(ctx context.Context, job scheduler.Job) (string, error) {
		return fixture.server.StartScheduledCheck(ctx, job)
	})
	fixture.server.sched = service
	t.Cleanup(service.Stop)

	ctx := context.Background()
	sub, err := fixture.store.CreateSubscription(ctx, store.Subscription{Name: "大批量订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	records := make([]store.NodeRecord, 0, 201)
	for i := 0; i < 201; i++ {
		records = append(records, store.NodeRecord{
			Name:        fmt.Sprintf("批量节点-%03d", i+1),
			Protocol:    "ss",
			Host:        "127.0.0.1",
			Port:        30000 + i,
			Credential:  "aes-256-gcm:pass-batch",
			Fingerprint: fmt.Sprintf("fp-batch-%03d", i),
		})
	}
	if _, _, err := fixture.store.ReplaceNodes(ctx, sub.ID, records); err != nil {
		t.Fatalf("写入 201 个节点失败: %v", err)
	}

	recorder := jsonRequest(fixture.server, http.MethodPost, schedulePath,
		`{"name":"全量定时检查","cron":"0 9 * * *","checkItems":["ai"],"scope":"all"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建任务应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	created := decodeBody[store.Schedule](t, recorder)

	// 立即执行与定时触发共用 startScheduledCheck，节点解析路径完全一致。
	recorder = jsonRequest(fixture.server, http.MethodPost, schedulePath+"/"+created.ID+"/run", "")
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("立即执行应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	ran := decodeBody[struct {
		RunID string `json:"runId"`
	}](t, recorder)

	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("任务列表应 200，实际 %d", recorder.Code)
	}
	listed := decodeBody[struct {
		Items []check.Job `json:"items"`
	}](t, recorder)
	if len(listed.Items) == 0 || listed.Items[0].ID != ran.RunID {
		t.Fatalf("应能看到刚启动的任务，实际 %+v", listed.Items)
	}
	total := listed.Items[0].Total
	if total != 203 {
		t.Fatalf("全节点检查应覆盖全部 203 个节点，实际 total=%d（分页钳制把第 201 个及以后的节点丢了）", total)
	}

	// 断言完成后取消运行，避免夹具清理时等剩余节点跑完；任务可能已自然结束（409 可接受）。
	recorder = jsonRequest(fixture.server, http.MethodPost, "/api/v1/runs/"+ran.RunID+"/cancel", "")
	if recorder.Code != http.StatusOK && recorder.Code != http.StatusAccepted && recorder.Code != http.StatusConflict {
		t.Fatalf("取消任务应成功，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
}

// attempt2/rework1：评分设置跨重启影响真实推荐结果——保存权重 → 关库重开 →
// 同一份检查结果按保存的权重重新算综合分。
func TestScoringWeightsAffectRecommendationAfterRestart(t *testing.T) {
	fixture := newM4Fixture(t)
	fixture.runCheck(t)

	recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/settings", settingsBody(t, func(value *settings.Settings) {
		value.Scoring = settings.Scoring{AIMax: 60, LatencyMax: 10, PurityMax: 20, SpeedMax: 10}
	}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存权重应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	// 重启（关库重开 + 新 Server），再跑一次检查，读推荐综合分。
	restarted := reopenM4Fixture(t, fixture)
	restarted.runCheck(t)
	recorder = doRequest(restarted.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重启后读取推荐应 200，实际 %d", recorder.Code)
	}
	body := decodeBody[struct {
		Report struct {
			Candidates []struct {
				Total float64 `json:"total"`
			} `json:"candidates"`
		} `json:"report"`
	}](t, recorder)
	if len(body.Report.Candidates) == 0 {
		t.Fatal("重启后应有候选节点")
	}
	// 60/10/20/10：AI 60 + 延迟 8 + 纯净 20 + 速度 2 = 90。
	if total := body.Report.Candidates[0].Total; total != 90 {
		t.Fatalf("重启后应按保存的权重算分（90），实际 %v", total)
	}
}

// attempt2/rework1 P1：备份 API 出口（GET /backup 与保存的备份文件）不得泄漏
// 端点 URL 里的 userinfo 密码与 query 令牌。哨兵是合成的。
func TestBackupEndpointsDoNotLeakCredentialsViaAPI(t *testing.T) {
	fixture := newM4Fixture(t)
	userinfoPass := "api-pass-a2r1"
	queryToken := "api-tok-a2r1"
	recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/settings", settingsBody(t, func(value *settings.Settings) {
		value.Endpoints.Google = "https://user:" + userinfoPass + "@panel.example/ip"
		value.Endpoints.ChatGPT = "https://chat.example/models?token=" + queryToken
	}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存含哨兵的设置应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	// GET /api/v1/backup
	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/backup", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取备份应 200，实际 %d", recorder.Code)
	}
	if text := recorder.Body.String(); strings.Contains(text, userinfoPass) || strings.Contains(text, queryToken) {
		t.Fatal("GET /backup 泄漏端点凭据哨兵")
	}

	// POST /api/v1/backup/save → 保存的文件同样不得泄漏。
	recorder = doRequest(fixture.server, http.MethodPost, "/api/v1/backup/save", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("保存备份应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	saved := decodeBody[struct {
		Path string `json:"path"`
	}](t, recorder)
	if saved.Path == "" {
		t.Fatal("保存备份应返回文件路径")
	}
	raw, err := os.ReadFile(saved.Path)
	if err != nil {
		t.Fatalf("读取备份文件失败: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, userinfoPass) || strings.Contains(text, queryToken) {
		t.Fatal("保存的备份文件泄漏端点凭据哨兵")
	}
	if !strings.Contains(text, "https://panel.example/ip") || !strings.Contains(text, "https://chat.example/models") {
		t.Fatal("备份文件应保留端点的 scheme://host/path（恢复后仍可用）")
	}
}

/* ------------------------------------------------------------------ *
 * M5：「仅 AI 可用」只认最近一次「已完成且包含 AI 结果」的运行。
 *
 * 旧口径直接取 runs.List()[0]——它可能是还在跑的任务（没有结果），也可能是
 * 一次没勾 AI 的检查（AI 证据为空）。两种情况下都会算出空集合，把「还没有
 * 合格样本」误报成「没有 AI 全通的节点」。
 * ------------------------------------------------------------------ */

// gateExecutor 是可控执行器：block=true 时任务停在运行中，
// Options.AI=false 时不产出 AI 证据（用来复现「最新完成任务没跑 AI」）。
type gateExecutor struct {
	mu      sync.Mutex
	block   bool
	closed  bool
	release chan struct{}
}

func newGateExecutor() *gateExecutor {
	return &gateExecutor{release: make(chan struct{})}
}

func (e *gateExecutor) setBlock(block bool) {
	e.mu.Lock()
	e.block = block
	e.mu.Unlock()
}

func (e *gateExecutor) unblock() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		e.block = false
		e.closed = true
		close(e.release)
	}
}

func (e *gateExecutor) Run(ctx context.Context, node check.NodeRef, options check.Options) check.NodeResult {
	e.mu.Lock()
	block := e.block
	e.mu.Unlock()
	if block {
		select {
		case <-e.release:
		case <-ctx.Done():
			return check.NodeResult{
				NodeID: node.ID, NodeName: node.Name, Protocol: node.Protocol,
				Status: "unknown", Error: "已取消",
			}
		}
	}
	result := check.NodeResult{
		NodeID: node.ID, NodeName: node.Name, Protocol: node.Protocol,
		Status: "ok",
		ExitIP: &check.Evidence{Status: "ok", IP: "203.0.113.5"},
	}
	if options.AI {
		result.AI = map[string]*check.Evidence{
			"chatgpt": {Status: "ok"},
			"claude":  {Status: "ok"},
			"gemini":  {Status: "ok"},
		}
	}
	return result
}

func newAIScopeFixture(t *testing.T) (*Server, *store.Store, *check.Runner, *gateExecutor, []store.Node) {
	t.Helper()
	ctx := context.Background()
	st := openSettingsStore(t)
	sub, err := st.CreateSubscription(ctx, store.Subscription{Name: "测试订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "香港-01", Protocol: "ss", Host: "127.0.0.1", Port: 8388, Fingerprint: "fp-a"},
		{Name: "日本-01", Protocol: "ss", Host: "127.0.0.1", Port: 8389, Fingerprint: "fp-b"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	nodes, err := st.ListNodes(ctx, store.NodeFilter{Limit: 10})
	if err != nil || len(nodes) != 2 {
		t.Fatalf("读取节点失败: %v (%d)", err, len(nodes))
	}
	executor := newGateExecutor()
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			items := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				items = append(items, check.NodeRef{ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port})
			}
			return items, nil
		}
	})
	t.Cleanup(func() {
		executor.unblock()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = runner.Shutdown(shutdownCtx)
	})
	return server, st, runner, executor, nodes
}

func waitGateRunStatus(t *testing.T, runner *check.Runner, id string, want check.Status) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if job, err := runner.Get(id); err == nil && job.Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待任务 %s 进入 %s 超时", id, want)
}

func createAIAvailableSchedule(t *testing.T, st *store.Store) store.Schedule {
	t.Helper()
	item, err := st.CreateSchedule(context.Background(), store.Schedule{
		Name: "仅 AI", Cron: "0 9 * * *", CheckItems: []string{store.ItemAI},
		Scope: store.ScopeAIAvailable, Enabled: true, NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	return item
}

func aiAvailableCoverage(t *testing.T, server *Server) int {
	t.Helper()
	recorder := doRequest(server, http.MethodGet, schedulePath, "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取定时任务应 200，实际 %d", recorder.Code)
	}
	var body struct {
		Items []store.Schedule `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	for _, item := range body.Items {
		if item.Scope == store.ScopeAIAvailable {
			return item.Coverage
		}
	}
	t.Fatal("响应里应包含仅 AI 可用节点任务")
	return 0
}

// 最新任务还在跑：必须回看最近一次已完成的 AI 运行，不能当成空集。
func TestAIAvailableScopeSkipsRunningRun(t *testing.T) {
	server, st, runner, executor, nodes := newAIScopeFixture(t)
	createAIAvailableSchedule(t, st)

	executor.setBlock(false)
	done, err := runner.Start([]check.NodeRef{{ID: nodes[0].ID, Name: nodes[0].Name, Protocol: nodes[0].Protocol}}, check.Options{AI: true})
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	waitGateRunStatus(t, runner, done.ID, check.StatusDone)
	if coverage := aiAvailableCoverage(t, server); coverage != 1 {
		t.Fatalf("完成一次 AI 全通检查后覆盖率应为 1，实际 %d", coverage)
	}

	// 再起一个任务并让它停在运行中：它是最新任务，但还没有任何结果。
	executor.setBlock(true)
	running, err := runner.Start([]check.NodeRef{
		{ID: nodes[0].ID, Name: nodes[0].Name, Protocol: nodes[0].Protocol},
		{ID: nodes[1].ID, Name: nodes[1].Name, Protocol: nodes[1].Protocol},
	}, check.Options{AI: true})
	if err != nil {
		t.Fatalf("启动第二个检查失败: %v", err)
	}
	waitGateRunStatus(t, runner, running.ID, check.StatusRunning)

	if coverage := aiAvailableCoverage(t, server); coverage != 1 {
		t.Fatalf("最新任务运行中时应回看已完成运行（覆盖 1 个），实际 %d", coverage)
	}
}

// 最新完成的任务没跑 AI：AI 证据为空，也必须回看更早那次带 AI 的运行。
func TestAIAvailableScopeSkipsCompletedRunWithoutAI(t *testing.T) {
	server, st, runner, executor, nodes := newAIScopeFixture(t)
	createAIAvailableSchedule(t, st)

	executor.setBlock(false)
	withAI, err := runner.Start([]check.NodeRef{{ID: nodes[0].ID, Name: nodes[0].Name, Protocol: nodes[0].Protocol}}, check.Options{AI: true})
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	waitGateRunStatus(t, runner, withAI.ID, check.StatusDone)

	// 新的一次只跑纯净度：它是最新完成的任务，但没有 AI 证据。
	withoutAI, err := runner.Start([]check.NodeRef{
		{ID: nodes[0].ID, Name: nodes[0].Name, Protocol: nodes[0].Protocol},
		{ID: nodes[1].ID, Name: nodes[1].Name, Protocol: nodes[1].Protocol},
	}, check.Options{Purity: true})
	if err != nil {
		t.Fatalf("启动第二次检查失败: %v", err)
	}
	waitGateRunStatus(t, runner, withoutAI.ID, check.StatusDone)

	if coverage := aiAvailableCoverage(t, server); coverage != 1 {
		t.Fatalf("最新完成的任务没有 AI 证据时应回看更早的 AI 运行（覆盖 1 个），实际 %d", coverage)
	}
}

// 一次 AI 运行都没有：不给假数字，也不退回全部节点，原因要说清。
func TestAIAvailableScopeWithoutAIHistoryIsExplicit(t *testing.T) {
	server, st, runner, executor, nodes := newAIScopeFixture(t)
	item := createAIAvailableSchedule(t, st)

	executor.setBlock(false)
	noAI, err := runner.Start([]check.NodeRef{{ID: nodes[0].ID, Name: nodes[0].Name, Protocol: nodes[0].Protocol}}, check.Options{Purity: true})
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	waitGateRunStatus(t, runner, noAI.ID, check.StatusDone)

	if coverage := aiAvailableCoverage(t, server); coverage != 0 {
		t.Fatalf("没有任何 AI 运行时应覆盖 0 个，实际 %d", coverage)
	}
	recorder := jsonRequest(server, http.MethodPost, schedulePath+"/"+item.ID+"/run", "")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("没有合格样本时应拒绝而不是跑全部节点，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	if message := decodeError(t, recorder).Error.Message; !strings.Contains(message, "没有 AI 全通的节点") {
		t.Fatalf("拒绝原因要说明缺少 AI 样本，实际 %q", message)
	}
}
