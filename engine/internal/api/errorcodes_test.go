package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/store"
)

// blockingExecutor 让任务一直停在「运行中」：这是把单任务队列灌满、
// 真实撞到 ErrQueueFull 的唯一办法（不 mock 队列本身）。
type blockingExecutor struct {
	release chan struct{}
}

func (e *blockingExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	<-e.release
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

/*
 * Task 6：PRD 5.4 错误码契约、只读降级与自动检查可见性。
 *
 * 这一组测试守的是「界面能不能照 PRD 说人话」：
 *   - 每个引擎内部码都必须有唯一的 PRD 码值映射与动作建议（新增码不许裸奔）；
 *   - 只读态下写入必须 403 + readonly_mode，但读取和退出不能被一起挡死；
 *   - 自动检查失败必须出现在刷新响应里，不能只写日志。
 */

// decodeRawError 按**线上 JSON**取值：prdCode / advice 是契约字段，
// 断言必须看到真实键，而不是内部结构体的零值。
func decodeRawError(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析错误体失败: %v（body=%s）", err, recorder.Body.String())
	}
	detail, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("错误体缺 error 对象：%s", recorder.Body.String())
	}
	return detail
}

// TestEveryWriteErrorCodeHasPrdMapping 扫描本包所有 writeError 字面码。
//
// 为什么用源码扫描而不是手写清单：手写清单会随着新增接口悄悄过期。
// 只要有人写了一个新码却没进表，这条测试立刻红——错误码映射只有一处，
// 不允许「大部分接口有映射」。
func TestEveryWriteErrorCodeHasPrdMapping(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读取包目录失败: %v", err)
	}
	pattern := regexp.MustCompile(`writeError\([^,]+,\s*[^,]+,\s*"([A-Z][A-Z0-9_]*)"`)
	found := make(map[string]string, 64)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, readErr := os.ReadFile(filepath.Clean(name))
		if readErr != nil {
			t.Fatalf("读取 %s 失败: %v", name, readErr)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(source), -1) {
			found[match[1]] = name
		}
	}
	if len(found) < 20 {
		t.Fatalf("扫描到的错误码只有 %d 个，扫描规则可能失效", len(found))
	}
	for code, file := range found {
		mapping, ok := prdErrorByCode[code]
		if !ok {
			t.Errorf("%s 里的错误码 %s 没有 PRD 映射（新增码必须进 errorcodes.go）", file, code)
			continue
		}
		if strings.TrimSpace(mapping.advice) == "" {
			t.Errorf("错误码 %s 缺动作建议：界面只有提示、没有下一步", code)
		}
	}
}

// TestErrorBodiesCarryPrdCodeAndAdvice：映射必须真的出现在 HTTP 响应里。
func TestErrorBodiesCarryPrdCodeAndAdvice(t *testing.T) {
	server := newTestServer(t, nil)

	// 检查队列没装配：CHECKS_UNAVAILABLE（503）→ PRD backend_error。
	queueMissing := doRequest(server, http.MethodPost, "/api/v1/runs", "127.0.0.1:8787", testToken)
	if queueMissing.Code != http.StatusServiceUnavailable {
		t.Fatalf("队列未装配应 503，实际 %d：%s", queueMissing.Code, queueMissing.Body.String())
	}
	detail := decodeRawError(t, queueMissing)
	if detail["code"] != "CHECKS_UNAVAILABLE" {
		t.Fatalf("内部码应保持 CHECKS_UNAVAILABLE，实际 %v", detail["code"])
	}
	if detail["prdCode"] != "backend_error" {
		t.Fatalf("CHECKS_UNAVAILABLE 的 PRD 码应为 backend_error，实际 %v", detail["prdCode"])
	}
	if advice, _ := detail["advice"].(string); !strings.Contains(advice, "重启") {
		t.Fatalf("backend_error 的建议应指向重启本地服务，实际 %q", advice)
	}

	// 缺令牌：UNAUTHORIZED 是 PRD 之外的边缘码——必须给建议，但绝不硬套 PRD 码值。
	unauthorized := doRequest(server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("缺令牌应 401，实际 %d", unauthorized.Code)
	}
	edge := decodeRawError(t, unauthorized)
	if _, exists := edge["prdCode"]; exists {
		t.Fatalf("边缘码不应凭空多出 PRD 码值：%v", edge["prdCode"])
	}
	if advice, _ := edge["advice"].(string); advice == "" {
		t.Fatal("边缘码也必须给动作建议")
	}
}

// TestReadonlyModeBlocksWritesKeepsReadsAndShutdown：只读降级只挡写入。
func TestReadonlyModeBlocksWritesKeepsReadsAndShutdown(t *testing.T) {
	shutdownCalled := make(chan struct{}, 1)
	server := newTestServer(t, func(options *Options) {
		options.Shutdown = func(context.Context) { shutdownCalled <- struct{}{} }
	})
	server.SetReadonly("kernel_invalid", "内核校验未通过：摘要与版本锁不一致")

	blocked := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"x","kind":"url"}`)
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("只读态写入应 403，实际 %d：%s", blocked.Code, blocked.Body.String())
	}
	detail := decodeRawError(t, blocked)
	if detail["code"] != "READONLY_MODE" || detail["prdCode"] != "readonly_mode" {
		t.Fatalf("只读错误码应为 READONLY_MODE/readonly_mode，实际 %v / %v", detail["code"], detail["prdCode"])
	}
	if advice, _ := detail["advice"].(string); !strings.Contains(advice, "内核") {
		t.Fatalf("只读建议应说明怎么离开只读，实际 %q", advice)
	}
	details, _ := detail["details"].(map[string]any)
	if details["cause"] != "kernel_invalid" {
		t.Fatalf("只读原因应带 cause=kernel_invalid，实际 %v", details["cause"])
	}

	// 读接口不受影响：只读态下用户仍要能看历史与设置。
	meta := doRequest(server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	if meta.Code != http.StatusOK {
		t.Fatalf("只读态读 meta 应 200，实际 %d", meta.Code)
	}
	var metaBody struct {
		Readonly       bool   `json:"readonly"`
		ReadonlyCause  string `json:"readonlyCause"`
		ReadonlyReason string `json:"readonlyReason"`
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &metaBody); err != nil {
		t.Fatalf("解析 meta 失败: %v", err)
	}
	if !metaBody.Readonly || metaBody.ReadonlyCause != "kernel_invalid" || metaBody.ReadonlyReason == "" {
		t.Fatalf("meta 必须暴露只读状态与原因，实际 %+v", metaBody)
	}

	// 退出通道不能被只读挡住：否则用户只能强杀。
	shutdown := doRequest(server, http.MethodPost, "/internal/shutdown", "127.0.0.1:8787", testToken)
	if shutdown.Code != http.StatusAccepted {
		t.Fatalf("只读态退出应 202，实际 %d", shutdown.Code)
	}
	<-shutdownCalled
}

// TestAutoCheckFailureIsVisibleWithAdvice：自动检查失败必须出现在刷新响应里。
//
// 口径（Task 6）：刷新本身成功，自动检查是**附带动作**；它失败不能反过来
// 让刷新报错，但也绝不能被静默吞掉——界面要能说「订阅更新了，但联动检查没起来」。
func TestAutoCheckFailureIsVisibleWithAdvice(t *testing.T) {
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	// 阻塞执行器：让队列一直占用，才能真实撞到「队列已满」。
	executor := &blockingExecutor{release: make(chan struct{})}
	t.Cleanup(func() { close(executor.release) })
	server := refreshDiffServer(t, st, source.server.URL, executor)

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"联动","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	patched := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.Subscription.ID, `{"autoCheck":true}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("开启关联体检应 200，实际 %d：%s", patched.Code, patched.Body.String())
	}

	// 空闲时刷新：写入节点，并在释放串行通道后发起联动检查（阻塞执行器占住队列）。
	first := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
	if first.Code != http.StatusOK {
		t.Fatalf("空闲时刷新应 200，实际 %d：%s", first.Code, first.Body.String())
	}
	var firstPayload struct {
		Imported   int `json:"imported"`
		Duplicated int `json:"duplicated"`
		AutoCheck  *struct {
			Started bool   `json:"started"`
			RunID   string `json:"runId"`
		} `json:"autoCheck"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &firstPayload); err != nil {
		t.Fatalf("解析刷新响应失败: %v", err)
	}
	if firstPayload.Imported+firstPayload.Duplicated < 2 {
		t.Fatalf("这次刷新应写入 2 个节点（新增或同指纹更新），实际 %+v", firstPayload)
	}
	if firstPayload.AutoCheck == nil || !firstPayload.AutoCheck.Started || firstPayload.AutoCheck.RunID == "" {
		t.Fatalf("释放串行通道后联动检查应立即入队：%s", first.Body.String())
	}

	// 把队列灌满：单任务在跑 + 20 个排队，再往后就拒绝。
	queueFull := false
	for attempt := 0; attempt < 30; attempt++ {
		recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/runs", `{"scope":{"kind":"all"}}`)
		if recorder.Code == http.StatusTooManyRequests {
			queueFull = true
			break
		}
	}
	if !queueFull {
		t.Fatal("队列没有被灌满：无法验证队列满的可见性")
	}

	// P1-001：检查在跑/排队时刷新不得并发写节点，如实 409 CHECKS_BUSY。
	busy := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
	if busy.Code != http.StatusConflict || !strings.Contains(busy.Body.String(), "CHECKS_BUSY") {
		t.Fatalf("队列忙时刷新应 409 CHECKS_BUSY，实际 %d：%s", busy.Code, busy.Body.String())
	}

	// 联动检查本身撞上队列满时，结果必须结构化可见（原因 + 动作建议）。
	updated, err := st.GetSubscription(context.Background(), sub.Subscription.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	result := server.maybeAutoCheck(context.Background(), updated)
	if result.Started {
		t.Fatalf("队列已满时不应声称自动检查已发起：%+v", result)
	}
	if result.Code != "queue_full" {
		t.Fatalf("自动检查失败原因应为 queue_full，实际 %q", result.Code)
	}
	if result.Message == "" || result.Advice == "" {
		t.Fatalf("自动检查失败必须带原因与动作建议：%+v", result)
	}
}

// TestReadonlyBlocksSchedulerRefresh：只读态下调度器的订阅刷新必须被拒。
//
// v1 审查抓到的绕过路径：HTTP 写接口有 requireWritable 拦截，但调度器持有的
// RefreshSubscription 是**内部直调入口**，绕过了中间件直接改库。只读的语义是
// 「无任何内部写路径」，不是「HTTP 层挡住就够了」——否则内核校验失败后，
// 后台订阅更新循环仍会在不可信内核上继续写数据。
func TestReadonlyBlocksSchedulerRefresh(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	executor := &recordingExecutor{}
	server := refreshDiffServer(t, st, source.server.URL, executor)

	// 只读之前把订阅建好：节点表有了基线，才能断言刷新没有写进去。
	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"联动","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	before := listNodeHosts(t, server)

	server.SetReadonly("kernel_invalid", "内核校验未通过：摘要与版本锁不一致")

	if err := server.RefreshSubscription(ctx, sub.Subscription.ID); err == nil {
		t.Fatal("只读态下调度器刷新订阅仍成功了：内部写路径绕过了 requireWritable")
	} else if !errors.Is(err, ErrReadonlyMode) {
		t.Fatalf("只读拒绝必须可判定（errors.Is ErrReadonlyMode），实际 %v", err)
	}

	after := listNodeHosts(t, server)
	if len(after) != len(before) {
		t.Fatalf("只读态刷新不得改节点表：before=%d after=%d", len(before), len(after))
	}
}

// TestReadonlyBlocksScheduledCheck：只读态下定时检查不得入队。
//
// 调度器到点触发走 StartScheduledCheck 内部直调，同样绕过 HTTP 中间件；
// 若这里不挡，定时任务会在只读期间把新检查写进队列与数据库。
func TestReadonlyBlocksScheduledCheck(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	executor := &blockingExecutor{release: make(chan struct{})}
	t.Cleanup(func() { close(executor.release) })
	server := refreshDiffServer(t, st, source.server.URL, executor)
	server.SetReadonly("kernel_invalid", "内核校验未通过：摘要与版本锁不一致")

	runID, err := server.StartScheduledCheck(ctx, scheduler.Job{
		Name:       "定时体检",
		CheckItems: []string{check.ItemAI},
	})
	if err == nil || runID != "" {
		t.Fatalf("只读态下定时检查仍入队了：runID=%q err=%v", runID, err)
	}
	if !errors.Is(err, ErrReadonlyMode) {
		t.Fatalf("只读拒绝必须可判定（errors.Is ErrReadonlyMode），实际 %v", err)
	}
	if jobs := server.runs.List(); len(jobs) != 0 {
		t.Fatalf("只读态下检查队列必须为空，实际 %d 个任务", len(jobs))
	}
}
