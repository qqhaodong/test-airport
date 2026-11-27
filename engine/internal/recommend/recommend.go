// Package recommend 把一次检查结果按门槛与四维权重折成可解释的推荐结论。
//
// 口径来自 PRD 5.1.5「节点推荐 - 页面字段明细」：
//   - 门槛：AI 可用 ≥ N/3、Google 延迟 ≤ X ms、纯净分 ≥ Y、速度 ≥ Z Mbps；
//   - 综合分 = AI 40 + 延迟 25 + 纯净度 25 + 速度 10（合计 100）；
//   - AI 项 = AI 全通数 ÷ 3 × 40；延迟项 = max(0, 1 − 延迟 ÷ 600) × 25；
//   - 纯净项 = 纯净分 ÷ 100 × 25；速度项 = min(速度 ÷ 50, 1) × 10；
//   - 未测速时速度维不计，总分按其余三维 ÷ 0.9 回填；
//   - 排序 = 综合分降序，同分按纯净分；
//   - 候选资格 = 节点状态正常（ok）且已采到纯净度证据。
//
// 「没测」不等于「不合格」：未测速的节点照常入选，只是速度维不参与评分与门槛。
// 任何未通过门槛的节点都会带上人话原因，界面直接展示，不做黑箱打分。
package recommend

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/purity"
)

// Thresholds 是推荐门槛。字段名与前端 contracts 的 RecommendationThresholds 一致。
type Thresholds struct {
	AIMinAvailable int     `json:"aiMinAvailable"`
	AITotal        int     `json:"aiTotal"`
	MaxLatencyMS   int     `json:"maxLatencyMs"`
	MinPurity      int     `json:"minPurity"`
	MinSpeedMbps   float64 `json:"minSpeedMbps"`
}

// DefaultThresholds 与 PRD 默认值一致：AI ≥ 2/3、延迟 ≤ 300ms、纯净分 ≥ 70、速度 ≥ 2Mbps。
func DefaultThresholds() Thresholds {
	return Thresholds{AIMinAvailable: 2, AITotal: 3, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: 2}
}

// Weights 是「设置 · 评分与推荐」里的四维权重，合计必须为 100。
//
// 权重来自用户设置（settings.Scoring），不再写死在评分函数里：
// 保存 60/20/10/10 就必须真的按 60/20/10/10 算，否则界面上的「权重」只是装饰。
type Weights struct {
	AI      float64 `json:"ai"`
	Latency float64 `json:"latency"`
	Purity  float64 `json:"purity"`
	Speed   float64 `json:"speed"`
}

// DefaultWeights 与 PRD 默认值一致。
func DefaultWeights() Weights {
	return Weights{AI: WeightAI, Latency: WeightLatency, Purity: WeightPurity, Speed: WeightSpeed}
}

// Total 返回四项合计。
func (w Weights) Total() float64 { return w.AI + w.Latency + w.Purity + w.Speed }

// usable 判断这组权重是否可用来评分：合计不为 100 或某项为负就回落到默认口径，
// 绝不拿一份自相矛盾的权重算出「看起来正常」的分数。
func (w Weights) usable() bool {
	if w.AI <= 0 || w.Latency < 0 || w.Purity < 0 || w.Speed < 0 {
		return false
	}
	return w.Total() == 100
}

func (w Weights) resolved() Weights {
	if !w.usable() {
		return DefaultWeights()
	}
	return w
}

// 权重常量：改这里就等于改口径，测试会跟着失败。
const (
	WeightAI      = 40.0
	WeightLatency = 25.0
	WeightPurity  = 25.0
	WeightSpeed   = 10.0

	// LatencyZeroAt 是延迟项归零的点（600ms）。
	LatencyZeroAt = 600.0
	// SpeedFullAt 是速度项拿满的点（50Mbps）。
	SpeedFullAt = 50.0
	// SpeedMissingScale 是未测速时的回填系数：其余三维 ÷ 0.9。
	SpeedMissingScale = 0.9
)

// Dimension 是一维评分的拆解：分值、满分、是否参与、以及一句人话解释。
type Dimension struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Score    float64 `json:"score"`
	Max      float64 `json:"max"`
	Measured bool    `json:"measured"`
	Detail   string  `json:"detail"`
}

// Purity 是纯净分的完整结构化输出（与 Word 表9「节点详情 - 纯净度 Tab」逐字段对应）。
//
// 口径只有一处：purity.Score（六维、100 起扣、0 下限）。本包只负责把
// 「检查结果里的证据」翻译成 purity.Input，再把结果原样上送，不再自己算分——
// 此前这里另写了一套扣分（−30 / −70），与 Word 表9 的 −25 / −8 / −15 对不上。
//
// 字段语义（未知与已测量必须可区分）：
//   - Measured：有没有确定总分。false 时 Score=0 只是占位，界面显示「—」；
//   - Available：基础纯度（出口一致 + 无代理头泄漏）实测干净，权重维度据此参与评分；
//   - Limited：仍有维度未测量，Score 是「已测量部分」的分数，不是全量结论；
//   - Breakdown：六维逐条拆解，Measured=false 的行既不扣分也不代表未命中。
type Purity struct {
	Score       int           `json:"score"`
	FinalScore  int           `json:"finalScore"`
	Measured    bool          `json:"measured"`
	Available   bool          `json:"available"`
	Limited     bool          `json:"limited"`
	Rating      string        `json:"rating"`
	RatingKey   string        `json:"ratingKey"`
	IPType      string        `json:"ipType"`
	IPTypeLabel string        `json:"ipTypeLabel"`
	Basis       []string      `json:"basis"`
	Deductions  []string      `json:"deductions"`
	Unmeasured  []string      `json:"unmeasured"`
	Breakdown   []purity.Item `json:"breakdown"`
}

// Candidate 是一个候选节点的完整结论。
type Candidate struct {
	NodeID    string    `json:"nodeId"`
	NodeName  string    `json:"nodeName"`
	Protocol  string    `json:"protocol"`
	ExitIP    string    `json:"exitIp,omitempty"`
	Rank      int       `json:"rank"`
	Total     float64   `json:"total"`
	AI        Dimension `json:"ai"`
	Latency   Dimension `json:"latency"`
	PurityDim Dimension `json:"purityDimension"`
	Speed     Dimension `json:"speed"`
	Purity    Purity    `json:"purity"`
	LatencyMS int64     `json:"latencyMs"`
	Mbps      *float64  `json:"mbps,omitempty"`
	Eligible  bool      `json:"eligible"`
	Reasons   []string  `json:"reasons,omitempty"`
}

// Report 是一轮推荐的完整结论：候选 + 未通过门槛的节点（带原因）。
type Report struct {
	GeneratedAt   time.Time   `json:"generatedAt"`
	RunID         string      `json:"runId,omitempty"`
	RunFinishedAt time.Time   `json:"runFinishedAt,omitempty"`
	Thresholds    Thresholds  `json:"thresholds"`
	Evaluated     int         `json:"evaluated"`
	Eligible      int         `json:"eligible"`
	Candidates    []Candidate `json:"candidates"`
	NonCandidates []Candidate `json:"nonCandidates"`
	// Explain 说明整份报告的口径，避免界面自己编文案。
	Explain []string `json:"explain"`
}

// Evaluate 把一次已完成任务的节点结果折成推荐结论。
// run.Results 为空时返回空候选（界面给真实空态），不编造节点。
func Evaluate(job check.Job, thresholds Thresholds, weights Weights) Report {
	effective := weights.resolved()
	report := Report{
		GeneratedAt:   time.Now(),
		RunID:         job.ID,
		RunFinishedAt: job.FinishedAt,
		Thresholds:    thresholds,
		Candidates:    []Candidate{},
		NonCandidates: []Candidate{},
		Explain: []string{
			fmt.Sprintf("综合分 = AI 可用性 %g + 延迟 %g + 纯净度 %g + 下载速度 %g",
				effective.AI, effective.Latency, effective.Purity, effective.Speed),
			"未测速的节点不参与速度门槛，综合分按其余三维等比例回填（没测 ≠ 不合格）",
			"候选资格：节点状态正常（ok）且已采到纯净度证据；其余节点列出未入选原因",
		},
	}
	for _, result := range job.Results {
		candidate := evaluateOne(result, thresholds, effective)
		report.Evaluated++
		if candidate.Eligible {
			report.Candidates = append(report.Candidates, candidate)
		} else {
			report.NonCandidates = append(report.NonCandidates, candidate)
		}
	}
	// 综合分降序，同分按纯净分，再按节点 ID 保证稳定。
	sort.SliceStable(report.Candidates, func(i, j int) bool {
		a, b := report.Candidates[i], report.Candidates[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.Purity.Score != b.Purity.Score {
			return a.Purity.Score > b.Purity.Score
		}
		return a.NodeID < b.NodeID
	})
	for index := range report.Candidates {
		report.Candidates[index].Rank = index + 1
	}
	sort.SliceStable(report.NonCandidates, func(i, j int) bool {
		if report.NonCandidates[i].Total != report.NonCandidates[j].Total {
			return report.NonCandidates[i].Total > report.NonCandidates[j].Total
		}
		return report.NonCandidates[i].NodeID < report.NonCandidates[j].NodeID
	})
	report.Eligible = len(report.Candidates)
	return report
}

func evaluateOne(result check.NodeResult, thresholds Thresholds, weights Weights) Candidate {
	candidate := Candidate{
		NodeID:   result.NodeID,
		NodeName: result.NodeName,
		Protocol: result.Protocol,
	}
	if result.ExitIP != nil {
		candidate.ExitIP = result.ExitIP.IP
	}

	purity := ScorePurity(result)
	candidate.Purity = purity
	candidate.PurityDim = Dimension{
		Key:      "purity",
		Label:    "纯净度",
		Max:      weights.Purity,
		Measured: purity.Available,
		Detail:   purityDetail(purity),
	}
	if purity.Available {
		candidate.PurityDim.Score = round1(float64(purity.Score) / 100 * weights.Purity)
	}

	aiAvailable, aiTotal := aiCounts(result, thresholds.AITotal)
	candidate.AI = Dimension{
		Key:      "ai",
		Label:    "AI 可用性",
		Max:      weights.AI,
		Measured: aiTotal > 0,
		Detail:   aiDetail(result, aiAvailable, aiTotal),
	}
	if aiTotal > 0 {
		candidate.AI.Score = round1(float64(aiAvailable) / float64(aiTotal) * weights.AI)
	}

	latency, latencyOK := googleLatency(result)
	candidate.LatencyMS = latency
	candidate.Latency = Dimension{
		Key:      "latency",
		Label:    "延迟表现",
		Max:      weights.Latency,
		Measured: latencyOK,
		Detail:   latencyDetail(latency, latencyOK),
	}
	if latencyOK {
		ratio := 1 - float64(latency)/LatencyZeroAt
		if ratio < 0 {
			ratio = 0
		}
		candidate.Latency.Score = round1(ratio * weights.Latency)
	}

	speed, speedOK := measuredSpeed(result)
	candidate.Speed = Dimension{
		Key:      "speed",
		Label:    "下载速度",
		Max:      weights.Speed,
		Measured: speedOK,
		Detail:   speedDetail(speed, speedOK),
	}
	if speedOK {
		candidate.Mbps = &speed
		ratio := speed / SpeedFullAt
		if ratio > 1 {
			ratio = 1
		}
		candidate.Speed.Score = round1(ratio * weights.Speed)
	}

	total := candidate.AI.Score + candidate.Latency.Score + candidate.PurityDim.Score + candidate.Speed.Score
	if !speedOK && weights.Total()-weights.Speed > 0 {
		// 未测速时按剩余维度的满分等比例放回到 100：默认权重下就是 ÷ 0.9。
		total = total * 100 / (weights.Total() - weights.Speed)
	}
	if total > 100 {
		total = 100
	}
	candidate.Total = round1(total)

	candidate.Reasons = ineligibilityReasons(result, candidate, thresholds)
	candidate.Eligible = len(candidate.Reasons) == 0
	return candidate
}

// ineligibilityReasons 返回全部未通过项（不只第一条），便于界面完整解释。
func ineligibilityReasons(result check.NodeResult, candidate Candidate, thresholds Thresholds) []string {
	reasons := []string{}
	if result.Status != "ok" {
		reasons = append(reasons, "节点判定为「"+statusLabel(result.Status)+"」，状态非正常不参与推荐")
	}
	if !candidate.Purity.Available {
		if candidate.Purity.Measured {
			// 有实测但基础纯度没通过：不能说「没证据」，要说清是不合格。
			reasons = append(reasons, "基础纯度实测未通过（代理 / VPN 特征），纯净度不计入综合分")
		} else {
			reasons = append(reasons, "未采到纯净度证据，无法给出纯净分")
		}
	} else if candidate.Purity.Score < thresholds.MinPurity {
		reasons = append(reasons, joinText("纯净分 ", candidate.Purity.Score, " 低于门槛 ", thresholds.MinPurity))
	} else if candidate.Purity.Limited {
		// UI-04（任务原文口径）：Limited 时 Score 是「已测量部分」的上限——
		// 上限达到门槛不能证明真实下限达标，按「排除未充分测量值」处理，
		// 界面对这类节点明确显示未知/不达标，不得为保留候选冒充实测。
		reasons = append(reasons, joinText(
			"纯净分 ", candidate.Purity.Score, " 是有限口径上限（",
			len(candidate.Purity.Unmeasured), " 维未测量），不能证明真实下限达到门槛 ", thresholds.MinPurity))
	}
	aiAvailable, aiTotal := aiCounts(result, thresholds.AITotal)
	if aiAvailable < thresholds.AIMinAvailable {
		reasons = append(reasons, joinText("AI 可用 ", aiAvailable, "/", aiTotal, " 低于门槛 ", thresholds.AIMinAvailable, "/", aiTotal))
	}
	if !candidate.Latency.Measured {
		reasons = append(reasons, "缺少 Google generate_204 延迟证据")
	} else if candidate.LatencyMS > int64(thresholds.MaxLatencyMS) {
		reasons = append(reasons, joinText("Google 延迟 ", int(candidate.LatencyMS), " ms 超过门槛 ", thresholds.MaxLatencyMS, " ms"))
	}
	if candidate.Speed.Measured {
		if candidate.Mbps != nil && *candidate.Mbps < thresholds.MinSpeedMbps {
			reasons = append(reasons, "下载速度 "+formatFloat(*candidate.Mbps)+" Mbps 低于门槛 "+formatFloat(thresholds.MinSpeedMbps)+" Mbps")
		}
	}
	return reasons
}

// ScorePurity 把一次节点检查折成 Word 表9 的六维纯净度评分。
//
// 分工（本轮专项的核心）：
//   - 扣分口径、起扣点、下限、评级、IP 类型全部在 purity.Score 一处实现；
//   - 本函数只做「事实翻译」：把检查结果里的基础纯度证据、Tor 画像结论、
//     四个外部数据源事实，翻成 purity.Input 的六维测量值；
//   - 翻不出事实的维度一律送 unknown（未测量），绝不送 miss——
//     「没有数据」与「实测未命中」在 API、合同和界面上都必须能区分。
func ScorePurity(result check.NodeResult) Purity {
	scored := purity.Score(purityInput(result))
	return Purity{
		Score:       scored.Score,
		FinalScore:  scored.FinalScore,
		Measured:    scored.Measured,
		Available:   scored.Available,
		Limited:     scored.Limited,
		Rating:      scored.Rating,
		RatingKey:   scored.RatingKey,
		IPType:      scored.IPType,
		IPTypeLabel: scored.IPTypeLabel,
		Basis:       scored.Basis,
		Deductions:  scored.Deductions,
		Unmeasured:  scored.Unmeasured,
		Breakdown:   scored.Breakdown,
	}
}

// purityInput 把检查结果翻译成六维输入。
//
// 三组事实来源：
//  1. 代理 / VPN：基础纯度探针（两个独立接口出口一致 + 头回显无代理头泄漏）；
//  2. Tor：结构化 TorVerdict（hit/miss/unknown/stale-*）；
//  3. 机房 ASN / DNSBL / 滥用投诉 / 注册国：执行器采集的 PurityFacts。
func purityInput(result check.NodeResult) purity.Input {
	input := purity.Input{
		IP:       purityExitIP(result),
		ProxyVPN: proxyMeasurement(result.Purity),
		TorExit:  torMeasurement(result.TorExit),
	}
	facts := purity.UnknownFacts("本次检查未采集该维度")
	if result.PurityFacts != nil {
		facts = *result.PurityFacts
	}
	input.DatacenterASN = facts.DatacenterASN
	input.DNSBL = facts.DNSBL
	input.Abuse = facts.Abuse
	input.RegCountry = facts.RegCountry
	return input
}

// purityExitIP 取本次判定的出口 IP：优先纯度证据里的实测出口，其次出口 IP 证据。
func purityExitIP(result check.NodeResult) string {
	if result.Purity != nil && result.Purity.IP != "" {
		return result.Purity.IP
	}
	if result.ExitIP != nil {
		return result.ExitIP.IP
	}
	return ""
}

// proxyMeasurement 把基础纯度证据翻成「代理 / VPN 特征」维度。
//
//   - ok：实测未发现代理特征 → miss（已测量，不扣分）；
//   - restricted：实测发现代理头泄漏 → hit（单次 −30）；
//   - nil / unknown / blocked：没有正面证据 → unknown，不扣分也不冒充实测。
func proxyMeasurement(evidence *check.Evidence) purity.Measurement {
	if evidence == nil {
		return purity.Unknown("本次检查未采集基础纯度证据")
	}
	switch evidence.Status {
	case "ok":
		return purity.Measurement{Status: purity.StatusMiss, Detail: evidence.Detail}
	case "restricted":
		return purity.Measurement{Status: purity.StatusHit, Count: 1, Detail: evidence.Detail}
	default:
		return purity.Unknown("基础纯度探测未拿到正面证据（" + evidence.Status + "）")
	}
}

// torMeasurement 把结构化 Tor 画像结论翻成「Tor 出口记录」维度。
//
// unknown / nil / 空状态一律未测量：没有画像能力或名单未刷新都不能当「未命中」。
// stale-* 原样透传，purity 层按未测量处理并如实说明名单陈旧。
func torMeasurement(verdict *check.TorVerdict) purity.Measurement {
	if verdict == nil || verdict.Status == "" {
		return purity.Unknown("本次检查未采集 Tor 画像")
	}
	switch verdict.Status {
	case check.TorHit:
		return purity.Measurement{Status: purity.StatusHit, Count: 1, Detail: verdict.Detail}
	case check.TorMiss:
		return purity.Measurement{Status: purity.StatusMiss, Detail: verdict.Detail}
	case check.TorStaleHit:
		return purity.Measurement{Status: purity.StatusStaleHit, Count: 1, Detail: verdict.Detail}
	case check.TorStaleMiss:
		return purity.Measurement{Status: purity.StatusStaleMiss, Detail: verdict.Detail}
	default:
		return purity.Unknown(purityDetailOr(verdict.Detail, "Tor 画像不可用"))
	}
}

func purityDetailOr(detail, fallback string) string {
	if detail != "" {
		return detail
	}
	return fallback
}

// purityDetail 生成「纯净度」这一维的一句话解释。
//
// 有限口径必须说清楚缺哪几维：只说「纯净分 100」而不说「5 维未测量」，
// 就等于把未知冒充成满分。
func purityDetail(purity Purity) string {
	if !purity.Available {
		if len(purity.Deductions) > 0 {
			return "纯净度不可用：" + purity.Deductions[0]
		}
		if !purity.Measured {
			return "无纯净度证据（六维全部未测量）"
		}
		return "基础纯度未通过实测，纯净分不计入综合分"
	}
	// 还有维度未测量时，分数与评级都只是上限（未测量只可能扣分、不会加分），
	// 文案必须带「≤」与「上限」，不能写成确定的 100 分 · 极净。
	scoreText := "纯净分 " + intText(purity.Score)
	ratingText := purity.Rating
	if purity.Limited {
		scoreText = "纯净分 ≤" + intText(purity.Score) + "（上限）"
		ratingText = purity.Rating + "（上限）"
	}
	detail := scoreText + " · 评级 " + ratingText + " · " + purity.IPTypeLabel
	if len(purity.Unmeasured) > 0 {
		detail += "（有限口径：" + strings.Join(purity.Unmeasured, "、") + " 未测量，不计入扣分）"
	}
	return detail
}

func aiCounts(result check.NodeResult, declaredTotal int) (available int, total int) {
	total = declaredTotal
	if total <= 0 {
		total = len(result.AI)
	}
	for _, evidence := range result.AI {
		if evidence != nil && evidence.Status == "ok" {
			available++
		}
	}
	return available, total
}

func aiDetail(result check.NodeResult, available, total int) string {
	if len(result.AI) == 0 {
		return "没有 AI 探测结果"
	}
	return joinText("AI 全通 ", available, "/", total)
}

// googleLatency 只认「Google 生成 204 页面」探针的延迟。
//
// 不用 Gemini 的延迟顶替：Gemini 可达只证明 Gemini 那一项通，不等于 Google
// 全球连通；两者是独立指标，缺 Google 证据就如实标成未测量（维度不计分、
// 原因写清楚），不能静默换成另一个服务的数字。
func googleLatency(result check.NodeResult) (int64, bool) {
	if result.Google != nil && result.Google.Status == "ok" && result.Google.LatencyMS > 0 {
		return result.Google.LatencyMS, true
	}
	return 0, false
}

func latencyDetail(latencyMS int64, ok bool) string {
	if !ok {
		return "缺少 Google 204 探针延迟证据"
	}
	return joinText("Google 延迟 ", int(latencyMS), " ms（600ms 归零）")
}

func measuredSpeed(result check.NodeResult) (float64, bool) {
	if result.Speed == nil || result.Speed.Status != "ok" || result.Speed.Mbps <= 0 {
		return 0, false
	}
	return result.Speed.Mbps, true
}

func speedDetail(mbps float64, ok bool) string {
	if !ok {
		return "未测速：该维不计，总分按其余三维 ÷ 0.9 回填"
	}
	return formatFloat(mbps) + " Mbps（50Mbps 拿满）"
}

func statusLabel(status string) string {
	switch status {
	case "ok":
		return "正常"
	case "restricted":
		return "受限"
	case "blocked":
		return "拦截"
	case "unknown":
		return "无法判定"
	default:
		return status
	}
}
