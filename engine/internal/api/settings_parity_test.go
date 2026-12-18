package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// doRequestWithBody 发一个带 Bearer 与 JSON 体的请求（PATCH/POST 共用）。
func doRequestWithBody(server *Server, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "127.0.0.1:8787"
	request.Header.Set("Authorization", "Bearer "+testToken)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

// 表35：清理 IP 画像缓存要真的删库，统计卡随之归零。
func TestClearProfilesEndpointDeletesAndReportsCount(t *testing.T) {
	st := openSettingsStore(t)
	ctx := context.Background()
	for _, ip := range []string{"198.51.100.1", "198.51.100.2"} {
		if err := st.UpsertIPProfile(ctx, store.IPProfile{IP: ip, TorExit: false, CheckedAt: time.Now()}); err != nil {
			t.Fatalf("写入画像失败: %v", err)
		}
	}
	server := newSettingsServer(t, st)

	recorder := postJSON(server, "/api/v1/settings/cache/clear-profiles", `{}`, testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("清理画像应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Deleted int64 `json:"deleted"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if body.Deleted != 2 {
		t.Fatalf("应报告删除 2 条，实际 %d", body.Deleted)
	}

	settings := doRequest(server, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	var view settingsView
	if err := json.Unmarshal(settings.Body.Bytes(), &view); err != nil {
		t.Fatalf("读取设置响应失败: %v", err)
	}
	if view.Stats.IPProfiles != 0 {
		t.Fatalf("清理后统计卡应为 0，实际 %d", view.Stats.IPProfiles)
	}
}

// 表29/30：订阅更新频率非法时 400，且名字等字段不能被部分写入。
func TestPatchSubscriptionInvalidCronLeavesNoPartialWrite(t *testing.T) {
	st := openSettingsStore(t)
	ctx := context.Background()
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "机场", Kind: "url", URL: "https://example.com/sub", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	server := newSettingsServer(t, st)

	body := `{"name":"改名了","updateCron":"0 9 * *"}`
	recorder := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.ID, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("非法 Cron 应 400，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	if envelope := decodeError(t, recorder); envelope.Error.Code != "INVALID_CRON" {
		t.Fatalf("错误码应为 INVALID_CRON，实际 %s", envelope.Error.Code)
	}
	after, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if after.Name != "机场" {
		t.Fatalf("非法请求不得改掉名字，实际 %q", after.Name)
	}

	// 合法频率：落库并给出下次更新时间（表29 下次更新）。
	valid := `{"updateCron":"0 */6 * * *","autoCheck":true}`
	ok := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.ID, valid)
	if ok.Code != http.StatusOK {
		t.Fatalf("合法频率应 200，实际 %d（%s）", ok.Code, ok.Body.String())
	}
	var updated store.Subscription
	if err := json.Unmarshal(ok.Body.Bytes(), &updated); err != nil {
		t.Fatalf("响应不是订阅 JSON: %v", err)
	}
	if updated.UpdateCron != "0 */6 * * *" || !updated.AutoCheck || updated.NextUpdateAt == nil {
		t.Fatalf("频率/关联体检/下次时间应落库，实际 %+v", updated)
	}
}

// 表30「关联体检」：刷新成功且 autoCheck=true 时真的发起 AI+纯净度检查；
// 关闭或刷新失败都不触发。全部走本地 httptest 订阅源与内存执行器。
func TestSubscriptionRefreshTriggersAutoCheckOnlyWhenEnabledAndSuccessful(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	// 本地订阅源：返回一条可解析的 ss 链接（不访问外网）。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ss://YWVzLTI1Ni1nY206cGFzcw==@node.example.com:8388#%E8%8A%82%E7%82%B9%E4%B8%80"))
	}))
	defer source.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer failing.Close()

	makeSub := func(name, url string, autoCheck bool) store.Subscription {
		t.Helper()
		sub, err := st.CreateSubscription(ctx, store.Subscription{
			Name: name, Kind: "url", URL: url, Enabled: true,
		})
		if err != nil {
			t.Fatalf("创建订阅失败: %v", err)
		}
		value := autoCheck
		if _, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, nil, &value); err != nil {
			t.Fatalf("设置关联体检失败: %v", err)
		}
		return sub
	}
	autoSub := makeSub("关联体检", source.URL, true)
	manualSub := makeSub("仅手动", source.URL, false)
	brokenSub := makeSub("会失败", failing.URL, true)

	executor := &recordingExecutor{}
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			out := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				out = append(out, check.NodeRef{ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port})
			}
			return out, nil
		}
	})

	// 1) autoCheck=true 且刷新成功：真的起一个 AI + 纯净度任务。
	ok := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+autoSub.ID+"/refresh", `{}`)
	if ok.Code != http.StatusOK {
		t.Fatalf("刷新应 200，实际 %d（%s）", ok.Code, ok.Body.String())
	}
	waitForJobs(t, runner, 1)
	job := runner.List()[0]
	if len(job.CheckItems) != 2 || job.CheckItems[0] != check.ItemAI || job.CheckItems[1] != check.ItemPurity {
		t.Fatalf("关联体检应只跑 AI+纯净度，实际 %v", job.CheckItems)
	}
	if job.Scope.Kind != check.ScopeSubscription || job.Scope.SubscriptionID != autoSub.ID {
		t.Fatalf("关联体检范围应为该订阅，实际 %+v", job.Scope)
	}
	// 订阅刷新与检查现在共用同一串行通道。下一条手动刷新必须等关联体检
	// 真正结束后再发起，避免把预期的 CHECKS_BUSY 当成刷新失败。
	waitRunStatus(t, server, job.ID, check.StatusDone)

	// 2) autoCheck=false：刷新成功也不起任务。
	manual := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+manualSub.ID+"/refresh", `{}`)
	if manual.Code != http.StatusOK {
		t.Fatalf("手动订阅刷新应 200，实际 %d", manual.Code)
	}
	time.Sleep(50 * time.Millisecond)
	if len(runner.List()) != 1 {
		t.Fatalf("autoCheck=false 不应触发检查，实际任务数 %d", len(runner.List()))
	}

	// 3) autoCheck=true 但刷新失败：只报刷新错误，不起任务。
	broken := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+brokenSub.ID+"/refresh", `{}`)
	if broken.Code != http.StatusBadGateway {
		t.Fatalf("刷新失败应 502，实际 %d", broken.Code)
	}
	time.Sleep(50 * time.Millisecond)
	if len(runner.List()) != 1 {
		t.Fatalf("刷新失败不应触发检查，实际任务数 %d", len(runner.List()))
	}
}

func waitForJobs(t *testing.T, runner *check.Runner, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(runner.List()) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待检查任务出现超时（期望 %d 个，实际 %d）", want, len(runner.List()))
}

// 表30 覆盖数：全部节点=节点总数；仅 AI 可用节点按最近一次检查结果计算，不再固定占位。
func TestSchedulesExposeRealCoverage(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	for _, rec := range []store.NodeRecord{
		{Name: "节点一", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-a"},
		{Name: "节点二", Protocol: "ss", Host: "b.example.com", Port: 1, Fingerprint: "fp-b"},
	} {
		sub, err := st.CreateSubscription(ctx, store.Subscription{Name: "s", Kind: "url", URL: "https://example.com", Enabled: true})
		if err != nil {
			t.Fatalf("创建订阅失败: %v", err)
		}
		if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{rec}); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
	}
	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "全部", Cron: "0 9 * * *", CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes, Enabled: true, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建全部任务失败: %v", err)
	}
	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "仅AI", Cron: "0 10 * * *", CheckItems: []string{store.ItemAI}, Scope: store.ScopeAIAvailable, Enabled: true, NextRunAt: time.Now().Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("创建 AI 任务失败: %v", err)
	}

	executor := &aiOkExecutor{}
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
	})
	// 先跑一次「AI 全通」的检查，让 AI 可用集合有真实来源。
	nodes, err := st.ListAllNodes(ctx)
	if err != nil || len(nodes) == 0 {
		t.Fatalf("读取节点失败: %v", err)
	}
	job, err := runner.Start([]check.NodeRef{{ID: nodes[0].ID, Name: nodes[0].Name}}, check.Options{AI: true})
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := runner.Get(job.ID)
		if err == nil && current.Status == check.StatusDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	recorder := doRequest(server, http.MethodGet, "/api/v1/schedules", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取定时任务应 200，实际 %d", recorder.Code)
	}
	var body struct {
		Items []store.Schedule `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	seenAI := false
	for _, item := range body.Items {
		if item.Scope == store.ScopeAIAvailable {
			seenAI = true
			if item.Coverage != 1 {
				t.Fatalf("仅 AI 可用节点应覆盖 1 个（最近一次检查 AI 全通），实际 %d", item.Coverage)
			}
		}
	}
	if !seenAI {
		t.Fatalf("响应里应包含仅 AI 可用节点任务")
	}
}

// 事件86 v2 审查：订阅「关联体检」必须覆盖**整份订阅**。
// 旧实现用 ListNodes(...Limit:500)，620 个节点的订阅只查前 500 个，
// 却把整个订阅写成任务范围。这里用本地 httptest 订阅源 + 隔离 SQLite +
// 内存执行器证明：>500 的节点全部进入这次 AI + 纯净度检查。
func TestAutoCheckCoversEntireLargeSubscription(t *testing.T) {
	const nodeCount = 620
	ctx := context.Background()
	st := openSettingsStore(t)

	lines := make([]string, 0, nodeCount)
	for index := 0; index < nodeCount; index++ {
		// 端口各不相同保证 fingerprint 唯一；地址只指向本机回环，
		// 且执行器是内存 fake，不会发起任何真实外部探测。
		lines = append(lines, fmt.Sprintf(
			"ss://YWVzLTI1Ni1nY206cGFzcw==@127.0.0.1:%d#Node%04d", 20000+index, index))
	}
	payload := strings.Join(lines, "\n")
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer source.Close()

	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "大订阅", Kind: "url", URL: source.URL, Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	auto := true
	if _, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, nil, &auto); err != nil {
		t.Fatalf("开启关联体检失败: %v", err)
	}

	runner := check.NewRunner(&recordingExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			out := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				out = append(out, check.NodeRef{
					ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port,
				})
			}
			return out, nil
		}
	})

	refreshed := doRequestWithBody(server, http.MethodPost,
		"/api/v1/subscriptions/"+sub.ID+"/refresh", `{}`)
	if refreshed.Code != http.StatusOK {
		t.Fatalf("刷新应 200，实际 %d（%s）", refreshed.Code, refreshed.Body.String())
	}
	stored, err := st.CountNodes(ctx)
	if err != nil {
		t.Fatalf("统计节点失败: %v", err)
	}
	if stored != nodeCount {
		t.Fatalf("本地假订阅应写入 %d 个节点，实际 %d", nodeCount, stored)
	}
	// 对照：旧的 UI 分页口径确实只给 500 条；关联体检必须走全量读取才会是 620。
	page, err := st.ListNodes(ctx, store.NodeFilter{SubscriptionID: sub.ID, Limit: 500})
	if err != nil {
		t.Fatalf("分页读取失败: %v", err)
	}
	if len(page) != 500 {
		t.Fatalf("分页口径应只有 500 条（证明截断确实存在），实际 %d", len(page))
	}
	full, err := st.ListAllNodesForSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("全量读取失败: %v", err)
	}
	if len(full) != nodeCount {
		t.Fatalf("全量口径应覆盖 %d 条，实际 %d", nodeCount, len(full))
	}

	waitForJobs(t, runner, 1)
	job := runner.List()[0]
	if job.Total != nodeCount {
		t.Fatalf("关联体检必须覆盖整份订阅 %d 个节点，实际 %d（>500 不得被截断）",
			nodeCount, job.Total)
	}
	if len(job.CheckItems) != 2 || job.CheckItems[0] != check.ItemAI || job.CheckItems[1] != check.ItemPurity {
		t.Fatalf("关联体检应只跑 AI + 纯净度，实际 %v", job.CheckItems)
	}
	if job.Scope.Kind != check.ScopeSubscription || job.Scope.SubscriptionID != sub.ID {
		t.Fatalf("任务范围应为该订阅，实际 %+v", job.Scope)
	}
}

// aiOkExecutor 让每个节点都返回 ChatGPT 可用，用于构造「AI 可用集合」。
type aiOkExecutor struct{}

func (aiOkExecutor) Run(_ context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	return check.NodeResult{
		NodeID: node.ID, NodeName: node.Name, Status: "ok",
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok"},
			"claude":  {Status: "ok"},
		},
	}
}
