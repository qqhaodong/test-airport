package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

func importAtomicSubscription(t *testing.T, server *Server, name, rawURL string) store.Subscription {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"kind":"url","url":%q}`, name, rawURL)
	recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", body)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入订阅应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	return response.Subscription
}

func waitAtomicRunFinished(t *testing.T, runner *check.Runner, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := runner.Get(id)
		if err != nil {
			t.Fatalf("读取联动检查任务失败: %v", err)
		}
		switch job.Status {
		case check.StatusDone:
			return
		case check.StatusFailed, check.StatusCanceled:
			t.Fatalf("联动检查任务应为 done，实际 %s", job.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待联动检查任务 %s 终态超时", id)
}

func TestRefreshAutoCheckReadsNodeRefsOnce(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		firstErr   error
		firstEmpty bool
		started    bool
		reads      int32
	}{
		{name: "首次解析失败", firstErr: errors.New("injected node refs failure"), reads: 1},
		{name: "首次解析为空", firstEmpty: true, reads: 1},
		{name: "独占期内优先入队", started: true, reads: 2},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			st := openSettingsStore(t)
			source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
			runner := check.NewRunner(&recordingExecutor{})
			var failFirst atomic.Bool
			failFirst.Store(testCase.firstErr != nil || testCase.firstEmpty)
			var calls, exclusiveReads atomic.Int32
			server := newTestServer(t, func(options *Options) {
				options.Store = st
				options.Runs = runner
				options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
					calls.Add(1)
					if runner.Exclusive().Label != "" {
						exclusiveReads.Add(1)
					}
					if failFirst.CompareAndSwap(true, false) {
						if testCase.firstErr != nil {
							return nil, testCase.firstErr
						}
						return []check.NodeRef{}, nil
					}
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
			sub := importAtomicSubscription(t, server, "一次性读取", source.server.URL)
			patched := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.ID, `{"autoCheck":true}`)
			if patched.Code != http.StatusOK {
				t.Fatalf("打开自动检查应 200，实际 %d：%s", patched.Code, patched.Body.String())
			}

			recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/refresh", `{}`)
			if recorder.Code != http.StatusOK {
				t.Fatalf("刷新本身应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
			}
			var payload struct {
				AutoCheck autoCheckResult `json:"autoCheck"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
				t.Fatalf("解析刷新响应失败: %v", err)
			}
			if payload.AutoCheck.Started != testCase.started {
				t.Fatalf("联动检查发起结果应为 %t，实际 %+v", testCase.started, payload.AutoCheck)
			}
			if testCase.started {
				if payload.AutoCheck.RunID == "" || payload.AutoCheck.Code != "" {
					t.Fatalf("已发起的联动检查应带 runId 且无错误码，实际 %+v", payload.AutoCheck)
				}
				waitAtomicRunFinished(t, runner, payload.AutoCheck.RunID)
			} else {
				if payload.AutoCheck.RunID != "" || payload.AutoCheck.Code != "store_error" {
					t.Fatalf("读取失败应结构化回报 store_error，实际 %+v", payload.AutoCheck)
				}
				if payload.AutoCheck.Message == "" || payload.AutoCheck.Advice == "" {
					t.Fatalf("读取失败必须带原因与动作建议：%+v", payload.AutoCheck)
				}
				if jobs := runner.List(); len(jobs) != 0 {
					t.Fatalf("读取失败不得降级为普通入队，实际 %+v", jobs)
				}
			}
			if got := calls.Load(); got != testCase.reads {
				t.Fatalf("节点清单应读取 %d 次，实际 %d 次", testCase.reads, got)
			}
			if got := exclusiveReads.Load(); got != 1 {
				t.Fatalf("独占期内应只读取 1 次节点清单，实际 %d 次", got)
			}
			if label := runner.Exclusive().Label; label != "" {
				t.Fatalf("刷新结束后串行通道应释放，实际 %q", label)
			}
			if hosts := listNodeHosts(t, server); len(hosts) != 2 {
				t.Fatalf("刷新应写入 2 个节点，实际 %v", hosts)
			}
		})
	}
}
