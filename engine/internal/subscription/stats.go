package subscription

import "strings"

// 源条目账目（设计 §6）：sourceCount = imported + duplicated + skipped。
//
// 账目在解析层按**条目**统计（而不是按 issue 条数）：一个条目可能产生多条
// issue（既有字段级问题又与前面重复），但每个实际协议条目只进入一个分类，
// 绝不双重计数。空行与注释行不是协议条目，不计入任何分类。
//
// 三个分类的口径（API 层最终合成）：
//   - Complete：摘要与规范配置都解析成功的条目 → 送存储；账目上按存储结果
//     记为 imported（新增）或存储侧 duplicated（库中已有同配置）。
//   - Incomplete：摘要可用但规范配置不完整（字段级问题已报告）的条目。
//     它们的占位摘要会落库并要求刷新，但**不算已导入**——不是可执行的
//     完整节点（设计 §6：不把不支持的条目算作已导入）。
//   - ParsedDuplicates：与同份内容中前面条目重复（解析重复）；API 层与
//     存储侧重复（库中已有同配置被更新）分列汇总进 duplicated。
//   - Failed：无法解析成节点（畸形/不支持协议/缺摘要必需字段）。
//
// parsedKinds 的既有含义（只统计解析成功节点的协议分布）保持不变；
// SourceKinds 是新增的源协议统计：每个能识别协议的条目按协议计数，
// 包括重复条目与「不支持协议」的失败条目；无法识别协议的畸形条目不计。

// PayloadStats 是一次订阅解析的源条目账目（条目级、互斥分类）。
type PayloadStats struct {
	// SourceCount 是源内容中实际协议条目总数；空行与注释行不计。
	// 恒等于 Complete + Incomplete + ParsedDuplicates + Failed。
	SourceCount int
	// Complete 是摘要与规范配置都配对成功的条目数。
	Complete int
	// Incomplete 是摘要可用但规范配置不完整的条目数（字段级问题已报告）。
	Incomplete int
	// ParsedDuplicates 是与同份内容中前面条目重复的条目数（解析重复）。
	ParsedDuplicates int
	// Failed 是无法解析成节点的条目数（畸形 / 不支持协议 / 缺摘要字段）。
	Failed int
	// SourceKinds 是源协议统计（能识别协议的条目按协议计数）。
	SourceKinds map[string]int
}

func newPayloadStats() PayloadStats {
	return PayloadStats{SourceKinds: map[string]int{}}
}

// countKind 把一个能识别协议的条目计入源协议统计。
//
// 协议 key 统一走 canonicalKind：先做与 Clash YAML 侧 sanitizeProtocolName
// 同口径的长度/字符集安全规范化（防止源内容里的异常 scheme——超长或任意
// 字符——直接流入 API 与界面），再把同一协议的别名归并成规范名（hy2 与
// hysteria2 是同一协议，不能在 sourceKinds 里分裂成两个 key）。
func (s *PayloadStats) countKind(protocol string) {
	key := canonicalKind(protocol)
	if key == "" {
		return
	}
	s.SourceKinds[key]++
}

// kindMaxLen 与 clash.go 的 sanitizeProtocolName 保持一致的截断长度。
const kindMaxLen = 24

// kindAliases 把源条目里同一协议的不同写法归并到规范协议名。
// 成功条目按 Node.Protocol（规范名）计数，失败条目按源 scheme/type 计数，
// 没有这张表两边会对不上。
var kindAliases = map[string]string{
	"hy2": "hysteria2",
}

// canonicalKind 返回源协议统计的安全规范 key；无法保留任何合法字符时为空。
func canonicalKind(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return ""
	}
	var builder strings.Builder
	for _, char := range trimmed {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
		if builder.Len() >= kindMaxLen {
			break
		}
	}
	key := builder.String()
	if alias, ok := kindAliases[key]; ok {
		return alias
	}
	return key
}

// uriSchemeOf 从一行内容里提取协议前缀；无法识别时返回空串。
// 仅用于源协议统计：解析失败的条目只要带 "://" 前缀就按该前缀计数。
// 返回值只做过小写化，长度/字符集安全与别名归并由 countKind 统一处理。
func uriSchemeOf(line string) string {
	idx := strings.Index(line, "://")
	if idx <= 0 {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(line[:idx]))
	if scheme == "" {
		return ""
	}
	return scheme
}
