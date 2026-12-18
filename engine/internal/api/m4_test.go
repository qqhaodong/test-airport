package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/export"
	"ipcheck/engine/internal/purity"
	"ipcheck/engine/internal/store"
)

// okExecutor 让一次检查稳定产出「全通」结果，供推荐口径断言。
type okExecutor struct{ latencyMS int64 }

func (e okExecutor) Run(_ context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	return check.NodeResult{
		NodeID:   node.ID,
		NodeName: node.Name,
		Protocol: node.Protocol,
		Status:   "ok",
		ExitIP:   &check.Evidence{Status: "ok", IP: "203.0.113.5"},
		// Google 延迟来自 generate_204 探针（与 Gemini 是两项独立指标）。
		Google: &check.Evidence{Status: "ok", LatencyMS: e.latencyMS},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 200},
			"claude":  {Status: "ok", LatencyMS: 180},
			"gemini":  {Status: "ok", LatencyMS: e.latencyMS},
		},
		Purity: &check.Evidence{Status: "ok", Detail: "两个接口出口一致且无代理头泄漏"},
		// 六维实测：纯净分是确定结论（UI-04 语义下有限上界不得认定达标）。
		PurityFacts: completePurityFacts(),
		TorExit:     &check.TorVerdict{Status: check.TorMiss},
		Speed:       &check.Evidence{Status: "ok", Mbps: 10},
	}
}

// completePurityFacts 返回六维全实测的事实（四个外部源 miss + Tor miss）。
func completePurityFacts() *purity.Facts {
	return &purity.Facts{
		DatacenterASN: purity.Measurement{Status: purity.StatusMiss},
		DNSBL:         purity.Measurement{Status: purity.StatusMiss},
		Abuse:         purity.Measurement{Status: purity.StatusMiss},
		RegCountry:    purity.Measurement{Status: purity.StatusMiss},
	}
}

type m4Fixture struct {
	server     *Server
	store      *store.Store
	runner     *check.Runner
	nodes      []store.Node
	exportsDir string
}

func newM4Fixture(t *testing.T) *m4Fixture {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	sub, err := s.CreateSubscription(ctx, store.Subscription{Name: "测试订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "香港-01", Protocol: "ss", Host: "127.0.0.1", Port: 8388, Credential: "aes-256-gcm:pass-1", Fingerprint: "fp-1"},
		{Name: "日本-01", Protocol: "trojan", Host: "127.0.0.1", Port: 443, TLS: true, Credential: "pass-2", Fingerprint: "fp-2"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	nodes, err := s.ListNodes(ctx, store.NodeFilter{Limit: 10})
	if err != nil || len(nodes) != 2 {
		t.Fatalf("读取节点失败: %v (%d)", err, len(nodes))
	}
	runner := check.NewRunner(okExecutor{latencyMS: 120})
	exportsDir := filepath.Join(t.TempDir(), "exports")
	server := newTestServer(t, func(options *Options) {
		options.Store = s
		options.Runs = runner
		options.ExportsDir = exportsDir
		options.Distribution = distribute.New("test-token")
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := s.NodeRefs(ctx, ids)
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
	server.distribution.SetRecord(func(pull distribute.Pull) {
		_ = s.AddPullRecord(context.Background(), store.PullRecord{
			At: pull.At, Client: pull.Client, IP: pull.IP,
			Template: pull.Template, Status: pull.Status, Note: pull.Note,
		})
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.distribution.Stop(ctx)
		_ = runner.Shutdown(ctx)
	})
	return &m4Fixture{server: server, store: s, runner: runner, nodes: nodes, exportsDir: exportsDir}
}

func (f *m4Fixture) runCheck(t *testing.T) {
	t.Helper()
	ids := []string{f.nodes[0].ID, f.nodes[1].ID}
	job, err := f.runner.Start([]check.NodeRef{
		{ID: f.nodes[0].ID, Name: f.nodes[0].Name, Protocol: f.nodes[0].Protocol},
		{ID: f.nodes[1].ID, Name: f.nodes[1].Name, Protocol: f.nodes[1].Protocol},
	}, check.Options{})
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	_ = ids
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := f.runner.Get(job.ID)
		if err == nil && current.Status == check.StatusDone {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("检查任务没有在限时内完成")
}

func jsonRequest(server *Server, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "127.0.0.1:8787"
	request.Header.Set("Authorization", "Bearer "+testToken)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func decodeBody[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var payload T
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v (%s)", err, recorder.Body.String())
	}
	return payload
}

func TestRecommendationsBeforeAndAfterRun(t *testing.T) {
	fixture := newM4Fixture(t)

	recorder := doRequest(fixture.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("未跑过检查也应 200 空报告，实际 %d", recorder.Code)
	}
	before := decodeBody[struct {
		HasRun bool `json:"hasRun"`
	}](t, recorder)
	if before.HasRun {
		t.Fatal("没跑过检查时 hasRun 必须是 false，不能编造结果")
	}

	fixture.runCheck(t)
	recorder = doRequest(fixture.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	after := decodeBody[struct {
		HasRun bool `json:"hasRun"`
		Report struct {
			Eligible   int `json:"eligible"`
			Candidates []struct {
				NodeName string  `json:"nodeName"`
				Total    float64 `json:"total"`
				AI       struct {
					Detail string `json:"detail"`
				} `json:"ai"`
				Purity struct {
					Score       int      `json:"score"`
					FinalScore  int      `json:"finalScore"`
					Measured    bool     `json:"measured"`
					Available   bool     `json:"available"`
					Limited     bool     `json:"limited"`
					Rating      string   `json:"rating"`
					RatingKey   string   `json:"ratingKey"`
					IPType      string   `json:"ipType"`
					IPTypeLabel string   `json:"ipTypeLabel"`
					Unmeasured  []string `json:"unmeasured"`
					Breakdown   []struct {
						Key      string `json:"key"`
						Measured bool   `json:"measured"`
						Count    int    `json:"count"`
						Deducted int    `json:"deducted"`
					} `json:"breakdown"`
				} `json:"purity"`
			} `json:"candidates"`
		} `json:"report"`
	}](t, recorder)
	if !after.HasRun || after.Report.Eligible != 2 {
		t.Fatalf("两个全通节点都应入选: %+v", after)
	}
	top := after.Report.Candidates[0]
	if top.Total != 87 {
		t.Fatalf("综合分应为 87.0（40+20+25+2），实际 %v", top.Total)
	}
	if !strings.Contains(top.AI.Detail, "3/3") {
		t.Fatalf("AI 维度必须带可读拆解: %q", top.AI.Detail)
	}
	if top.Purity.Limited {
		// UI-04：夹具已是六维实测，分数必须是确定结论；有限口径会直接进非候选。
		t.Fatal("六维实测不应再标有限口径")
	}
	// 表9 结构化输出：评级 / IP 类型 / 最终得分 / 逐条拆解都要能上 API，
	// 且最终得分与顶部纯净分必须一致（不能两处各算一套）。
	if top.Purity.FinalScore != top.Purity.Score {
		t.Fatalf("最终得分必须等于顶部纯净分: %+v", top.Purity)
	}
	if top.Purity.Score != 100 || top.Purity.Rating != "极净" || top.Purity.RatingKey != "extreme-clean" {
		t.Fatalf("基础纯度 ok 且无扣分应为 100 分/极净，实际 %+v", top.Purity)
	}
	if !top.Purity.Measured || !top.Purity.Available {
		t.Fatalf("实测干净必须有确定总分且可用: %+v", top.Purity)
	}
	// ASN 实测未命中（miss）→「住宅 IP」是确定结论；未测量时才是 unknown 且不得冒充住宅。
	if top.Purity.IPType != "residential" || top.Purity.IPTypeLabel != "住宅 IP" {
		t.Fatalf("ASN 实测未命中应为住宅 IP，实际 %q/%q", top.Purity.IPType, top.Purity.IPTypeLabel)
	}
	if len(top.Purity.Breakdown) != 6 {
		t.Fatalf("六维拆解必须逐条输出，实际 %d 条: %+v", len(top.Purity.Breakdown), top.Purity.Breakdown)
	}
	// 夹具六维全实测：没有未测量维度，有限口径标志必须为 false。
	if len(top.Purity.Unmeasured) != 0 || top.Purity.Limited {
		t.Fatalf("六维实测不应有未测量维度: %+v", top.Purity.Unmeasured)
	}
	for _, item := range top.Purity.Breakdown {
		if !item.Measured {
			t.Fatalf("六维实测时拆解各行都应已测量: %+v", item)
		}
		if item.Key != "proxy-vpn" && item.Deducted != 0 {
			t.Fatalf("外部源 miss 不产生扣分: %+v", item)
		}
		if item.Key == "proxy-vpn" && item.Deducted != 0 {
			t.Fatalf("基础纯度实测未命中不应扣分: %+v", item)
		}
	}
}

func TestThresholdsEndpointPersistsAndBlocksBadValues(t *testing.T) {
	fixture := newM4Fixture(t)
	recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/settings/thresholds",
		`{"aiMinAvailable":2,"aiTotal":3,"maxLatencyMs":150,"minPurity":80,"minSpeedMbps":5}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("合法门槛应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	saved, err := fixture.store.GetThresholds(context.Background())
	if err != nil || saved.MaxLatencyMS != 150 || saved.MinPurity != 80 {
		t.Fatalf("门槛没有落库: %+v (%v)", saved, err)
	}
	metaRecorder := doRequest(fixture.server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	meta := decodeBody[struct {
		Thresholds struct {
			MaxLatencyMS int `json:"maxLatencyMs"`
		} `json:"thresholds"`
	}](t, metaRecorder)
	if meta.Thresholds.MaxLatencyMS != 150 {
		t.Fatalf("meta 必须反映保存后的门槛，实际 %d", meta.Thresholds.MaxLatencyMS)
	}

	bad := jsonRequest(fixture.server, http.MethodPut, "/api/v1/settings/thresholds",
		`{"aiMinAvailable":5,"aiTotal":3,"maxLatencyMs":150,"minPurity":80,"minSpeedMbps":5}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("越界门槛必须 400，实际 %d", bad.Code)
	}
}

func TestExportDefaultsToPlaceholderAndRequiresConfirmForRealCredentials(t *testing.T) {
	fixture := newM4Fixture(t)
	draft := `{"draft":{"template":"minimal","nodeIds":["` + fixture.nodes[0].ID + `","` + fixture.nodes[1].ID + `"],"mixedPort":7890,"sortByScore":true}}`

	// 预览：默认占位凭据，不写真实密码。
	preview := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports/preview", draft)
	if preview.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", preview.Code, preview.Body.String())
	}
	content := decodeBody[struct {
		Content string `json:"content"`
	}](t, preview).Content
	if strings.Contains(content, "pass-1") || strings.Contains(content, "pass-2") {
		t.Fatalf("预览默认不能出现真实凭据:\n%s", content)
	}
	if !strings.Contains(content, "<YOUR_PASSWORD>") {
		t.Fatalf("预览应写占位凭据:\n%s", content)
	}

	// 未确认就写真实凭据 → 400，一个文件都不能落盘。
	realDraft := `{"draft":{"template":"minimal","placeholder":false,"nodeIds":["` + fixture.nodes[0].ID + `"],"mixedPort":7890}}`
	rejected := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports", realDraft)
	if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body.String(), "CONFIRM_REQUIRED") {
		t.Fatalf("真实凭据必须显式确认，实际 %d：%s", rejected.Code, rejected.Body.String())
	}

	// 默认口径生成 → 201，文件 0600，历史里有一条记录。
	created := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("生成配置应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	payload := decodeBody[struct {
		FileName string `json:"fileName"`
		Path     string `json:"path"`
		Record   struct {
			ID             string `json:"id"`
			CredentialMode string `json:"credentialMode"`
			NodeCount      int    `json:"nodeCount"`
		} `json:"record"`
	}](t, created)
	if payload.Record.CredentialMode != "placeholder" || payload.Record.NodeCount != 2 {
		t.Fatalf("导出记录口径不对: %+v", payload.Record)
	}
	// 验证导出文件私有性（平台无关）。
	if _, _, err := export.VerifyModes(payload.Path); err != nil {
		t.Fatalf("导出文件私有性验证失败: %v", err)
	}
	if !strings.HasPrefix(payload.Path, fixture.exportsDir) {
		t.Fatalf("导出文件应在 exports 目录: %s", payload.Path)
	}

	history := doRequest(fixture.server, http.MethodGet, "/api/v1/exports", "127.0.0.1:8787", testToken)
	list := decodeBody[struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}](t, history)
	if len(list.Items) != 1 || list.Items[0].ID != payload.Record.ID {
		t.Fatalf("导出历史应有一条记录: %+v", list.Items)
	}

	// 按记录重建：内容仍然不含真实凭据。
	detail := doRequest(fixture.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if detail.Code != http.StatusOK {
		t.Fatalf("读取导出记录失败: %d", detail.Code)
	}
	rebuilt := decodeBody[struct {
		Content string `json:"content"`
	}](t, detail).Content
	if strings.Contains(rebuilt, "pass-1") {
		t.Fatal("按记录重建时也必须沿用当时的占位口径")
	}
}

// proxyNames 从生成的 YAML 里读出 proxies 段的最终名称（含解引号），供名称碰撞断言。
func proxyNames(t *testing.T, content string) []string {
	t.Helper()
	var names []string
	inProxies := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case line == "proxies:":
			inProxies = true
		case line == "proxy-groups:" || line == "rules:":
			inProxies = false
		case inProxies && strings.HasPrefix(trimmed, "- name:"):
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:"))
			if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
				if unquoted, err := strconv.Unquote(raw); err == nil {
					raw = unquoted
				}
			}
			names = append(names, raw)
		}
	}
	return names
}

// 回归（v3 审查：名称碰撞）：导出链路的最终节点名称必须全局唯一。
// 旧实现只按 base 计数，["香港","香港","香港 #2"] 会产出两个「香港 #2」。
func TestExportResolvesCollidingNodeNamesAcrossPreviewCreateAndHistory(t *testing.T) {
	fixture := newM4Fixture(t)
	ctx := context.Background()
	sub, err := fixture.store.CreateSubscription(ctx, store.Subscription{Name: "碰撞订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := fixture.store.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "香港", Protocol: "ss", Host: "127.0.0.1", Port: 8801, Credential: "aes-256-gcm:collide-1", Fingerprint: "fp-c1"},
		{Name: "香港", Protocol: "ss", Host: "127.0.0.1", Port: 8802, Credential: "aes-256-gcm:collide-2", Fingerprint: "fp-c2"},
		{Name: "香港 #2", Protocol: "ss", Host: "127.0.0.1", Port: 8803, Credential: "aes-256-gcm:collide-3", Fingerprint: "fp-c3"},
	}); err != nil {
		t.Fatalf("写入碰撞节点失败: %v", err)
	}
	all, err := fixture.store.ListNodes(ctx, store.NodeFilter{Limit: 50})
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	// 按端口取固定顺序，避免同纳秒 created_at 造成的排序抖动影响名称序列断言。
	byPort := map[int]string{}
	for _, node := range all {
		if node.Port >= 8801 && node.Port <= 8803 {
			byPort[node.Port] = node.ID
		}
	}
	var ids []string
	for port := 8801; port <= 8803; port++ {
		id, ok := byPort[port]
		if !ok {
			t.Fatalf("缺少端口 %d 的碰撞节点", port)
		}
		ids = append(ids, id)
	}

	draft := `{"draft":{"template":"proxies","nodeIds":["` + ids[0] + `","` + ids[1] + `","` + ids[2] + `"],"mixedPort":7890,"sortByScore":false}}`

	// 预览
	preview := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports/preview", draft)
	if preview.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", preview.Code, preview.Body.String())
	}
	previewContent := decodeBody[struct {
		Content string `json:"content"`
	}](t, preview).Content
	names := proxyNames(t, previewContent)
	if len(names) != 3 {
		t.Fatalf("预览应有 3 个节点，实际 %v\n%s", names, previewContent)
	}
	if names[0] != "香港" || names[1] != "香港 #2" || names[2] != "香港 #3" {
		t.Fatalf("预览最终名称不合预期：%v\n%s", names, previewContent)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Fatalf("预览里出现重复名称「%s」：%v", name, names)
		}
		seen[name] = true
	}
	if strings.Contains(previewContent, "collide-") {
		t.Fatal("预览默认不得出现真实凭据")
	}

	// 生成并落盘
	created := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("生成应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	payload := decodeBody[struct {
		Content string `json:"content"`
		Record  struct {
			ID string `json:"id"`
		} `json:"record"`
	}](t, created)
	if got := proxyNames(t, payload.Content); strings.Join(got, "|") != "香港|香港 #2|香港 #3" {
		t.Fatalf("生成结果名称不合预期：%v", got)
	}

	// 按记录重建（历史）同样必须唯一且一致
	detail := doRequest(fixture.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if detail.Code != http.StatusOK {
		t.Fatalf("读取导出记录失败: %d", detail.Code)
	}
	rebuilt := decodeBody[struct {
		Content string `json:"content"`
	}](t, detail).Content
	if got := proxyNames(t, rebuilt); strings.Join(got, "|") != "香港|香港 #2|香港 #3" {
		t.Fatalf("历史重建名称不合预期：%v", got)
	}
	if built := payload.Content; rebuilt != built {
		t.Fatalf("历史重建应与原文件逐字一致")
	}
}

func TestDistributionServesDraftAndLogsPulls(t *testing.T) {
	fixture := newM4Fixture(t)

	// 没有草稿就启动 → 409，不假装能拉取。
	empty := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/start", `{"port":0}`)
	if empty.Code != http.StatusConflict {
		t.Fatalf("没有草稿应 409，实际 %d：%s", empty.Code, empty.Body.String())
	}

	draft := `{"template":"minimal","nodeIds":["` + fixture.nodes[0].ID + `"]}`
	if recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/exports/draft", draft); recorder.Code != http.StatusOK {
		t.Fatalf("保存草稿失败: %d %s", recorder.Code, recorder.Body.String())
	}
	started := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/start", `{"port":0}`)
	if started.Code != http.StatusOK {
		t.Fatalf("启动分发失败: %d %s", started.Code, started.Body.String())
	}
	status := decodeBody[struct {
		Running bool   `json:"running"`
		URL     string `json:"url"`
		Token   string `json:"token"`
	}](t, started)
	if !status.Running || !strings.HasPrefix(status.URL, "http://127.0.0.1:") {
		t.Fatalf("分发地址不对: %+v", status)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(status.URL)
	if err != nil {
		t.Fatalf("客户端拉取失败: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("合法令牌应 200，实际 %d", response.StatusCode)
	}
	if !strings.Contains(string(body), "proxies:") || strings.Contains(string(body), "pass-1") {
		t.Fatalf("拉取内容应是占位凭据的配置:\n%s", body)
	}

	// 错误令牌 → 401。
	badResp, err := client.Get(strings.Replace(status.URL, status.Token, "wrong-token", 1))
	if err != nil {
		t.Fatalf("错误令牌请求失败: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，实际 %d", badResp.StatusCode)
	}

	// 重置令牌：旧地址立即失效，新地址可用。
	reset := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/token/reset", `{}`)
	if reset.Code != http.StatusOK {
		t.Fatalf("重置令牌失败: %d %s", reset.Code, reset.Body.String())
	}
	oldResp, err := client.Get(status.URL)
	if err != nil {
		t.Fatalf("旧地址请求失败: %v", err)
	}
	_ = oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("重置后旧地址必须 401，实际 %d", oldResp.StatusCode)
	}

	// 拉取记录：成功 1 条 + 失败 2 条（错误令牌、旧地址）。
	pulls := doRequest(fixture.server, http.MethodGet, "/api/v1/distribution/pulls", "127.0.0.1:8787", testToken)
	records := decodeBody[struct {
		Items []struct {
			Status int    `json:"status"`
			Note   string `json:"note"`
		} `json:"items"`
	}](t, pulls)
	if len(records.Items) != 3 {
		t.Fatalf("三次拉取都应记录，实际 %d: %+v", len(records.Items), records.Items)
	}
	statuses := map[int]int{}
	for _, item := range records.Items {
		statuses[item.Status]++
	}
	if statuses[http.StatusOK] != 1 || statuses[http.StatusUnauthorized] != 2 {
		t.Fatalf("拉取状态统计不对: %+v", statuses)
	}
}

// skewedExecutor 让指定节点的检查结果明显更差，制造「自定义顺序」与
// 「按综合分排序」结果相反的真实场景（不是 mock，走的是真的 Runner/推荐）。
type skewedExecutor struct{ slowName string }

func (e skewedExecutor) Run(_ context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	result := check.NodeResult{
		NodeID: node.ID, NodeName: node.Name, Protocol: node.Protocol,
		Status: "ok",
		ExitIP: &check.Evidence{Status: "ok", IP: "203.0.113.5"},
		// Google 延迟只认 204 探针，缺了它节点直接不入候选（Gemini 不顶替），
		// 所以这里必须显式给出 204 证据。
		Google: &check.Evidence{Status: "ok", LatencyMS: 120},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 200},
			"claude":  {Status: "ok", LatencyMS: 180},
			"gemini":  {Status: "ok", LatencyMS: 120},
		},
		Purity:      &check.Evidence{Status: "ok", Detail: "两个接口出口一致且无代理头泄漏"},
		PurityFacts: completePurityFacts(),
		TorExit:     &check.TorVerdict{Status: check.TorMiss},
		Speed:       &check.Evidence{Status: "ok", Mbps: 10},
	}
	if node.Name == e.slowName {
		result.AI = map[string]*check.Evidence{
			"chatgpt": {Status: "blocked"},
			"claude":  {Status: "blocked"},
			"gemini":  {Status: "blocked"},
		}
		result.Speed = nil
		// 慢节点仍是有效候选，只是 204 延迟明显更差。
		result.Google = &check.Evidence{Status: "ok", LatencyMS: 900}
	}
	return result
}

// 回归（review revise ①）：自定义端口 / 自定义顺序的导出，从历史查看时
// 必须与当时落盘的内容逐字一致；记录本身也要能说明当时用了什么口径。
func TestExportHistoryKeepsCustomPortAndOrder(t *testing.T) {
	f := newM4Fixture(t)
	f.runner = check.NewRunner(skewedExecutor{slowName: f.nodes[0].Name})
	f.server.runs = f.runner
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = f.runner.Shutdown(ctx)
	})
	f.runCheck(t)

	// 低分节点在前：自定义顺序与「按综合分排序」恰好相反。
	draft := `{"draft":{"template":"minimal","placeholder":true,"nodeIds":["` +
		f.nodes[0].ID + `","` + f.nodes[1].ID + `"],"mixedPort":17890,"sortByScore":false}}`
	created := jsonRequest(f.server, http.MethodPost, "/api/v1/exports", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("自定义导出应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var payload struct {
		Content string `json:"content"`
		Record  struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析创建响应失败: %v", err)
	}
	if !strings.Contains(payload.Content, "mixed-port: 17890") {
		t.Fatalf("原导出必须使用自定义端口 17890:\n%s", payload.Content)
	}
	lowFirst := strings.Index(payload.Content, "  - name: "+f.nodes[0].Name)
	highLater := strings.Index(payload.Content, "  - name: "+f.nodes[1].Name)
	if lowFirst < 0 || highLater < 0 || lowFirst > highLater {
		t.Fatalf("原导出应保持自定义顺序:\n%s", payload.Content)
	}

	// 历史必须记下当时的口径，否则界面无法解释这条导出用了什么参数。
	history := doRequest(f.server, http.MethodGet, "/api/v1/exports", "127.0.0.1:8787", testToken)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(history.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析导出历史失败: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("导出历史应只有一条，实际 %d", len(list.Items))
	}
	record := list.Items[0]
	if port, ok := record["mixedPort"]; !ok || port != float64(17890) {
		t.Errorf("导出记录必须持久化 mixedPort=17890，实际 %v", record["mixedPort"])
	}
	if sorted, ok := record["sortByScore"]; !ok || sorted != false {
		t.Errorf("导出记录必须持久化 sortByScore=false，实际 %v", record["sortByScore"])
	}

	// 按记录重建：内容必须与当时落盘的逐字一致。
	detail := doRequest(f.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if detail.Code != http.StatusOK {
		t.Fatalf("读取导出记录失败: %d %s", detail.Code, detail.Body.String())
	}
	rebuilt := decodeBody[struct {
		Content string `json:"content"`
	}](t, detail).Content
	if rebuilt != payload.Content {
		t.Errorf("历史重建与原导出不一致（端口/顺序/时间被改写）：\n--- 原 ---\n%s\n--- 重建 ---\n%s", payload.Content, rebuilt)
	}
}

// reopenM4Fixture 模拟引擎重启：关掉当前数据库与检查队列，用同一个数据目录
// 重新打开一个全新的 Server。新 Runner 里没有任何检查结果——历史重建若还
// 依赖「最近一次推荐」，这里会立刻暴露。
func reopenM4Fixture(t *testing.T, previous *m4Fixture) *m4Fixture {
	t.Helper()
	ctx := context.Background()
	dbPath := previous.store.Path()
	if err := previous.store.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重新打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	runner := check.NewRunner(okExecutor{latencyMS: 120})
	server := newTestServer(t, func(options *Options) {
		options.Store = s
		options.Runs = runner
		options.ExportsDir = previous.exportsDir
		options.Distribution = distribute.New("test-token")
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := s.NodeRefs(ctx, ids)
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
	server.distribution.SetRecord(func(pull distribute.Pull) {
		_ = s.AddPullRecord(context.Background(), store.PullRecord{
			At: pull.At, Client: pull.Client, IP: pull.IP,
			Template: pull.Template, Status: pull.Status, Note: pull.Note,
		})
	})
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.distribution.Stop(c)
		_ = runner.Shutdown(c)
	})
	nodes, err := s.ListNodes(ctx, store.NodeFilter{Limit: 10})
	if err != nil {
		t.Fatalf("重启后读取节点失败: %v", err)
	}
	return &m4Fixture{server: server, store: s, runner: runner, nodes: nodes, exportsDir: previous.exportsDir}
}

// 回归：重启后（新 Server、空 Runner）历史内容仍与当时落盘的逐字一致；
// 重启后再跑一次分数反转的检查，也不允许改写历史。
func TestExportHistoryReconstructionSurvivesRestart(t *testing.T) {
	f := newM4Fixture(t)
	f.runner = check.NewRunner(skewedExecutor{slowName: f.nodes[0].Name})
	f.server.runs = f.runner
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = f.runner.Shutdown(ctx)
	})
	f.runCheck(t)

	// 自定义端口 + 按综合分排序：生成时顺序真的被重排过。
	draft := `{"draft":{"template":"minimal","placeholder":true,"nodeIds":["` +
		f.nodes[0].ID + `","` + f.nodes[1].ID + `"],"mixedPort":17890,"sortByScore":true}}`
	created := jsonRequest(f.server, http.MethodPost, "/api/v1/exports", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("自定义导出应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var payload struct {
		Content string `json:"content"`
		Record  struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析创建响应失败: %v", err)
	}
	if !strings.Contains(payload.Content, "mixed-port: 17890") {
		t.Fatalf("原导出应使用自定义端口:\n%s", payload.Content)
	}
	high := strings.Index(payload.Content, "  - name: "+f.nodes[1].Name)
	low := strings.Index(payload.Content, "  - name: "+f.nodes[0].Name)
	if high < 0 || low < 0 || high > low {
		t.Fatalf("按综合分排序时高分节点应在前:\n%s", payload.Content)
	}

	inProcess := doRequest(f.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if inProcess.Code != http.StatusOK {
		t.Fatalf("同进程读取历史失败: %d", inProcess.Code)
	}
	if got := decodeBody[struct {
		Content string `json:"content"`
	}](t, inProcess).Content; got != payload.Content {
		t.Fatalf("同进程历史重建已漂移:\n--- 原 ---\n%s\n--- 重建 ---\n%s", payload.Content, got)
	}

	// 重启：数据库关掉再开，Server / Runner 全部换成新的。
	restarted := reopenM4Fixture(t, f)
	afterRestart := doRequest(restarted.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if afterRestart.Code != http.StatusOK {
		t.Fatalf("重启后读取历史失败: %d %s", afterRestart.Code, afterRestart.Body.String())
	}
	var detail struct {
		Content string `json:"content"`
		Record  struct {
			MixedPort       int      `json:"mixedPort"`
			SortByScore     bool     `json:"sortByScore"`
			ResolvedNodeIDs []string `json:"resolvedNodeIds"`
		} `json:"record"`
	}
	if err := json.Unmarshal(afterRestart.Body.Bytes(), &detail); err != nil {
		t.Fatalf("解析重启后历史失败: %v", err)
	}
	if detail.Content != payload.Content {
		t.Errorf("重启后历史重建漂移:\n--- 原 ---\n%s\n--- 重建 ---\n%s", payload.Content, detail.Content)
	}
	if detail.Record.MixedPort != 17890 || !detail.Record.SortByScore || len(detail.Record.ResolvedNodeIDs) != 2 {
		t.Errorf("重启后记录里的当时口径应仍在: %+v", detail.Record)
	}

	// 重启后跑一次分数反转的检查：历史不依赖「最近一次推荐」，不能被改写。
	restarted.runner = check.NewRunner(skewedExecutor{slowName: restarted.nodes[1].Name})
	restarted.server.runs = restarted.runner
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = restarted.runner.Shutdown(ctx)
	})
	restarted.runCheck(t)
	afterNewRun := doRequest(restarted.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if got := decodeBody[struct {
		Content string `json:"content"`
	}](t, afterNewRun).Content; got != payload.Content {
		t.Errorf("新检查结果不应改写已有导出历史:\n--- 原 ---\n%s\n--- 重建 ---\n%s", payload.Content, got)
	}
}

// 表23（Qoder v4 第3项）：关闭「按综合分排序」时 proxies 顺序=节点管理顺序，
// 而不是勾选顺序；并且这条记录之后按历史重建时必须逐字回放（不能被
// 「节点管理顺序」再排一次——那正是本轮修掉的真实回退）。
func TestExportOrderFollowsCatalogWhenScoreSortDisabled(t *testing.T) {
	f := newM4Fixture(t)
	f.runCheck(t)
	catalogFirst, catalogSecond := f.nodes[0], f.nodes[1]
	// 传入顺序与节点管理顺序相反：如果实现按传入顺序，会得到 catalogSecond 在前。
	draft := `{"draft":{"template":"minimal","placeholder":true,"nodeIds":["` +
		catalogSecond.ID + `","` + catalogFirst.ID + `"],"mixedPort":17891,"sortByScore":false}}`
	created := jsonRequest(f.server, http.MethodPost, "/api/v1/exports", draft)
	if created.Code != http.StatusCreated {
		t.Fatalf("导出应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var payload struct {
		Content string `json:"content"`
		Record  struct {
			ID              string   `json:"id"`
			SortByScore     bool     `json:"sortByScore"`
			ResolvedNodeIDs []string `json:"resolvedNodeIds"`
		} `json:"record"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析创建响应失败: %v", err)
	}
	if payload.Record.SortByScore {
		t.Fatalf("记录里应保留「关闭评分排序」的口径: %+v", payload.Record)
	}
	first := strings.Index(payload.Content, "  - name: "+catalogFirst.Name)
	second := strings.Index(payload.Content, "  - name: "+catalogSecond.Name)
	if first < 0 || second < 0 {
		t.Fatalf("导出内容缺少节点:\n%s", payload.Content)
	}
	if first > second {
		t.Fatalf("关闭评分排序时 proxies 必须按节点管理顺序（%s 在前），实际相反:\n%s",
			catalogFirst.Name, payload.Content)
	}
	if len(payload.Record.ResolvedNodeIDs) != 2 || payload.Record.ResolvedNodeIDs[0] != catalogFirst.ID {
		t.Fatalf("落库的 resolvedNodeIds 必须记录实际写入顺序: %+v", payload.Record.ResolvedNodeIDs)
	}

	// 历史重建：必须逐字一致（这里就是旧实现失败的断言）。
	rebuilt := doRequest(f.server, http.MethodGet, "/api/v1/exports/"+payload.Record.ID, "127.0.0.1:8787", testToken)
	if rebuilt.Code != http.StatusOK {
		t.Fatalf("读取历史失败: %d %s", rebuilt.Code, rebuilt.Body.String())
	}
	if got := decodeBody[struct {
		Content string `json:"content"`
	}](t, rebuilt).Content; got != payload.Content {
		t.Fatalf("关闭评分排序的记录重建漂移（顺序被二次重排）:\n--- 原 ---\n%s\n--- 重建 ---\n%s",
			payload.Content, got)
	}

	// 预览也走同一口径：不能只在落盘时按节点管理顺序，预览却是勾选顺序。
	preview := jsonRequest(f.server, http.MethodPost, "/api/v1/exports/preview", draft)
	if preview.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", preview.Code, preview.Body.String())
	}
	if got := decodeBody[struct {
		Content string `json:"content"`
	}](t, preview).Content; got != payload.Content {
		t.Fatalf("预览与生成必须同口径:\n--- 生成 ---\n%s\n--- 预览 ---\n%s", payload.Content, got)
	}

	// 记录里的实际顺序与「节点管理顺序」不同（例如导出后节点被改名/新增，
	// 列表顺序变了）。历史重建必须按记录逐字回放，不能被节点管理顺序重排。
	legacyOrder := []string{catalogSecond.ID, catalogFirst.ID}
	record, err := f.store.CreateExportRecord(context.Background(), store.ExportRecord{
		Template:        "minimal",
		NodeCount:       len(legacyOrder),
		CredentialMode:  "placeholder",
		FileName:        "ipcheck-20260101-0000.yaml",
		NodeIDs:         legacyOrder,
		MixedPort:       17891,
		SortByScore:     false,
		ResolvedNodeIDs: legacyOrder,
	})
	if err != nil {
		t.Fatalf("写入历史记录失败: %v", err)
	}
	snapshot := doRequest(f.server, http.MethodGet, "/api/v1/exports/"+record.ID, "127.0.0.1:8787", testToken)
	if snapshot.Code != http.StatusOK {
		t.Fatalf("读取历史记录失败: %d %s", snapshot.Code, snapshot.Body.String())
	}
	snapshotText := decodeBody[struct {
		Content string `json:"content"`
	}](t, snapshot).Content
	snapshotFirst := strings.Index(snapshotText, "  - name: "+catalogSecond.Name)
	snapshotSecond := strings.Index(snapshotText, "  - name: "+catalogFirst.Name)
	if snapshotFirst < 0 || snapshotSecond < 0 || snapshotFirst > snapshotSecond {
		t.Fatalf("历史重建必须保持记录里的顺序（%s 在前），实际:\n%s", catalogSecond.Name, snapshotText)
	}
}

// 审查 rework2 ③：「仅下载预览」也必须走 export.WriteFile 的可信落盘路径——
// 真实凭据必须确认、文件 0600 / 目录 0700 可核验，且不写入导出历史。
func TestSaveExportEnforcesConfirmationPermissionsAndNoHistory(t *testing.T) {
	f := newM4Fixture(t)
	nodeID := f.nodes[0].ID

	rejected := jsonRequest(f.server, http.MethodPost, "/api/v1/exports/save",
		`{"draft":{"template":"minimal","placeholder":false,"nodeIds":["`+nodeID+`"],"mixedPort":7890}}`)
	if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body.String(), "CONFIRM_REQUIRED") {
		t.Fatalf("真实凭据未确认必须 400 CONFIRM_REQUIRED，实际 %d：%s", rejected.Code, rejected.Body.String())
	}

	saved := jsonRequest(f.server, http.MethodPost, "/api/v1/exports/save",
		`{"draft":{"template":"minimal","nodeIds":["`+nodeID+`"],"mixedPort":7890}}`)
	if saved.Code != http.StatusCreated {
		t.Fatalf("占位保存应 201，实际 %d：%s", saved.Code, saved.Body.String())
	}
	var payload struct {
		Path     string `json:"path"`
		FileMode string `json:"fileMode"`
		DirMode  string `json:"dirMode"`
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析保存响应失败: %v", err)
	}
	// 访问控制验证：通过平台无关的 export.VerifyModes 核验，
	// 而不是在测试层硬编码 Mode().Perm()（Windows 上总是 0777，不能反映 ACL）。
	fileMode, dirMode, err := export.VerifyModes(payload.Path)
	if err != nil {
		t.Errorf("导出文件/目录私有性验证失败: %v", err)
	}
	if fileMode == "" || dirMode == "" {
		t.Errorf("响应回传的权限标签不能为空，实际 file=%s dir=%s", payload.FileMode, payload.DirMode)
	}
	// 响应中的 fileMode/dirMode 应匹配实际核验结果：
	// POSIX: "0600"/"0700"；Windows: "owner-only"/"owner-only"。
	if payload.FileMode != fileMode || payload.DirMode != dirMode {
		t.Errorf("响应权限标签应与核验结果一致：响应 file=%s dir=%s，核验 file=%s dir=%s",
			payload.FileMode, payload.DirMode, fileMode, dirMode)
	}

	history := doRequest(f.server, http.MethodGet, "/api/v1/exports", "127.0.0.1:8787", testToken)
	list := decodeBody[struct {
		Total int `json:"total"`
	}](t, history)
	if list.Total != 0 {
		t.Errorf("仅下载预览不应写入导出历史，实际 %d 条", list.Total)
	}

	// 显式确认后允许写真实凭据，且落盘权限仍被强制为 0600。
	confirmed := jsonRequest(f.server, http.MethodPost, "/api/v1/exports/save",
		`{"draft":{"template":"minimal","placeholder":false,"nodeIds":["`+nodeID+`"],"mixedPort":7890},"confirmRealCredentials":true}`)
	if confirmed.Code != http.StatusCreated {
		t.Fatalf("确认后应允许保存真实凭据，实际 %d：%s", confirmed.Code, confirmed.Body.String())
	}
	var realPayload struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(confirmed.Body.Bytes(), &realPayload); err != nil {
		t.Fatalf("解析确认保存响应失败: %v", err)
	}
	// 夹具两个节点的 created_at 可能落在同一纳秒，ListNodes 次级按名称排序，
	// nodes[0] 不一定是 pass-1 那个节点；这里断言「写的是真实凭据且不是占位」，
	// 避免把节点顺序的偶发差异误判成安全回归失败（60 次复跑曾出现 2 次）。
	if strings.Contains(realPayload.Content, "<YOUR_PASSWORD>") ||
		(!strings.Contains(realPayload.Content, "pass-1") && !strings.Contains(realPayload.Content, "pass-2")) {
		t.Error("确认后应写入真实凭据，且不得仍是占位")
	}
	// 真实凭据文件也必须仅当前用户可读（平台无关验证）。
	_, _, err = export.VerifyModes(realPayload.Path)
	if err != nil {
		t.Errorf("真实凭据文件私有性验证失败: %v", err)
	}
}

// ---- M4 安全门：分发真实凭据的显式授权（v3 审查 22bdf727...） ----
//
// 审查指出的漏洞：PUT /exports/draft 可直接保存 placeholder=false，
// 启动分发后每次拉取都调用 buildExport 输出真实凭据，前后端都没有确认。
// 下面这组回归只走真实 HTTP API 与真实本机监听端口，不用 mock 替换生成函数。

const testDistributionScope = "distribution.real-credentials"

func realCredentialsDraft(fixture *m4Fixture) exportDraft {
	return exportDraft{
		Template:    "minimal",
		Placeholder: boolPtr(false),
		NodeIDs:     []string{fixture.nodes[0].ID, fixture.nodes[1].ID},
		MixedPort:   7890,
		SortByScore: false,
	}.normalized()
}

func putDraft(t *testing.T, fixture *m4Fixture, draft exportDraft) {
	t.Helper()
	payload, err := json.Marshal(draft)
	if err != nil {
		t.Fatalf("序列化草稿失败: %v", err)
	}
	if recorder := jsonRequest(fixture.server, http.MethodPut, "/api/v1/exports/draft", string(payload)); recorder.Code != http.StatusOK {
		t.Fatalf("保存草稿失败: %d %s", recorder.Code, recorder.Body.String())
	}
}

func startDistribution(t *testing.T, fixture *m4Fixture, body string) string {
	t.Helper()
	if body == "" {
		body = `{"port":0}`
	}
	recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/start", body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("启动分发失败: %d %s", recorder.Code, recorder.Body.String())
	}
	status := decodeBody[distribute.Status](t, recorder)
	if status.URL == "" {
		t.Fatalf("分发订阅地址为空: %+v", status)
	}
	return status.URL
}

func pullDistribution(t *testing.T, url string) string {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		t.Fatalf("拉取订阅失败: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("合法令牌拉取应 200，实际 %d", response.StatusCode)
	}
	return string(body)
}

func authorizeDistributionBody(draft exportDraft, scope string, confirm bool) string {
	payload, _ := json.Marshal(map[string]any{
		"draft": draft, "scope": scope, "confirmRealCredentials": confirm,
	})
	return string(payload)
}

func expectError(t *testing.T, recorder *httptest.ResponseRecorder, code int, errorCode string) {
	t.Helper()
	if recorder.Code != code || !strings.Contains(recorder.Body.String(), errorCode) {
		t.Fatalf("应被拒绝（%d / %s），实际 %d %s", code, errorCode, recorder.Code, recorder.Body.String())
	}
}

func expectPlaceholder(t *testing.T, body, scenario string) {
	t.Helper()
	if strings.Contains(body, "pass-1") || !strings.Contains(body, "<YOUR_PASSWORD>") {
		t.Fatalf("%s：拉取仍输出真实凭据（或没有回落占位）", scenario)
	}
}

func expectReal(t *testing.T, body, scenario string) {
	t.Helper()
	if !strings.Contains(body, "pass-1") || strings.Contains(body, "<YOUR_PASSWORD>") {
		t.Fatalf("%s：已授权但拉取没有输出真实凭据", scenario)
	}
}

// 覆盖启动、每次拉取、拒绝、确认、运行中草稿变化、撤销、令牌重置、停止/重启。
func TestDistributionRequiresBoundAuthorizationForRealCredentials(t *testing.T) {
	fixture := newM4Fixture(t)
	draft := realCredentialsDraft(fixture)
	putDraft(t, fixture, draft)
	// ① 启动：直接 API 往 start 里塞确认字段不能代替授权（严格解码直接拒绝）。
	expectError(t, jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/start",
		`{"port":0,"confirmRealCredentials":true}`), http.StatusBadRequest, "INVALID_BODY")
	url := startDistribution(t, fixture, "")
	// 草稿已保存为 placeholder=false，但没有任何授权 → 任何拉取都不得输出真实凭据。
	expectPlaceholder(t, pullDistribution(t, url), "未授权启动")

	status := decodeBody[struct {
		Authorization struct {
			RealCredentialsAuthorized bool   `json:"realCredentialsAuthorized"`
			Reason                    string `json:"reason"`
		} `json:"authorization"`
	}](t, jsonRequest(fixture.server, http.MethodGet, "/api/v1/distribution", ""))
	if status.Authorization.RealCredentialsAuthorized {
		t.Fatal("状态里不得声称已授权")
	}

	// ② 拒绝：未确认 / 范围不对 / 草稿与实际内容不一致。
	expectError(t, jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(draft, testDistributionScope, false)), http.StatusBadRequest, "CONFIRM_REQUIRED")
	expectError(t, jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(draft, "wrong.scope", true)), http.StatusBadRequest, "INVALID_SCOPE")
	mismatched := draft
	mismatched.MixedPort = 17999
	expectError(t, jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(mismatched, testDistributionScope, true)), http.StatusConflict, "DRAFT_MISMATCH")

	// ③ 确认：授权与具体草稿/内容绑定，响应里不得出现真实凭据。
	granted := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(draft, testDistributionScope, true))
	if granted.Code != http.StatusOK {
		t.Fatalf("确认后应授权成功，实际 %d %s", granted.Code, granted.Body.String())
	}
	if strings.Contains(granted.Body.String(), "pass-1") {
		t.Fatal("授权响应里不得出现真实凭据")
	}
	grantView := decodeBody[struct {
		DraftFingerprint string `json:"draftFingerprint"`
		ContentDigest    string `json:"contentDigest"`
	}](t, granted)
	if grantView.DraftFingerprint == "" || grantView.ContentDigest == "" {
		t.Fatalf("授权必须绑定草稿指纹与内容摘要: %+v", grantView)
	}

	// ④ 每次拉取都重新核验；授权有效期内两次拉取都拿真实凭据。
	expectReal(t, pullDistribution(t, url), "第一次已授权拉取")
	expectReal(t, pullDistribution(t, url), "第二次已授权拉取")

	// ⑤ 运行中草稿变化：授权立即失效，回落占位。
	changed := draft
	changed.MixedPort = 17999
	putDraft(t, fixture, changed)
	expectPlaceholder(t, pullDistribution(t, url), "运行中草稿变化")

	// ⑥ 重新授权后输出真实凭据，显式撤销后立即失效。
	if recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(changed, testDistributionScope, true)); recorder.Code != http.StatusOK {
		t.Fatalf("新草稿重新授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	expectReal(t, pullDistribution(t, url), "重新授权后")
	if recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/revoke", `{}`); recorder.Code != http.StatusOK {
		t.Fatalf("撤销授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	expectPlaceholder(t, pullDistribution(t, url), "撤销授权后")

	// ⑦ 令牌重置：授权绑定的分发会话已变，旧授权不能沿用。
	if recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(changed, testDistributionScope, true)); recorder.Code != http.StatusOK {
		t.Fatalf("重新授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	reset := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/token/reset", `{}`)
	if reset.Code != http.StatusOK {
		t.Fatalf("重置令牌失败: %d %s", reset.Code, reset.Body.String())
	}
	newStatus := decodeBody[distribute.Status](t, reset)
	expectPlaceholder(t, pullDistribution(t, newStatus.URL), "令牌重置后")

	// ⑧ 停止再启动：新会话不得沿用上次授权。
	if recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(changed, testDistributionScope, true)); recorder.Code != http.StatusOK {
		t.Fatalf("重新授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/distribution/stop", `{}`); recorder.Code != http.StatusOK {
		t.Fatalf("停止分发失败: %d %s", recorder.Code, recorder.Body.String())
	}
	expectPlaceholder(t, pullDistribution(t, startDistribution(t, fixture, "")), "停止并重启分发后")

	// ⑨ 拉取记录与日志产物不得含真实凭据。
	pulls := decodeBody[struct {
		Items []struct {
			Note string `json:"note"`
		} `json:"items"`
	}](t, jsonRequest(fixture.server, http.MethodGet, "/api/v1/distribution/pulls", ""))
	for _, item := range pulls.Items {
		if strings.Contains(item.Note, "pass-1") {
			t.Fatal("拉取记录的 note 不得含真实凭据")
		}
	}
}

// 引擎重启（新 Server、新分发服务、同一份数据目录）不得沿用内存中的授权。
func TestDistributionGrantDoesNotSurviveEngineRestart(t *testing.T) {
	f := newM4Fixture(t)
	draft := realCredentialsDraft(f)
	putDraft(t, f, draft)
	url := startDistribution(t, f, "")
	if recorder := jsonRequest(f.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(draft, testDistributionScope, true)); recorder.Code != http.StatusOK {
		t.Fatalf("授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	expectReal(t, pullDistribution(t, url), "重启前已授权")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = f.server.distribution.Stop(ctx)
	restarted := reopenM4Fixture(t, f)
	expectPlaceholder(t, pullDistribution(t, startDistribution(t, restarted, "")), "引擎重启后")

	status := decodeBody[struct {
		Authorization struct {
			RealCredentialsAuthorized bool `json:"realCredentialsAuthorized"`
		} `json:"authorization"`
	}](t, jsonRequest(restarted.server, http.MethodGet, "/api/v1/distribution", ""))
	if status.Authorization.RealCredentialsAuthorized {
		t.Fatal("重启后状态不得声称已授权")
	}
}

// 草稿没变、但实际分发内容变了（跑一次检查后按综合分重排节点顺序），
// 内容摘要必须对不上，授权随即失效。
func TestDistributionGrantInvalidatedByContentChangeWithoutDraftChange(t *testing.T) {
	f := newM4Fixture(t)
	draft := realCredentialsDraft(f)
	draft.SortByScore = true
	putDraft(t, f, draft)
	url := startDistribution(t, f, "")
	if recorder := jsonRequest(f.server, http.MethodPost, "/api/v1/distribution/authorize",
		authorizeDistributionBody(draft, testDistributionScope, true)); recorder.Code != http.StatusOK {
		t.Fatalf("授权失败: %d %s", recorder.Code, recorder.Body.String())
	}
	expectReal(t, pullDistribution(t, url), "内容未变化且已授权")

	// 用真实 Runner 跑一次分数反转的检查：草稿字段不变，渲染出的 proxies 顺序会变。
	f.runner = check.NewRunner(skewedExecutor{slowName: f.nodes[0].Name})
	f.server.runs = f.runner
	f.runCheck(t)
	expectPlaceholder(t, pullDistribution(t, url), "内容变化（草稿未变）")

	view := decodeBody[struct {
		Authorization struct {
			Reason string `json:"reason"`
		} `json:"authorization"`
	}](t, jsonRequest(f.server, http.MethodGet, "/api/v1/distribution", ""))
	if view.Authorization.Reason != "分发内容已变化" {
		t.Fatalf("状态应如实说明内容变化导致授权失效，实际 %q", view.Authorization.Reason)
	}
}

// Qoder v2：recommendations?runId 的重启持久化回归——内存 runner 无该任务时，
// 按 id 直查落库载荷重建报告（不受最近 200 条扫描上限影响，老报告不再错误 404）。
func TestRecommendationsRunIdFallsBackToPersistedAfterRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 直接落库一份 done 任务（等价重启前的历史终态），六维实测保证纯净分确定。
	result := check.NodeResult{
		NodeID: "n1", NodeName: "香港-n1", Protocol: "ss", Status: "ok",
		ExitIP: &check.Evidence{Status: "ok", IP: "203.0.113.9"},
		// Google 延迟只来自 204 探针；缺了它节点不该入选（哪怕 Gemini 很快）。
		Google: &check.Evidence{Status: "ok", LatencyMS: 120},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 200},
			"claude":  {Status: "ok", LatencyMS: 180},
			"gemini":  {Status: "ok", LatencyMS: 120},
		},
		Purity:      &check.Evidence{Status: "ok", Detail: "两个接口出口一致且无代理头泄漏"},
		PurityFacts: completePurityFacts(),
		TorExit:     &check.TorVerdict{Status: check.TorMiss},
		Speed:       &check.Evidence{Status: "ok", Mbps: 10},
	}
	job := check.Job{ID: "run-old", Status: check.StatusDone, CreatedAt: time.Now().Add(-time.Hour),
		StartedAt: time.Now().Add(-time.Hour), FinishedAt: time.Now(), Total: 1, Completed: 1,
		Results: []check.NodeResult{result}}
	payload, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := st.SaveCheckRun(ctx, store.CheckRun{ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload}); err != nil {
		t.Fatalf("落库失败: %v", err)
	}

	// 重启语义：全新 runner（内存为空）+ 同一 store。
	runner := check.NewRunner(&okExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "香港-n1", Protocol: "ss"}}, nil
		}
	})

	recorder := doRequest(server, http.MethodGet, "/api/v1/recommendations?runId=run-old", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重启后 runId 报告应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		HasRun bool   `json:"hasRun"`
		RunID  string `json:"runId"`
		Report struct {
			Candidates []struct {
				Purity struct {
					Measured bool   `json:"measured"`
					Limited  bool   `json:"limited"`
					Score    int    `json:"score"`
					Rating   string `json:"rating"`
				} `json:"purity"`
			} `json:"candidates"`
		} `json:"report"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if !response.HasRun || response.RunID != "run-old" || len(response.Report.Candidates) != 1 {
		t.Fatalf("落库回退应重建报告: %+v", response)
	}
	if !response.Report.Candidates[0].Purity.Measured || response.Report.Candidates[0].Purity.Limited {
		t.Fatalf("六维实测的纯净分应为确定结论: %+v", response.Report.Candidates[0].Purity)
	}
}

// Qoder v3：最新推荐在重启后（内存为空）回退落库最近 done 任务——
// 候选全集/导出页在重启后不空，且 hasRun=true + runId 指向落库任务。
func TestRecommendationsLatestFallsBackToPersistedAfterRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	result := check.NodeResult{
		NodeID: "n1", NodeName: "香港-n1", Protocol: "ss", Status: "ok",
		ExitIP: &check.Evidence{Status: "ok", IP: "203.0.113.9"},
		Google: &check.Evidence{Status: "ok", LatencyMS: 120},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 200},
			"claude":  {Status: "ok", LatencyMS: 180},
			"gemini":  {Status: "ok", LatencyMS: 120},
		},
		Purity:      &check.Evidence{Status: "ok", Detail: "两个接口出口一致且无代理头泄漏"},
		PurityFacts: completePurityFacts(),
		TorExit:     &check.TorVerdict{Status: check.TorMiss},
		Speed:       &check.Evidence{Status: "ok", Mbps: 10},
	}
	job := check.Job{ID: "run-persisted", Status: check.StatusDone, CreatedAt: time.Now().Add(-time.Hour),
		FinishedAt: time.Now(), Total: 1, Completed: 1, Results: []check.NodeResult{result}}
	payload, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := st.SaveCheckRun(ctx, store.CheckRun{ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload}); err != nil {
		t.Fatalf("落库失败: %v", err)
	}
	runner := check.NewRunner(&okExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "香港-n1", Protocol: "ss"}}, nil
		}
	})
	recorder := doRequest(server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d", recorder.Code)
	}
	var response struct {
		HasRun bool   `json:"hasRun"`
		RunID  string `json:"runId"`
		Report struct {
			Candidates []json.RawMessage `json:"candidates"`
		} `json:"report"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if !response.HasRun || response.RunID != "run-persisted" || len(response.Report.Candidates) != 1 {
		t.Fatalf("最新推荐应回退落库 done 任务: hasRun=%v runId=%s candidates=%d",
			response.HasRun, response.RunID, len(response.Report.Candidates))
	}
}
