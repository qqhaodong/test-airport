package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * ENG-01：订阅刷新与编辑/删除的并发竞态测试
 *
 * 使用 httptest 控制慢响应 + 屏障确保确定性交错，验证刷新期间并发修改时
 * 旧响应不能污染新状态。全部使用本地 loopback，不访问外网。
 * ------------------------------------------------------------------ */

const refreshRaceNodeOne = "ss://YWVzLTI1Ni1nY206cGFzcw==@one.example.com:8388#节点一"
const refreshRaceNodeTwo = "ss://YWVzLTI1Ni1nY206cGFzcw==@two.example.com:8388#节点二"

// slowRefreshSource 是一个可阻塞的本地订阅源：在 barrier 释放前阻塞响应。
type slowRefreshSource struct {
	server  *httptest.Server
	mu      sync.Mutex
	payload string
	barrier chan struct{}
	entered chan struct{}
	once    sync.Once
}

func newSlowRefreshSource(t *testing.T, payload string) *slowRefreshSource {
	t.Helper()
	source := &slowRefreshSource{
		payload: payload,
		barrier: make(chan struct{}),
		entered: make(chan struct{}),
	}
	source.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		source.mu.Lock()
		barrier := source.barrier
		entered := source.entered
		once := &source.once
		source.mu.Unlock()

		once.Do(func() { close(entered) })
		<-barrier

		source.mu.Lock()
		body := source.payload
		source.mu.Unlock()
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(func() {
		source.release() // 确保屏障释放，避免 httptest.Server.Close 阻塞
		source.server.Close()
	})
	return source
}

func (s *slowRefreshSource) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.barrier:
		// Already closed
	default:
		close(s.barrier)
	}
}

func (s *slowRefreshSource) waitEntered() {
	<-s.entered
}

func (s *slowRefreshSource) setPayload(payload string) {
	s.mu.Lock()
	s.payload = payload
	s.mu.Unlock()
}

func (s *slowRefreshSource) resetBarrier() {
	s.mu.Lock()
	s.barrier = make(chan struct{})
	s.entered = make(chan struct{})
	s.once = sync.Once{}
	s.mu.Unlock()
}

// TestRefreshRace_URLModified：刷新等待期间修改 URL，旧响应不能写入新 URL 的节点。
func TestRefreshRace_URLModified(t *testing.T) {
	st := openSettingsStore(t)
	source := newSlowRefreshSource(t, refreshRaceNodeOne)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

	// 允许初始创建订阅时下载内容
	source.release()

	// 1. 创建订阅
	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
		`{"name":"竞态","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	subID := sub.Subscription.ID

	// 2. 准备第二个源
	source2 := newSlowRefreshSource(t, refreshRaceNodeTwo)

	// 设置 source 返回 nodeTwo，并重置为阻塞状态
	source.setPayload(refreshRaceNodeTwo)
	source.resetBarrier()

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- server.RefreshSubscription(context.Background(), subID)
	}()

	source.waitEntered()

	// 3. 刷新已进入下载等待，现在修改 URL 为另一个源
	newURL := source2.server.URL
	source2.release() // 允许修改操作完成
	patched := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
		`{"url":"`+newURL+`"}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("编辑订阅应 200，实际 %d：%s", patched.Code, patched.Body.String())
	}

	// 4. 释放旧刷新，等待完成
	source.release()
	var refreshErr error
	select {
	case refreshErr = <-refreshDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新完成超时")
	}

	// 5. 验证：刷新应返回 REFRESH_STALE 错误（通过 errors.Is 识别 sentinel）
	if refreshErr == nil {
		t.Fatal("刷新应返回 stale 错误")
	}
	if !errors.Is(refreshErr, store.ErrSubscriptionStale) {
		t.Fatalf("刷新应返回 ErrSubscriptionStale，实际: %v", refreshErr)
	}

	// 6. 验证：旧响应应被丢弃，订阅仍指向新 URL，节点应该仍是初始创建时的节点（不应包含刷新的 nodeTwo）
	final, err := st.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if final.URL != newURL {
		t.Fatalf("URL 应保持为新值 %s，实际 %s", newURL, final.URL)
	}
	hosts := listNodeHosts(t, server)
	// 初始创建时写入了 nodeOne，刷新 nodeTwo 被拒绝，所以应该仍是 nodeOne
	if len(hosts) != 1 || hosts[0] != "one.example.com" {
		t.Fatalf("节点应保持初始创建时的 nodeOne，实际 %v", hosts)
	}
	if final.LastError != "" {
		t.Fatalf("旧响应被丢弃时不应写入 last_error，实际 %q", final.LastError)
	}
}

// TestRefreshRace_Disabled：刷新等待期间停用订阅，旧响应不能写入。
func TestRefreshRace_Disabled(t *testing.T) {
	st := openSettingsStore(t)
	source := newSlowRefreshSource(t, refreshRaceNodeOne)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

	// 允许初始创建订阅时下载内容
	source.release()

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
		`{"name":"停用竞态","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	subID := sub.Subscription.ID

	// 重置为阻塞状态用于刷新测试
	source.resetBarrier()

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- server.RefreshSubscription(context.Background(), subID)
	}()

	source.waitEntered()

	// 刷新等待期间停用订阅
	disabled := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
		`{"enabled":false}`)
	if disabled.Code != http.StatusOK {
		t.Fatalf("停用订阅应 200，实际 %d：%s", disabled.Code, disabled.Body.String())
	}

	// 释放旧刷新
	source.release()
	select {
	case <-refreshDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新完成超时")
	}

	// 验证：旧响应应被丢弃，订阅仍为停用状态，节点应该仍是初始创建时的节点
	final, err := st.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if final.Enabled {
		t.Fatal("订阅应保持停用状态")
	}
	if final.NodeCount != 1 {
		t.Fatalf("节点应保持初始创建时的 1 个节点，实际节点数 %d", final.NodeCount)
	}
	// last_refreshed_at 在初始创建时已设置，刷新被拒绝后不应该更新
	var initial struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &initial); err != nil {
		t.Fatalf("解析初始订阅失败: %v", err)
	}
	if final.LastRefreshedAt == nil || initial.Subscription.LastRefreshedAt == nil {
		t.Fatal("初始创建应设置 last_refreshed_at")
	}
	if !final.LastRefreshedAt.Equal(*initial.Subscription.LastRefreshedAt) {
		t.Fatalf("旧响应被丢弃时 last_refreshed_at 不应更新，初始 %v，最终 %v",
			initial.Subscription.LastRefreshedAt, final.LastRefreshedAt)
	}
}

// TestRefreshRace_Deleted：刷新等待期间删除订阅，旧响应不能复活订阅。
func TestRefreshRace_Deleted(t *testing.T) {
	st := openSettingsStore(t)
	source := newSlowRefreshSource(t, refreshRaceNodeOne)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

	// 允许初始创建订阅时下载内容
	source.release()

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
		`{"name":"删除竞态","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	subID := sub.Subscription.ID

	// 重置为阻塞状态用于刷新测试
	source.resetBarrier()

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- server.RefreshSubscription(context.Background(), subID)
	}()

	source.waitEntered()

	// 刷新等待期间删除订阅
	deleted := doRequestWithBody(server, http.MethodDelete, "/api/v1/subscriptions/"+subID, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("删除订阅应 204，实际 %d：%s", deleted.Code, deleted.Body.String())
	}

	// 释放旧刷新
	source.release()
	select {
	case <-refreshDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新完成超时")
	}

	// 验证：订阅应保持删除状态，不能被旧响应复活
	_, err := st.GetSubscription(context.Background(), subID)
	if err != store.ErrNotFound {
		t.Fatalf("订阅应保持删除状态，实际读取结果 err=%v", err)
	}
}

// TestRefreshRace_FailureAfterEdit：刷新失败路径同样要检查快照，编辑后不能写入旧 last_error。
func TestRefreshRace_FailureAfterEdit(t *testing.T) {
	st := openSettingsStore(t)
	source := newSlowRefreshSource(t, refreshRaceNodeOne)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

	// 允许初始创建订阅时下载内容（成功）
	source.release()

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
		`{"name":"失败竞态","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	subID := sub.Subscription.ID

	// 设置 source 返回 HTML（失败场景），并重置为阻塞状态用于刷新测试
	source.setPayload("<html>login page</html>")
	source.resetBarrier()

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- server.RefreshSubscription(context.Background(), subID)
	}()

	source.waitEntered()

	// 刷新等待期间修改 URL
	source2 := newSlowRefreshSource(t, refreshRaceNodeTwo)
	source2.release() // 允许修改操作完成
	patched := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
		`{"url":"`+source2.server.URL+`"}`)
	if patched.Code != http.StatusOK {
		t.Fatalf("编辑订阅应 200，实际 %d：%s", patched.Code, patched.Body.String())
	}

	// 释放旧刷新，让旧失败尝试写入
	source.release()
	var refreshErr error
	select {
	case refreshErr = <-refreshDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待刷新完成超时")
	}

	// 验证：刷新应返回 REFRESH_STALE 错误（sentinel 必须可穿透，供 errors.Is 识别）
	if refreshErr == nil {
		t.Fatal("刷新应返回 stale 错误")
	}
	if !errors.Is(refreshErr, store.ErrSubscriptionStale) {
		t.Fatalf("刷新应返回 ErrSubscriptionStale，实际: %v", refreshErr)
	}
	if !strings.Contains(refreshErr.Error(), "刷新期间订阅已被修改") {
		t.Fatalf("刷新应返回 stale 错误，实际: %v", refreshErr)
	}

	// 验证：旧失败应被丢弃，不应写入 last_error
	final, err := st.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if final.URL != source2.server.URL {
		t.Fatal("URL 应保持为新值")
	}
	if final.LastError != "" {
		t.Fatalf("旧失败被丢弃时不应写入 last_error，实际 %q", final.LastError)
	}
}

// TestRefreshRace_FailureStaleSentinels 覆盖「下载/解析失败分支 + 各类并发编辑」：
// 上游返回 HTML（触发 SUB_CONTENT_UNSUPPORTED → recordRefreshFailure CAS）时，
// Profile 修改、停用、删除都必须返回 REFRESH_STALE 且保留 ErrSubscriptionStale
// sentinel——不能降级成普通失败或静默吞掉。
func TestRefreshRace_FailureStaleSentinels(t *testing.T) {
	tests := []struct {
		name       string
		editAction func(t *testing.T, server *Server, subID string)
	}{
		{
			name: "Profile修改",
			editAction: func(t *testing.T, server *Server, subID string) {
				t.Helper()
				resp := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
					`{"requestProfile":"clash"}`)
				if resp.Code != http.StatusOK {
					t.Fatalf("修改 Profile 应 200，实际 %d：%s", resp.Code, resp.Body.String())
				}
			},
		},
		{
			name: "停用",
			editAction: func(t *testing.T, server *Server, subID string) {
				t.Helper()
				resp := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
					`{"enabled":false}`)
				if resp.Code != http.StatusOK {
					t.Fatalf("停用应 200，实际 %d：%s", resp.Code, resp.Body.String())
				}
			},
		},
		{
			name: "删除",
			editAction: func(t *testing.T, server *Server, subID string) {
				t.Helper()
				resp := doRequestWithBody(server, http.MethodDelete, "/api/v1/subscriptions/"+subID, "")
				if resp.Code != http.StatusNoContent {
					t.Fatalf("删除应 204，实际 %d：%s", resp.Code, resp.Body.String())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := openSettingsStore(t)
			source := newSlowRefreshSource(t, refreshRaceNodeOne)
			server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

			// 允许初始创建下载成功内容。
			source.release()
			created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
				`{"name":"失败stale-`+tt.name+`","kind":"url","url":"`+source.server.URL+`"}`)
			if created.Code != http.StatusCreated {
				t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
			}
			var sub struct {
				Subscription store.Subscription `json:"subscription"`
			}
			if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
				t.Fatalf("解析订阅失败: %v", err)
			}
			subID := sub.Subscription.ID

			// 刷新时上游返回 HTML → SUB_CONTENT_UNSUPPORTED → recordRefreshFailure。
			source.setPayload("<html>login page</html>")
			source.resetBarrier()

			refreshDone := make(chan error, 1)
			go func() {
				refreshDone <- server.RefreshSubscription(context.Background(), subID)
			}()
			source.waitEntered()

			tt.editAction(t, server, subID)

			source.release()
			var refreshErr error
			select {
			case refreshErr = <-refreshDone:
			case <-time.After(5 * time.Second):
				t.Fatal("等待刷新完成超时")
			}

			if refreshErr == nil {
				t.Fatal("刷新应返回错误")
			}
			if !errors.Is(refreshErr, store.ErrSubscriptionStale) {
				t.Fatalf("失败路径 + %s 应保持 ErrSubscriptionStale sentinel，实际: %v", tt.name, refreshErr)
			}
			var refreshHTTP *refreshError
			if !errors.As(refreshErr, &refreshHTTP) {
				t.Fatalf("返回错误应是 refreshError，实际 %T %v", refreshErr, refreshErr)
			}
			if refreshHTTP.code != "REFRESH_STALE" {
				t.Fatalf("错误码应为 REFRESH_STALE，实际 %q", refreshHTTP.code)
			}
		})
	}
}

// TestRefreshRaceHTTP409：验证成功节点替换阶段的 stale 通过 HTTP API 返回 409 + REFRESH_STALE。
// 覆盖：URL 修改、Profile 修改、停用、删除。
func TestRefreshRaceHTTP409(t *testing.T) {
	tests := []struct {
		name       string
		editAction func(server *Server, subID string) int
	}{
		{
			name: "URL修改",
			editAction: func(server *Server, subID string) int {
				resp := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
					`{"url":"http://example.com/new"}`)
				return resp.Code
			},
		},
		{
			name: "Profile修改",
			editAction: func(server *Server, subID string) int {
				resp := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
					`{"requestProfile":"clash"}`)
				return resp.Code
			},
		},
		{
			name: "停用",
			editAction: func(server *Server, subID string) int {
				resp := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+subID,
					`{"enabled":false}`)
				return resp.Code
			},
		},
		{
			name: "删除",
			editAction: func(server *Server, subID string) int {
				resp := doRequestWithBody(server, http.MethodDelete, "/api/v1/subscriptions/"+subID, "")
				return resp.Code
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := openSettingsStore(t)
			source := newSlowRefreshSource(t, refreshRaceNodeOne)
			server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

			source.release()
			created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
				`{"name":"HTTP 409 `+tt.name+`","kind":"url","url":"`+source.server.URL+`"}`)
			if created.Code != http.StatusCreated {
				t.Fatalf("创建订阅应 201，实际 %d", created.Code)
			}
			var sub struct {
				Subscription store.Subscription `json:"subscription"`
			}
			if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
				t.Fatalf("解析订阅失败: %v", err)
			}
			subID := sub.Subscription.ID

			source.setPayload(refreshRaceNodeTwo)
			source.resetBarrier()

			refreshDone := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				resp := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+subID+"/refresh", "{}")
				refreshDone <- resp
			}()

			source.waitEntered()

			// 并发修改
			editCode := tt.editAction(server, subID)
			if tt.name == "删除" {
				if editCode != http.StatusNoContent {
					t.Fatalf("删除应 204，实际 %d", editCode)
				}
			} else {
				if editCode != http.StatusOK {
					t.Fatalf("编辑应 200，实际 %d", editCode)
				}
			}

			source.release()
			var resp *httptest.ResponseRecorder
			select {
			case resp = <-refreshDone:
			case <-time.After(10 * time.Second):
				t.Fatalf("[%s] 等待刷新完成超时", tt.name)
			}

			// 验证 HTTP 409 + REFRESH_STALE
			if resp.Code != http.StatusConflict {
				t.Fatalf("stale 刷新应返回 409，实际 %d：%s", resp.Code, resp.Body.String())
			}
			var envelope struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("解析错误响应失败: %v", err)
			}
			if envelope.Error.Code != "REFRESH_STALE" {
				t.Fatalf("错误代码应为 REFRESH_STALE，实际 %q", envelope.Error.Code)
			}
			if !strings.Contains(envelope.Error.Message, "刷新期间订阅已被修改") {
				t.Fatalf("错误消息应包含说明，实际 %q", envelope.Error.Message)
			}
		})
	}
}
