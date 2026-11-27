// 节点规范运行配置的私密持久化（订阅兼容设计 §7.2 / §7.3）。
//
// 三条纪律：
//   - 规范配置与 credential 同级：只在 store 内部流转，公共节点结构里只有
//     configState / runtimeConfigVersion / configChangedAt 这类摘要；
//   - 有配置 ⇔ 有修订标识：半截写入（有配置没修订、有修订没配置、非法 JSON）
//     直接拒绝，避免出现「两份参数不一致时不知道该信谁」的状态；
//   - 旧数据不推导：迁移默认值把历史行标成 legacy，缺的 SNI/REALITY/WS 参数
//     如实说明「需刷新或重新导入」，不拿 host/port 补一份看似完整的配置。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 节点规范配置状态（nodes.runtime_config_state）。
const (
	// ConfigStateCanonical 表示有版本化规范配置，执行参数完整。
	ConfigStateCanonical = "canonical"
	// ConfigStateIncomplete 表示本次解析没有生成完整配置，字段级问题已另行报告。
	ConfigStateIncomplete = "incomplete"
	// ConfigStateLegacy 是迁移默认值：旧版本写入的数据，从未有过规范配置。
	ConfigStateLegacy = "legacy"
)

// 需刷新说明。只描述「缺什么、该做什么」，不含任何参数值。
const (
	refreshReasonLegacy     = "该节点来自旧版本数据，缺少 SNI、REALITY、WS 等执行参数，需刷新订阅或重新导入"
	refreshReasonIncomplete = "本次导入未生成完整的执行参数，请修正订阅条目后重新导入"
)

// NodeRuntimeConfigRecord 是一条节点的版本化规范运行配置（含凭据原文）。
//
// 它**不是**对外结构：只给内核配置生成、导出与分发内部使用。调用方必须保证
// 原文只写进 0600 的临时文件或已有的私密字段，不进日志、报告、事件与错误信息。
type NodeRuntimeConfigRecord struct {
	// Payload 是规范配置 JSON 原文；空表示这条节点没有规范配置。
	Payload []byte
	// Version 是 JSON 的结构版本；0 表示没有配置。
	Version int
	// State 是 canonical / incomplete / legacy。
	State string
	// Revision 是带版本的配置身份哈希；空表示没有可比较的修订。
	Revision string
	// ChangedAt 是修订最近一次真正变化的时刻；nil 表示没有可比较的修订。
	ChangedAt *time.Time
}

// NodeConfigRevision 是配置修订的**非敏感摘要**：给「结果是否跑在旧参数上」用。
// 它不含任何配置内容，可以出现在判定逻辑与诊断里。
type NodeConfigRevision struct {
	Revision  string
	State     string
	ChangedAt *time.Time
}

// nodeConfigWrite 是 normalizeNodeConfig 的结果。
type nodeConfigWrite struct {
	Payload  []byte
	Version  int
	State    string
	Revision string
}

// normalizeNodeConfig 校验并归一化一条写入的规范配置。
//
// 错误信息只说缺什么，绝不回显 JSON 内容或凭据——写库失败的信息会进日志。
func normalizeNodeConfig(rec NodeRecord) (nodeConfigWrite, error) {
	state := strings.TrimSpace(rec.RuntimeConfigState)
	if state == "" {
		if len(rec.RuntimeConfig) > 0 {
			state = ConfigStateCanonical
		} else {
			state = ConfigStateIncomplete
		}
	}
	switch state {
	case ConfigStateCanonical, ConfigStateIncomplete:
	case ConfigStateLegacy:
		// 旧数据状态只能由迁移产生：新写入声明 legacy 等于把新数据伪装成旧数据。
		return nodeConfigWrite{}, errors.New("store: 无法把节点显式写入旧数据状态")
	default:
		return nodeConfigWrite{}, fmt.Errorf("store: 未知的规范配置状态 %q", state)
	}

	if len(rec.RuntimeConfig) == 0 {
		if strings.TrimSpace(rec.ConfigRevision) != "" {
			return nodeConfigWrite{}, errors.New("store: 规范配置缺失却带修订标识，拒绝写入半截状态")
		}
		if rec.RuntimeConfigVersion != 0 {
			return nodeConfigWrite{}, errors.New("store: 规范配置缺失却带配置版本，拒绝写入半截状态")
		}
		if state != ConfigStateIncomplete {
			return nodeConfigWrite{}, errors.New("store: 没有规范配置时状态只能是不完整")
		}
		return nodeConfigWrite{State: state}, nil
	}

	if !json.Valid(rec.RuntimeConfig) {
		return nodeConfigWrite{}, errors.New("store: 规范运行配置不是合法 JSON")
	}
	if rec.RuntimeConfigVersion < 1 {
		return nodeConfigWrite{}, errors.New("store: 规范运行配置缺少结构版本")
	}
	revision := strings.TrimSpace(rec.ConfigRevision)
	if revision == "" {
		return nodeConfigWrite{}, errors.New("store: 规范运行配置缺少修订标识")
	}
	if state != ConfigStateCanonical {
		return nodeConfigWrite{}, errors.New("store: 带规范配置时状态必须是 canonical")
	}
	return nodeConfigWrite{
		Payload:  append([]byte(nil), rec.RuntimeConfig...),
		Version:  rec.RuntimeConfigVersion,
		State:    state,
		Revision: revision,
	}, nil
}

// applyConfigSummary 把库里的配置列折叠成公共节点结构里的摘要字段。
func applyConfigSummary(node *Node, version int, state string, changed sql.NullString) {
	node.RuntimeConfigVersion = version
	if strings.TrimSpace(state) == "" {
		// 理论上不会发生（列有默认值）；真遇到就按旧数据处理，不当作参数完整。
		state = ConfigStateLegacy
	}
	node.ConfigState = state
	if changed.Valid {
		if at := parseTime(changed.String); !at.IsZero() {
			node.ConfigChangedAt = &at
		}
	}
	node.NeedsRefresh = state != ConfigStateCanonical
	switch state {
	case ConfigStateLegacy:
		node.RefreshReason = refreshReasonLegacy
	case ConfigStateIncomplete:
		node.RefreshReason = refreshReasonIncomplete
	}
}

// existingNodeConfig 是库里已有的一条节点的配置修订与变更时刻。
// changedAt 保持 any 类型（string 或 nil），便于直接作为 SQL 参数写回。
type existingNodeConfig struct {
	revision  string
	changedAt any
}

// existingConfigRevisions 一次取全某个订阅下现有节点的配置修订。
// 调用方在同一个事务里用它决定「这次写入要不要推进变更时刻」。
func existingConfigRevisions(ctx context.Context, tx *sql.Tx, subscriptionID string) (map[string]existingNodeConfig, error) {
	out := make(map[string]existingNodeConfig, 64)
	rows, err := tx.QueryContext(ctx, `SELECT fingerprint, config_revision, config_changed_at
		FROM nodes WHERE subscription_id = ?`, subscriptionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var fingerprint, revision string
		var changed sql.NullString
		if err := rows.Scan(&fingerprint, &revision, &changed); err != nil {
			return nil, err
		}
		entry := existingNodeConfig{revision: revision}
		if changed.Valid {
			entry.changedAt = changed.String
		}
		out[fingerprint] = entry
	}
	return out, rows.Err()
}

// NodeRuntimeConfig 读取节点规范运行配置原文，**仅供内核配置生成/导出/分发内部使用**。
//
// 它不经过任何 API 序列化：对外结构里只有 configState 等摘要。调用方必须保证
// 原文不被写进日志、错误信息、事件或报告。
func (s *Store) NodeRuntimeConfig(ctx context.Context, id string) (NodeRuntimeConfigRecord, error) {
	var record NodeRuntimeConfigRecord
	var payload string
	var changed sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT runtime_config_json, runtime_config_version,
		runtime_config_state, config_revision, config_changed_at FROM nodes WHERE id = ?`, id).
		Scan(&payload, &record.Version, &record.State, &record.Revision, &changed)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeRuntimeConfigRecord{}, ErrNotFound
	}
	if err != nil {
		return NodeRuntimeConfigRecord{}, err
	}
	record.Payload = []byte(payload)
	if changed.Valid {
		if at := parseTime(changed.String); !at.IsZero() {
			record.ChangedAt = &at
		}
	}
	return record, nil
}

// NodeConfigRevisions 按 id 批量读取配置修订摘要（不含配置原文）。
//
// 用途：判断「最近一次检查结果是不是跑在旧参数上」。不存在的 id 直接跳过；
// 分批查询避免一次传入整份订阅时撞上绑定变量上限（与 NodeRefs 同口径）。
func (s *Store) NodeConfigRevisions(ctx context.Context, ids []string) (map[string]NodeConfigRevision, error) {
	out := make(map[string]NodeConfigRevision, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += nodeRefsBatchSize {
		end := start + nodeRefsBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch))
		for _, id := range batch {
			if _, exists := out[id]; exists {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		if len(placeholders) == 0 {
			continue
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, config_revision, runtime_config_state, config_changed_at
			FROM nodes WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, revision, state string
			var changed sql.NullString
			if err := rows.Scan(&id, &revision, &state, &changed); err != nil {
				_ = rows.Close()
				return nil, err
			}
			entry := NodeConfigRevision{Revision: revision, State: state}
			if changed.Valid {
				if at := parseTime(changed.String); !at.IsZero() {
					entry.ChangedAt = &at
				}
			}
			out[id] = entry
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}
