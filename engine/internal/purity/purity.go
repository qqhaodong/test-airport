// Package purity 实现 Word 5.2.2① / 表9 的六维纯净度评分（100 分起扣、下限 0）。
//
// 六个扣分维度与口径（Word 表9「评分拆解」行）：
//   - 机房 ASN −25（单次）
//   - 代理 / VPN 特征 −30（单次）
//   - DNSBL 命中 −8/条（逐条计数）
//   - Tor 出口记录 −20（单次）
//   - 滥用投诉 −15/条（逐条计数）
//   - 注册国家与出口不一致 −10（单次）
//
// 三态语义（与 check.TorVerdict 的 hit/miss/unknown 同构）：
//   - hit：实测命中 → 按条扣分；
//   - miss：实测未命中 → 不扣分，计为「已测量」；
//   - unknown（及 stale-*）：未测量 → 既不产生确定满分也不产生扣除，
//     原样列入 Unmeasured。**任何数据源都不得把未知冒充未命中**。
//
// 总分 = max(0, 100 − Σ已测命中扣分)。六维全部未测量时没有确定总分：
// Score=0 且 Available=false，界面显示「—」而不是编造满分/0 分结论。
package purity

import (
	"net"
	"strconv"
)

// 扣分口径常量：改这里就等于改口径，公式测试会跟着失败。
const (
	DeductDatacenterASN = 25 // 机房 ASN（单次）
	DeductProxyVPN      = 30 // 代理 / VPN 特征（单次）
	DeductDNSBLPerHit   = 8  // DNSBL 每命中一条
	DeductTorExit       = 20 // Tor 出口记录（单次）
	DeductAbusePerItem  = 15 // 滥用投诉每条
	DeductRegCountry    = 10 // 注册国家与出口不一致（单次）
)

// maxDeduction 是单个维度能计入的最大扣分（等于起扣点 100）。
//
// 为什么需要它：DNSBL / 滥用投诉是逐条计数维度，扣分 = 单条扣分 × 条数。
// 条数来自外部数据源，一旦给出超大值（如 MaxInt），乘法会溢出成负数，
// 于是「扣分」反而把总分抬到 100 以上（复现：count=MaxInt、unit=8 → deducted=−8、
// 总分 108、评级「极净」，推荐层纯净度分项还会超过 25 的权重）。
// 因为起扣点是 100、下限是 0，任何 ≥100 的扣分与扣满 100 完全等价，
// 所以统一饱和到 100：既不会溢出，也不让单维扣分无界。
const maxDeduction = 100

// deductFor 计算单维扣分，饱和到 [0, maxDeduction]。
//
// 用「先比上限再相乘」避免乘法本身溢出：unit ≤ 30、count 任意大都不会越界。
func deductFor(unit, count int) int {
	if unit <= 0 || count <= 0 {
		return 0
	}
	if count > maxDeduction/unit {
		return maxDeduction
	}
	return unit * count
}

// 测量状态常量（与 check.TorVerdict 的协议值保持一致）。
const (
	StatusHit       = "hit"
	StatusMiss      = "miss"
	StatusUnknown   = "unknown"
	StatusStaleHit  = "stale-hit"
	StatusStaleMiss = "stale-miss"
)

// 维度键（合同/界面按 key 对齐）。
const (
	DimDatacenterASN = "datacenter-asn"
	DimProxyVPN      = "proxy-vpn"
	DimDNSBL         = "dnsbl"
	DimTorExit       = "tor-exit"
	DimAbuse         = "abuse"
	DimRegCountry    = "reg-country"
)

// IP 类型键与标签（Word 表9「IP 类型」行；ASN 未测量时不得冒充住宅）。
const (
	IPTypeDatacenter = "datacenter"
	IPTypeResidential = "residential"
	IPTypeLocal      = "local"
	IPTypeUnknown    = "unknown"

	IPTypeLabelDatacenter  = "机房 IP"
	IPTypeLabelResidential = "住宅 IP"
	IPTypeLabelLocal       = "本地·内网（不判住宅）"
	IPTypeLabelUnknown     = "未知（未测量）"
)

// 评级键与标签（Word 表9「评级」行：≥90 极净 / 70–89 干净 / 40–69 一般 / <40 高风控）。
const (
	RatingExtremeClean = "extreme-clean"
	RatingClean        = "clean"
	RatingFair         = "fair"
	RatingHighRisk     = "high-risk"
	RatingUnknown      = "unknown"

	RatingLabelExtremeClean = "极净"
	RatingLabelClean        = "干净"
	RatingLabelFair         = "一般"
	RatingLabelHighRisk     = "高风控"
	RatingLabelUnknown      = "—"
)

// Measurement 是单个维度的一次测量事实。
//
// hit/miss 是「已测量」；unknown 与 stale-* 是「未测量」——stale-* 只为
// 保留陈旧名单的如实说明（不扣分、不冒充实测），评分上与 unknown 同待遇。
type Measurement struct {
	Status string `json:"status"`
	Count  int    `json:"count,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Unknown 返回未测量事实。
func Unknown(detail string) Measurement {
	return Measurement{Status: StatusUnknown, Detail: detail}
}

// measured 判断该测量是否构成实测结论（hit/miss 才算）。
func (m Measurement) measured() bool {
	return m.Status == StatusHit || m.Status == StatusMiss
}

// Input 是六维评分的全部输入事实。未测量的维度传 Unknown——绝不传 miss。
type Input struct {
	// IP 是被判定的出口 IP（用于「本地·内网（不判住宅）」识别）。
	IP           string
	DatacenterASN Measurement
	ProxyVPN      Measurement
	DNSBL         Measurement
	TorExit       Measurement
	Abuse         Measurement
	RegCountry    Measurement
}

// Facts 是四个外部数据源维度的测量集合（代理/VPN 与 Tor 走既有链路）。
type Facts struct {
	DatacenterASN Measurement `json:"datacenterAsn"`
	DNSBL         Measurement `json:"dnsbl"`
	Abuse         Measurement `json:"abuse"`
	RegCountry    Measurement `json:"regCountry"`
}

// UnknownFacts 返回全未测量的外部维度集合（fail-closed 的默认值）。
func UnknownFacts(detail string) Facts {
	return Facts{
		DatacenterASN: Unknown(detail),
		DNSBL:         Unknown(detail),
		Abuse:         Unknown(detail),
		RegCountry:    Unknown(detail),
	}
}

// Item 是评分拆解里的一行（Word 表9「评分拆解」）。
//
// Measured=false 的行是未测量维度：不产生确定满分也不产生扣除。
// Count/UnitDeduct/Deducted 让「逐条计数」可复核（如 DNSBL 3 条 → 8×3=24）。
// Deducted 恒在 [0, maxDeduction]：条数极大时按扣满 100 计（下限 0 等价），
// 因此 Count × UnitDeduct 与 Deducted 只在 Deducted<100 时严格相等。
type Item struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	Measured   bool   `json:"measured"`
	Count      int    `json:"count"`
	UnitDeduct int    `json:"unitDeduct"`
	Deducted   int    `json:"deducted"`
	Detail     string `json:"detail"`
}

// Result 是结构化的纯净度评分输出（与 contracts.PurityScore 一一对应）。
//
// FinalScore 恒等于 Score（Word 表9「最终得分」行：与顶部纯净分一致）。
//
// 三种语义必须靠字段区分，不能只看 Score：
//   - Measured=false：六维全未测量，Score=0 只是占位（界面「—」）；
//   - Measured=true 且 Limited=true：仍有维度未测量。未测量维度只可能扣分、
//     不可能加分，所以此时的 Score/Rating 是**上限**而不是确定结论；
//     界面必须显示成「≤N」并把未测量维度并列出来；
//   - Limited=false：六维全部实测，Score/Rating 才是确定结论。
type Result struct {
	Score      int `json:"score"`
	FinalScore int `json:"finalScore"`
	// Measured 表示「有没有可说的分数」：至少一个维度实测过才为 true。
	// 全未测量时 Score=0 只是占位，界面必须显示「—」而不是 0 分或满分。
	Measured  bool `json:"measured"`
	// Available 保留既有语义：基础纯度（出口一致 + 无代理头泄漏）实测干净。
	Available bool `json:"available"`
	// Limited=true 表示 Score/Rating 是上限（还有维度未测量），不是确定结论。
	Limited     bool     `json:"limited"`
	Rating      string   `json:"rating"`
	RatingKey   string   `json:"ratingKey"`
	IPType      string   `json:"ipType"`
	IPTypeLabel string   `json:"ipTypeLabel"`
	Basis       []string `json:"basis"`
	Deductions  []string `json:"deductions"`
	Unmeasured  []string `json:"unmeasured"`
	Breakdown   []Item   `json:"breakdown"`
}

// 六个维度的展示标签（与 Word 表9 扣分口径逐字一致；也是 Unmeasured 行文案）。
const (
	labelDatacenterASN = "机房 ASN（−25）"
	labelProxyVPN      = "代理 / VPN 特征（−30）"
	labelDNSBL         = "DNSBL 命中（−8/条）"
	labelTorExit       = "Tor 出口记录（−20）"
	labelAbuse         = "滥用投诉（−15/条）"
	labelRegCountry    = "注册国与出口一致性（−10）"
)

// Score 按 100 分起扣、下限 0 计算纯净分，并给出评级、IP 类型与完整拆解。
//
// 规则（Word 5.2.2①）：
//  1. 只有实测命中（hit）才扣分；DNSBL/滥用逐条计数，其余单次；
//  2. 未测量维度不计入扣分，也不记 0 分——原样列入 Unmeasured 且
//     Breakdown 行 Measured=false（未知与已测量在结构上可区分）；
//  3. 六维全部未测量 → 没有确定总分：Score=0、Measured=false、Available=false，
//     不产生确定满分/扣除（界面据此显示「—」）；
//  4. Available 保持既有语义：基础纯度（出口一致 + 无代理头泄漏）实测
//     干净才算可用（推荐层门槛沿用该标志）。
func Score(in Input) Result {
	items := []Item{
		itemFor(DimDatacenterASN, labelDatacenterASN, in.DatacenterASN, DeductDatacenterASN, 1),
		itemFor(DimProxyVPN, labelProxyVPN, in.ProxyVPN, DeductProxyVPN, 1),
		itemFor(DimDNSBL, labelDNSBL, in.DNSBL, DeductDNSBLPerHit, 0),
		itemFor(DimTorExit, labelTorExit, in.TorExit, DeductTorExit, 1),
		itemFor(DimAbuse, labelAbuse, in.Abuse, DeductAbusePerItem, 0),
		itemFor(DimRegCountry, labelRegCountry, in.RegCountry, DeductRegCountry, 1),
	}

	result := Result{
		Basis:      []string{},
		Deductions: []string{},
		Unmeasured: []string{},
		Breakdown:  items,
	}

	total := 100
	measuredCount := 0
	for _, item := range items {
		if !item.Measured {
			result.Unmeasured = append(result.Unmeasured, item.Label)
			continue
		}
		measuredCount++
		total -= item.Deducted
		if item.Deducted > 0 {
			result.Deductions = append(result.Deductions, deductionText(item, in))
		}
	}
	// 下限 0：扣满就到底。上限 100 是兜底——单维扣分已在 itemFor 里饱和，
	// 这里再夹一次，保证「扣分只减不增」这条不变式不会被任何输入破坏。
	if total < 0 {
		total = 0
	}
	if total > 100 {
		total = 100
	}

	// 实测依据（miss 也是实测——「已测量的未命中」与「未测量」必须可区分）。
	result.Basis = appendBasis(result.Basis, in)

	// 基础纯度实测干净才算「可用」（保留既有语义：受限/缺失都不算可用）。
	result.Available = in.ProxyVPN.Status == StatusMiss

	if measuredCount == 0 {
		// 全未测量：没有确定总分。Score=0 只是「无结论」占位，
		// Available=false 且不给评级——界面显示「—」。
		result.Score = 0
		result.FinalScore = 0
		result.Rating = RatingLabelUnknown
		result.RatingKey = RatingUnknown
	} else {
		result.Score = total
		result.FinalScore = total
		result.Rating, result.RatingKey = ratingFor(total)
	}
	result.Limited = len(result.Unmeasured) > 0
	result.Measured = measuredCount > 0
	result.IPType, result.IPTypeLabel = ipTypeFor(in.IP, in.DatacenterASN)
	return result
}

// itemFor 把一次测量折成拆解行；perHit=false 表示单次扣分维度。
func itemFor(key, label string, m Measurement, unit int, single int) Item {
	item := Item{Key: key, Label: label, Status: m.Status, Detail: m.Detail, UnitDeduct: unit}
	if single > 0 {
		item.Count = 1
	} else if m.Status == StatusHit {
		item.Count = m.Count
	}
	switch {
	case !m.measured():
		// 未测量（unknown / stale-*）：不产生确定满分也不产生扣除。
		// stale-* 保留原状态值供界面展示「基于陈旧名单」，但按未测量计。
		item.Measured = false
		item.Count = 0
		item.Deducted = 0
		return item
	case m.Status == StatusMiss:
		item.Measured = true
		item.Deducted = 0
		return item
	default: // hit
		item.Measured = true
		if single > 0 {
			item.Deducted = deductFor(unit, 1)
		} else {
			if item.Count < 1 {
				// hit 却数不出条数 = 数据源违约（逐条计数维度必须带 count）。
				// fail-closed：按未测量处理，绝不按 0 条冒充未命中、也不虚扣。
				item.Measured = false
				item.Status = StatusUnknown
				item.Deducted = 0
				if item.Detail == "" {
					item.Detail = "数据源未给出命中条数，按未测量处理"
				}
				return item
			}
			// 饱和计算：超大条数只会让这一维扣满 100，不会溢出成负扣分。
			item.Deducted = deductFor(unit, item.Count)
		}
		return item
	}
}

// deductionText 生成拆解行的扣分说明（逐条计数维度写明条数与合计）。
func deductionText(item Item, in Input) string {
	switch item.Key {
	case DimDatacenterASN:
		return labelDatacenterASN + "：" + detailOr(item.Detail, "出口 ASN 判定为机房")
	case DimProxyVPN:
		// 保留既有文案（回归测试按「代理特征泄漏」检索）。
		return "代理特征泄漏（−30）：" + detailOr(item.Detail, "发现代理/VPN 特征")
	case DimDNSBL:
		return labelDNSBL + "：命中 " + strconv.Itoa(item.Count) + " 条（共 −" + strconv.Itoa(item.Deducted) + "）：" +
			detailOr(item.Detail, "命中 DNSBL 名单")
	case DimTorExit:
		return labelTorExit + "：" + detailOr(item.Detail, "命中 Tor 出口名单")
	case DimAbuse:
		return labelAbuse + "：" + strconv.Itoa(item.Count) + " 条（共 −" + strconv.Itoa(item.Deducted) + "）：" +
			detailOr(item.Detail, "存在滥用投诉记录")
	case DimRegCountry:
		return labelRegCountry + "：" + detailOr(item.Detail, "注册国家与出口不一致")
	default:
		return item.Label + "：" + item.Detail
	}
}

// appendBasis 把「已测量未命中」的实测依据写进 Basis（未知不写——不冒充实测）。
func appendBasis(basis []string, in Input) []string {
	if in.ProxyVPN.Status == StatusMiss {
		basis = append(basis, "两个独立接口出口一致", "头回显未发现代理头泄漏")
	}
	if in.TorExit.Status == StatusMiss {
		basis = append(basis, "出口 IP 未命中 Tor 出口名单（画像实测）")
	}
	if in.TorExit.Status == StatusStaleHit || in.TorExit.Status == StatusStaleMiss {
		basis = append(basis, "Tor 名单已陈旧（刷新失败），本次基于旧名单的判定不参与扣分")
	}
	if in.DatacenterASN.Status == StatusMiss {
		basis = append(basis, "机房 ASN 实测未命中（住宅口径）")
	}
	if in.DNSBL.Status == StatusMiss {
		basis = append(basis, "DNSBL 实测未命中")
	}
	if in.Abuse.Status == StatusMiss {
		basis = append(basis, "滥用投诉实测 0 条")
	}
	if in.RegCountry.Status == StatusMiss {
		basis = append(basis, "注册国家与出口一致（实测）")
	}
	return basis
}

// ratingFor 按 Word 表9 的分值段位联动评级。
func ratingFor(score int) (label, key string) {
	switch {
	case score >= 90:
		return RatingLabelExtremeClean, RatingExtremeClean
	case score >= 70:
		return RatingLabelClean, RatingClean
	case score >= 40:
		return RatingLabelFair, RatingFair
	default:
		return RatingLabelHighRisk, RatingHighRisk
	}
}

// ipTypeFor 判定出口类型：本地·内网优先（不判住宅），其次按机房 ASN 实测；
// ASN 未测量时保持未知——不得把未知冒充住宅（未命中）。
func ipTypeFor(ip string, asn Measurement) (key, label string) {
	if isLocalIP(ip) {
		return IPTypeLocal, IPTypeLabelLocal
	}
	switch asn.Status {
	case StatusHit:
		return IPTypeDatacenter, IPTypeLabelDatacenter
	case StatusMiss:
		return IPTypeResidential, IPTypeLabelResidential
	default:
		return IPTypeUnknown, IPTypeLabelUnknown
	}
}

// isLocalIP 识别本地/内网出口（私网、环回、链路本地、未指定地址）。
func isLocalIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	return parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast() ||
		parsed.IsLinkLocalMulticast() || parsed.IsUnspecified()
}

func detailOr(detail, fallback string) string {
	if detail != "" {
		return detail
	}
	return fallback
}
