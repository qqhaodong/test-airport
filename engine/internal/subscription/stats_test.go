package subscription

import (
	"encoding/base64"
	"strings"
	"testing"
)

// 源条目账目回归（设计 §6）：sourceCount = imported + duplicated + skipped。
// 每个实际协议条目互斥分类；空行/注释不计；parsedKinds 语义不变。

func TestParsePayloadWithStatsURIMixedAccounting(t *testing.T) {
	ssURI := "ss://" + b64Accounting("aes-256-gcm:acc-pass-1") + "@a.example.com:8388#A"
	// 内容：1 有效 ss、1 与前面重复的 ss、1 gRPC 组合 vless（字段级）、
	// 1 不支持协议 tuic、1 畸形行；另有空行与注释（不计协议条目）。
	content := joinLines(
		"# 注释行",
		ssURI,
		"",
		ssURI,
		"vless://11111111-2222-3333-4444-555555555555@us.example.com:443?encryption=none&security=tls&type=grpc&serviceName=SyntheticService#X",
		"tuic://acc-secret@t.example.com:443#T",
		"not-a-uri",
		"// 斜杠注释",
	)
	nodes, _, stats, err := ParsePayloadWithStats([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	// 节点列表 = 完整 1 + 不完整 1（重复与失败不进节点列表）。
	if len(nodes) != 2 {
		t.Fatalf("节点列表应有 2 条（完整+不完整），实际 %d", len(nodes))
	}
	if stats.SourceCount != 5 {
		t.Fatalf("源条目应为 5（空行/注释不计），实际 %d", stats.SourceCount)
	}
	if stats.Complete != 1 || stats.Incomplete != 1 || stats.ParsedDuplicates != 1 || stats.Failed != 2 {
		t.Fatalf("分类不正确: %+v", stats)
	}
	// 账目恒等式：sourceCount = imported + duplicated + skipped。
	// imported = Complete - 存储侧重复；导入场景库为空 → imported = Complete。
	imported, duplicated, skipped := stats.Complete, stats.ParsedDuplicates, stats.Incomplete+stats.Failed
	if imported+duplicated+skipped != stats.SourceCount {
		t.Fatalf("账目不封闭: %d+%d+%d != %d", imported, duplicated, skipped, stats.SourceCount)
	}
	// 源协议统计：重复条目与不支持协议都计入；畸形行无协议不计。
	if stats.SourceKinds["ss"] != 2 || stats.SourceKinds["vless"] != 1 || stats.SourceKinds["tuic"] != 1 {
		t.Fatalf("源协议统计不正确: %+v", stats.SourceKinds)
	}
	if len(stats.SourceKinds) != 3 {
		t.Fatalf("源协议统计不应含畸形条目: %+v", stats.SourceKinds)
	}
}

func TestParseClashYAMLWithStatsMixedAccounting(t *testing.T) {
	yamlBody := `proxies:
  - name: "A"
    type: ss
    server: a.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "acc-pass-1"
  - name: "A-重复"
    type: ss
    server: a.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "acc-pass-1"
  - name: "T"
    type: tuic
    server: t.example.com
    port: 443
    uuid: 123e4567-e89b-12d3-a456-426614174000
    password: "acc-tuic"
  - name: "缺字段"
    type: ss
    server: b.example.com
    port: 8388
    cipher: aes-256-gcm
  - "不是键值结构"
`
	nodes, _, stats, err := ParsePayloadWithStats([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("只有重复对里的第一条进入节点列表，实际 %d", len(nodes))
	}
	if stats.SourceCount != 5 {
		t.Fatalf("源条目应为 5，实际 %d", stats.SourceCount)
	}
	if stats.Complete != 1 || stats.ParsedDuplicates != 1 || stats.Failed != 3 {
		t.Fatalf("分类不正确（缺字段与不支持协议都算失败）: %+v", stats)
	}
	if stats.Incomplete != 0 {
		t.Fatalf("本夹具无不完整条目: %+v", stats)
	}
	// 源协议统计：type 可识别的条目都计数——缺 password 的 ss 失败条目
	// 同样标明自己是 ss，与「不支持协议」条目同口径。
	if stats.SourceKinds["ss"] != 3 || stats.SourceKinds["tuic"] != 1 {
		t.Fatalf("源协议统计不正确: %+v", stats.SourceKinds)
	}
	imported, duplicated, skipped := stats.Complete, stats.ParsedDuplicates, stats.Incomplete+stats.Failed
	if imported+duplicated+skipped != stats.SourceCount {
		t.Fatalf("账目不封闭: %d+%d+%d != %d", imported, duplicated, skipped, stats.SourceCount)
	}
}

// 重复条目不得同时算 skipped：即便重复条目自身带字段级问题，也只算
// duplicated（互斥分类以重复优先）。
func TestParsePayloadWithStatsDuplicateWithFieldIssuesCountsOnce(t *testing.T) {
	grpc := "vless://11111111-2222-3333-4444-555555555555@us.example.com:443?encryption=none&security=tls&type=grpc&serviceName=SyntheticService#X"
	content := joinLines(grpc, grpc)
	_, issues, stats, err := ParsePayloadWithStats([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if stats.SourceCount != 2 || stats.Incomplete != 1 || stats.ParsedDuplicates != 1 {
		t.Fatalf("第一条算 incomplete、第二条算 duplicate（互斥）: %+v", stats)
	}
	skipped := stats.Incomplete + stats.Failed
	if stats.ParsedDuplicates+skipped != stats.SourceCount {
		t.Fatalf("账目不封闭: %+v", stats)
	}
	// 两条的字段级 issue 都在（第二条重复时也会重跑规范解析），但条目分类
	// 互斥：第一条 incomplete、第二条 duplicate。
	kinds := map[string]int{}
	for _, issue := range issues {
		kinds[issue.Kind]++
	}
	if kinds["unsupported_field"] != 4 || kinds["duplicate"] != 1 {
		t.Fatalf("issue 列表应含字段级（type+serviceName 各两条）与重复一条: %+v", issues)
	}
}

// 源协议统计的安全规范化（Qoder 返工 finding 3）：URI 失败条目按源 scheme
// 计数，但 key 必须走与 YAML 侧一致的安全规范化——小写化、只保留
// [a-z0-9-_]、截断到 24 字符；全部非法字符的 scheme 不产生 key，
// 防止超长/任意字符内容流入 API 与界面。
func TestSourceKindsFailureKeysSanitizedAndCapped(t *testing.T) {
	weird := "We!rd.SCH-01://x@w.example.com:443#W"
	long := strings.Repeat("x", 30) + "://x@l.example.com:443#L"
	noise := "%%%$$://x@n.example.com:443#N"
	content := joinLines(weird, long, noise)
	_, _, stats, err := ParsePayloadWithStats([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if stats.SourceCount != 3 || stats.Failed != 3 {
		t.Fatalf("三条都算解析失败: %+v", stats)
	}
	if stats.SourceKinds["werdsch-01"] != 1 {
		t.Fatalf("特殊字符应被剔除后再计数: %+v", stats.SourceKinds)
	}
	if stats.SourceKinds[strings.Repeat("x", 24)] != 1 {
		t.Fatalf("超长 scheme 应截断到 24 字符: %+v", stats.SourceKinds)
	}
	if len(stats.SourceKinds) != 2 {
		t.Fatalf("全非法字符 scheme 不应产生 key: %+v", stats.SourceKinds)
	}
}

// 源协议统计的别名归并（Qoder 返工 finding 4）：hy2 与 hysteria2 是同一
// 协议——失败条目按源 scheme（hy2）计数、成功条目按 Node.Protocol
// （hysteria2）计数，两者必须归并成同一个 key，不得分裂。
func TestSourceKindsUnifyHy2AliasWithHysteria2(t *testing.T) {
	hy2Failed := "hy2://acc-pass@h.example.com:99999#H" // 端口超界 → 解析失败
	hysteria2OK := "hysteria2://acc-pass@h2.example.com:443#H2"
	content := joinLines(hy2Failed, hysteria2OK)
	_, _, stats, err := ParsePayloadWithStats([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if stats.Failed != 1 || stats.Complete != 1 {
		t.Fatalf("分类不正确: %+v", stats)
	}
	if stats.SourceKinds["hysteria2"] != 2 {
		t.Fatalf("hy2 失败条目应与 hysteria2 成功条目归并计数: %+v", stats.SourceKinds)
	}
	if _, ok := stats.SourceKinds["hy2"]; ok {
		t.Fatalf("hy2 不应单独成 key: %+v", stats.SourceKinds)
	}
}

// YAML 失败条目同样走安全规范化与别名归并（两条路径共用 countKind）。
func TestSourceKindsYAMLFailureKeysSanitizedAndAliased(t *testing.T) {
	yamlBody := `proxies:
  - name: "H"
    type: Hy2!!
    server: h.example.com
    port: 443
`
	_, _, stats, err := ParsePayloadWithStats([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if stats.Failed != 1 {
		t.Fatalf("不支持的 type 应算失败: %+v", stats)
	}
	if stats.SourceKinds["hysteria2"] != 1 {
		t.Fatalf("YAML type 也应归并 hy2 → hysteria2: %+v", stats.SourceKinds)
	}
	if len(stats.SourceKinds) != 1 {
		t.Fatalf("不应产生多余 key: %+v", stats.SourceKinds)
	}
}

// ParsePayload（不带账目）行为保持不变：节点与 issue 列表一致。
func TestParsePayloadBackwardCompatibleWithStatsVariant(t *testing.T) {
	content := joinLines(
		"ss://"+b64Accounting("aes-256-gcm:acc-pass-1")+"@a.example.com:8388#A",
		"not-a-uri",
	)
	nodesPlain, issuesPlain, err := ParsePayload([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	nodesStats, issuesStats, _, err := ParsePayloadWithStats([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodesPlain) != len(nodesStats) || len(issuesPlain) != len(issuesStats) {
		t.Fatalf("两个入口结果不一致: %d/%d vs %d/%d",
			len(nodesPlain), len(issuesPlain), len(nodesStats), len(issuesStats))
	}
}

func b64Accounting(value string) string {
	return base64.StdEncoding.EncodeToString([]byte(value))
}

func joinLines(lines ...string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}
