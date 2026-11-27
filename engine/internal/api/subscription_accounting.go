package api

import (
	"context"

	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// 源条目账目（设计 §6）：sourceCount = imported + duplicated + skipped。
//
// 解析层（subscription.ParsePayloadWithStats）按条目给出互斥分类：
// Complete（摘要+规范配置都成功）/ Incomplete（字段级问题，占位入库待刷新，
// 不算已导入）/ ParsedDuplicates（解析重复）/ Failed（畸形/不支持/缺字段）。
// 这里把它与存储侧对比合成最终账目：
//
//   - imported：完整条目中「库里还没有」的数量（真正新增）；
//   - storedDuplicates：完整条目中「库中已有同配置」的数量（刷新场景被
//     UPSERT 更新）——这就是「存储侧重复」，与「解析重复」分列统计；
//   - duplicated = 解析重复 + 存储侧重复；
//   - skipped = 不完整条目 + 解析失败条目（不支持的条目不算已导入）
//     + 配置标识失败条目（见 identityFailure 说明）；
//   - sourceCount 恒等于 imported + duplicated + skipped（解析层已保证
//     Complete+Incomplete+ParsedDuplicates+Failed = SourceCount）。
//
// 存储对比用配置修订标识（config_revision = 规范配置 Identity 的哈希）：
// 同配置内容必然同修订，与名称/地区无关，也不会把 legacy/无配置条目误判
// （它们的修订为空，不参与比较）。store 不可修改（不在本任务范围内），
// 因此不使用 ReplaceNodesResult 的汇总数——它把不完整条目的更新也计进
// Duplicated，无法与账目口径对应。
//
// 两条诚实话边界：
//
//  1. 读取库中已有修订失败时，绝不静默把所有完整条目报成新增——响应带
//     accountingDegraded=true，界面显式说明「无法区分存储重复」；账目仍
//     封闭（完整条目全部按新增计）。
//  2. 完整条目的 Config.Identity 失败时不计入 imported（不能冒充新增），
//     也不参与存储重复判定；计入 skipped 保持账目闭合。该分支实际不可达：
//     Config 只在规范解析+Normalize 全部成功后挂载，Identity 是同一内容
//     Clone+Normalize+序列化哈希，纯数据结构不会序列化失败——但守住不变量
//     比论证可达性更重要，因此保留可判定的兜底分类。

// sourceAccounting 是导入/刷新响应的最终源条目账目。
type sourceAccounting struct {
	SourceCount      int            `json:"sourceCount"`
	Imported         int            `json:"imported"`
	Duplicated       int            `json:"duplicated"`
	ParsedDuplicates int            `json:"parsedDuplicates"`
	StoredDuplicates int            `json:"storedDuplicates"`
	Skipped          int            `json:"skipped"`
	SourceKinds      map[string]int `json:"sourceKinds"`
	ParsedKinds      map[string]int `json:"parsedKinds"`
	// ComparisonDegraded 为 true 表示「库中已有配置修订」对比失败：
	// 完整条目全部按新增计，imported 与存储侧重复无法区分。
	ComparisonDegraded bool `json:"accountingDegraded"`
}

// existingRevisionSet 在替换节点之前，取出该订阅现有节点的规范配置修订集合
// （按修订标识索引，只收 canonical）。读取失败时返回错误，由调用方决定
// 降级口径——这里不再自行吞错，避免「全部算新增」被静默冒充成真实对比。
func (s *Server) existingRevisionSet(ctx context.Context, subscriptionID string) (map[string]store.NodeConfigRevision, error) {
	nodes, err := s.store.ListAllNodesForSubscription(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return map[string]store.NodeConfigRevision{}, nil
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	revisions, err := s.store.NodeConfigRevisions(ctx, ids)
	if err != nil {
		return nil, err
	}
	byRevision := make(map[string]store.NodeConfigRevision, len(revisions))
	for _, revision := range revisions {
		if revision.Revision == "" || revision.State != store.ConfigStateCanonical {
			continue
		}
		byRevision[revision.Revision] = revision
	}
	return byRevision, nil
}

// accountingWithComparison 是刷新/导入共用的账目合成入口：给定解析层账目、
// 库中已有修订集合与「读取该集合」的错误，产出最终账目。
//
// compareErr 非空时显式标记 ComparisonDegraded：导入行为不变（完整条目
// 仍全部送存储），只是「新增 vs 存储重复」的区分不可信，账目按全部新增计
// 并保持 sourceCount = imported + duplicated + skipped 恒等式成立。
func accountingWithComparison(nodes []subscription.Node, stats subscription.PayloadStats, existing map[string]store.NodeConfigRevision, compareErr error) sourceAccounting {
	if existing == nil {
		existing = map[string]store.NodeConfigRevision{}
	}
	accounting := buildSourceAccounting(nodes, stats, existing)
	accounting.ComparisonDegraded = compareErr != nil
	return accounting
}

// buildSourceAccounting 把解析层账目与库中已有修订合成最终账目。
// nodes 是解析成功的条目（Complete 与 Incomplete 的并集），与 stats 同源。
func buildSourceAccounting(nodes []subscription.Node, stats subscription.PayloadStats, existing map[string]store.NodeConfigRevision) sourceAccounting {
	storedDuplicates := 0
	// identityFailures：完整条目但配置标识算不出来（实际不可达，见文件头
	// 说明 2）。它们既不能算 imported（不是可信的新增），也不能算存储重复
	// （没有可比对的修订），归入 skipped——账目恒等式因此保持封闭：
	// Complete = imported + storedDuplicates + identityFailures。
	identityFailures := 0
	for i := range nodes {
		node := nodes[i]
		// 不完整条目恒算 skipped：无论它在存储侧是新增还是更新占位，
		// 都不是「已导入的完整节点」，不参与存储重复判定（无双重分类）。
		if node.Config == nil {
			continue
		}
		revision, err := node.Config.Clone().Identity()
		if err != nil || revision == "" {
			identityFailures++
			continue
		}
		if _, ok := existing[revision]; ok {
			storedDuplicates++
		}
	}
	imported := stats.Complete - storedDuplicates - identityFailures
	if imported < 0 {
		imported = 0
	}
	parsedKinds := map[string]int{}
	for _, node := range nodes {
		parsedKinds[node.Protocol]++
	}
	return sourceAccounting{
		SourceCount:      stats.SourceCount,
		Imported:         imported,
		Duplicated:       stats.ParsedDuplicates + storedDuplicates,
		ParsedDuplicates: stats.ParsedDuplicates,
		StoredDuplicates: storedDuplicates,
		Skipped:          stats.Incomplete + stats.Failed + identityFailures,
		SourceKinds:      stats.SourceKinds,
		ParsedKinds:      parsedKinds,
	}
}
