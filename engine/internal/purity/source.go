package purity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Source 是单个扣分维度的本地数据源接口。
//
// fail-closed 约定（Word 5.2.2①「维度来源缺失时不计入扣分」+ 任务验收
// 「无任何数据源把未知冒充未命中」）：
//   - 数据不可得（未配置、网络失败、响应异常、字段缺失）→ 返回 error 或
//     Status=unknown 的测量值，评分层按未测量处理；
//   - **绝不允许**把「查不到」写成 miss（未命中）——miss 只能来自实测。
//
// 逐条计数维度（DNSBL、滥用投诉）的 hit 必须带 Count ≥ 1；数不出条数
// 一律按未测量处理（见 Score），不虚扣也不冒充 0 条。
type Source interface {
	Lookup(ctx context.Context, ip string) (Measurement, error)
}

// Sources 是四个外部维度的数据源集合。未配置（nil）的维度一律 unknown。
type Sources struct {
	DatacenterASN Source
	DNSBL         Source
	Abuse         Source
	RegCountry    Source
}

// FactsFor 逐维查询四个外部数据源，聚合成 Facts。
//
// 每个维度独立 fail-closed：单个源失败只影响自己，其余维度照常出结论；
// 任何错误都映射为 unknown，绝不落 miss。
func (s Sources) FactsFor(ctx context.Context, ip string) Facts {
	return Facts{
		DatacenterASN: lookupOrUnknown(s.DatacenterASN, ctx, ip, "机房 ASN 数据源未配置"),
		DNSBL:         lookupOrUnknown(s.DNSBL, ctx, ip, "DNSBL 数据源未配置"),
		Abuse:         lookupOrUnknown(s.Abuse, ctx, ip, "滥用投诉数据源未配置"),
		RegCountry:    lookupOrUnknown(s.RegCountry, ctx, ip, "注册国数据源未配置"),
	}
}

// lookupOrUnknown 是 fail-closed 闸门：nil 源、查询错误、非法状态一律 unknown。
func lookupOrUnknown(source Source, ctx context.Context, ip, unconfigured string) Measurement {
	if source == nil {
		return Unknown(unconfigured)
	}
	measured, err := source.Lookup(ctx, ip)
	if err != nil {
		return Unknown("数据源查询失败（按未测量处理）：" + err.Error())
	}
	switch measured.Status {
	case StatusHit, StatusMiss, StatusUnknown:
		return measured
	default:
		// stale-* 等协议值不得由外部数据源直接给出；出现即按未测量处理。
		return Unknown("数据源返回非法状态 " + measured.Status + "（按未测量处理）")
	}
}

// MapSource 是内存夹具数据源（fixture）：按 IP 查表，查不到即报错 → unknown。
// 供测试与本地静态数据使用；缺失键绝不冒充 miss。
type MapSource map[string]Measurement

// Lookup 实现 Source。
func (m MapSource) Lookup(_ context.Context, ip string) (Measurement, error) {
	measured, ok := m[ip]
	if !ok {
		return Measurement{}, errors.New("fixture 中没有该 IP 的测量结果")
	}
	return measured, nil
}

// countingDims 是必须逐条计数的维度：hit 必须带 count ≥ 1。
var countingDims = map[Dimension]bool{DimDNSBL: true, DimAbuse: true}

// maxCountPerItem 是逐条计数维度可接受的最大命中条数。
//
// 单个出口 IP 在一份 DNSBL/投诉名单里命中上百万条没有现实意义，
// 更大的值只会让「单条扣分 × 条数」溢出或失真。超过即视为数据源违约 →
// unknown（未测量），而不是把它当成有效事实去虚扣或虚增分数。
const maxCountPerItem = 1_000_000

// Dimension 标识扣分维度（HTTPSource 按维度校验响应）。
type Dimension string

// HTTPSourceConfig 是 JSON-over-HTTP 数据源的配置。
//
// 接口约定（本地 fake 服务 / 自建服务同样适用）：
//
//	GET {URL}?ip={出口IP} → 200 application/json
//	{"status":"hit"|"miss"|"unknown","count":N,"detail":"..."}
//
// 校验是严格的：缺 status、非法状态、逐条维度 hit 缺 count 或条数不可信（> 1e6）、
// 响应体不是**单个** JSON 文档（含垃圾尾缀 / 第二个 JSON）、HTTP 非 200
// 一律报错（→ unknown）。**任何异常都不落 miss。**
type HTTPSourceConfig struct {
	// URL 是数据源端点；空串表示未配置（NewHTTPSource 返回 nil）。
	URL string
	// Dimension 决定逐条计数校验（DNSBL / 滥用投诉）。
	Dimension Dimension
	// Client 可注入；nil 时用默认 10s 超时客户端（显式禁用环境代理）。
	Client *http.Client
}

// NewHTTPSource 构造 HTTP 数据源。URL 为空返回 nil（未配置 → unknown）。
func NewHTTPSource(config HTTPSourceConfig) Source {
	if strings.TrimSpace(config.URL) == "" {
		return nil
	}
	client := config.Client
	if client == nil {
		client = &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil, // 显式禁用环境代理（与 ippic 名单拉取同口径）
				DisableKeepAlives:     true,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 10 * time.Second,
			},
		}
	}
	return &httpSource{baseURL: strings.TrimSpace(config.URL), dimension: config.Dimension, client: client}
}

type httpSource struct {
	baseURL  string
	dimension Dimension
	client   *http.Client
}

// Lookup 实现 Source。任何传输/解析/校验失败都返回 error（fail-closed）。
func (h *httpSource) Lookup(ctx context.Context, ip string) (Measurement, error) {
	endpoint, err := url.Parse(h.baseURL)
	if err != nil {
		return Measurement{}, fmt.Errorf("purity: 数据源 URL 非法: %w", err)
	}
	query := endpoint.Query()
	query.Set("ip", ip)
	endpoint.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return Measurement{}, err
	}
	response, err := h.client.Do(request)
	if err != nil {
		return Measurement{}, fmt.Errorf("purity: 查询 %s 数据源失败: %w", h.dimension, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return Measurement{}, fmt.Errorf("purity: %s 数据源返回 HTTP %d", h.dimension, response.StatusCode)
	}

	// 严格解析：status 是必填的判定字段，缺失即未知——不得默认成 miss。
	var raw struct {
		Status string `json:"status"`
		Count  *int   `json:"count"`
		Detail string `json:"detail"`
	}
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&raw); err != nil {
		return Measurement{}, fmt.Errorf("purity: %s 数据源响应不是合法 JSON: %w", h.dimension, err)
	}
	// 整个响应体必须**恰好**是一个 JSON 文档。
	//
	// 只 Decode 一次会把 `{"status":"miss"}garbage` 和
	// `{"status":"miss"}{"status":"hit","count":1}` 都读成「实测未命中」——
	// 一个畸形响应当场变成有结论的清白证明，这是最危险的一类误判。
	// 因此再解一次：只有干净的 EOF 才说明没有多余内容。
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Measurement{}, fmt.Errorf(
			"purity: %s 数据源响应含多余内容（必须以单个 JSON 对象结尾）", h.dimension)
	}

	measurement := Measurement{Status: raw.Status, Detail: raw.Detail}
	switch raw.Status {
	case StatusUnknown:
		return measurement, nil
	case StatusMiss:
		return measurement, nil
	case StatusHit:
		if countingDims[h.dimension] {
			if raw.Count == nil || *raw.Count < 1 {
				// 逐条计数维度数不出条数 = 无法计分 → 未测量，绝不冒充 0 条。
				return Measurement{}, fmt.Errorf("purity: %s 数据源命中未给出有效条数", h.dimension)
			}
			if *raw.Count > maxCountPerItem {
				// 条数只是「每条扣多少分」的乘数：超过这个量级只可能是数据源故障
				//（单位错、聚合了整段 IP 段、或故意构造超大值让乘法溢出）。
				// 判不出可信条数就按未测量处理，不虚扣也不冒充未命中。
				return Measurement{}, fmt.Errorf(
					"purity: %s 数据源命中条数不可信（%d > %d）", h.dimension, *raw.Count, maxCountPerItem)
			}
			measurement.Count = *raw.Count
		} else {
			measurement.Count = 1
		}
		return measurement, nil
	default:
		return Measurement{}, fmt.Errorf("purity: %s 数据源返回非法状态 %q", h.dimension, raw.Status)
	}
}
