package api

// M4：推荐、配置导出、导出历史与带令牌的本地分发服务。
//
// 三条纪律：
//   - 推荐只读「最近一次检查的真实结果」，没有检查就给空报告 + hasRun=false；
//   - 导出默认占位凭据，写真实凭据必须由调用方显式 confirmRealCredentials；
//   - 分发服务只监听 127.0.0.1，令牌写在 URL 路径里，拉取记录落库（30 天淘汰）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/export"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/recommend"
	"ipcheck/engine/internal/store"
)

const draftSettingKey = "export.draft"

// M4 安全门：真实凭据只有经过「明确、服务端可核验、且与具体草稿/内容绑定」
// 的授权，才能通过本地分发输出。授权只存内存中的摘要，绝不存正文或凭据。
const (
	distributionScope    = "distribution.real-credentials"
	distributionGrantTTL = 10 * time.Minute
)

// 固定时刻用于计算内容摘要：配置正文里有生成时刻的注释，直接用 time.Now()
// 会让每次拉取的摘要都不同，反而使绑定失效。
var distributionDigestTime = time.Unix(0, 0).UTC()

// distributionGrant 是一次显式授权。只存摘要与会话标识，不落库、不写日志，
// 引擎重启后随进程一起消失，因此重启不能沿用旧授权。
type distributionGrant struct {
	draftFingerprint string
	contentDigest    string
	token            string
	issuedAt         time.Time
	expiresAt        time.Time
}

// exportDraft 是「模板 + 凭据占位 + 已选节点 + 排序」四元组。
type exportDraft struct {
	Template    string   `json:"template"`
	Placeholder *bool    `json:"placeholder"`
	NodeIDs     []string `json:"nodeIds"`
	MixedPort   int      `json:"mixedPort"`
	SortByScore bool     `json:"sortByScore"`

	// literalOrder 表示 NodeIDs 已经是一次生成时**实际写入 proxies 的顺序**
	// （历史重建/导出记录回放）。此时既不能按节点管理顺序重排（那会让历史
	// 随节点列表变化），也不能再按最近一次推荐重算分数（那会让历史随新检查
	// 变化）——只能逐字沿用。只在本进程内使用，不参与 JSON 编解码。
	literalOrder bool `json:"-"`
}

// usePlaceholder 默认 true：只有显式 false 才写真实凭据。
func (d exportDraft) usePlaceholder() bool {
	return d.Placeholder == nil || *d.Placeholder
}

func (d exportDraft) normalized() exportDraft {
	if strings.TrimSpace(d.Template) == "" {
		d.Template = string(export.TemplateMinimal)
	}
	if d.MixedPort == 0 {
		d.MixedPort = export.DefaultMixedPort
	}
	if d.NodeIDs == nil {
		d.NodeIDs = []string{}
	}
	return d
}

// effectiveThresholds 读全局门槛；未设置时用 PRD 默认值。
func (s *Server) effectiveThresholds(ctx context.Context) recommend.Thresholds {
	if s.store != nil {
		if saved, err := s.store.GetThresholds(ctx); err == nil {
			return recommend.Thresholds{
				AIMinAvailable: saved.AIMinAvailable,
				AITotal:        saved.AITotal,
				MaxLatencyMS:   saved.MaxLatencyMS,
				MinPurity:      saved.MinPurity,
				MinSpeedMbps:   saved.MinSpeedMbps,
			}
		}
	}
	return recommend.DefaultThresholds()
}

// latestFinishedJob 取最近一次「已结束且有结果」的检查；running 的不算。
func (s *Server) latestFinishedJob() (check.Job, bool) {
	if s.runs == nil {
		return check.Job{}, false
	}
	jobs := s.runs.List()
	var latest check.Job
	found := false
	for _, job := range jobs {
		if job.Status != check.StatusDone && job.Status != check.StatusCanceled {
			continue
		}
		if len(job.Results) == 0 {
			continue
		}
		if !found || job.CreatedAt.After(latest.CreatedAt) {
			latest = job
			found = true
		}
	}
	return latest, found
}

// GET /api/v1/recommendations?runId=
func (s *Server) handleRecommendations(w http.ResponseWriter, r *http.Request) {
	if s.store == nil || s.runs == nil {
		s.writeError(w, http.StatusServiceUnavailable, "ENGINE_NOT_READY", "检查队列或本地数据库未就绪", nil)
		return
	}
	if runID := strings.TrimSpace(r.URL.Query().Get("runId")); runID != "" {
		job, err := s.runs.Get(runID)
		if err != nil {
			// 重启后内存任务已淘汰：按 id 直查落库任务（不扫描运行历史列表）。
			row, dbErr := s.store.GetCheckRun(r.Context(), runID)
			if dbErr != nil {
				s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "找不到这次检查", nil)
				return
			}
			job, ok := jobFromPayload(row.Payload)
			if !ok {
				s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "落库载荷损坏，无法重建报告", nil)
				return
			}
			s.writeJSON(w, http.StatusOK, s.recommendationReport(r.Context(), job))
			return
		}
		s.writeJSON(w, http.StatusOK, s.recommendationReport(r.Context(), job))
		return
	}
	job, ok := s.latestFinishedJob()
	if !ok {
		// 重启回退：内存无终态任务时，取落库里最近一条 done（历史报告/导出候选
		// 在重启后必须仍然可用，与 ?runId= 的直查回退同口径）。
		persistedJobs, persistErr := s.persistedJobs(r.Context())
		if persistErr != nil {
			s.writeError(w, http.StatusInternalServerError, "HISTORY_UNAVAILABLE", "检查历史读取失败，请重试", nil)
			return
		}
		for _, persisted := range persistedJobs {
			if persisted.Status == check.StatusDone {
				s.writeJSON(w, http.StatusOK, s.recommendationReport(r.Context(), persisted))
				return
			}
		}
		s.writeJSON(w, http.StatusOK, s.recommendationReport(r.Context(), check.Job{}))
		return
	}
	s.writeJSON(w, http.StatusOK, s.recommendationReport(r.Context(), job))
}

// recommendationReport 组装推荐响应：报告 + 「哪些节点的参数已经变了」。
//
// 推荐没有独立的落库缓存，它的输入是某次检查的结果；节点配置修订变化之后，
// 那份结果已经跑在旧参数上，报告必须显式失效（列出节点与原因），而不是继续
// 被当成候选名单用。历史任务本身保留当时快照，不做改写。
func (s *Server) recommendationReport(ctx context.Context, job check.Job) map[string]any {
	report := recommend.Evaluate(job, s.effectiveThresholds(ctx), s.effectiveWeights(ctx))
	envelope := map[string]any{
		"hasRun":      job.ID != "",
		"report":      report,
		"configStale": s.staleConfigNodes(ctx, jobResultReferences(job)),
	}
	if job.ID != "" {
		envelope["runId"] = job.ID
	}
	return envelope
}

// GET /api/v1/settings/thresholds
func (s *Server) handleGetThresholds(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, s.effectiveThresholds(r.Context()))
}

// PUT /api/v1/settings/thresholds
func (s *Server) handlePutThresholds(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	var payload store.Thresholds
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	if err := s.store.SetThresholds(r.Context(), payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_THRESHOLDS", err.Error(), nil)
		return
	}
	s.writeJSON(w, http.StatusOK, payload)
}

// GET /api/v1/exports/draft
func (s *Server) handleGetDraft(w http.ResponseWriter, r *http.Request) {
	draft := exportDraft{Template: string(export.TemplateMinimal), MixedPort: export.DefaultMixedPort}
	if s.store != nil {
		if raw, err := s.store.GetSetting(r.Context(), draftSettingKey); err == nil {
			if json.Unmarshal([]byte(raw), &draft) != nil {
				draft = exportDraft{Template: string(export.TemplateMinimal), MixedPort: export.DefaultMixedPort}
			}
		}
	}
	s.writeJSON(w, http.StatusOK, draft.normalized())
}

// PUT /api/v1/exports/draft
func (s *Server) handlePutDraft(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	var draft exportDraft
	if err := decodeJSON(r, &draft); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	draft = draft.normalized()
	if _, err := export.ParseTemplate(draft.Template); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_TEMPLATE", err.Error(), nil)
		return
	}
	payload, err := json.Marshal(draft)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "ENCODE_FAILED", "保存草稿失败", nil)
		return
	}
	if err := s.store.SetSetting(r.Context(), draftSettingKey, string(payload)); err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "保存草稿失败", nil)
		return
	}
	// 草稿变化即撤销旧授权：授权只对被确认的那一份草稿有效，运行中改草稿
	// 不能沿用之前的确认。
	s.revokeDistributionGrant()
	s.writeJSON(w, http.StatusOK, draft)
}

// previewRequest 是预览/生成的请求体。
type previewRequest struct {
	Draft                  exportDraft `json:"draft"`
	ConfirmRealCredentials bool        `json:"confirmRealCredentials"`
}

// POST /api/v1/exports/preview —— 只生成不落盘，供配置预览区实时显示。
func (s *Server) handlePreviewExport(w http.ResponseWriter, r *http.Request) {
	var payload previewRequest
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	draft := payload.Draft.normalized()
	content, template, err := s.buildExport(r.Context(), draft)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "EXPORT_FAILED", err.Error(), nil)
		return
	}
	// 预览顺手做结构校验：界面上的「校验」就是这个结果，不额外造一个假状态。
	validationError := ""
	if err := export.Validate(content, template); err != nil {
		validationError = err.Error()
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"content":         content,
		"fileName":        export.FileName(time.Now()),
		"credential":      export.CredentialMode(draft.usePlaceholder()),
		"valid":           validationError == "",
		"validationError": validationError,
	})
}

// POST /api/v1/exports —— 校验通过的配置才落盘并写导出历史。
func (s *Server) handleCreateExport(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	var payload previewRequest
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	draft := payload.Draft.normalized()
	// 真实凭据必须显式确认：前端把开关关掉还不够，必须有确认字段。
	if !draft.usePlaceholder() && !payload.ConfirmRealCredentials {
		s.writeError(w, http.StatusBadRequest, "CONFIRM_REQUIRED",
			"写入真实凭据需要明确确认（confirmRealCredentials=true）", nil)
		return
	}
	// 同一个 now 贯穿文件头注释、文件名、记录时间与历史重建，保证可逐字复现。
	now := time.Now()
	built, err := s.renderExport(r.Context(), draft, now)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "EXPORT_FAILED", err.Error(), nil)
		return
	}
	if err := export.Validate(built.content, built.template); err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "配置未通过结构校验："+err.Error(), nil)
		return
	}
	fileName := export.FileName(now)
	path, err := export.WriteFile(s.exportsDir(), fileName, built.content)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "WRITE_FAILED", err.Error(), nil)
		return
	}
	// WriteFile 返回的 path 包含随机后缀，提取实际文件名用于历史记录。
	actualFileName := filepath.Base(path)
	record, err := s.store.CreateExportRecord(r.Context(), store.ExportRecord{
		CreatedAt:       now,
		Template:        string(built.template),
		NodeCount:       len(draft.NodeIDs),
		CredentialMode:  export.CredentialMode(draft.usePlaceholder()),
		FileName:        actualFileName,
		ValidatedAt:     now,
		NodeIDs:         draft.NodeIDs,
		MixedPort:       draft.MixedPort,
		SortByScore:     draft.SortByScore,
		ResolvedNodeIDs: built.nodeIDs,
	})
	if err != nil {
		// 历史入库失败：删除已写入的文件，避免遗留含凭据的文件且无记录追踪。
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR",
				fmt.Sprintf("写入导出记录失败: %v（清理导出文件也失败: %v）", err, removeErr), nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "写入导出记录失败", nil)
		return
	}
	// 草稿顺手落库：分发服务与「重新生成」都读同一份。生成动作也会改写草稿，
	// 因此同样撤销旧授权，避免出现「确认的是 A、实际分发的是 B」。
	if saved, err := json.Marshal(draft); err == nil {
		_ = s.store.SetSetting(r.Context(), draftSettingKey, string(saved))
		s.revokeDistributionGrant()
	}
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"record": record, "content": built.content, "fileName": actualFileName, "path": path,
	})
}

// POST /api/v1/exports/save —— 「仅下载预览」专用落盘。
//
// 与 POST /exports 共用同一条 export.WriteFile 可信路径（0600/0700 强制核验），
// 同样要求真实凭据显式确认，但**不写导出历史**：预览下载不该留下一条记录。
// 渲染层因此不再用浏览器 Blob 写文件，两个下载动作都落在可验证的桌面保存路径上。
func (s *Server) handleSaveExport(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	var payload previewRequest
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	draft := payload.Draft.normalized()
	if !draft.usePlaceholder() && !payload.ConfirmRealCredentials {
		s.writeError(w, http.StatusBadRequest, "CONFIRM_REQUIRED",
			"写入真实凭据需要明确确认（confirmRealCredentials=true）", nil)
		return
	}
	now := time.Now()
	built, err := s.renderExport(r.Context(), draft, now)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "EXPORT_FAILED", err.Error(), nil)
		return
	}
	if err := export.Validate(built.content, built.template); err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "配置未通过结构校验："+err.Error(), nil)
		return
	}
	fileName := export.FileName(now)
	path, err := export.WriteFile(s.exportsDir(), fileName, built.content)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "WRITE_FAILED", err.Error(), nil)
		return
	}
	// WriteFile 返回的 path 包含随机后缀，提取实际文件名。
	actualFileName := filepath.Base(path)
	// 落盘后重新 Stat 核验并回传实际权限，让「仅下载预览」也能被行为测试与
	// 真实引擎证据直接断言，而不是只靠代码约定。
	fileMode, dirMode, err := verifyExportModes(path)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "WRITE_FAILED", err.Error(), nil)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"path": path, "fileName": actualFileName, "content": built.content,
		"credential": export.CredentialMode(draft.usePlaceholder()),
		"fileMode":   fileMode, "dirMode": dirMode,
	})
}

// verifyExportModes 落盘后重新核验访问控制；权限不符直接报错，不放过过宽的文件/目录。
// 实际核验委托给 export.VerifyModes，它在 POSIX 上比较 mode bits，
// 在 Windows 上读回 NTFS ACL，返回平台语义串（"0600"/"0700" 或 "owner-only"）。
func verifyExportModes(path string) (string, string, error) {
	return export.VerifyModes(path)
}

// GET /api/v1/exports
func (s *Server) handleListExports(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	// 导出历史是「最近 100 次」的列表口，PRD 5.1.6（1）口径；更早的记录仍可导出备份。
	records, err := s.store.ListExportRecords(r.Context(), 100)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取导出历史失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": records, "total": len(records)})
}

// GET /api/v1/exports/{id} —— 按记录原样重建配置（不重新落盘）。
func (s *Server) handleGetExport(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	record, err := s.store.GetExportRecord(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "EXPORT_NOT_FOUND", "找不到这条导出记录", nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取导出记录失败", nil)
		return
	}
	// v3 起记录里固化了生成时实际写入 proxies 的顺序；重建直接用它，
	// 不再按「最近一次推荐分数」重排（那会让历史随后续检查结果变化）。
	nodeIDs := record.ResolvedNodeIDs
	reSort := false
	if len(nodeIDs) == 0 {
		// v2 老记录没有固化顺序，如实按老口径回落：选择顺序 + 记录里的排序标志。
		nodeIDs = record.NodeIDs
		reSort = record.SortByScore
	}
	draft := exportDraft{
		Template:     record.Template,
		Placeholder:  boolPtr(record.CredentialMode == "placeholder"),
		NodeIDs:      nodeIDs,
		MixedPort:    record.MixedPort,
		SortByScore:  reSort,
		literalOrder: true,
	}
	// 生成时间取记录时间：文件头注释才能与当时落盘的逐字一致。
	// 落库时统一写成 UTC，读回来要还原成本地时区，否则注释里的时刻会差 8 小时。
	built, err := s.renderExport(r.Context(), draft, record.CreatedAt.Local())
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "EXPORT_FAILED", err.Error(), nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"record": record, "content": built.content, "fileName": record.FileName,
	})
}

func boolPtr(value bool) *bool { return &value }

// renderedExport 是一次生成的可复现快照：正文、模板、实际写入 proxies 的节点顺序。
type renderedExport struct {
	content  string
	template export.Template
	nodeIDs  []string
}

// renderExport 把草稿变成配置正文。now 由调用方给定，使文件名与文件头注释一致；
// 历史重建传入记录时间后即可逐字复现。最终节点顺序经 renderedExport.nodeIDs
// 返回给落库方固化，避免重建时依赖「最近一次推荐」。
func (s *Server) renderExport(ctx context.Context, draft exportDraft, now time.Time) (renderedExport, error) {
	draft = draft.normalized()
	template, err := export.ParseTemplate(draft.Template)
	if err != nil {
		return renderedExport{}, err
	}
	if s.store == nil {
		return renderedExport{}, errors.New("本地数据库未就绪")
	}
	if len(draft.NodeIDs) == 0 {
		return renderedExport{}, errors.New("请先选择要导出的节点")
	}
	// 活草稿（预览 / 保存 / 分发）只导出「当前还在」的节点：订阅刷新按快照移除
	// 节点后，旧草稿里的 id 不该把整份配置卡死。历史回放（literalOrder）不放宽——
	// 当时的快照必须逐字复现，缺一个就是真的对不上，宁可报错。
	if !draft.literalOrder {
		existing, filterErr := s.store.NodeRefs(ctx, draft.NodeIDs)
		if filterErr != nil {
			return renderedExport{}, filterErr
		}
		if len(existing) == 0 {
			return renderedExport{}, store.ErrExportNodesGone
		}
		alive := make(map[string]bool, len(existing))
		for _, ref := range existing {
			alive[ref.ID] = true
		}
		filtered := make([]string, 0, len(draft.NodeIDs))
		for _, id := range draft.NodeIDs {
			if alive[id] {
				filtered = append(filtered, id)
			}
		}
		draft.NodeIDs = filtered
	}
	var nodes []store.ExportNode
	switch {
	case draft.literalOrder:
		// 历史记录回放：NodeIDs 就是当时写进文件的顺序，原样取回。
		// v2 老记录没有固化顺序，仍按记录里的排序标志走一次综合分排序，
		// 与当时「选择顺序 + 可选重排」的口径一致。
		nodes, err = s.store.NodesForExport(ctx, draft.NodeIDs)
		if err == nil && draft.SortByScore {
			nodes = s.sortByScore(ctx, nodes)
		}
	case draft.SortByScore:
		nodes, err = s.store.NodesForExport(ctx, draft.NodeIDs)
		if err == nil {
			nodes = s.sortByScore(ctx, nodes)
		}
	default:
		// 表23：关闭「按综合分排序」时 proxies 顺序=节点管理顺序，
		// 不是勾选/传入顺序——用户看到的节点列表顺序才是一致参照。
		nodes, err = s.store.NodesForExportCatalogOrder(ctx, draft.NodeIDs)
	}
	if err != nil {
		return renderedExport{}, err
	}
	items := make([]export.Node, 0, len(nodes))
	resolved := make([]string, 0, len(nodes))
	for _, node := range nodes {
		item := export.Node{
			ID: node.ID, Name: node.Name, Protocol: node.Protocol,
			Host: node.Host, Port: node.Port, TLS: node.TLS, Credential: node.Credential,
		}
		// 规范运行配置接线（兼容设计 §7.2）：预览/保存/分发同走这里，
		// canonical 节点经统一生成器保留全部执行参数；其余状态走旧摘要
		// 路径，不伪造。原文只进 export.Node 的私密字段，不进日志与错误。
		record, recordErr := s.store.NodeRuntimeConfig(ctx, node.ID)
		switch {
		case recordErr == nil && record.State == store.ConfigStateCanonical && len(record.Payload) > 0:
			var cfg nodeconfig.RuntimeConfig
			if err := json.Unmarshal(record.Payload, &cfg); err != nil {
				// 半截/损坏数据宁可拒绝生成，也不静默丢参数导出。
				// 错误信息只带节点 ID，不回显配置内容（可能含凭据）。
				return renderedExport{}, fmt.Errorf("节点 %s 的规范运行配置损坏，无法生成导出", node.ID)
			}
			item.Runtime = &cfg
		case recordErr == nil, errors.Is(recordErr, store.ErrNotFound):
			// 无配置记录或非 canonical 状态：旧数据如实走旧路径。
		default:
			return renderedExport{}, fmt.Errorf("读取节点 %s 的运行配置失败", node.ID)
		}
		items = append(items, item)
		resolved = append(resolved, node.ID)
	}
	content, err := export.Build(items, export.Options{
		Template: template, Placeholder: draft.usePlaceholder(),
		MixedPort: draft.MixedPort, Now: now,
	})
	if err != nil {
		return renderedExport{}, err
	}
	return renderedExport{content: content, template: template, nodeIDs: resolved}, nil
}

// buildExport 供预览与本地分发使用：它们不需要历史快照，生成时间取当前。
func (s *Server) buildExport(ctx context.Context, draft exportDraft) (string, export.Template, error) {
	built, err := s.renderExport(ctx, draft, time.Now())
	if err != nil {
		return "", "", err
	}
	return built.content, built.template, nil
}

// sortByScore 按最近一次推荐的综合分降序；没有推荐结果的节点排在后面（保持原顺序）。
func (s *Server) sortByScore(ctx context.Context, nodes []store.ExportNode) []store.ExportNode {
	job, ok := s.latestFinishedJob()
	if !ok {
		return nodes
	}
	scores := map[string]float64{}
	for _, candidate := range recommend.Evaluate(job, s.effectiveThresholds(ctx), s.effectiveWeights(ctx)).Candidates {
		scores[candidate.NodeID] = candidate.Total
	}
	index := map[string]int{}
	for position, node := range nodes {
		index[node.ID] = position
	}
	sorted := append([]store.ExportNode{}, nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		left, hasLeft := scores[sorted[i].ID]
		right, hasRight := scores[sorted[j].ID]
		if hasLeft != hasRight {
			return hasLeft
		}
		if hasLeft && right != left {
			return left > right
		}
		return index[sorted[i].ID] < index[sorted[j].ID]
	})
	return sorted
}

func (s *Server) exportsDir() string {
	if s.opts.ExportsDir != "" {
		return s.opts.ExportsDir
	}
	return filepath.Join(s.opts.DataDir, "exports")
}

// ---------------------------------------------------------------------------
// 本地分发：真实凭据的显式授权（M4 安全门）
// ---------------------------------------------------------------------------

// draftFingerprint 对规范化草稿做稳定摘要（固定字段顺序，不用 map 序列化）。
func draftFingerprint(draft exportDraft) string {
	d := draft.normalized()
	canonical, _ := json.Marshal(struct {
		Template    string   `json:"template"`
		Placeholder bool     `json:"placeholder"`
		NodeIDs     []string `json:"nodeIds"`
		MixedPort   int      `json:"mixedPort"`
		SortByScore bool     `json:"sortByScore"`
	}{d.Template, d.usePlaceholder(), d.NodeIDs, d.MixedPort, d.SortByScore})
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// distributionContentDigest 用固定时刻渲染一次，摘要只反映「内容」本身，
// 不受每次拉取的时间影响；节点凭据、节点顺序、模板或端口变化都会改变它。
// 只留摘要，不保存、不回传、不记录配置正文。
func (s *Server) distributionContentDigest(ctx context.Context, draft exportDraft) (string, error) {
	built, err := s.renderExport(ctx, draft, distributionDigestTime)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(built.content))
	return hex.EncodeToString(sum[:]), nil
}

type grantDecision struct {
	allowed bool
	reason  string
}

// evaluateDistributionGrant 是「能否输出真实凭据」的唯一判定入口。
// 草稿指纹、渲染内容摘要、分发令牌、授权时效必须全部匹配；任一不满足都给出
// 拒绝原因，调用方一律回落占位凭据。每次拉取都会重新走一遍，不是启动时判断一次。
func (s *Server) evaluateDistributionGrant(ctx context.Context, draft exportDraft) grantDecision {
	s.distAuthMu.Lock()
	grant := s.distAuth
	s.distAuthMu.Unlock()
	if grant == nil {
		return grantDecision{false, "未授权真实凭据分发"}
	}
	if !time.Now().Before(grant.expiresAt) {
		return grantDecision{false, "授权已过期"}
	}
	if s.distribution == nil || !distribute.SecureTokenEqual(s.distribution.Token(), grant.token) {
		return grantDecision{false, "分发令牌已变更"}
	}
	if draftFingerprint(draft) != grant.draftFingerprint {
		return grantDecision{false, "草稿已变化"}
	}
	digest, err := s.distributionContentDigest(ctx, draft)
	if err != nil {
		return grantDecision{false, "无法核验分发内容"}
	}
	if digest != grant.contentDigest {
		return grantDecision{false, "分发内容已变化"}
	}
	return grantDecision{true, "已授权"}
}

func (s *Server) revokeDistributionGrant() {
	s.distAuthMu.Lock()
	s.distAuth = nil
	s.distAuthMu.Unlock()
}

type distributionAuthorizationView struct {
	RealCredentialsAuthorized bool   `json:"realCredentialsAuthorized"`
	Reason                    string `json:"reason"`
	Scope                     string `json:"scope"`
	DraftFingerprint          string `json:"draftFingerprint,omitempty"`
	ContentDigest             string `json:"contentDigest,omitempty"`
	ExpiresAt                 string `json:"expiresAt,omitempty"`
}

// distributionAuthorizationView 用与拉取完全相同的判定，界面看到的状态不会
// 比实际行为更乐观。
func (s *Server) authorizationView(ctx context.Context) distributionAuthorizationView {
	s.distAuthMu.Lock()
	grant := s.distAuth
	s.distAuthMu.Unlock()
	view := distributionAuthorizationView{Scope: distributionScope}
	if grant == nil {
		view.Reason = "未授权真实凭据分发"
		return view
	}
	view.DraftFingerprint = grant.draftFingerprint
	view.ContentDigest = grant.contentDigest
	view.ExpiresAt = grant.expiresAt.UTC().Format(time.RFC3339)
	draft, err := s.currentDraft()
	if err != nil {
		view.Reason = "无法读取当前草稿"
		return view
	}
	decision := s.evaluateDistributionGrant(ctx, draft)
	view.RealCredentialsAuthorized = decision.allowed
	view.Reason = decision.reason
	return view
}

// writeDistributionStatus 让所有分发状态响应都带上同一个授权视图，
// 避免启动/停止/重置令牌的响应与 GET 状态口径不一致。
func (s *Server) writeDistributionStatus(w http.ResponseWriter, ctx context.Context, status distribute.Status) {
	s.writeJSON(w, http.StatusOK, struct {
		distribute.Status
		Authorization distributionAuthorizationView `json:"authorization"`
	}{status, s.authorizationView(ctx)})
}

// GET /api/v1/distribution —— 状态里带上授权视图。
func (s *Server) handleDistributionStatus(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	s.writeDistributionStatus(w, r.Context(), s.distribution.Status())
}

// POST /api/v1/distribution/authorize
type distributionAuthorizeRequest struct {
	Draft                  exportDraft `json:"draft"`
	Scope                  string      `json:"scope"`
	ConfirmRealCredentials bool        `json:"confirmRealCredentials"`
}

// handleDistributionAuthorize 是**唯一**能产生真实凭据分发授权的入口。
// 必须同时给出明确的 scope、显式确认、与当前持久化草稿逐字一致的草稿，
// 且分发服务处于运行态；授权只绑定这份草稿与它渲染出的内容摘要。
func (s *Server) handleDistributionAuthorize(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil || s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	var payload distributionAuthorizeRequest
	if err := decodeJSON(r, &payload); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	if payload.Scope != distributionScope {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCOPE", "授权范围必须是 distribution.real-credentials", nil)
		return
	}
	if !payload.ConfirmRealCredentials {
		s.writeError(w, http.StatusBadRequest, "CONFIRM_REQUIRED",
			"通过本地分发输出真实凭据需要明确确认（confirmRealCredentials=true）", nil)
		return
	}
	current, err := s.currentDraft()
	if err != nil {
		s.writeError(w, http.StatusConflict, "DRAFT_EMPTY", err.Error(), nil)
		return
	}
	if draftFingerprint(payload.Draft.normalized()) != draftFingerprint(current) {
		s.writeError(w, http.StatusConflict, "DRAFT_MISMATCH",
			"授权内容与当前导出草稿不一致，请刷新后重新确认", nil)
		return
	}
	if current.usePlaceholder() {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCOPE",
			"当前草稿已经是占位凭据，无需授权真实凭据分发", nil)
		return
	}
	status := s.distribution.Status()
	if !status.Running {
		s.writeError(w, http.StatusConflict, "NOT_RUNNING", "请先启动分发服务，再对本次会话授权", nil)
		return
	}
	digest, err := s.distributionContentDigest(r.Context(), current)
	if err != nil {
		// 不回传 err.Error()：里面可能夹带节点字段或凭据。
		s.writeError(w, http.StatusUnprocessableEntity, "CONTENT_UNAVAILABLE",
			"无法核验当前分发内容（节点数据可能已变化）", nil)
		return
	}
	now := time.Now()
	grant := &distributionGrant{
		draftFingerprint: draftFingerprint(current),
		contentDigest:    digest,
		token:            status.Token,
		issuedAt:         now,
		expiresAt:        now.Add(distributionGrantTTL),
	}
	s.distAuthMu.Lock()
	s.distAuth = grant
	s.distAuthMu.Unlock()
	s.writeJSON(w, http.StatusOK, map[string]any{
		"authorized":       true,
		"scope":            distributionScope,
		"credential":       "real",
		"draftFingerprint": grant.draftFingerprint,
		"contentDigest":    grant.contentDigest,
		"expiresAt":        grant.expiresAt.UTC().Format(time.RFC3339),
	})
}

// POST /api/v1/distribution/revoke —— 显式撤销，下一次拉取立刻回落占位。
func (s *Server) handleDistributionRevoke(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	s.revokeDistributionGrant()
	s.writeJSON(w, http.StatusOK, map[string]any{"authorized": false, "revoked": true})
}

// POST /api/v1/distribution/start {port}
func (s *Server) handleDistributionStart(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil || s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	var payload struct {
		Port int `json:"port"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &payload); err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
			return
		}
	}
	if payload.Port == 0 {
		payload.Port = distribute.DefaultPort
	}
	if payload.Port < 1024 || payload.Port > 65535 {
		s.writeError(w, http.StatusBadRequest, "INVALID_PORT", "端口必须在 1024–65535 之间", nil)
		return
	}
	if _, err := s.store.GetSetting(r.Context(), draftSettingKey); err != nil {
		s.writeError(w, http.StatusConflict, "DRAFT_EMPTY", "还没有导出草稿：先在快速导出里选好节点", nil)
		return
	}
	// 每次启动都是新会话：旧授权不继承，必须重新走 /authorize。
	s.revokeDistributionGrant()
	status, err := s.distribution.Start(payload.Port, func() (string, string, string, error) {
		draft, err := s.currentDraft()
		if err != nil {
			return "", "", "", err
		}
		effective := draft
		note := "拉取成功（占位凭据）"
		if !draft.usePlaceholder() {
			decision := s.evaluateDistributionGrant(context.Background(), draft)
			if decision.allowed {
				note = "已授权：真实凭据分发"
			} else {
				// 关键：草稿关闭占位本身不是授权。未确认或确认失效时，
				// 把本次渲染强制回落为占位，绝不把真实凭据交给分发通道。
				effective.Placeholder = boolPtr(true)
				note = "未授权，已回落占位凭据（" + decision.reason + "）"
			}
		}
		content, template, err := s.buildExport(context.Background(), effective)
		if err != nil {
			return "", string(effective.Template), note, err
		}
		return content, string(template), note, nil
	})
	if err != nil {
		s.writeError(w, http.StatusConflict, "START_FAILED", err.Error(), nil)
		return
	}
	s.writeDistributionStatus(w, r.Context(), status)
}

// currentDraft 读持久化草稿；没有草稿时返回错误。
func (s *Server) currentDraft() (exportDraft, error) {
	raw, err := s.store.GetSetting(context.Background(), draftSettingKey)
	if err != nil {
		return exportDraft{}, errors.New("还没有导出草稿")
	}
	var draft exportDraft
	if err := json.Unmarshal([]byte(raw), &draft); err != nil {
		return exportDraft{}, errors.New("导出草稿已损坏")
	}
	return draft.normalized(), nil
}

// POST /api/v1/distribution/stop
func (s *Server) handleDistributionStop(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	// 停止即结束本次会话，授权一并撤销。
	s.revokeDistributionGrant()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.distribution.Stop(ctx); err != nil {
		s.writeError(w, http.StatusInternalServerError, "STOP_FAILED", err.Error(), nil)
		return
	}
	s.writeDistributionStatus(w, r.Context(), s.distribution.Status())
}

// POST /api/v1/distribution/token/reset
func (s *Server) handleDistributionResetToken(w http.ResponseWriter, r *http.Request) {
	if s.distribution == nil || s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "DISTRIBUTION_UNAVAILABLE", "分发服务未装配", nil)
		return
	}
	// 令牌重置换掉订阅地址与会话，授权不能跟着带过去。
	s.revokeDistributionGrant()
	token, err := s.distribution.ResetToken()
	if err != nil {
		// 令牌是唯一门禁：生成失败绝不降级到可预测来源，如实报错。
		s.writeError(w, http.StatusInternalServerError, "TOKEN_GENERATION_FAILED", "生成新令牌失败，原令牌仍然有效", nil)
		return
	}
	if err := s.store.SetSetting(r.Context(), "distribution.token", token); err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "保存新令牌失败", nil)
		return
	}
	s.writeDistributionStatus(w, r.Context(), s.distribution.Status())
}

// GET /api/v1/distribution/pulls
func (s *Server) handleDistributionPulls(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	records, err := s.store.ListPullRecords(r.Context(), 100)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取拉取记录失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"items": records, "total": len(records), "retentionDays": 30,
	})
}
