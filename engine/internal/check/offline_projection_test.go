package check

// f623173b8958a2aaa8b9fe3d 集中任务 · 原 ab540a1cba95c9cfd1cfef2a（O1）：
// 离线重算按本次 CheckItems/Options 投影缓存的组合矩阵回归。
// 全部为纯函数级 + Runner 级本地测试：零网络、零 executor、不推进出口历史。

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"ipcheck/engine/internal/purity"
)

func projectionSpec(items []string, speedTest bool) Spec {
	options, err := OptionsFromItems(items)
	if err != nil {
		panic(err)
	}
	options.SpeedTest = speedTest
	return Spec{CheckItems: items, Options: options}
}

// fullCached 构造一次「全维度成功」的历史缓存（AI 两服务、流媒体、纯净度、测速、出口）。
func fullCached() NodeResult {
	return NodeResult{
		NodeID:   "n1",
		NodeName: "节点一",
		Protocol: "ss",
		Status:   "ok",
		ExitIP:   &Evidence{Status: "ok", IP: "203.0.113.10"},
		AI: map[string]*Evidence{
			"ChatGPT": {Status: "ok", HTTPStatus: 200},
			"Claude":  {Status: "ok", HTTPStatus: 200},
		},
		Streaming: map[string]*Evidence{
			"Netflix": {Status: "ok", HTTPStatus: 200},
		},
		Google:      &Evidence{Status: "ok", HTTPStatus: 200},
		Purity:      &Evidence{Status: "ok", Detail: "出口一致"},
		PurityFacts: ptrFacts(purityFactsStub()),
		Speed:       &Evidence{Status: "ok", Mbps: 42.5},
	}
}

func purityFactsStub() purity.Facts { return purity.Facts{} }

func ptrFacts(f purity.Facts) *purity.Facts { return &f }

func deepCloneResult(r NodeResult) NodeResult {
	raw, _ := json.Marshal(r)
	var out NodeResult
	_ = json.Unmarshal(raw, &out)
	if r.PurityFacts != nil {
		raw2, _ := json.Marshal(r.PurityFacts)
		var facts purity.Facts
		_ = json.Unmarshal(raw2, &facts)
		out.PurityFacts = &facts
	}
	return out
}

func deepEqualResults(a, b NodeResult) bool {
	return reflect.DeepEqual(a, b)
}

func contains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}

// T1【原缺陷复现】AI-only 缓存 → purity-only 重算：purity 明确 unknown、
// 未选 AI 不冒充、汇总不再是旧 ok。
func TestOfflineProjectionPurityOnlyFromAIOnlyCache(t *testing.T) {
	cached := fullCached()
	cached.AI = map[string]*Evidence{"ChatGPT": {Status: "ok", HTTPStatus: 200}}
	cached.Streaming = nil
	cached.Purity = nil
	cached.PurityFacts = nil
	cached.Speed = nil
	cached.Status = "ok"

	got := projectOffline(cached, projectionSpec([]string{ItemPurity}, false), "run-cache-1")
	if got.Purity == nil || got.Purity.Status != "unknown" {
		t.Fatalf("所选 purity 缺失必须明确 unknown: %+v", got.Purity)
	}
	if got.AI != nil {
		t.Fatalf("未选 AI 不得从缓存冒充本次结果: %+v", got.AI)
	}
	if got.Status != "unknown" {
		t.Fatalf("所选维度缺失时汇总必须 unknown（不得沿用旧 ok），实际 %s", got.Status)
	}
	if got.Error == "" || !contains(got.Error, "purity") {
		t.Fatalf("缺口说明应点名缺失维度: %q", got.Error)
	}
	if !got.Recalculated || got.CacheRunID != "run-cache-1" {
		t.Fatalf("重算归属标记缺失: recalculated=%v cacheRunID=%s", got.Recalculated, got.CacheRunID)
	}
	if got.ExitIP == nil || got.ExitIP.IP != "203.0.113.10" {
		t.Fatalf("出口身份元数据应保留: %+v", got.ExitIP)
	}
}

// T2 purity-only 缓存 → ai+streaming 重算：两个所选维度明确 unknown。
func TestOfflineProjectionAIStreamingFromPurityOnlyCache(t *testing.T) {
	cached := fullCached()
	cached.AI = nil
	cached.Streaming = nil
	cached.Purity = &Evidence{Status: "ok", Detail: "出口一致"}
	cached.Speed = nil
	cached.Status = "ok"

	got := projectOffline(cached, projectionSpec([]string{ItemAI, ItemStreaming}, false), "run-cache-2")
	if got.AI == nil || len(got.AI) != 0 {
		t.Fatalf("所选 AI 缺失应给空证据集: %+v", got.AI)
	}
	if got.Streaming == nil || len(got.Streaming) != 0 {
		t.Fatalf("所选 streaming 缺失应给空证据集: %+v", got.Streaming)
	}
	if got.Status != "unknown" {
		t.Fatalf("所选维度缺失时汇总必须 unknown，实际 %s", got.Status)
	}
	if got.Error == "" || !contains(got.Error, "ai") || !contains(got.Error, "streaming") {
		t.Fatalf("缺口说明应点名 ai/streaming: %q", got.Error)
	}
	if got.Purity != nil {
		t.Fatalf("未选 purity 不得冒充: %+v", got.Purity)
	}
}

// T3 子集选择：全维度缓存 + 只选 ai ⇒ ai=ok；未选 purity 时汇总与在线同口径
// （summarize：纯净度是关键证据，nil ⇒ unknown——镜像在线行为，不特判离线）。
// 所选子集含 purity 且证据 ok ⇒ 汇总 ok（所选证据齐全时给正确成功结论）。
func TestOfflineProjectionSubsetKeepsPositiveVerdict(t *testing.T) {
	cached := fullCached()

	aiOnly := projectOffline(cached, projectionSpec([]string{ItemAI}, false), "run-cache-3a")
	if aiOnly.AI == nil || aiOnly.AI["ChatGPT"] == nil || aiOnly.AI["ChatGPT"].Status != "ok" {
		t.Fatalf("缓存 AI 证据应投影: %+v", aiOnly.AI)
	}
	if aiOnly.Status != "unknown" {
		t.Fatalf("未选 purity 时应与在线同口径 unknown，实际 %s", aiOnly.Status)
	}
	if aiOnly.Purity != nil || aiOnly.Speed != nil {
		t.Fatalf("未选维度不得出现: purity=%+v speed=%+v", aiOnly.Purity, aiOnly.Speed)
	}

	aiPurity := projectOffline(cached, projectionSpec([]string{ItemAI, ItemPurity}, false), "run-cache-3b")
	if aiPurity.Status != "ok" {
		t.Fatalf("所选 ai+purity 均有 ok 证据时汇总应为 ok，实际 %s", aiPurity.Status)
	}
}

// T4 全选 + 完整缓存：全部证据保留、汇总 ok。
func TestOfflineProjectionFullSelectionFullCache(t *testing.T) {
	cached := fullCached()
	got := projectOffline(cached, projectionSpec([]string{ItemAI, ItemStreaming, ItemPurity, ItemSpeed}, true), "run-cache-4")
	if got.Status != "ok" {
		t.Fatalf("完整缓存全选应为 ok，实际 %s", got.Status)
	}
	if got.Purity == nil || got.Speed == nil || got.PurityFacts == nil || got.TorExit != nil {
		// TorExit：缓存未携带则保持 nil（不伪造）；此处断言不误删已有画像链路字段。
		if got.Purity == nil || got.Speed == nil || got.PurityFacts == nil {
			t.Fatalf("全选证据不完整: purity=%v speed=%v facts=%v", got.Purity, got.Speed, got.PurityFacts)
		}
	}
	if got.Speed.Mbps != 42.5 {
		t.Fatalf("测速证据应投影: %+v", got.Speed)
	}
}

// T5 失败/未知维度如实：缓存 purity=blocked ⇒ 汇总 blocked；AI unknown ⇒ 汇总 unknown。
func TestOfflineProjectionFailedAndUnknownDimensions(t *testing.T) {
	blocked := fullCached()
	blocked.Purity = &Evidence{Status: "blocked", Detail: "黑名单命中"}
	got := projectOffline(blocked, projectionSpec([]string{ItemPurity}, false), "run-cache-5")
	if got.Status != "blocked" {
		t.Fatalf("缓存失败维度必须如实失败，实际 %s", got.Status)
	}

	unknownAI := fullCached()
	unknownAI.AI = map[string]*Evidence{"ChatGPT": {Status: "unknown", Detail: "超时"}}
	got2 := projectOffline(unknownAI, projectionSpec([]string{ItemAI}, false), "run-cache-6")
	if got2.Status != "unknown" {
		t.Fatalf("缓存 unknown 维度必须如实 unknown，实际 %s", got2.Status)
	}
}

// T6 测速组合：未选 ⇒ 不出现；已选有缓存 ⇒ 保留；已选无缓存 ⇒ unknown 且降级。
func TestOfflineProjectionSpeedCombinations(t *testing.T) {
	cached := fullCached()
	got := projectOffline(cached, projectionSpec([]string{ItemAI}, false), "run-cache-7")
	if got.Speed != nil {
		t.Fatalf("未选测速不得出现: %+v", got.Speed)
	}

	got2 := projectOffline(cached, projectionSpec([]string{ItemAI, ItemSpeed}, true), "run-cache-8")
	if got2.Speed == nil || got2.Speed.Mbps != 42.5 {
		t.Fatalf("已选且有缓存应保留测速: %+v", got2.Speed)
	}

	empty := fullCached()
	empty.Speed = nil
	got3 := projectOffline(empty, projectionSpec([]string{ItemAI, ItemSpeed}, true), "run-cache-9")
	if got3.Speed == nil || got3.Speed.Status != "unknown" {
		t.Fatalf("已选无缓存测速必须明确 unknown: %+v", got3.Speed)
	}
	if got3.Status != "unknown" {
		t.Fatalf("测速缺失必须降级汇总，实际 %s", got3.Status)
	}
}

// T7 缓存不可被污染：投影前后缓存对象深一致。
func TestOfflineProjectionDoesNotMutateCache(t *testing.T) {
	cached := fullCached()
	before := deepCloneResult(cached)
	_ = projectOffline(cached, projectionSpec([]string{ItemAI, ItemStreaming, ItemPurity, ItemSpeed}, true), "run-cache-10")
	after := deepCloneResult(cached)
	if !deepEqualResults(before, after) {
		t.Fatalf("投影不得修改缓存对象")
	}
}

// T8 Runner 级：离线重算零 executor、零网络路径、退出历史不推进（真实 Runner）。
func TestOfflineProjectionRunnerLevelZeroSideEffects(t *testing.T) {
	calls := 0
	exec := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		calls++
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	cache := &recordingCache{result: fullCached(), runID: "run-cache-11"}
	pr, _ := openPersistedRunner(t, exec)
	pr.SetOfflineCache(cache)

	options, _ := OptionsFromItems([]string{ItemPurity})
	options.RunMode = RunModeOfflineRecalc
	job, err := pr.StartSpec(Spec{
		Nodes:      []NodeRef{{ID: "n1", Name: "节点一"}},
		CheckItems: []string{ItemPurity},
		Options:    options,
	})
	if err != nil {
		t.Fatalf("离线重算受理失败: %v", err)
	}
	final := waitStatus(t, pr.Runner, job.ID, StatusDone)
	if calls != 0 {
		t.Fatalf("离线重算不得调用执行器，实际 %d", calls)
	}
	if cache.fetches != 1 {
		t.Fatalf("应恰好读取一次缓存，实际 %d", cache.fetches)
	}
	if len(final.Results) != 1 || final.Results[0].Status != "ok" {
		t.Fatalf("purity-only 对全量缓存应投影出 purity 证据且汇总 ok: %+v", final.Results)
	}
	if final.Results[0].Purity == nil || final.Results[0].Purity.Status != "ok" {
		t.Fatalf("全量缓存含 purity 证据，投影应保留: %+v", final.Results[0].Purity)
	}
	// 出口历史不推进：离线重算的出口不写入漂移基线（RunModeOfflineRecalc 门禁）。
	// recordExits 的门禁已有专门回归；此处断言最终任务标记 Recalculated。
	if !final.Results[0].Recalculated || final.Results[0].CacheRunID != "run-cache-11" {
		t.Fatalf("重算归属标记缺失: %+v", final.Results[0])
	}
}

// recordingCache：记录读取次数的缓存夹具。
type recordingCache struct {
	result  NodeResult
	runID   string
	fetches int
}

func (c *recordingCache) CachedResult(ctx context.Context, nodeID string) (NodeResult, string, bool) {
	c.fetches++
	cached := deepCloneResult(c.result)
	cached.NodeID = nodeID
	return cached, c.runID, true
}
