package store

// M4 持久化：推荐门槛（全局唯一一份）、导出记录、分发拉取记录。
// 三张表都在 migrations v2 里建，这里只放读写，不放业务判断。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrExportNodesGone 表示草稿里的节点已全部不在当前节点列表（多半是订阅刷新移除了）。
var ErrExportNodesGone = errors.New("store: 所选节点已不在当前节点列表（订阅刷新可能已移除）")

// ErrSettingNotFound 表示门槛从未被写过（调用方应回落到默认门槛）。
var ErrSettingNotFound = errors.New("store: 设置不存在")

// Thresholds 是「设置 · 评分与推荐」的全局门槛，与 PRD 5.1.5 字段一一对应。
type Thresholds struct {
	AIMinAvailable int     `json:"aiMinAvailable"`
	AITotal        int     `json:"aiTotal"`
	MaxLatencyMS   int     `json:"maxLatencyMs"`
	MinPurity      int     `json:"minPurity"`
	MinSpeedMbps   float64 `json:"minSpeedMbps"`
}

// Validate 只做范围校验：门槛是用户输入，越界要拒绝而不是悄悄裁剪。
func (t Thresholds) Validate() error {
	if t.AITotal <= 0 || t.AITotal > 10 {
		return errors.New("aiTotal 必须在 1..10 之间")
	}
	if t.AIMinAvailable < 0 || t.AIMinAvailable > t.AITotal {
		return errors.New("aiMinAvailable 必须在 0..aiTotal 之间")
	}
	if t.MaxLatencyMS <= 0 || t.MaxLatencyMS > 60000 {
		return errors.New("maxLatencyMs 必须在 1..60000 之间")
	}
	if t.MinPurity < 0 || t.MinPurity > 100 {
		return errors.New("minPurity 必须在 0..100 之间")
	}
	if t.MinSpeedMbps < 0 || t.MinSpeedMbps > 10000 {
		return errors.New("minSpeedMbps 必须在 0..10000 之间")
	}
	return nil
}

const thresholdsKey = "recommendation.thresholds"

// GetThresholds 读取门槛；未设置时返回 ErrSettingNotFound，由调用方决定默认值。
func (s *Store) GetThresholds(ctx context.Context) (Thresholds, error) {
	return BackupReader{db: s.db}.GetThresholds(ctx)
}

func (s BackupReader) GetThresholds(ctx context.Context) (Thresholds, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, thresholdsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Thresholds{}, ErrSettingNotFound
	}
	if err != nil {
		return Thresholds{}, fmt.Errorf("store: 读取推荐门槛失败: %w", err)
	}
	var thresholds Thresholds
	if err := json.Unmarshal([]byte(raw), &thresholds); err != nil {
		return Thresholds{}, fmt.Errorf("store: 推荐门槛记录损坏: %w", err)
	}
	return thresholds, nil
}

// SetThresholds 覆盖写入门槛（全局唯一一份）。
func (s *Store) SetThresholds(ctx context.Context, thresholds Thresholds) error {
	if err := thresholds.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(thresholds)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		thresholdsKey, string(payload), nowText())
	if err != nil {
		return fmt.Errorf("store: 写入推荐门槛失败: %w", err)
	}
	return nil
}

// legacyExportMixedPort 与 export.DefaultMixedPort 保持一致：v3 之前的历史记录
// 没有存端口，读取时回落到这个默认值（不假装知道当时用了什么）。
const legacyExportMixedPort = 7890

// ExportRecord 是一次「校验通过」的导出记录；只记元数据，不存配置正文
// （正文含凭据，重新生成比留档更安全）。
//
// v3 起记下当时的完整口径：MixedPort / SortByScore 是用户在界面上选的参数，
// ResolvedNodeIDs 是**实际写入 proxies 的顺序**（按综合分排序之后的结果）。
// 重建只依赖这三项 + 记录时间，不再读「最近一次推荐」，避免历史漂移。
type ExportRecord struct {
	ID              string    `json:"id"`
	CreatedAt       time.Time `json:"createdAt"`
	Template        string    `json:"template"`
	NodeCount       int       `json:"nodeCount"`
	CredentialMode  string    `json:"credentialMode"` // placeholder | real
	FileName        string    `json:"fileName"`
	ValidatedAt     time.Time `json:"validatedAt"`
	NodeIDs         []string  `json:"nodeIds"`
	MixedPort       int       `json:"mixedPort"`
	SortByScore     bool      `json:"sortByScore"`
	ResolvedNodeIDs []string  `json:"resolvedNodeIds"`
}

// CreateExportRecord 追加一条导出记录。
func (s *Store) CreateExportRecord(ctx context.Context, record ExportRecord) (ExportRecord, error) {
	if record.ID == "" {
		record.ID = NewID("exp")
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now()
	}
	if record.ValidatedAt.IsZero() {
		record.ValidatedAt = record.CreatedAt
	}
	if record.MixedPort == 0 {
		record.MixedPort = legacyExportMixedPort
	}
	if record.NodeIDs == nil {
		record.NodeIDs = []string{}
	}
	if record.ResolvedNodeIDs == nil {
		record.ResolvedNodeIDs = []string{}
	}
	ids, err := json.Marshal(record.NodeIDs)
	if err != nil {
		return record, err
	}
	resolved, err := json.Marshal(record.ResolvedNodeIDs)
	if err != nil {
		return record, err
	}
	sortByScore := 0
	if record.SortByScore {
		sortByScore = 1
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO export_records
		 (id, created_at, template, node_count, credential_mode, file_name, validated_at,
		  node_ids, mixed_port, sort_by_score, resolved_node_ids)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.CreatedAt.UTC().Format(time.RFC3339Nano), record.Template,
		record.NodeCount, record.CredentialMode, record.FileName,
		record.ValidatedAt.UTC().Format(time.RFC3339Nano), string(ids),
		record.MixedPort, sortByScore, string(resolved))
	if err != nil {
		return record, fmt.Errorf("store: 写入导出记录失败: %w", err)
	}
	return record, nil
}

// ListExportRecords 按时间倒序返回导出历史。
func (s *Store) ListExportRecords(ctx context.Context, limit int) ([]ExportRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, created_at, template, node_count, credential_mode, file_name, validated_at,
		        node_ids, mixed_port, sort_by_score, resolved_node_ids
		 FROM export_records ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: 读取导出历史失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]ExportRecord, 0, limit)
	for rows.Next() {
		record, err := scanExportRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// ListAllExportRecords 返回**全部**导出历史（不分页钳制）。
//
// 独立复现（设置调度与备份专项）：ListExportRecords 的 limit>500 会被钳到 100——
// 备份传 100000 实际只读到 100 条，101 条记录的备份缺最后一条。UI 分页口径保持
// 不变；备份/全量消费场景用本方法读完整历史。本地单人使用，全量读取开销可忽略。
func (s *Store) ListAllExportRecords(ctx context.Context) ([]ExportRecord, error) {
	return BackupReader{db: s.db}.ListAllExportRecords(ctx)
}

func (s BackupReader) ListAllExportRecords(ctx context.Context) ([]ExportRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, created_at, template, node_count, credential_mode, file_name, validated_at,
		        node_ids, mixed_port, sort_by_score, resolved_node_ids
		 FROM export_records ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: 读取导出历史失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]ExportRecord, 0, 64)
	for rows.Next() {
		record, err := scanExportRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// GetExportRecord 读取单条导出记录。
func (s *Store) GetExportRecord(ctx context.Context, id string) (ExportRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, created_at, template, node_count, credential_mode, file_name, validated_at,
		        node_ids, mixed_port, sort_by_score, resolved_node_ids
		 FROM export_records WHERE id = ?`, id)
	record, err := scanExportRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ExportRecord{}, ErrNotFound
	}
	return record, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanExportRecord(row rowScanner) (ExportRecord, error) {
	var (
		record          ExportRecord
		createdAt       string
		validatedAt     string
		nodeIDs         string
		resolvedNodeIDs string
		mixedPort       int
		sortByScore     int
	)
	if err := row.Scan(&record.ID, &createdAt, &record.Template, &record.NodeCount,
		&record.CredentialMode, &record.FileName, &validatedAt, &nodeIDs,
		&mixedPort, &sortByScore, &resolvedNodeIDs); err != nil {
		return ExportRecord{}, err
	}
	record.CreatedAt = parseTime(createdAt)
	record.ValidatedAt = parseTime(validatedAt)
	record.MixedPort = mixedPort
	if record.MixedPort == 0 {
		record.MixedPort = legacyExportMixedPort
	}
	record.SortByScore = sortByScore != 0
	if nodeIDs != "" {
		_ = json.Unmarshal([]byte(nodeIDs), &record.NodeIDs)
	}
	if record.NodeIDs == nil {
		record.NodeIDs = []string{}
	}
	if resolvedNodeIDs != "" {
		_ = json.Unmarshal([]byte(resolvedNodeIDs), &record.ResolvedNodeIDs)
	}
	if record.ResolvedNodeIDs == nil {
		record.ResolvedNodeIDs = []string{}
	}
	return record, nil
}

// PullRecord 是分发服务的一次拉取（成功与失败都记）。
type PullRecord struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Client   string    `json:"client"`
	IP       string    `json:"ip"`
	Template string    `json:"template"`
	Status   int       `json:"status"`
	Note     string    `json:"note"`
}

// PullRetention 是拉取记录的保留窗口（PRD：仅保留最近 30 天）。
const PullRetention = 30 * 24 * time.Hour

// AddPullRecord 追加拉取记录，并顺手淘汰 30 天前的旧记录。
func (s *Store) AddPullRecord(ctx context.Context, record PullRecord) error {
	if record.ID == "" {
		record.ID = NewID("pull")
	}
	if record.At.IsZero() {
		record.At = time.Now()
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO pull_records (id, at, client, ip, template, status, note) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.At.UTC().Format(time.RFC3339Nano), record.Client, record.IP,
		record.Template, record.Status, record.Note); err != nil {
		return fmt.Errorf("store: 写入拉取记录失败: %w", err)
	}
	cutoff := time.Now().Add(-PullRetention).UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pull_records WHERE at < ?`, cutoff); err != nil {
		return fmt.Errorf("store: 清理过期拉取记录失败: %w", err)
	}
	return nil
}

// ListPullRecords 按时间倒序返回拉取记录。
func (s *Store) ListPullRecords(ctx context.Context, limit int) ([]PullRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, at, client, ip, template, status, note FROM pull_records ORDER BY at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: 读取拉取记录失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]PullRecord, 0, limit)
	for rows.Next() {
		var (
			record PullRecord
			at     string
		)
		if err := rows.Scan(&record.ID, &at, &record.Client, &record.IP, &record.Template, &record.Status, &record.Note); err != nil {
			return nil, err
		}
		record.At = parseTime(at)
		records = append(records, record)
	}
	return records, rows.Err()
}

// ExportNode 是导出所需的节点全量字段（含凭据）。
// 凭据只用于生成配置文件，不写日志、不进接口响应。
type ExportNode struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	SubscriptionID string `json:"subscriptionId"`
	Protocol       string `json:"protocol"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Transport      string `json:"transport,omitempty"`
	TLS            bool   `json:"tls"`
	Credential     string `json:"-"`
}

// NodesForExport 按给定顺序返回节点（含凭据）；缺失的 ID 直接报错，不静默跳过。
func (s *Store) NodesForExport(ctx context.Context, ids []string) ([]ExportNode, error) {
	return s.nodesForExport(ctx, ids, false)
}

// NodesForExportCatalogOrder 返回同一批节点，但按**节点管理列表顺序**
// （created_at 升序 → 名称 → rowid）排列——表23「关闭按综合分排序」时
// 导出的 proxies 顺序必须与用户在节点管理页看到的顺序一致，而不是勾选顺序。
func (s *Store) NodesForExportCatalogOrder(ctx context.Context, ids []string) ([]ExportNode, error) {
	return s.nodesForExport(ctx, ids, true)
}

func (s *Store) nodesForExport(ctx context.Context, ids []string, catalogOrder bool) ([]ExportNode, error) {
	if len(ids) == 0 {
		return nil, errors.New("store: 导出节点列表为空")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, subscription_id, protocol, host, port, transport, tls, credential,
			created_at, rowid
		 FROM nodes WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: 读取导出节点失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type orderedNode struct {
		node      ExportNode
		createdAt string
		rowID     int64
	}
	byID := map[string]orderedNode{}
	for rows.Next() {
		var (
			entry orderedNode
			tls   int
		)
		if err := rows.Scan(&entry.node.ID, &entry.node.Name, &entry.node.SubscriptionID,
			&entry.node.Protocol, &entry.node.Host, &entry.node.Port, &entry.node.Transport,
			&tls, &entry.node.Credential, &entry.createdAt, &entry.rowID); err != nil {
			return nil, err
		}
		entry.node.TLS = tls != 0
		byID[entry.node.ID] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	nodes := make([]ExportNode, 0, len(ids))
	if !catalogOrder {
		for _, id := range ids {
			entry, ok := byID[id]
			if !ok {
				// store 层的口径不变：给进来的 id 必须都能解析，否则静默少导出
				// 比失败更危险（M4 v2 review）。活草稿的「节点已被刷新移除」
				// 由上层先过滤，见 api.renderExport。
				return nil, fmt.Errorf("store: 节点 %s 不存在", id)
			}
			nodes = append(nodes, entry.node)
		}
		return nodes, nil
	}
	ordered := make([]orderedNode, 0, len(ids))
	for _, id := range ids {
		entry, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("store: 节点 %s 不存在", id)
		}
		ordered = append(ordered, entry)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		left := parseTime(ordered[i].createdAt)
		right := parseTime(ordered[j].createdAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		if ordered[i].node.Name != ordered[j].node.Name {
			return ordered[i].node.Name < ordered[j].node.Name
		}
		return ordered[i].rowID < ordered[j].rowID
	})
	for _, entry := range ordered {
		nodes = append(nodes, entry.node)
	}
	return nodes, nil
}

// SetSetting 写入任意设置项（草稿、门槛之外的偏好都走这里）。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("store: 设置键不能为空")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, nowText())
	if err != nil {
		return fmt.Errorf("store: 写入设置失败: %w", err)
	}
	return nil
}

// GetSetting 读取设置项；不存在时返回 ErrSettingNotFound。
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	return BackupReader{db: s.db}.GetSetting(ctx, key)
}

func (s BackupReader) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSettingNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: 读取设置失败: %w", err)
	}
	return value, nil
}
