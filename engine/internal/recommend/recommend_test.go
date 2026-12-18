package recommend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/purity"
)

// 一个「全通」的节点结果：AI 3/3、Google 204 120ms、纯净度 ok、测速 10Mbps。
func healthyResult(id string) check.NodeResult {
	return check.NodeResult{
		NodeID:   id,
		NodeName: "香港-" + id,
		Protocol: "ss",
		Status:   "ok",
		ExitIP:   &check.Evidence{Status: "ok", IP: "203.0.113.9"},
		// Google 延迟只认 generate_204 探针；Gemini 是另一项指标。
		Google: &check.Evidence{Status: "ok", LatencyMS: 120},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 200},
			"claude":  {Status: "ok", LatencyMS: 180},
			"gemini":  {Status: "ok", LatencyMS: 120},
		},
		Purity: &check.Evidence{Status: "ok", Detail: "两个接口出口一致且无代理头泄漏"},
		// 六维全部实测：纯净分是确定结论（不是有限口径上限）。
		PurityFacts: &purity.Facts{
			DatacenterASN: purity.Measurement{Status: purity.StatusMiss},
			DNSBL:         purity.Measurement{Status: purity.StatusMiss},
			Abuse:         purity.Measurement{Status: purity.StatusMiss},
			RegCountry:    purity.Measurement{Status: purity.StatusMiss},
		},
		TorExit: &check.TorVerdict{Status: check.TorMiss},
		Speed:   &check.Evidence{Status: "ok", Mbps: 10},
	}
}

// C4：缺 Google 204 证据时不得回退成 Gemini 的延迟。
// 「Gemini 可达」只说明 Gemini 那一项通，不能证明 Google 全球连通。
func TestGoogleLatencyDoesNotFallBackToGemini(t *testing.T) {
	result := healthyResult("n1")
	result.Google = nil // 本次没采到 204 探针，但 Gemini 仍然 ok
	job := check.Job{ID: "run-1", FinishedAt: time.Now(), Results: []check.NodeResult{result}}

	report := Evaluate(job, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 0 || report.Eligible != 0 {
		t.Fatalf("缺 Google 证据的节点不得入选（Gemini 120ms 不能顶替）: %+v", report.Candidates)
	}
	non := report.NonCandidates[0]
	if non.Latency.Measured {
		t.Fatalf("延迟维度应标记为未测量: %+v", non.Latency)
	}
	if non.LatencyMS != 0 || non.Latency.Score != 0 {
		t.Fatalf("缺 Google 证据时延迟应为 0 且不计分，实际 latencyMs=%d score=%v", non.LatencyMS, non.Latency.Score)
	}
	mentioned := false
	for _, reason := range non.Reasons {
		if !strings.Contains(reason, "Google") {
			continue
		}
		mentioned = true
		if strings.Contains(reason, "gemini") || strings.Contains(reason, "Gemini") {
			t.Fatalf("原因文案不应把 Google 与 Gemini 混为一谈: %s", reason)
		}
	}
	if !mentioned {
		t.Fatalf("应明确说明缺少 Google 证据: %+v", non.Reasons)
	}
}

// C4：Google 延迟取 204 探针自己的值，不被 Gemini 的延迟覆盖。
func TestGoogleLatencyUsesProbeNotGeminiLatency(t *testing.T) {
	result := healthyResult("n1")
	result.Google = &check.Evidence{Status: "ok", LatencyMS: 300}
	result.AI["gemini"] = &check.Evidence{Status: "ok", LatencyMS: 60}
	job := check.Job{ID: "run-1", FinishedAt: time.Now(), Results: []check.NodeResult{result}}

	report := Evaluate(job, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 1 {
		t.Fatalf("应有 1 个候选: %+v", report.NonCandidates)
	}
	candidate := report.Candidates[0]
	if candidate.LatencyMS != 300 {
		t.Fatalf("Google 延迟应为 204 探针的 300ms，实际 %d（被 Gemini 的 60ms 覆盖了？）", candidate.LatencyMS)
	}
	if !candidate.Latency.Measured {
		t.Fatalf("有 204 证据时延迟维度应计分: %+v", candidate.Latency)
	}
}

func TestEvaluateFollowsPRDFormula(t *testing.T) {
	job := check.Job{ID: "run-1", FinishedAt: time.Now(), Results: []check.NodeResult{healthyResult("n1")}}
	report := Evaluate(job, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 1 || report.Eligible != 1 {
		t.Fatalf("应有 1 个候选，实际 %d（非候选 %d）", len(report.Candidates), len(report.NonCandidates))
	}
	candidate := report.Candidates[0]
	// AI 3/3 → 40；延迟 120ms → (1−120/600)×25 = 20；纯净 100 → 25；速度 10 → 10/50×10 = 2
	if candidate.AI.Score != 40 || candidate.Latency.Score != 20 || candidate.PurityDim.Score != 25 || candidate.Speed.Score != 2 {
		t.Fatalf("四维拆解不符合 PRD 口径: %+v", candidate)
	}
	if candidate.Total != 87 {
		t.Fatalf("综合分应为 87.0，实际 %v", candidate.Total)
	}
	if candidate.Rank != 1 || !candidate.Eligible {
		t.Fatalf("候选状态不对: rank=%d eligible=%v", candidate.Rank, candidate.Eligible)
	}
	if candidate.AI.Detail == "" || candidate.Latency.Detail == "" || candidate.PurityDim.Detail == "" || candidate.Speed.Detail == "" {
		t.Fatal("每一维都必须带可读解释，不能只有分数")
	}
}

func TestEvaluateRescalesWhenSpeedMissing(t *testing.T) {
	result := healthyResult("n1")
	result.Speed = nil // 未测速
	report := Evaluate(check.Job{ID: "run", Results: []check.NodeResult{result}}, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 1 {
		t.Fatalf("未测速不能当成不合格: %+v", report.NonCandidates)
	}
	candidate := report.Candidates[0]
	if candidate.Speed.Measured {
		t.Fatal("未测速时速度维必须是 Measured=false")
	}
	// (40 + 20 + 25) / 0.9 = 94.4
	if candidate.Total != 94.4 {
		t.Fatalf("未测速回填公式应为 ÷0.9，实际 %v", candidate.Total)
	}
	if candidate.Mbps != nil {
		t.Fatal("未测速不应伪造速度值")
	}
	if !strings.Contains(candidate.Speed.Detail, "未测速") {
		t.Fatalf("速度维解释没说明未测速: %q", candidate.Speed.Detail)
	}
}

func TestEvaluateExplainsEveryRejection(t *testing.T) {
	// AI 只有 1/3 可用；204 延迟 400ms 超门槛；无纯净度证据。
	failing := check.NodeResult{
		NodeID: "bad", NodeName: "受限节点", Protocol: "vmess", Status: "restricted",
		// 延迟门槛只读 Google 204 探针；Gemini 的 900ms 是哨兵值，用来证明没被顶替。
		Google: &check.Evidence{Status: "ok", LatencyMS: 400},
		AI: map[string]*check.Evidence{
			"chatgpt": {Status: "ok", LatencyMS: 400},
			"claude":  {Status: "blocked", LatencyMS: 500},
			"gemini":  {Status: "restricted", LatencyMS: 900},
		},
	}
	report := Evaluate(check.Job{ID: "run", Results: []check.NodeResult{failing}}, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 0 || len(report.NonCandidates) != 1 {
		t.Fatalf("受限节点不该进候选: %+v", report)
	}
	reasons := strings.Join(report.NonCandidates[0].Reasons, " | ")
	for _, want := range []string{"受限", "纯净度", "AI 可用 1/3", "延迟 400 ms"} {
		if !strings.Contains(reasons, want) {
			t.Fatalf("未入选原因缺少 %q: %s", want, reasons)
		}
	}
}

// 纯净分门槛分支：当前口径下 ok=100，只有未来接入扣分项才会低于门槛；
// 这里直接构造拆解，钉住「低于门槛时给原因」的行为。
func TestPurityThresholdProducesReason(t *testing.T) {
	candidate := Candidate{
		Purity:    Purity{Score: 65, Available: true},
		AI:        Dimension{Score: 40},
		Latency:   Dimension{Score: 20, Measured: true},
		Speed:     Dimension{Measured: false},
		LatencyMS: 120,
	}
	reasons := ineligibilityReasons(check.NodeResult{Status: "ok"}, candidate, DefaultThresholds())
	joined := strings.Join(reasons, " | ")
	if !strings.Contains(joined, "纯净分 65 低于门槛 70") {
		t.Fatalf("纯净分门槛未生效: %s", joined)
	}
}

func TestEvaluateSortsByTotalThenPurity(t *testing.T) {
	fast := healthyResult("fast") // 87.0
	slow := healthyResult("slow") // 速度 3Mbps → 0.6 分（仍过 2Mbps 门槛）
	slow.Speed = &check.Evidence{Status: "ok", Mbps: 3}
	same := healthyResult("same") // 与 fast 同分，纯净分相同 → 按 ID
	job := check.Job{ID: "run", Results: []check.NodeResult{slow, same, fast}}
	report := Evaluate(job, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 3 {
		t.Fatalf("三个节点都应入选: %+v", report.NonCandidates)
	}
	if report.Candidates[0].NodeID != "fast" && report.Candidates[0].NodeID != "same" {
		t.Fatalf("同分节点应排在前两位: %+v", report.Candidates)
	}
	if report.Candidates[2].NodeID != "slow" {
		t.Fatalf("速度低的节点应排在最后: %+v", report.Candidates)
	}
	if report.Candidates[0].Rank != 1 || report.Candidates[1].Rank != 2 || report.Candidates[2].Rank != 3 {
		t.Fatal("排名必须从 1 连续编号")
	}
}

func TestPurityScoreIsExplicitlyLimited(t *testing.T) {
	// UI-04 语义：没有外部数据源事实时，纯净分是有限口径上限（不是确定结论）。
	result := healthyResult("n1")
	result.PurityFacts = nil
	result.TorExit = nil
	purity := ScorePurity(result)
	if !purity.Available || purity.Score != 100 {
		t.Fatalf("有证据的纯净度应为 100 且可用: %+v", purity)
	}
	if !purity.Limited {
		t.Fatal("必须标记为有限口径：ASN/DNSBL/Tor/滥用/注册国数据本机不可得")
	}
	if len(purity.Unmeasured) != 5 {
		t.Fatalf("未测维度必须逐条列出，实际 %+v", purity.Unmeasured)
	}

	blocked := ScorePurity(check.NodeResult{Purity: &check.Evidence{Status: "restricted", Detail: "代理头泄漏：x-forwarded-for"}})
	if blocked.Available {
		t.Fatal("纯净度受限不能算可用")
	}
	if blocked.Score != 70 || len(blocked.Deductions) == 0 {
		t.Fatalf("受限时应有明确扣分说明: %+v", blocked)
	}
}

func TestEvaluateEmptyRunKeepsJSONArrays(t *testing.T) {
	report := Evaluate(check.Job{ID: "run-empty"}, DefaultThresholds(), DefaultWeights())
	if report.Candidates == nil || report.NonCandidates == nil {
		t.Fatal("空结果也必须是 []，不能序列化成 null")
	}
	payload, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if strings.Contains(string(payload), `"candidates":null`) || strings.Contains(string(payload), `"nonCandidates":null`) {
		t.Fatalf("空结果序列化出现 null: %s", payload)
	}
}

func TestThresholdsDefaultsMatchPRD(t *testing.T) {
	thresholds := DefaultThresholds()
	if thresholds.AIMinAvailable != 2 || thresholds.AITotal != 3 ||
		thresholds.MaxLatencyMS != 300 || thresholds.MinPurity != 70 || thresholds.MinSpeedMbps != 2 {
		t.Fatalf("默认门槛与 PRD 不一致: %+v", thresholds)
	}
}

// attempt3/rework2（监督方复现项）：真实 Tor 命中此前被推荐层归因为
// 「代理特征泄漏（−30）」且 Tor 仍显示未测。结构化 TorVerdict 的四态回归：
// hit 扣 20、miss 算实测、stale 只说明不扣分、unknown/nil 保持未测量。
func TestScorePurityConsumesTorVerdict(t *testing.T) {
	t.Run("hit扣Tor出口记录20分且不再是代理特征泄漏", func(t *testing.T) {
		purity := ScorePurity(check.NodeResult{
			Purity:  &check.Evidence{Status: "ok"},
			TorExit: &check.TorVerdict{Status: check.TorHit, Detail: "出口 IP 命中 Tor 出口名单"},
		})
		if purity.Score != 80 {
			t.Fatalf("ok+hit 应为 100−20=80，实际 %d", purity.Score)
		}
		joined := strings.Join(purity.Deductions, "\n")
		if !strings.Contains(joined, "Tor 出口记录") || !strings.Contains(joined, "−20") {
			t.Fatalf("应出现 Tor 出口记录（−20）扣分项，实际: %s", joined)
		}
		if strings.Contains(joined, "代理特征泄漏") {
			t.Fatalf("基础纯度 ok 时不得归因为代理特征泄漏: %s", joined)
		}
		for _, item := range purity.Unmeasured {
			if strings.Contains(item, "Tor") {
				t.Fatalf("命中后 Tor 不应留在未测量清单: %v", purity.Unmeasured)
			}
		}
	})
	t.Run("miss算实测依据", func(t *testing.T) {
		purity := ScorePurity(check.NodeResult{
			Purity:  &check.Evidence{Status: "ok"},
			TorExit: &check.TorVerdict{Status: check.TorMiss, Detail: "出口 IP 未命中 Tor 出口名单"},
		})
		if purity.Score != 100 {
			t.Fatalf("ok+miss 不扣分，应为 100，实际 %d", purity.Score)
		}
		basis := strings.Join(purity.Basis, "\n")
		if !strings.Contains(basis, "未命中 Tor 出口名单") {
			t.Fatalf("miss 应在依据里给出画像实测说明: %s", basis)
		}
		for _, item := range purity.Unmeasured {
			if strings.Contains(item, "Tor") {
				t.Fatalf("实测未命中后 Tor 不应留在未测量清单: %v", purity.Unmeasured)
			}
		}
	})
	t.Run("stale判定不扣分且如实说明", func(t *testing.T) {
		for _, status := range []string{check.TorStaleHit, check.TorStaleMiss} {
			purity := ScorePurity(check.NodeResult{
				Purity:  &check.Evidence{Status: "ok"},
				TorExit: &check.TorVerdict{Status: status, Detail: "基于陈旧名单"},
			})
			if purity.Score != 100 {
				t.Fatalf("陈旧判定不得扣分（%s），实际 %d", status, purity.Score)
			}
			basis := strings.Join(purity.Basis, "\n")
			if !strings.Contains(basis, "陈旧") {
				t.Fatalf("陈旧情形必须在依据里如实说明: %s", basis)
			}
			found := false
			for _, item := range purity.Unmeasured {
				if strings.Contains(item, "Tor") {
					found = true
				}
			}
			if !found {
				t.Fatalf("陈旧判定不算实测，Tor 应保留在未测量清单: %v", purity.Unmeasured)
			}
		}
	})
	t.Run("unknown与nil保持未测量", func(t *testing.T) {
		for _, verdict := range []*check.TorVerdict{nil, {}, {Status: check.TorUnknown, Detail: "画像不可用"}} {
			purity := ScorePurity(check.NodeResult{
				Purity:  &check.Evidence{Status: "ok"},
				TorExit: verdict,
			})
			if purity.Score != 100 {
				t.Fatalf("未测量不得扣分，实际 %d", purity.Score)
			}
			found := false
			for _, item := range purity.Unmeasured {
				if strings.Contains(item, "Tor") {
					found = true
				}
			}
			if !found {
				t.Fatalf("未测量时 Tor 必须留在未测量清单: %v", purity.Unmeasured)
			}
		}
	})
	t.Run("restricted叠加Tor扣分仍不被错标", func(t *testing.T) {
		purity := ScorePurity(check.NodeResult{
			Purity:  &check.Evidence{Status: "restricted", Detail: "代理头泄漏"},
			TorExit: &check.TorVerdict{Status: check.TorHit, Detail: "命中"},
		})
		if purity.Score != 50 {
			t.Fatalf("restricted(70)+hit(−20) 应为 50，实际 %d", purity.Score)
		}
		joined := strings.Join(purity.Deductions, "\n")
		if !strings.Contains(joined, "代理特征泄漏") || !strings.Contains(joined, "Tor 出口记录") {
			t.Fatalf("restricted 基础扣分与 Tor 扣分应并存: %s", joined)
		}
	})
}

// 端到端口径：Evaluate 的纯度维度跟着 TorVerdict 走（ok+hit → 25×0.8=20）。
func TestEvaluatePurityDimFollowsTorHit(t *testing.T) {
	result := healthyResult("n1")
	result.TorExit = &check.TorVerdict{Status: check.TorHit, Detail: "命中 Tor 出口名单"}
	job := check.Job{ID: "run-tor", Results: []check.NodeResult{result}}
	report := Evaluate(job, DefaultThresholds(), DefaultWeights())
	if len(report.Candidates) != 1 {
		t.Fatalf("应有 1 个候选: %+v", report.NonCandidates)
	}
	if got := report.Candidates[0].PurityDim.Score; got != 20 {
		t.Fatalf("Tor 命中后纯度维应为 25×0.8=20，实际 %v", got)
	}
}

// 六维扣分口径（Word 表9）：机房 ASN −25、代理 / VPN −30、DNSBL −8/条、
// Tor −20、滥用 −15/条、注册国 −10；100 起扣、下限 0。
//
// 这条用例盯的是「六维都真的有公式」：拆解逐条可复核（条数 × 单条扣分），
// 评级、IP 类型、最终得分都结构化输出，且最终得分与顶部纯净分一致。
func TestScorePuritySixDimensions(t *testing.T) {
	facts := purity.Facts{
		DatacenterASN: purity.Measurement{Status: purity.StatusHit, Count: 1, Detail: "AS15169 机房段"},
		DNSBL:         purity.Measurement{Status: purity.StatusHit, Count: 3, Detail: "命中 3 条名单"},
		Abuse:         purity.Measurement{Status: purity.StatusHit, Count: 2, Detail: "2 起投诉"},
		RegCountry:    purity.Measurement{Status: purity.StatusMiss, Detail: "注册国与出口一致"},
	}
	result := check.NodeResult{
		Purity:      &check.Evidence{Status: "ok", IP: "203.0.113.9", Detail: "两个接口出口一致"},
		TorExit:     &check.TorVerdict{Status: check.TorMiss, Detail: "未命中 Tor 出口名单"},
		PurityFacts: &facts,
	}
	scored := ScorePurity(result)
	// 100 − 25（机房 ASN）− 8×3（DNSBL）− 15×2（滥用投诉）= 21
	if scored.Score != 21 || scored.FinalScore != 21 {
		t.Fatalf("六维扣分应为 21 且最终得分与顶部一致，实际 %d/%d", scored.Score, scored.FinalScore)
	}
	if scored.Rating != "高风控" || scored.RatingKey != "high-risk" {
		t.Fatalf("21 分评级应为高风控，实际 %s/%s", scored.Rating, scored.RatingKey)
	}
	if scored.IPType != purity.IPTypeDatacenter || scored.IPTypeLabel != purity.IPTypeLabelDatacenter {
		t.Fatalf("机房 ASN 命中应判机房 IP，实际 %s/%s", scored.IPType, scored.IPTypeLabel)
	}
	if !scored.Measured || !scored.Available {
		t.Fatalf("六维全部实测时必须有确定总分且可用: %+v", scored)
	}
	if scored.Limited || len(scored.Unmeasured) != 0 {
		t.Fatalf("六维全部实测不应再标有限口径: %+v", scored)
	}
	if len(scored.Deductions) != 3 {
		t.Fatalf("应有三条扣分说明（ASN / DNSBL / 滥用），实际 %+v", scored.Deductions)
	}
	want := map[string][3]int{
		purity.DimDatacenterASN: {1, purity.DeductDatacenterASN, 25},
		purity.DimProxyVPN:      {1, purity.DeductProxyVPN, 0},
		purity.DimDNSBL:         {3, purity.DeductDNSBLPerHit, 24},
		purity.DimTorExit:       {1, purity.DeductTorExit, 0},
		purity.DimAbuse:         {2, purity.DeductAbusePerItem, 30},
		purity.DimRegCountry:    {1, purity.DeductRegCountry, 0},
	}
	if len(scored.Breakdown) != len(want) {
		t.Fatalf("拆解必须六维齐全，实际 %+v", scored.Breakdown)
	}
	for _, item := range scored.Breakdown {
		expected, ok := want[item.Key]
		if !ok {
			t.Fatalf("出现未知维度 %q", item.Key)
		}
		if item.Count != expected[0] || item.UnitDeduct != expected[1] || item.Deducted != expected[2] {
			t.Fatalf("%s 拆解应为 count=%d × %d = %d，实际 %+v",
				item.Key, expected[0], expected[1], expected[2], item)
		}
		if !item.Measured {
			t.Fatalf("%s 已实测却标成未测量: %+v", item.Key, item)
		}
	}
}

// 下限 0：扣分总和超过 100 时不得出现负分。
func TestScorePurityFloorsAtZeroAcrossDimensions(t *testing.T) {
	facts := purity.Facts{
		DatacenterASN: purity.Measurement{Status: purity.StatusHit, Count: 1},
		DNSBL:         purity.Measurement{Status: purity.StatusHit, Count: 6}, // −48
		Abuse:         purity.Measurement{Status: purity.StatusHit, Count: 4}, // −60
		RegCountry:    purity.Measurement{Status: purity.StatusHit, Count: 1}, // −10
	}
	result := check.NodeResult{
		Purity:      &check.Evidence{Status: "restricted", IP: "203.0.113.9", Detail: "代理头泄漏"}, // −30
		TorExit:     &check.TorVerdict{Status: check.TorHit, Detail: "命中"},                     // −20
		PurityFacts: &facts,
	}
	scored := ScorePurity(result)
	if scored.Score != 0 || scored.FinalScore != 0 {
		t.Fatalf("扣分总和超过 100 时必须下限 0，实际 %d/%d", scored.Score, scored.FinalScore)
	}
	if scored.Rating != "高风控" {
		t.Fatalf("0 分评级应为高风控，实际 %s", scored.Rating)
	}
	if scored.Available {
		t.Fatal("代理特征命中不能算可用")
	}
}

// 数据源给出超大条数时，纯净分与纯净度分项都必须有界：
// 分项不得超过权重（25），总分不得超过 100。旧实现里 count 乘法溢出会让
// 纯净分变成 108、纯净度分项变成 27，推荐结论凭空变好。
func TestHugeCountNeverInflatesRecommendation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"hit","count":9223372036854775807}`))
	}))
	defer server.Close()

	facts := (purity.Sources{DNSBL: purity.NewHTTPSource(purity.HTTPSourceConfig{
		URL: server.URL, Dimension: purity.DimDNSBL,
	})}).FactsFor(context.Background(), "203.0.113.9")

	result := healthyResult("n1")
	result.PurityFacts = &facts
	report := Evaluate(check.Job{ID: "run", Results: []check.NodeResult{result}}, DefaultThresholds(), DefaultWeights())

	all := append(append([]Candidate{}, report.Candidates...), report.NonCandidates...)
	if len(all) != 1 {
		t.Fatalf("应评估 1 个节点，实际 %d", len(all))
	}
	candidate := all[0]
	if candidate.Purity.Score < 0 || candidate.Purity.Score > 100 {
		t.Fatalf("纯净分必须落在 [0,100]，实际 %d", candidate.Purity.Score)
	}
	if candidate.PurityDim.Score > candidate.PurityDim.Max {
		t.Fatalf("纯净度分项不得超过权重：score=%v max=%v", candidate.PurityDim.Score, candidate.PurityDim.Max)
	}
	if candidate.Total > 100 {
		t.Fatalf("综合分不得超过 100，实际 %v", candidate.Total)
	}
}

// 畸形数据源响应（垃圾尾缀）不得变成「已测量未命中」：该维度留在未测量里，
// 纯净度必须标有限口径，而不是给出确定满分。
func TestMalformedSourceStaysUnmeasuredInRecommendation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"miss"}garbage`))
	}))
	defer server.Close()

	facts := (purity.Sources{DNSBL: purity.NewHTTPSource(purity.HTTPSourceConfig{
		URL: server.URL, Dimension: purity.DimDNSBL,
	})}).FactsFor(context.Background(), "203.0.113.9")

	result := healthyResult("n1")
	result.PurityFacts = &facts
	scored := ScorePurity(result)
	if !scored.Limited {
		t.Fatalf("DNSBL 未测量时必须标有限口径: %+v", scored)
	}
	found := false
	for _, item := range scored.Breakdown {
		if item.Key != purity.DimDNSBL {
			continue
		}
		found = true
		if item.Measured || item.Status == purity.StatusMiss || item.Deducted != 0 {
			t.Fatalf("畸形响应不得记为已测量未命中: %+v", item)
		}
	}
	if !found {
		t.Fatal("拆解必须包含 DNSBL 行")
	}
}

// UI-04（任务原文口径）：部分证据时「纯净度」维的解释必须写成上限，
// 且有限上限达到门槛不能认定真实下限达标——这类节点进非候选并带边界原因；
// 候选不足时界面显示未知/不达标，不得为保留候选冒充实测。
func TestPurityDetailMarksUpperBoundWhenLimited(t *testing.T) {
	partialResult := healthyResult("n1")
	partialResult.PurityFacts = nil
	partialResult.TorExit = nil
	partialReport := Evaluate(check.Job{ID: "r", Results: []check.NodeResult{partialResult}},
		DefaultThresholds(), DefaultWeights())
	if len(partialReport.Candidates) != 0 || len(partialReport.NonCandidates) != 1 {
		t.Fatalf("有限上限不得认定达标：候选 %d 非候选 %d", len(partialReport.Candidates), len(partialReport.NonCandidates))
	}
	partial := partialReport.NonCandidates[0]
	if !partial.Purity.Limited {
		t.Fatal("没有外部数据源事实时应有未测量维度")
	}
	if !strings.Contains(partial.PurityDim.Detail, "≤100") || !strings.Contains(partial.PurityDim.Detail, "上限") {
		t.Fatalf("有限口径的解释必须标成上限: %q", partial.PurityDim.Detail)
	}
	joined := strings.Join(partial.Reasons, "；")
	if !strings.Contains(joined, "上限") || !strings.Contains(joined, "不能证明真实下限") {
		t.Fatalf("非候选原因必须写明上界不得冒充达标: %q", joined)
	}

	// 六维全部实测：不再有上限语气，分数是确定结论，恢复为候选。
	facts := purity.Facts{
		DatacenterASN: purity.Measurement{Status: purity.StatusMiss},
		DNSBL:         purity.Measurement{Status: purity.StatusMiss},
		Abuse:         purity.Measurement{Status: purity.StatusMiss},
		RegCountry:    purity.Measurement{Status: purity.StatusMiss},
	}
	complete := healthyResult("n2")
	complete.TorExit = &check.TorVerdict{Status: check.TorMiss}
	complete.PurityFacts = &facts
	scored := Evaluate(check.Job{ID: "r2", Results: []check.NodeResult{complete}},
		DefaultThresholds(), DefaultWeights()).Candidates[0]
	if scored.Purity.Limited {
		t.Fatalf("六维全部实测不应再标有限口径: %+v", scored.Purity)
	}
	if strings.Contains(scored.PurityDim.Detail, "上限") {
		t.Fatalf("确定结论不应带上限语气: %q", scored.PurityDim.Detail)
	}
	if !strings.Contains(scored.PurityDim.Detail, "纯净分 100") {
		t.Fatalf("确定结论应写明确分数: %q", scored.PurityDim.Detail)
	}
}

// UI-04 五类输入的评估口径回归：完整→候选；有限→非候选+上界原因；
// unknown（未采到纯净度证据）→非候选；legacy（旧结果无 purityFacts 字段，
// 等价有限口径）→非候选+上界原因；纯度不可用（available=false）→非候选。
func TestEvaluatePurityInputClassesFrontBackConsistent(t *testing.T) {
	facts := purity.Facts{
		DatacenterASN: purity.Measurement{Status: purity.StatusMiss},
		DNSBL:         purity.Measurement{Status: purity.StatusMiss},
		Abuse:         purity.Measurement{Status: purity.StatusMiss},
		RegCountry:    purity.Measurement{Status: purity.StatusMiss},
	}
	evaluate := func(result check.NodeResult) (int, int, string) {
		report := Evaluate(check.Job{ID: "r", Results: []check.NodeResult{result}},
			DefaultThresholds(), DefaultWeights())
		reasons := ""
		for _, item := range append(report.Candidates, report.NonCandidates...) {
			reasons = strings.Join(item.Reasons, "；")
		}
		return len(report.Candidates), len(report.NonCandidates), reasons
	}

	// 完整：候选
	complete := healthyResult("n1")
	complete.TorExit = &check.TorVerdict{Status: check.TorMiss}
	complete.PurityFacts = &facts
	if candidates, _, _ := evaluate(complete); candidates != 1 {
		t.Fatalf("完整实测应为候选")
	}

	// 有限：非候选 + 上界原因
	limited := healthyResult("n2")
	limited.PurityFacts = nil
	limited.TorExit = nil
	candidates, nonCandidates, reasons := evaluate(limited)
	if candidates != 0 || nonCandidates != 1 || !strings.Contains(reasons, "上限") {
		t.Fatalf("有限口径不得认定达标: %d/%d %q", candidates, nonCandidates, reasons)
	}

	// unknown：未采到纯净度证据
	unknown := healthyResult("n3")
	unknown.Purity = nil
	unknown.PurityFacts = nil
	unknown.TorExit = nil
	if candidates, _, _ := evaluate(unknown); candidates != 0 {
		t.Fatalf("unknown 纯净度不得成为候选")
	}

	// legacy：旧结果 payload 没有 PurityFacts（与有限同口径）
	legacy := healthyResult("n4")
	legacy.PurityFacts = nil
	if candidates, nonCandidates, reasons := evaluate(legacy); candidates != 0 || !strings.Contains(reasons, "上限") {
		t.Fatalf("legacy 结果按有限口径处理: %d/%d %q", candidates, nonCandidates, reasons)
	}

	// 纯度不可用：代理头泄漏
	unavailable := healthyResult("n5")
	unavailable.Purity = &check.Evidence{Status: "restricted", Detail: "代理头泄漏：x-forwarded-for"}
	unavailable.TorExit = &check.TorVerdict{Status: check.TorMiss}
	unavailable.PurityFacts = &facts
	if candidates, _, reasons := evaluate(unavailable); candidates != 0 || !strings.Contains(reasons, "基础纯度") {
		t.Fatalf("基础纯度未通过不得成为候选: %q", reasons)
	}
}
