package check

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// 本文件是 Word 表14「新建检查弹窗」与 5.2.2④「出口漂移判定」的引擎侧口径：
// 运行模式、检查范围、检查项、测速体积与漂移文案。默认值逐字对齐 Word，
// 界面不传也必须得到同一份默认语义（历史调用方只带 nodeIds/speedTest）。

// RunMode 是检查任务的执行方式（Word 表14：增量 / 全量刷新 / 离线重算）。
//
// 三者的网络与缓存边界是本任务的核心语义，必须显式区分：
//   - incremental（默认）：复用 IP 画像缓存（ipCacheDays）与名单缓存（torListHours），
//     窗口内不重复拉取；窗口外照常刷新；
//   - full-refresh：**绕过** IP 画像缓存并强制刷新名单，再按新名单重新判定；
//   - offline-recalc：只消费本地缓存，不发起任何网络请求；缓存缺失时结论是
//     unknown（「没有本地缓存」），绝不退回在线探测。
type RunMode string

const (
	// RunModeIncremental 复用 IP 画像缓存。
	RunModeIncremental RunMode = "incremental"
	// RunModeFullRefresh 绕过画像缓存并刷新名单。
	RunModeFullRefresh RunMode = "full-refresh"
	// RunModeOfflineRecalc 只消费本地缓存，全程离线。
	RunModeOfflineRecalc RunMode = "offline-recalc"
)

// DefaultRunMode 是 Word 表14 的默认值：增量。
func DefaultRunMode() RunMode { return RunModeIncremental }

// ParseRunMode 把请求里的字符串收窄成三种合法模式；空串按默认值处理。
// 不认识的模式一律报错——静默回退成增量会把「全量刷新」跑成「用旧缓存」。
func ParseRunMode(raw string) (RunMode, error) {
	mode := RunMode(strings.TrimSpace(raw))
	switch mode {
	case "":
		return DefaultRunMode(), nil
	case RunModeIncremental, RunModeFullRefresh, RunModeOfflineRecalc:
		return mode, nil
	default:
		return "", fmt.Errorf("check: 运行模式 %q 不认识（可选 incremental / full-refresh / offline-recalc）", raw)
	}
}

// Label 是界面展示用的中文名。
func (m RunMode) Label() string {
	switch m {
	case RunModeFullRefresh:
		return "全量刷新"
	case RunModeOfflineRecalc:
		return "离线重算"
	default:
		return "增量"
	}
}

// UsesNetwork 表示这种模式是否允许发起网络请求。
func (m RunMode) UsesNetwork() bool { return m != RunModeOfflineRecalc }

// ReusesProfileCache 表示这种模式是否允许复用已落库的 IP 画像。
func (m RunMode) ReusesProfileCache() bool { return m != RunModeFullRefresh }

// ScopeKind 是检查范围的四种口径（Word 表14：全部节点 / 按订阅 / 按地区 / 手动选择）。
type ScopeKind string

const (
	// ScopeAll 全部可用节点（默认）。
	ScopeAll ScopeKind = "all"
	// ScopeSubscription 按订阅收窄。
	ScopeSubscription ScopeKind = "subscription"
	// ScopeRegion 按地区收窄。
	ScopeRegion ScopeKind = "region"
	// ScopeManual 手动勾选的节点清单。
	ScopeManual ScopeKind = "manual"
)

// Scope 是一次检查覆盖哪些节点的结构化描述。
//
// 它必须跟着任务一起落库：报告里的「范围」列与「对比上次同范围检查」都靠它，
// 只把节点清单算出来而不记录口径，等于事后无法解释「这次为什么只跑了 3 个」。
type Scope struct {
	Kind           ScopeKind `json:"kind"`
	SubscriptionID string    `json:"subscriptionId,omitempty"`
	Regions        []string  `json:"regions,omitempty"`
	NodeIDs        []string  `json:"nodeIds,omitempty"`
}

// DefaultScope 是 Word 表14 的默认值：全部节点。
func DefaultScope() Scope { return Scope{Kind: ScopeAll} }

// Normalize 校验并清洗范围描述。
//
// 反向要求同样重要：声明「全部节点」却带着 subscriptionId / regions / nodeIds，
// 说明调用方两处口径不一致——这里直接拒绝，避免「界面显示全部、实际只跑一个订阅」。
func (s Scope) Normalize() (Scope, error) {
	out := Scope{
		Kind:           ScopeKind(strings.TrimSpace(string(s.Kind))),
		SubscriptionID: strings.TrimSpace(s.SubscriptionID),
		Regions:        dedupeTrim(s.Regions),
		NodeIDs:        dedupeTrim(s.NodeIDs),
	}
	if out.Kind == "" {
		out.Kind = ScopeAll
	}
	switch out.Kind {
	case ScopeAll:
		if out.SubscriptionID != "" || len(out.Regions) > 0 || len(out.NodeIDs) > 0 {
			return Scope{}, fmt.Errorf("check: 检查范围是「全部节点」，不应携带订阅 / 地区 / 节点清单")
		}
	case ScopeSubscription:
		if out.SubscriptionID == "" {
			return Scope{}, fmt.Errorf("check: 检查范围是「按订阅」但没给订阅")
		}
		out.Regions, out.NodeIDs = nil, nil
	case ScopeRegion:
		out.Regions = normalizeRegionCodes(s.Regions)
		if len(out.Regions) == 0 {
			return Scope{}, fmt.Errorf("check: 检查范围是「按地区」但没选地区")
		}
		out.SubscriptionID, out.NodeIDs = "", nil
	case ScopeManual:
		if len(out.NodeIDs) == 0 {
			return Scope{}, fmt.Errorf("check: 检查范围是「手动选择」但没选节点")
		}
		out.SubscriptionID, out.Regions = "", nil
	default:
		return Scope{}, fmt.Errorf("check: 检查范围 %q 不认识（可选 all / subscription / region / manual）", s.Kind)
	}
	return out, nil
}

// Label 是界面展示用的中文名（带参数时给出可复核的收窄口径）。
func (s Scope) Label() string {
	switch s.Kind {
	case ScopeSubscription:
		return "按订阅"
	case ScopeRegion:
		return "按地区"
	case ScopeManual:
		return "手动选择"
	default:
		return "全部节点"
	}
}

// 检查项常量：与 Word 表14 的四个复选项一一对应。
const (
	ItemAI        = "ai"
	ItemStreaming = "streaming"
	ItemPurity    = "purity"
	ItemSpeed     = "speed"
)

// DefaultCheckItems 是 Word 表14 的默认勾选：AI / 流媒体 / 纯净度，测速不勾。
func DefaultCheckItems() []string {
	return []string{ItemAI, ItemStreaming, ItemPurity}
}

// NormalizeCheckItems 校验检查项并固定顺序。
//
// 空清单按默认三项处理（老调用方只传 speedTest 时的兼容口径）；出现不认识的
// 检查项直接报错——把拼错的 "purity2" 静默忽略，用户会以为纯净度跑了。
func NormalizeCheckItems(items []string) ([]string, error) {
	if len(items) == 0 {
		return DefaultCheckItems(), nil
	}
	seen := map[string]bool{}
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		switch item {
		case ItemAI, ItemStreaming, ItemPurity, ItemSpeed:
			seen[item] = true
		case "":
			continue
		default:
			return nil, fmt.Errorf("check: 检查项 %q 不认识（可选 ai / streaming / purity / speed）", raw)
		}
	}
	out := make([]string, 0, len(seen))
	for _, item := range []string{ItemAI, ItemStreaming, ItemPurity, ItemSpeed} {
		if seen[item] {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("check: 至少要选一个检查项")
	}
	return out, nil
}

// OptionsFromItems 把检查项清单翻译成执行器开关。
func OptionsFromItems(items []string) (Options, error) {
	normalized, err := NormalizeCheckItems(items)
	if err != nil {
		return Options{}, err
	}
	options := Options{}
	for _, item := range normalized {
		switch item {
		case ItemAI:
			options.AI = true
		case ItemStreaming:
			options.Streaming = true
		case ItemPurity:
			options.Purity = true
		case ItemSpeed:
			options.SpeedTest = true
		}
	}
	return options, nil
}

// Items 反向给出这次任务真正开启的检查项（旧任务没有 items 字段时按开关推导）。
func (o Options) Items() []string {
	items := make([]string, 0, 4)
	if o.AI {
		items = append(items, ItemAI)
	}
	if o.Streaming {
		items = append(items, ItemStreaming)
	}
	if o.Purity {
		items = append(items, ItemPurity)
	}
	if o.SpeedTest {
		items = append(items, ItemSpeed)
	}
	return items
}

// 测速体积（Word 表14：10 MB / 25 MB / 50 MB，默认 10 MB）。
const (
	// SpeedVolumeDefaultMB 是默认单节点下载量。
	SpeedVolumeDefaultMB = 10
	// bytesPerMB 用十进制 MB：设置页默认端点就是 bytes=10000000，
	// 与「10 MB」在界面与请求上保持同一个数。
	bytesPerMB = 1_000_000
)

// allowedSpeedVolumes 是 Word 给出的三档；别的值一律拒绝。
var allowedSpeedVolumes = map[int]bool{10: true, 25: true, 50: true}

// NormalizeSpeedVolumeMB 校验单节点下载量；0（未传）按默认 10 MB。
func NormalizeSpeedVolumeMB(mb int) (int, error) {
	if mb == 0 {
		return SpeedVolumeDefaultMB, nil
	}
	if !allowedSpeedVolumes[mb] {
		return 0, fmt.Errorf("check: 测速体积 %d MB 不在 10 / 25 / 50 MB 之内", mb)
	}
	return mb, nil
}

// SpeedVolumeBytes 把 MB 换算成测速要读的字节数。
func SpeedVolumeBytes(mb int) int {
	if mb <= 0 {
		mb = SpeedVolumeDefaultMB
	}
	return mb * bytesPerMB
}

// 出口漂移的固定文案（Word 5.2.2④ 逐字口径）。
const (
	// DriftMessageChanged 是出口变化时的说明：必须点明「纯净度已重新计算」，
	// 否则用户会以为分数还是上一次的。
	DriftMessageChanged = "本次检查检测到 IP 变化，纯净度已重新计算"
	// DriftMessageSame 是出口一致时的说明。
	DriftMessageSame = "与上次检查一致"
)

// Drift 是同一节点相邻两次已完成检查的出口 IP 对比。
//
// 只与「已完成」的检查比较：取消/失败任务里的半截结果不能当基线，
// 否则一次中途取消就会让下一个任务误报漂移。
type Drift struct {
	PreviousExitIP string `json:"previousExitIp,omitempty"`
	Changed        bool   `json:"changed"`
	Message        string `json:"message"`
}

// ExitRecord 是一条「某节点某次已完成检查的出口 IP」记录。
type ExitRecord struct {
	NodeID    string    `json:"nodeId"`
	RunID     string    `json:"runId"`
	ExitIP    string    `json:"exitIp"`
	CheckedAt time.Time `json:"checkedAt"`
}

// ExitHistory 是出口历史的读写口（实现在装配层，check 不依赖 store）。
type ExitHistory interface {
	// LastExit 返回该节点最近一次已完成检查的出口；没有记录时 ok=false。
	LastExit(ctx context.Context, nodeID string) (ExitRecord, bool)
	// RecordExit 落一条已完成检查的出口记录。
	RecordExit(ctx context.Context, record ExitRecord) error
}

// OfflineCache 是离线重算的唯一数据来源：同一节点上一次已完成的检查结果。
//
// 返回的 runID 只用于说明「这份缓存来自哪次检查」，不参与评分。
type OfflineCache interface {
	CachedResult(ctx context.Context, nodeID string) (result NodeResult, runID string, ok bool)
}

// projectOffline 把缓存结果按【本次选择的检查项】投影成一条离线重算结果。
//
// f623 ②（原 ab540）缺陷：旧实现整包复用缓存——未选维度（如 AI）照搬进结果、
// 节点汇总沿用旧 ok，即使本次所选维度在缓存里根本不存在（AI-only 缓存 +
// purity-only 重算仍报 ok 的误报成功）。
// 投影规则：
//   - 未选维度：字段清空，绝不冒充本次测量；
//   - 已选维度：用缓存证据；缓存缺失 ⇒ 明确 unknown（不联网补测）；
//   - 汇总 Status 按【投影后的结果】用与在线一致的 summarize 重算，不复制旧
//     聚合；存在缺失维度时整体降级 unknown 并在 Error 写明缺口；
//   - 出口/身份是通用元数据：ExitIP 保留；TorExit 属纯净度画像链路，仅在选中
//     purity 时保留；Recalculated/CacheRunID 明确重算归属；
//   - 缓存对象不得被修改（同一缓存可能服务多次重算）：证据一律浅拷贝。
// 有限来源纯净分的测量边界不变：缓存证据经 Recalculated 标记说明「结论是
// 复用的」，评分层既有边界继续生效。
func projectOffline(cached NodeResult, spec Spec, runID string) NodeResult {
	out := NodeResult{
		NodeID:       cached.NodeID,
		NodeName:     cached.NodeName,
		Protocol:     cached.Protocol,
		ExitIP:       cached.ExitIP, // 元数据保留（投影不改写其字段）
		Recalculated: true,
		CacheRunID:   runID,
	}
	selected := map[string]bool{}
	for _, item := range spec.CheckItems {
		selected[item] = true
	}
	missing := []string{}
	unknownEvidence := func(detail string) *Evidence {
		return &Evidence{Status: "unknown", Detail: detail}
	}
	cacheMiss := "缓存缺少本次所选维度证据"

	if selected[ItemAI] {
		if len(cached.AI) > 0 {
			out.AI = make(map[string]*Evidence, len(cached.AI))
			for key, value := range cached.AI {
				if value == nil {
					continue
				}
				copied := *value
				out.AI[key] = &copied
			}
		} else {
			missing = append(missing, ItemAI)
			out.AI = map[string]*Evidence{}
		}
	}
	if selected[ItemStreaming] {
		if len(cached.Streaming) > 0 {
			out.Streaming = make(map[string]*Evidence, len(cached.Streaming))
			for key, value := range cached.Streaming {
				if value == nil {
					continue
				}
				copied := *value
				out.Streaming[key] = &copied
			}
		} else {
			missing = append(missing, ItemStreaming)
			out.Streaming = map[string]*Evidence{}
		}
	}
	if selected[ItemPurity] {
		if cached.Purity != nil {
			copied := *cached.Purity
			out.Purity = &copied
			out.PurityFacts = cached.PurityFacts
			out.TorExit = cached.TorExit
		} else {
			missing = append(missing, ItemPurity)
			out.Purity = unknownEvidence(cacheMiss + "（purity）")
		}
	}
	if selected[ItemSpeed] {
		if cached.Speed != nil {
			copied := *cached.Speed
			out.Speed = &copied
		} else {
			missing = append(missing, ItemSpeed)
			out.Speed = unknownEvidence(cacheMiss + "（speed）")
		}
	}

	// 汇总按投影后的结果重算（与在线同一 summarize 口径），不复制旧聚合。
	out.Status = summarize(out)
	if len(missing) > 0 {
		// 所选维度在缓存中缺失 ⇒ 如实未知，整体不得沿用旧 ok。
		out.Status = "unknown"
		out.Error = "离线重算：" + cacheMiss + "（" + strings.Join(missing, "/") + "）"
	}
	return out
}

func dedupeTrim(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// normalizeRegionCodes 把地区代码统一成大写并去重：HK / hk / " HK " 是同一个
// 地区，不统一大小写会让「按地区」明明选了却筛出空集。
func normalizeRegionCodes(values []string) []string {
	cleaned := dedupeTrim(values)
	for index, value := range cleaned {
		cleaned[index] = strings.ToUpper(value)
	}
	return cleaned
}
