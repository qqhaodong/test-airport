// Package backup 实现 M5 的备份与恢复。
//
// 默认排除两样东西，且是结构性的（不是靠「过滤字段」）：
//  1. **导出文件**：备份只带导出记录的元数据，不带 YAML 正文，也不打包 exports 目录；
//  2. **任何凭据**：订阅 URL、节点 credential 都不在结构体里，类型层面就无从泄漏。
//
// 恢复前必须通过 Validate：版本、设置取值、任务数量与间隔都校验；
// 校验不通过一律整体拒绝，不做「部分恢复」。
package backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

// Version 是备份格式版本；不兼容时直接拒绝。
const Version = 1

const (
	maxScheduleNameLength = 60
	maxSchedules          = 100
)

var knownCheckItems = map[string]bool{
	store.ItemAI: true, store.ItemStreaming: true, store.ItemPurity: true, store.ItemSpeed: true,
}

// NormalizeSchedule 校验并归一化任务定义；规则与接口层创建/修改任务一致，
// 备份恢复必须走同一套口径，不能绕过合法性检查。
func NormalizeSchedule(item ScheduleMeta) (ScheduleMeta, error) {
	if _, err := cron.Parse(item.Cron); err != nil {
		return item, err
	}
	return NormalizeScheduleFields(item)
}

// NormalizeScheduleFields 归一化任务的非 Cron 字段：名称、检查项与范围。
func NormalizeScheduleFields(item ScheduleMeta) (ScheduleMeta, error) {
	name := strings.TrimSpace(item.Name)
	if name == "" {
		return item, errors.New("请输入任务名称")
	}
	if len([]rune(name)) > maxScheduleNameLength {
		return item, errors.New("任务名称不能超过 60 个字")
	}
	items := make([]string, 0, len(item.CheckItems))
	seen := make(map[string]bool, len(item.CheckItems))
	for _, checkItem := range item.CheckItems {
		trimmed := strings.TrimSpace(checkItem)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		if !knownCheckItems[trimmed] {
			return item, errors.New("检查项 " + trimmed + " 不认识")
		}
		seen[trimmed] = true
		items = append(items, trimmed)
	}
	if len(items) == 0 {
		return item, errors.New("至少选择一个检查项")
	}
	scope := strings.TrimSpace(item.Scope)
	if scope == "" {
		scope = store.ScopeAllNodes
	}
	if scope != store.ScopeAllNodes && scope != store.ScopeAIAvailable {
		return item, errors.New("检查范围只能是全部节点或仅 AI 可用节点")
	}
	return ScheduleMeta{
		Name: name, Enabled: item.Enabled, Cron: strings.TrimSpace(item.Cron),
		CheckItems: items, Scope: scope,
	}, nil
}

// SubscriptionMeta 是订阅的元数据（不含 URL）。
type SubscriptionMeta struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Enabled   bool   `json:"enabled"`
	NodeCount int    `json:"nodeCount"`
}

// NodeMeta 是节点元数据（不含 credential）。
type NodeMeta struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	HasCredential bool   `json:"hasCredential"`
}

// ExportMeta 是导出记录的元数据（不含 YAML 正文）。
type ExportMeta struct {
	ID             string    `json:"id"`
	FileName       string    `json:"fileName"`
	Template       string    `json:"template"`
	CredentialMode string    `json:"credentialMode"`
	NodeCount      int       `json:"nodeCount"`
	CreatedAt      time.Time `json:"createdAt"`
}

// ScheduleMeta 是可恢复的任务定义（不含历史执行结果）。
//
// 与 PRD 一致：频率是五段式 Cron，另外带上检查项与检查范围，
// 否则恢复出来的任务和备份时配置的不是同一个东西。
type ScheduleMeta struct {
	Name       string   `json:"name"`
	Enabled    bool     `json:"enabled"`
	Cron       string   `json:"cron"`
	CheckItems []string `json:"checkItems"`
	Scope      string   `json:"scope"`
}

// Payload 是备份内容。
//
// Thresholds 单独一份：评分门槛与「评分权重」不是同一份数据，门槛存在
// `recommendation.thresholds` 这个独立键里。v1 审查指出备份漏了它，
// 而界面写着「备份包含门槛」——要么补上，要么改文案；这里选择补上。
type Payload struct {
	Version       int                `json:"version"`
	GeneratedAt   time.Time          `json:"generatedAt"`
	Settings      settings.Settings  `json:"settings"`
	Thresholds    *store.Thresholds  `json:"thresholds,omitempty"`
	Schedules     []ScheduleMeta     `json:"schedules"`
	Subscriptions []SubscriptionMeta `json:"subscriptions"`
	Nodes         []NodeMeta         `json:"nodes"`
	Exports       []ExportMeta       `json:"exports"`
	// Excluded 明确告诉用户「这份备份里没有什么」，避免误以为能靠它迁移凭据。
	Excluded []string `json:"excluded"`
}

// DefaultExcluded 是备份固定排除的内容说明。
func DefaultExcluded() []string {
	return []string{
		"节点凭据（password/uuid）",
		"订阅源地址（含令牌）",
		"导出 YAML 文件与正文",
		"分发令牌",
		"检查端点 URL 里的凭据（userinfo 密码与 query 令牌）——恢复后端点只剩 scheme://host/path，需手动补回",
		"节点与导出记录的元数据仅随备份留档：恢复只覆盖设置、推荐门槛与定时任务，不重建节点与导出历史",
	}
}

// SanitizeEndpointURL 剥掉端点 URL 里的凭据形态信息。
//
// 监督方独立复现（attempt2 / rework1，合成哨兵）：合法设置端点 URL 的 userinfo
// 合成密码（https://user:pass@host/…）与 query 合成令牌（https://host/…?token=…）
// 会原样进入 GET /api/v1/backup 与保存的备份文件。备份的契约是「不含任何凭据」，
// 所以这里结构性剥离：只保留 scheme://host[:port]/escaped-path，userinfo、query、
// fragment 一律不进备份。
//
// attempt3 / rework2（官方审查 P2）：路径必须用 EscapedPath() 保留原始转义。
// 此前用解码后的 parsed.Path，%3F、%23、%2F 会被解码成 ?、#、/，恢复后再发起
// 请求时路径语义已经变了（%2F 甚至会改变路由段）。脱敏只删凭据承载位
// （userinfo/query/fragment），不动路径本身的字节序列。
//
// 空串原样返回；解析失败的 URL 不该出现在已通过 Validate 的设置里，
// 防御性返回空串（宁可备份里少一个端点，也不把无法证明安全的原文写出去）。
func SanitizeEndpointURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}

// Build 汇总备份内容；current 是调用方刚从存储读出的设置。
func Build(ctx context.Context, st *store.Store, current settings.Settings) (Payload, error) {
	return buildSnapshot(ctx, st, &current)
}

// BuildSnapshot 在只读事务里读取备份所需的全部数据，保证各表来自同一快照。
func BuildSnapshot(ctx context.Context, st *store.Store) (Payload, error) {
	return buildSnapshot(ctx, st, nil)
}

func buildSnapshot(ctx context.Context, st *store.Store, override *settings.Settings) (Payload, error) {
	if st == nil {
		return Payload{}, errors.New("backup: 缺少存储")
	}
	var payload Payload
	if err := st.WithBackupSnapshot(ctx, func(reader store.BackupReader) error {
		current := settings.Settings{}
		if override != nil {
			current = *override
		} else {
			var err error
			current, _, err = settings.LoadFrom(ctx, reader)
			if err != nil {
				return err
			}
		}
		var err error
		payload, err = buildPayload(ctx, reader, current)
		return err
	}); err != nil {
		return Payload{}, err
	}
	return payload, nil
}

func buildPayload(ctx context.Context, st store.BackupReader, current settings.Settings) (Payload, error) {
	payload := Payload{Version: Version, GeneratedAt: time.Now(), Excluded: DefaultExcluded()}
	// 端点凭据剥离（attempt2 / rework1）：settings 里端点 URL 的 userinfo 密码与
	// query 令牌是凭据形态的信息，进备份就等于泄漏（监督方哨兵复现过）。
	// 运行中的设置原样保留（真实探测需要）；只有备份出口做结构性脱敏。
	current.Endpoints.Google = SanitizeEndpointURL(current.Endpoints.Google)
	current.Endpoints.ChatGPT = SanitizeEndpointURL(current.Endpoints.ChatGPT)
	current.Endpoints.Claude = SanitizeEndpointURL(current.Endpoints.Claude)
	current.Endpoints.Gemini = SanitizeEndpointURL(current.Endpoints.Gemini)
	current.Endpoints.SpeedTest = SanitizeEndpointURL(current.Endpoints.SpeedTest)
	payload.Settings = current
	// 门槛是独立存储的一份数据：读不到就留空并在 Excluded 里说明，
	// 不伪造一份默认门槛（那会把用户的配置悄悄改回默认值）。
	thresholds, err := st.GetThresholds(ctx)
	if err != nil && !errors.Is(err, store.ErrSettingNotFound) {
		return Payload{}, fmt.Errorf("backup: 读取推荐门槛失败: %w", err)
	}
	if err == nil {
		value := thresholds
		payload.Thresholds = &value
	}

	subs, err := st.ListSubscriptions(ctx)
	if err != nil {
		return Payload{}, fmt.Errorf("backup: 读取订阅失败: %w", err)
	}
	for _, sub := range subs {
		payload.Subscriptions = append(payload.Subscriptions, SubscriptionMeta{
			ID: sub.ID, Name: sub.Name, Kind: sub.Kind, Enabled: sub.Enabled, NodeCount: sub.NodeCount,
		})
	}

	// 全量读取（设置调度与备份专项）：ListNodes/ListExportRecords 是 UI 分页口径
	// （分别钳到 200/100），备份传大数也只拿得到钳制值——独立复现过「201 节点 +
	// 101 导出记录的备份只含 200 与 100」。改用无钳制的全量读取。
	nodes, err := st.ListAllNodes(ctx)
	if err != nil {
		return Payload{}, fmt.Errorf("backup: 读取节点失败: %w", err)
	}
	for _, node := range nodes {
		payload.Nodes = append(payload.Nodes, NodeMeta{
			ID: node.ID, Name: node.Name, Protocol: node.Protocol, Host: node.Host,
			Port: node.Port, HasCredential: node.HasCredential,
		})
	}

	exports, err := st.ListAllExportRecords(ctx)
	if err != nil {
		return Payload{}, fmt.Errorf("backup: 读取导出记录失败: %w", err)
	}
	for _, record := range exports {
		payload.Exports = append(payload.Exports, ExportMeta{
			ID: record.ID, FileName: record.FileName, Template: record.Template,
			CredentialMode: record.CredentialMode, NodeCount: record.NodeCount, CreatedAt: record.CreatedAt,
		})
	}

	schedules, err := st.ListSchedules(ctx)
	if err != nil {
		return Payload{}, fmt.Errorf("backup: 读取定时任务失败: %w", err)
	}
	for _, item := range schedules {
		payload.Schedules = append(payload.Schedules, ScheduleMeta{
			Name: item.Name, Enabled: item.Enabled, Cron: item.Cron,
			CheckItems: item.CheckItems, Scope: item.Scope,
		})
	}
	return payload, nil
}

// Validate 校验备份是否可安全恢复。
func Validate(payload Payload) error {
	if payload.Version != Version {
		return fmt.Errorf("备份版本 %d 与当前支持的 %d 不一致", payload.Version, Version)
	}
	if payload.Settings == (settings.Settings{}) {
		// 空设置块不是「用默认值」，是这个备份不完整：恢复会悄悄改掉用户配置。
		return errors.New("备份中的设置为空，无法判断这是否是完整备份")
	}
	if err := payload.Settings.Normalize().Validate(); err != nil {
		return fmt.Errorf("备份中的设置不合法: %w", err)
	}
	if payload.Thresholds != nil {
		if err := payload.Thresholds.Validate(); err != nil {
			return fmt.Errorf("备份中的推荐门槛不合法: %w", err)
		}
	}
	if len(payload.Schedules) > maxSchedules {
		return fmt.Errorf("备份中的定时任务过多（%d 个，上限 %d）", len(payload.Schedules), maxSchedules)
	}
	for index, item := range payload.Schedules {
		if _, err := NormalizeSchedule(item); err != nil {
			return fmt.Errorf("第 %d 个定时任务不合法: %w", index+1, err)
		}
	}
	return nil
}

// Result 描述恢复做了什么。
type Result struct {
	SettingsApplied   bool `json:"settingsApplied"`
	ThresholdsApplied bool `json:"thresholdsApplied"`
	SchedulesRestored int  `json:"schedulesRestored"`
	SchedulesReplaced int  `json:"schedulesReplaced"`
}

// NextFunc 按 Cron 计算下次执行时间（时区由调用方决定，生产用系统时区）。
type NextFunc func(expr string, after time.Time) (time.Time, error)

// Apply 覆盖恢复设置、门槛与定时任务；调用前必须已经 Validate。
//
// 整份恢复走 store 的单事务：设置、门槛、任务要么全部换成备份里的，
// 要么一条都不动。上一版先存设置再逐条删建任务，中途失败会留下半新半旧的数据。
func Apply(ctx context.Context, st *store.Store, payload Payload, next NextFunc) (Result, error) {
	if st == nil {
		return Result{}, errors.New("backup: 恢复依赖未就绪")
	}
	if next == nil {
		return Result{}, errors.New("backup: 缺少 Cron 计算器")
	}
	if err := Validate(payload); err != nil {
		return Result{}, err
	}
	// 先把要新建的任务全部算好下次执行时间：算不出来就整体放弃。
	planned := make([]store.Schedule, 0, len(payload.Schedules))
	for index, item := range payload.Schedules {
		normalized, err := NormalizeSchedule(item)
		if err != nil {
			return Result{}, fmt.Errorf("backup: 第 %d 个定时任务不合法: %w", index+1, err)
		}
		nextAt, err := next(normalized.Cron, time.Now())
		if err != nil {
			return Result{}, fmt.Errorf("backup: 任务 %q 的 Cron 无法计算下次执行时间: %w", normalized.Name, err)
		}
		planned = append(planned, store.Schedule{
			Name: normalized.Name, Enabled: normalized.Enabled, Cron: normalized.Cron,
			CheckItems: normalized.CheckItems, Scope: normalized.Scope, NextRunAt: nextAt,
		})
	}
	// 设置也先在事务外编好：编码失败（例如取值越界）不该写进去任何东西。
	doc, err := settings.Encode(payload.Settings)
	if err != nil {
		return Result{}, fmt.Errorf("backup: 备份中的设置不合法: %w", err)
	}
	replaced, err := st.ApplyRestore(ctx, store.RestorePlan{
		SettingsKey: settings.DocumentKey,
		SettingsDoc: doc,
		Thresholds:  payload.Thresholds,
		Schedules:   planned,
	})
	if err != nil {
		return Result{}, err
	}
	return Result{
		SettingsApplied:   true,
		ThresholdsApplied: payload.Thresholds != nil,
		SchedulesRestored: len(planned),
		SchedulesReplaced: replaced,
	}, nil
}

// DefaultNext 用系统时区计算下次执行时间，供 api 层直接传入。
func DefaultNext(expr string, after time.Time) (time.Time, error) {
	spec, err := cron.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	return spec.Next(after, time.Local)
}
