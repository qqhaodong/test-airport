package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * M2 返工：空快照不能被当成「刷新成功」
 *
 * 上游返回一份合法但没有任何可用节点的快照时（Clash `proxies: []`，或整份文本
 * 里每一行都解析失败），旧节点会原样留在库里。若这时仍走 ReplaceNodesDetailed
 * （空输入是防御性 no-op，**不是**「删除全部节点」的授权）再 MarkRefreshed，
 * 界面会看到 200 +「刷新成功」，库里节点却和订阅真实快照对不上。
 *
 * 正确语义与导入保持一致：422 NO_NODES、记录 last_error，
 * 不动 nodes / node_count / last_refreshed_at，也不发起自动检查。
 * ------------------------------------------------------------------ */

// 合法的 Clash 配置，但 proxies 是空列表。
const refreshEmptyClashSnapshot = "proxies: []\n"

// 非空文本，但每一行都不是可解析的节点链接（协议不支持）。
const refreshEmptyBadLinks = "ftp://bad-one.example.com:21#%E5%9D%8F%E4%B8%80\n" +
	"ftp://bad-two.example.com:22#%E5%9D%8F%E4%BA%8C\n"

// readSubscription 通过接口读回订阅（含 lastError / lastRefreshedAt / nodeCount）。
func readSubscription(t *testing.T, server *Server, id string) store.Subscription {
	t.Helper()
	recorder := doRequestWithBody(server, http.MethodGet, "/api/v1/subscriptions/"+id, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取订阅应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var item store.Subscription
	if err := json.Unmarshal(recorder.Body.Bytes(), &item); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	return item
}

// countRuns 读 /api/v1/runs 的 total，用来判断有没有新检查被发起。
func countRuns(t *testing.T, server *Server) int {
	t.Helper()
	recorder := doRequestWithBody(server, http.MethodGet, "/api/v1/runs", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取检查列表应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析检查列表失败: %v", err)
	}
	return payload.Total
}

// TestRefreshRejectsSnapshotWithNoUsableNodes：上游快照合法但 0 个可用节点时，
// 刷新必须失败而不是「成功但什么都没做」。
func TestRefreshRejectsSnapshotWithNoUsableNodes(t *testing.T) {
	cases := []struct {
		name       string
		payload    string
		wantIssues int
	}{
		{"Clash 空 proxies", refreshEmptyClashSnapshot, 0},
		// 两行都解析失败：422 里要像导入那样把逐条问题带回去。
		{"链接全部无法解析", refreshEmptyBadLinks, 2},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.Background()
			st := openSettingsStore(t)
			source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
			server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

			created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions",
				`{"name":"空快照","kind":"url","url":"`+source.server.URL+`"}`)
			if created.Code != http.StatusCreated {
				t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
			}
			var sub struct {
				Subscription store.Subscription `json:"subscription"`
			}
			if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
				t.Fatalf("解析订阅失败: %v", err)
			}

			// 打开「更新后自动检查」：后面「不触发自动检查」的断言才有意义。
			patch := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.Subscription.ID,
				`{"autoCheck":true}`)
			if patch.Code != http.StatusOK {
				t.Fatalf("开启自动检查应 200，实际 %d：%s", patch.Code, patch.Body.String())
			}

			// 先用正常快照把节点写进去，并触发一次正常自动检查。
			first := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
			if first.Code != http.StatusOK {
				t.Fatalf("首次刷新应 200，实际 %d：%s", first.Code, first.Body.String())
			}

			before := readSubscription(t, server, sub.Subscription.ID)
			if before.LastRefreshedAt == nil {
				t.Fatalf("首次刷新成功后 lastRefreshedAt 应有值")
			}
			if before.NodeCount != 2 {
				t.Fatalf("首次刷新后订阅节点数应为 2，实际 %d", before.NodeCount)
			}
			beforeHosts := listNodeHosts(t, server)
			if len(beforeHosts) != 2 {
				t.Fatalf("首次刷新后应有 2 个节点，实际 %v", beforeHosts)
			}
			beforeRuns := countRuns(t, server)
			if beforeRuns < 1 {
				t.Fatalf("自动检查应已发起过至少 1 次，实际 %d", beforeRuns)
			}

			// 上游换成「合法但没有任何可用节点」的快照。
			source.set(testCase.payload)
			rejected := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
			if rejected.Code != http.StatusUnprocessableEntity {
				t.Fatalf("0 节点快照必须返回 422，实际 %d：%s", rejected.Code, rejected.Body.String())
			}
			if !strings.Contains(rejected.Body.String(), "NO_NODES") {
				t.Fatalf("错误码应为 NO_NODES：%s", rejected.Body.String())
			}
			// 与导入同口径：错误体要能把「为什么没有节点」逐条带回去。
			var failure struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Details struct {
						Issues []struct {
							Kind string `json:"kind"`
						} `json:"issues"`
					} `json:"details"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rejected.Body.Bytes(), &failure); err != nil {
				t.Fatalf("解析错误响应失败: %v（%s）", err, rejected.Body.String())
			}
			if failure.Error.Code != "NO_NODES" {
				t.Fatalf("错误码应为 NO_NODES，实际 %q", failure.Error.Code)
			}
			if failure.Error.Message != "订阅解析后没有可用节点" {
				t.Fatalf("提示应说明「订阅解析后没有可用节点」，实际 %q", failure.Error.Message)
			}
			if len(failure.Error.Details.Issues) != testCase.wantIssues {
				t.Fatalf("应回传 %d 条解析问题（与导入一致），实际 %d：%s",
					testCase.wantIssues, len(failure.Error.Details.Issues), rejected.Body.String())
			}

			after := readSubscription(t, server, sub.Subscription.ID)
			if after.LastRefreshedAt == nil || !after.LastRefreshedAt.Equal(*before.LastRefreshedAt) {
				t.Fatalf("失败的刷新不能改 lastRefreshedAt：before=%v after=%v",
					before.LastRefreshedAt, after.LastRefreshedAt)
			}
			if strings.TrimSpace(after.LastError) == "" {
				t.Fatalf("失败的刷新必须记录 lastError")
			}
			if after.NodeCount != before.NodeCount {
				t.Fatalf("失败的刷新不能改 node_count：before=%d after=%d", before.NodeCount, after.NodeCount)
			}
			afterHosts := listNodeHosts(t, server)
			if len(afterHosts) != len(beforeHosts) {
				t.Fatalf("失败的刷新不能改节点表：before=%v after=%v", beforeHosts, afterHosts)
			}
			if afterRuns := countRuns(t, server); afterRuns != beforeRuns {
				t.Fatalf("0 节点快照不能发起自动检查：before=%d after=%d", beforeRuns, afterRuns)
			}

			// store 的空输入保护仍然是 no-op：节点一条都没少。
			nodes, err := st.ListAllNodesForSubscription(ctx, sub.Subscription.ID)
			if err != nil {
				t.Fatalf("读取节点失败: %v", err)
			}
			if len(nodes) != 2 {
				t.Fatalf("节点表应保持 2 条，实际 %d", len(nodes))
			}
		})
	}
}
