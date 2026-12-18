package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

const (
	subscriptionSecret = "sub-token-9f3c"
	nodeSecret         = "aes-256-gcm:pass-7d1"
)

func openBackupStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedStore(t *testing.T, st *store.Store) store.Subscription {
	t.Helper()
	ctx := context.Background()
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "机场订阅", Kind: "url", Enabled: true,
		URL: "https://example.com/sub?token=" + subscriptionSecret,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "香港-01", Protocol: "ss", Host: "127.0.0.1", Port: 8388, Credential: nodeSecret, Fingerprint: "fp-1"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	if _, err := st.CreateExportRecord(ctx, store.ExportRecord{
		Template: "clash", NodeCount: 1, CredentialMode: "real", FileName: "ipcheck.yaml",
		MixedPort: 7890, SortByScore: true, NodeIDs: []string{"node-1"},
	}); err != nil {
		t.Fatalf("写入导出记录失败: %v", err)
	}
	return sub
}

func testNext(expr string, after time.Time) (time.Time, error) {
	spec, err := cron.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	return spec.Next(after, time.UTC)
}

// 本任务最关键的一条：备份默认排除导出正文与任何凭据，
// 而且排除必须靠「结构里根本没有这个字段」，不是靠事后过滤。
func TestBuildExcludesCredentialsAndExportBody(t *testing.T) {
	st := openBackupStore(t)
	seedStore(t, st)
	ctx := context.Background()

	payload, err := Build(ctx, st, settings.Default())
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化备份失败: %v", err)
	}
	body := string(raw)
	for label, secret := range map[string]string{
		"订阅令牌":      subscriptionSecret,
		"节点凭据":      nodeSecret,
		"导出正文":      "real-secret",
		"proxies 块": "proxies:",
	} {
		if strings.Contains(body, secret) {
			t.Fatalf("备份里出现了%s：%s", label, secret)
		}
	}
	if payload.Version != Version {
		t.Fatalf("备份版本应为 %d，实际 %d", Version, payload.Version)
	}
	if len(payload.Excluded) == 0 {
		t.Fatal("备份必须显式声明排除了哪些内容")
	}
	if len(payload.Nodes) != 1 || !payload.Nodes[0].HasCredential {
		t.Fatalf("节点元数据应保留「有无凭据」的标记，实际 %+v", payload.Nodes)
	}
	if len(payload.Exports) != 1 || payload.Exports[0].FileName != "ipcheck.yaml" {
		t.Fatalf("导出记录只应保留元数据，实际 %+v", payload.Exports)
	}
}

func TestValidateRejectsUnsafeBackups(t *testing.T) {
	base := func() Payload {
		return Payload{
			Version:  Version,
			Settings: settings.Default(),
			Schedules: []ScheduleMeta{{
				Name: "每天九点", Enabled: true, Cron: "0 9 * * *",
				CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
			}},
		}
	}

	cases := []struct {
		name   string
		mutate func(*Payload)
		want   string
	}{
		{"版本不一致", func(p *Payload) { p.Version = 99 }, "版本"},
		{"设置为零值", func(p *Payload) { p.Settings = settings.Settings{} }, "设置为空"},
		// Task 9：lanAccess 已是合法设置（真实生效的开关），备份恢复不再拒绝它，
		// 由 settings.Validate 统一口径。
		{"Cron 不是五段", func(p *Payload) { p.Schedules[0].Cron = "每 6 小时" }, "不合法"},
		{"Cron 越界", func(p *Payload) { p.Schedules[0].Cron = "0 25 * * *" }, "不合法"},
		{"任务没有检查项", func(p *Payload) { p.Schedules[0].CheckItems = nil }, "不合法"},
		{"任务没有名称", func(p *Payload) { p.Schedules[0].Name = "  " }, "不合法"},
		{"检查项不认识", func(p *Payload) { p.Schedules[0].CheckItems = []string{"bogus"} }, "不认识"},
		{"检查范围不认识", func(p *Payload) { p.Schedules[0].Scope = "some" }, "不合法"},
		{"任务数量超过上限", func(p *Payload) {
			p.Schedules = make([]ScheduleMeta, 101)
			for index := range p.Schedules {
				p.Schedules[index] = ScheduleMeta{
					Name: "任务", Enabled: true, Cron: "0 9 * * *",
					CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
				}
			}
		}, "过多"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			payload := base()
			testCase.mutate(&payload)
			err := Validate(payload)
			if err == nil {
				t.Fatal("应被拒绝，实际通过")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("错误信息应提到 %q，实际: %v", testCase.want, err)
			}
		})
	}
}

// 恢复与接口创建/修改任务共用同一套校验：备份里带进来的任务也必须合法，
// 空 scope 归一化为全部节点，空白检查项被过滤，重复项被去重。
func TestNormalizeScheduleMatchesInterfaceRules(t *testing.T) {
	normalized, err := NormalizeSchedule(ScheduleMeta{
		Name: "  每日巡检  ", Enabled: true, Cron: "  0 9 * * *  ",
		CheckItems: []string{" ai ", "", "ai", store.ItemPurity}, Scope: "",
	})
	if err != nil {
		t.Fatalf("合法任务应通过规范化: %v", err)
	}
	if normalized.Name != "每日巡检" || normalized.Cron != "0 9 * * *" {
		t.Fatalf("名称与 Cron 应被 trim: %+v", normalized)
	}
	if normalized.Scope != store.ScopeAllNodes {
		t.Fatalf("空 scope 应默认 all-nodes，实际 %q", normalized.Scope)
	}
	if len(normalized.CheckItems) != 2 || normalized.CheckItems[0] != store.ItemAI || normalized.CheckItems[1] != store.ItemPurity {
		t.Fatalf("空白过滤、去重后检查项不符: %+v", normalized.CheckItems)
	}
	if len([]rune(normalized.Name)) > 60 {
		t.Fatalf("名称超长应被拒绝: %q", normalized.Name)
	}

	invalid := []ScheduleMeta{
		{Name: "", Cron: "0 9 * * *", CheckItems: []string{store.ItemAI}},
		{Name: strings.Repeat("字", 61), Cron: "0 9 * * *", CheckItems: []string{store.ItemAI}},
		{Name: "任务", Cron: "每 6 小时", CheckItems: []string{store.ItemAI}},
		{Name: "任务", Cron: "0 25 * * *", CheckItems: []string{store.ItemAI}},
		{Name: "任务", Cron: "0 9 * * *", CheckItems: nil},
		{Name: "任务", Cron: "0 9 * * *", CheckItems: []string{"bogus"}},
		{Name: "任务", Cron: "0 9 * * *", CheckItems: []string{store.ItemAI}, Scope: "some"},
	}
	for index, item := range invalid {
		if _, err := NormalizeSchedule(item); err == nil {
			t.Fatalf("第 %d 个非法任务应被拒绝: %+v", index+1, item)
		}
	}
}

// 非法任务不得进入恢复：Apply 在事务前规范化，任一不合法整体拒绝。
func TestApplyRejectsInvalidSchedulesBeforeTransaction(t *testing.T) {
	st := openBackupStore(t)
	ctx := context.Background()
	payload := Payload{
		Version:  Version,
		Settings: settings.Default(),
		Schedules: []ScheduleMeta{
			{Name: "好任务", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{store.ItemAI}},
			{Name: "坏任务", Enabled: true, Cron: "每 6 小时", CheckItems: []string{store.ItemAI}},
		},
	}
	if _, err := Apply(ctx, st, payload, testNext); err == nil {
		t.Fatal("非法任务应被整体拒绝")
	}
	items, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("拒绝时不得写入任何任务，实际 %d 个", len(items))
	}
}

func TestApplyReplacesSchedulesAndSavesSettings(t *testing.T) {
	st := openBackupStore(t)
	seedStore(t, st)
	ctx := context.Background()

	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "旧任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("写入旧任务失败: %v", err)
	}

	payload := Payload{
		Version:  Version,
		Settings: settings.Default(),
		Schedules: []ScheduleMeta{
			{Name: "任务一", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{store.ItemAI, store.ItemPurity}, Scope: store.ScopeAllNodes},
			{Name: "任务二", Enabled: false, Cron: "0 10 * * 1", CheckItems: []string{store.ItemStreaming}, Scope: store.ScopeAIAvailable},
		},
	}
	result, err := Apply(ctx, st, payload, testNext)
	if err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	if !result.SettingsApplied || result.SchedulesRestored != 2 || result.SchedulesReplaced != 1 {
		t.Fatalf("恢复结果不符: %+v", result)
	}
	restored, _, err := settings.Load(ctx, st)
	if err != nil {
		t.Fatalf("回读设置失败: %v", err)
	}
	if restored.Run.NodeConcurrency != settings.Default().Run.NodeConcurrency {
		t.Fatalf("恢复后设置应真的落库，实际 %+v", restored.Run)
	}

	items, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("恢复后应只剩备份里的 2 个任务，实际 %d", len(items))
	}
	for _, item := range items {
		if item.Name == "旧任务" {
			t.Fatal("恢复必须替换而不是叠加旧任务")
		}
		if item.NextRunAt.IsZero() {
			t.Fatalf("恢复的任务必须有下次执行时间: %+v", item)
		}
	}
	// 检查范围与检查项都要还原，否则恢复出来的任务跑的不是同一件事。
	var weekly *store.Schedule
	for index := range items {
		if items[index].Name == "任务二" {
			weekly = &items[index]
		}
	}
	if weekly == nil || weekly.Scope != store.ScopeAIAvailable || weekly.Enabled {
		t.Fatalf("任务二未按备份还原: %+v", weekly)
	}
}

// 恢复失败不能留下半套数据：校验失败时既不能写设置，也不能动既有任务。
func TestApplyIsRejectedBeforeTouchingData(t *testing.T) {
	st := openBackupStore(t)
	seedStore(t, st)
	ctx := context.Background()
	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "原任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("写入任务失败: %v", err)
	}

	// 先记下当前设置，恢复被拒后必须逐字不变。
	before, _, err := settings.Load(ctx, st)
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}

	broken := Payload{Version: Version + 1, Settings: settings.Default()}
	if _, err := Apply(ctx, st, broken, testNext); err == nil {
		t.Fatal("版本不一致必须拒绝")
	}
	after, _, err := settings.Load(ctx, st)
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}
	if after != before {
		t.Fatalf("校验失败时不应写设置，实际从 %+v 变成 %+v", before.Run, after.Run)
	}
	items, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "原任务" {
		t.Fatalf("校验失败时不能动既有任务，实际 %+v", items)
	}
}

func TestBuildKeepsSchedulesForRoundTrip(t *testing.T) {
	st := openBackupStore(t)
	seedStore(t, st)
	ctx := context.Background()
	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "往返任务", Enabled: true, Cron: "*/30 * * * *",
		CheckItems: []string{store.ItemAI, store.ItemSpeed}, Scope: store.ScopeAIAvailable,
		NextRunAt: time.Now().Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("写入任务失败: %v", err)
	}
	payload, err := Build(ctx, st, settings.Default())
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if len(payload.Schedules) != 1 {
		t.Fatalf("任务应进入备份，实际 %+v", payload.Schedules)
	}
	got := payload.Schedules[0]
	if got.Cron != "*/30 * * * *" || len(got.CheckItems) != 2 || got.Scope != store.ScopeAIAvailable {
		t.Fatalf("任务口径应完整进入备份，实际 %+v", got)
	}
	if payload.GeneratedAt.IsZero() || payload.GeneratedAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("生成时间不可信: %v", payload.GeneratedAt)
	}
}

// 门槛必须随备份走一个来回（v1 审查问题 3 后半）。
//
// 门槛存在独立的 recommendation.thresholds 键里，不在 Settings 文档内；
// 备份漏掉它，界面却写着「备份包含门槛」，恢复后门槛会悄悄回落到默认值。
func TestThresholdsSurviveBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	source := openBackupStore(t)
	seedStore(t, source)
	want := store.Thresholds{AITotal: 3, AIMinAvailable: 2, MaxLatencyMS: 250, MinPurity: 80, MinSpeedMbps: 5}
	if err := source.SetThresholds(ctx, want); err != nil {
		t.Fatalf("写入门槛失败: %v", err)
	}

	payload, err := Build(ctx, source, settings.Default())
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if payload.Thresholds == nil {
		t.Fatal("备份必须包含已保存的门槛")
	}
	if *payload.Thresholds != want {
		t.Fatalf("备份里的门槛应与库里一致，实际 %+v", *payload.Thresholds)
	}

	target := openBackupStore(t)
	if _, err := Apply(ctx, target, payload, testNext); err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	restored, err := target.GetThresholds(ctx)
	if err != nil {
		t.Fatalf("恢复后应能读到门槛，实际 %v", err)
	}
	if restored != want {
		t.Fatalf("门槛往返后变了: want %+v, got %+v", want, restored)
	}
}

// 从未保存过门槛时，备份里不应凭空多出一份默认门槛（那会把用户配置改回默认）。
func TestBuildOmitsThresholdsWhenNeverSaved(t *testing.T) {
	ctx := context.Background()
	st := openBackupStore(t)
	seedStore(t, st)
	payload, err := Build(ctx, st, settings.Default())
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if payload.Thresholds != nil {
		t.Fatalf("没保存过门槛时不应伪造一份，实际 %+v", *payload.Thresholds)
	}
}

// 独立复现（设置调度与备份专项）：201 个节点与 101 条导出记录的备份，
// 此前只含 200 与 100——ListNodes/ListExportRecords 是 UI 分页口径
// （limit>500 分别钳到 200/100），备份传大数也只拿得到钳制值，第 201 个
// 节点和第 101 条导出记录被静默丢出备份。备份是全量消费场景，必须读全。
func TestBuildReadsBeyondPageLimits(t *testing.T) {
	st := openBackupStore(t)
	ctx := context.Background()

	// 201 个节点：一个订阅、指纹各不相同（同订阅内指纹唯一）。
	const totalNodes = 201
	records := make([]store.NodeRecord, 0, totalNodes)
	for index := 0; index < totalNodes; index++ {
		records = append(records, store.NodeRecord{
			Name:        fmt.Sprintf("节点-%03d", index+1),
			Protocol:    "ss",
			Host:        "127.0.0.1",
			Port:        20000 + index,
			Credential:  nodeSecret,
			Fingerprint: fmt.Sprintf("fp-%03d", index+1),
		})
	}
	sub, err := st.CreateSubscription(ctx, store.Subscription{Name: "分片订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	inserted, duplicated, err := st.ReplaceNodes(ctx, sub.ID, records)
	if err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	if inserted != totalNodes || duplicated != 0 {
		t.Fatalf("应插入 %d 个节点，实际 inserted=%d duplicated=%d", totalNodes, inserted, duplicated)
	}

	// 101 条导出记录（时间各差 1 毫秒，保证创建顺序可辨）。
	const totalExports = 101
	base := time.Now()
	for index := 0; index < totalExports; index++ {
		if _, err := st.CreateExportRecord(ctx, store.ExportRecord{
			CreatedAt:      base.Add(time.Duration(index) * time.Millisecond),
			Template:       "clash",
			NodeCount:      1,
			CredentialMode: "placeholder",
			FileName:       fmt.Sprintf("export-%03d.yaml", index+1),
		}); err != nil {
			t.Fatalf("写入导出记录失败: %v", err)
		}
	}

	payload, err := Build(ctx, st, settings.Default())
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if len(payload.Nodes) != totalNodes {
		t.Fatalf("备份应包含全部 %d 个节点，实际 %d（分页钳制把尾部节点丢了）", totalNodes, len(payload.Nodes))
	}
	if len(payload.Exports) != totalExports {
		t.Fatalf("备份应包含全部 %d 条导出记录，实际 %d（分页钳制把尾部记录丢了）", totalExports, len(payload.Exports))
	}
	// 边界行必须在场：编号最大的节点与最新一条导出记录。
	lastNode := fmt.Sprintf("节点-%03d", totalNodes)
	found := false
	for _, node := range payload.Nodes {
		if node.Name == lastNode {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("备份缺最后一个节点 %s", lastNode)
	}
	if payload.Exports[0].FileName != fmt.Sprintf("export-%03d.yaml", totalExports) {
		t.Fatalf("备份缺最新的导出记录，实际首条 %s", payload.Exports[0].FileName)
	}
}

// 哨兵是合成的（监督方独立复现口径），不是任何真实凭据。
const (
	sentinelUserinfoPass = "sup-pass-a2r1"
	sentinelQueryToken   = "qtok-a2r1"
)

// attempt2/rework1 P1：合法设置端点 URL 的 userinfo 密码与 query 令牌
// 不得进入备份（GET 与保存文件共用 Build 出口）。
func TestBuildSanitizesEndpointCredentialsInBackup(t *testing.T) {
	ctx := context.Background()
	st := openBackupStore(t)
	saved := settings.Default()
	saved.Endpoints.Google = "https://user:" + sentinelUserinfoPass + "@panel.example/ip"
	saved.Endpoints.ChatGPT = "https://chat.example/models?token=" + sentinelQueryToken
	saved.Endpoints.Claude = "https://user:" + sentinelUserinfoPass + "@claude.example/org?api_key=" + sentinelQueryToken
	saved.Endpoints.Gemini = "https://gem.example/v1#frag-" + sentinelQueryToken
	saved.Endpoints.SpeedTest = "https://speed.example/down?token=" + sentinelQueryToken
	if _, err := settings.Save(ctx, st, saved); err != nil {
		t.Fatalf("保存含哨兵的设置失败: %v", err)
	}
	loaded, _, err := settings.Load(ctx, st)
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}
	// 运行中的设置必须原样保留（真实探测需要凭据），脱敏只发生在备份出口。
	if !strings.Contains(loaded.Endpoints.Google, sentinelUserinfoPass) {
		t.Fatal("运行中的设置不应被脱敏改动（只有备份出口脱敏）")
	}

	payload, err := Build(ctx, st, loaded)
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化备份失败: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, sentinelUserinfoPass) {
		t.Fatal("备份泄漏 userinfo 密码哨兵")
	}
	if strings.Contains(text, sentinelQueryToken) {
		t.Fatal("备份泄漏 query 令牌哨兵")
	}
	for _, want := range []string{
		"https://panel.example/ip",
		"https://chat.example/models",
		"https://claude.example/org",
		"https://gem.example/v1",
		"https://speed.example/down",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("备份应保留端点的 scheme://host/path（恢复后仍可用），缺 %q", want)
		}
	}
	excluded := strings.Join(payload.Excluded, "\n")
	if !strings.Contains(excluded, "userinfo") || !strings.Contains(excluded, "query") {
		t.Fatalf("Excluded 应说明端点 URL 凭据已被剥离，实际: %s", excluded)
	}
}

// 恢复语义：脱敏后的端点参与恢复，且必须仍是合法设置；凭据不会被写回。
func TestRestoreAppliesSanitizedEndpointsWithoutCredentials(t *testing.T) {
	ctx := context.Background()
	st := openBackupStore(t)
	saved := settings.Default()
	saved.Endpoints.Google = "https://user:" + sentinelUserinfoPass + "@panel.example/ip"
	saved.Endpoints.SpeedTest = "https://speed.example/down?token=" + sentinelQueryToken
	if _, err := settings.Save(ctx, st, saved); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	loaded, _, err := settings.Load(ctx, st)
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}
	payload, err := Build(ctx, st, loaded)
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}

	target := openBackupStore(t)
	if _, err := Apply(ctx, target, payload, DefaultNext); err != nil {
		t.Fatalf("恢复脱敏备份失败: %v", err)
	}
	restored, _, err := settings.Load(ctx, target)
	if err != nil {
		t.Fatalf("恢复后读取设置失败: %v", err)
	}
	raw, err := json.Marshal(restored)
	if err != nil {
		t.Fatalf("序列化恢复结果失败: %v", err)
	}
	if strings.Contains(string(raw), sentinelUserinfoPass) || strings.Contains(string(raw), sentinelQueryToken) {
		t.Fatal("恢复后的设置不得包含端点凭据哨兵")
	}
	if restored.Endpoints.Google != "https://panel.example/ip" {
		t.Fatalf("恢复后的端点应为脱敏后的 scheme://host/path，实际 %q", restored.Endpoints.Google)
	}
	if err := restored.Validate(); err != nil {
		t.Fatalf("脱敏后的端点必须仍是合法设置（恢复不得被卡在校验）: %v", err)
	}
}

// attempt2/rework1：恢复失败保护。中途写失败的回滚证明在 store 包
// （restore_rollback_test.go，注入点在 store.ApplyRestore 内部）；这里覆盖
// backup.Apply 的校验失败路径：在触碰数据前就被整体拒绝。
// 校验失败路径：版本不合法时 Apply 在触碰数据前就被拒绝，库里什么都没变。
func TestApplyRestoreValidationFailureLeavesDataUntouched(t *testing.T) {
	ctx := context.Background()
	st := openBackupStore(t)
	orig := settings.Default()
	orig.Scoring = settings.Scoring{AIMax: 45, LatencyMax: 25, PurityMax: 20, SpeedMax: 10}
	if _, err := settings.Save(ctx, st, orig); err != nil {
		t.Fatalf("保存原始设置失败: %v", err)
	}
	if _, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "原始任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{"ai"}, Scope: store.ScopeAllNodes,
		NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建原始任务失败: %v", err)
	}

	payload := Payload{Version: 99, GeneratedAt: time.Now(), Settings: settings.Default()}
	if _, err := Apply(ctx, st, payload, DefaultNext); err == nil {
		t.Fatal("版本不合法的备份必须被整体拒绝")
	}
	loaded, _, err := settings.Load(ctx, st)
	if err != nil || loaded.Scoring != orig.Scoring {
		t.Fatalf("校验失败后设置必须原样: %v %+v", err, loaded.Scoring)
	}
	schedules, err := st.ListSchedules(ctx)
	if err != nil || len(schedules) != 1 || schedules[0].Name != "原始任务" {
		t.Fatalf("校验失败后任务必须原样: %v (%+v)", err, schedules)
	}
}

// attempt3/rework2 P2：脱敏必须保留路径的原始转义。
// 此前用解码后的 parsed.Path，%3F→?、%23→#、%2F→/，恢复后再发起请求时
// 路径语义已经变了（%2F 甚至会改变路由段）。脱敏只删 userinfo/query/fragment。
func TestSanitizeEndpointURLPreservesPathEscaping(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "路径里的 %3F 不能变成问号",
			raw:  "https://host.example/a%3Fb?token=" + sentinelQueryToken,
			want: "https://host.example/a%3Fb",
		},
		{
			name: "路径里的 %23 不能变成井号",
			raw:  "https://host.example/a%23b#frag",
			want: "https://host.example/a%23b",
		},
		{
			name: "路径里的 %2F 不能变成斜杠",
			raw:  "https://host.example/seg%2Frest",
			want: "https://host.example/seg%2Frest",
		},
		{
			name: "userinfo 与 query 一起剥掉但路径转义保留",
			raw:  "https://user:" + sentinelUserinfoPass + "@host.example/ip%3Fv%2F2?token=" + sentinelQueryToken,
			want: "https://host.example/ip%3Fv%2F2",
		},
		{
			name: "普通路径不受影响",
			raw:  "https://host.example/plain/path",
			want: "https://host.example/plain/path",
		},
		{
			name: "空串原样返回",
			raw:  "  ",
			want: "",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := SanitizeEndpointURL(testCase.raw); got != testCase.want {
				t.Fatalf("SanitizeEndpointURL(%q) = %q, want %q", testCase.raw, got, testCase.want)
			}
		})
	}
}

// attempt3/rework2 P2 端到端：备份→恢复→用恢复后的端点发起真实 HTTP 请求，
// 服务器收到的请求目标必须与脱敏前的转义路径逐字节一致，且不带凭据。
func TestBackupRestoreRoundTripKeepsEscapedRequestTarget(t *testing.T) {
	var gotEscapedPath string
	var gotRawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEscapedPath = r.URL.EscapedPath()
		gotRawQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const escapedSegment = "/ip%2Fseg%3Fq%23f"
	ctx := context.Background()
	source := openBackupStore(t)
	saved := settings.Default()
	saved.Endpoints.SpeedTest = server.URL + escapedSegment + "?token=" + sentinelQueryToken
	if _, err := settings.Save(ctx, source, saved); err != nil {
		t.Fatalf("保存含转义端点的设置失败: %v", err)
	}
	loaded, _, err := settings.Load(ctx, source)
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}

	payload, err := Build(ctx, source, loaded)
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if payload.Settings.Endpoints.SpeedTest != server.URL+escapedSegment {
		t.Fatalf("备份里的端点应保留转义路径，实际 %q", payload.Settings.Endpoints.SpeedTest)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化备份失败: %v", err)
	}
	if strings.Contains(string(raw), sentinelQueryToken) {
		t.Fatal("备份泄漏 query 令牌哨兵")
	}

	target := openBackupStore(t)
	if _, err := Apply(ctx, target, payload, DefaultNext); err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	restored, _, err := settings.Load(ctx, target)
	if err != nil {
		t.Fatalf("恢复后读取设置失败: %v", err)
	}
	if restored.Endpoints.SpeedTest != server.URL+escapedSegment {
		t.Fatalf("恢复后的端点应保留转义路径，实际 %q", restored.Endpoints.SpeedTest)
	}

	// 用恢复后的端点发起真实请求：服务器必须收到逐字节一致的转义路径，
	// 且 query 为空（令牌已剥离，不会随请求发出）。
	resp, err := http.Get(restored.Endpoints.SpeedTest)
	if err != nil {
		t.Fatalf("用恢复后的端点发起请求失败: %v", err)
	}
	resp.Body.Close()
	if gotEscapedPath != escapedSegment {
		t.Fatalf("服务器收到的转义路径不符: got %q, want %q（若变成解码后的 %q 说明转义被破坏）",
			gotEscapedPath, escapedSegment, "/ip/seg?q#f")
	}
	if gotRawQuery != "" {
		t.Fatalf("恢复后的端点不应携带 query，实际收到 %q", gotRawQuery)
	}
}
