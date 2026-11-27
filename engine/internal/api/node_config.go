package api

// 规范运行配置的落库与失效判定（订阅兼容设计 §7.2 / §7.3）。
//
// 两条纪律：
//   - 规范配置只进私密列：这里负责把解析结果序列化进 store 的 NodeRecord，
//     但从不把原文放进响应、错误或日志；公共响应只有 configState 这类摘要。
//   - 修订变了才失效：节点参数真的变化后，跑在旧参数上的检查结果与推荐必须
//     被显式标成「需重新体检」，而不是继续当结论用；同一份参数重新导入不算变化。

import (
	"context"
	"encoding/json"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// configStaleMessage 是「这条结果跑在旧参数上」的固定说明。
// 它只描述事实与建议，不含任何参数值。
const configStaleMessage = "节点参数已更新，需重新体检"

// configStale 是单个节点的失效说明。
type configStale struct {
	ChangedAt string `json:"changedAt"`
	Message   string `json:"message"`
}

// nodeRecordsFromParsed 把解析结果转成落库记录，并把规范运行配置序列化进私密列。
//
// 序列化或身份计算失败按「本次未生成完整参数」处理：宁可让界面明确要求重新
// 导入，也不写半截 JSON 或没有修订标识的配置（store 会直接拒绝后者）。
func nodeRecordsFromParsed(nodes []subscription.Node) []store.NodeRecord {
	records := make([]store.NodeRecord, 0, len(nodes))
	for _, node := range nodes {
		record := store.NodeRecord{
			Name:        node.Name,
			Protocol:    node.Protocol,
			Host:        node.Host,
			Port:        node.Port,
			Transport:   node.Transport,
			TLS:         node.TLS,
			Credential:  node.Credential,
			Fingerprint: node.Fingerprint,
		}
		if node.Config != nil {
			config := node.Config.Clone()
			identity, identityErr := config.Identity()
			payload, marshalErr := json.Marshal(config)
			if identityErr == nil && marshalErr == nil {
				record.RuntimeConfig = payload
				record.RuntimeConfigVersion = config.Version
				record.ConfigRevision = identity
			}
		}
		records = append(records, record)
	}
	return records
}

// resultReferenceTime 返回「这条结果是在哪个时刻的参数下产生的」。
//
// 用任务开始时刻而不是结束时刻，是保守口径：运行期间参数被改过，这次结果就
// 可能混用两套参数，宁可判为过期让用户重跑，也不给出一个不可复现的结论。
func resultReferenceTime(job check.Job) time.Time {
	if !job.StartedAt.IsZero() {
		return job.StartedAt
	}
	if !job.CreatedAt.IsZero() {
		return job.CreatedAt
	}
	return job.FinishedAt
}

// jobResultReferences 收集一次任务里每个节点的结果参考时刻。
func jobResultReferences(job check.Job) map[string]time.Time {
	reference := resultReferenceTime(job)
	if reference.IsZero() || len(job.Results) == 0 {
		return map[string]time.Time{}
	}
	out := make(map[string]time.Time, len(job.Results))
	for _, result := range job.Results {
		if _, exists := out[result.NodeID]; !exists {
			out[result.NodeID] = reference
		}
	}
	return out
}

// staleConfigNodes 找出「配置修订在结果产生之后变化过」的节点。
//
// 只在两边都可比较时才判定：节点必须有 config_changed_at（真的写过某个修订），
// 且结果来自一次有时间的运行。旧数据没有修订，已经由 needsRefresh 说明，
// 不在这里再编一个「已过期」。
func (s *Server) staleConfigNodes(ctx context.Context, references map[string]time.Time) map[string]configStale {
	out := make(map[string]configStale, 0)
	if s.store == nil || len(references) == 0 {
		return out
	}
	ids := make([]string, 0, len(references))
	for id := range references {
		ids = append(ids, id)
	}
	revisions, err := s.store.NodeConfigRevisions(ctx, ids)
	if err != nil {
		// 读不到修订就如实不判定：宁可少标一条过期，也不编造「参数没变」。
		s.logger.Warn("读取节点配置修订失败，本次不做失效标记", "error", err)
		return out
	}
	for id, reference := range references {
		entry, ok := revisions[id]
		if !ok || entry.ChangedAt == nil || reference.IsZero() {
			continue
		}
		if entry.ChangedAt.After(reference) {
			out[id] = configStale{
				ChangedAt: entry.ChangedAt.UTC().Format(time.RFC3339Nano),
				Message:   configStaleMessage,
			}
		}
	}
	return out
}
