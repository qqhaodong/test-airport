package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// runScopeRequest 是「检查范围」的请求形态（Word 表14）。
type runScopeRequest struct {
	Kind           string   `json:"kind"`
	SubscriptionID string   `json:"subscriptionId"`
	Regions        []string `json:"regions"`
	NodeIDs        []string `json:"nodeIds"`
}

// runRequest 是创建检查任务的请求体。
//
// 兼容口径：老的 `{nodeIds, speedTest}` 仍然合法——此时范围按「手动选择」、
// 检查项按 Word 默认三项、测速体积 10 MB、运行模式增量，与表14 的默认值一致。
type runRequest struct {
	ClientRequestID string   `json:"clientRequestId"`
	NodeIDs         []string `json:"nodeIds"`
	SpeedTest       *bool    `json:"speedTest"`
	// Scope 缺省时由 nodeIds 推出手动选择；两者都缺时落「全部节点」。
	Scope       *runScopeRequest `json:"scope"`
	CheckItems  []string         `json:"checkItems"`
	SpeedVolume *int             `json:"speedVolumeMB"`
	RunMode     string           `json:"runMode"`
}

func (s *Server) requireRuns(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.runs == nil {
			s.writeError(w, http.StatusServiceUnavailable, "CHECKS_UNAVAILABLE", "检查队列未就绪", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleCreateRun 受理一次检查。全局串行：空闲立刻跑，忙则入队并返回排队位置。
func (s *Server) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	var req runRequest
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	if len(req.ClientRequestID) > 128 || strings.TrimSpace(req.ClientRequestID) != req.ClientRequestID {
		s.writeError(w, http.StatusBadRequest, "INVALID_REQUEST_ID", "clientRequestId 格式不正确", nil)
		return
	}
	// apiRequest 会在 12 秒后取消客户端等待，但服务端可能已经受理并开始执行。
	// 重试带相同键时先返回内存或历史记录里的原任务，不能重新解析节点后再建一个。
	if req.ClientRequestID != "" {
		existing, ok, err := s.findRunByClientRequestID(r.Context(), req.ClientRequestID)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取检查任务失败，请重试", nil)
			return
		}
		if ok {
			s.writeJSON(w, http.StatusAccepted, existing)
			return
		}
	}
	if s.nodeRefs == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	mode, err := check.ParseRunMode(req.RunMode)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_RUN_MODE", err.Error(), nil)
		return
	}
	items, err := resolveRunItems(req)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_CHECK_ITEMS", err.Error(), nil)
		return
	}
	speedMB := check.SpeedVolumeDefaultMB
	if req.SpeedVolume != nil {
		speedMB, err = check.NormalizeSpeedVolumeMB(*req.SpeedVolume)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_SPEED_VOLUME", err.Error(), nil)
			return
		}
	}
	scope, err := scopeFromRequest(req)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_SCOPE", err.Error(), nil)
		return
	}
	nodes, resolved, scopeFailure := s.resolveRunScope(r.Context(), scope)
	if scopeFailure != nil {
		s.writeError(w, scopeFailure.status, scopeFailure.code, scopeFailure.message, nil)
		return
	}
	options, err := check.OptionsFromItems(items)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_CHECK_ITEMS", err.Error(), nil)
		return
	}
	options.RunMode = mode
	options.SpeedVolumeMB = speedMB

	job, err := s.runs.StartSpec(check.Spec{
		Nodes:           nodes,
		Options:         options,
		Scope:           resolved,
		CheckItems:      items,
		SpeedVolumeMB:   speedMB,
		ClientRequestID: req.ClientRequestID,
		QueuedBy:        "manual",
		ResolveAtStart:  s.resolveSpecNodesAtStart,
	})
	switch {
	case errors.Is(err, check.ErrQueueFull):
		// 排队也满了：这是唯一该拒绝的情形，如实告知而不是无限排队。
		s.writeError(w, http.StatusTooManyRequests, "QUEUE_FULL", "检查队列已满，请等待当前任务结束后再试", nil)
		return
	case errors.Is(err, check.ErrPersistenceBacklog):
		// INT-04: 待补写快照已达上限，拒绝新任务并提示用户先重试保存
		s.writeError(w, http.StatusServiceUnavailable, "PERSISTENCE_BACKLOG", "待补写快照已达上限，请先重试保存失败的任务", nil)
		return
	case errors.Is(err, check.ErrBusy):
		s.writeError(w, http.StatusConflict, "CHECKS_BUSY", "已有检查任务在运行，请等待或取消", nil)
		return
	case errors.Is(err, check.ErrNoNodes):
		s.writeError(w, http.StatusUnprocessableEntity, "NO_VALID_NODES", "没有可检查的节点", nil)
		return
	case err != nil:
		s.writeError(w, http.StatusBadRequest, "CHECK_START_FAILED", "启动检查失败："+err.Error(), nil)
		return
	}
	s.writeJSON(w, http.StatusAccepted, job)
}

// findRunByClientRequestID 按幂等键恢复一次创建请求的原任务。检查历史载荷会保存
// 该键，因此应用重启后客户端仍可安全重试超时请求。
func (s *Server) findRunByClientRequestID(ctx context.Context, requestID string) (check.Job, bool, error) {
	for _, job := range s.runs.List() {
		if job.ClientRequestID == requestID {
			return job, true, nil
		}
	}
	if s.store == nil {
		return check.Job{}, false, nil
	}
	record, err := s.store.FindCheckRunByClientRequestID(ctx, requestID)
	if errors.Is(err, store.ErrNotFound) {
		return check.Job{}, false, nil
	}
	if err != nil {
		return check.Job{}, false, err
	}
	job, ok := jobFromPayload(record.Payload)
	if !ok {
		return check.Job{}, false, errors.New("读取的检查任务载荷无效")
	}
	return job, true, nil
}

// runScopeError 是范围解析的可判定失败（带 HTTP 口径）。
type runScopeError struct {
	status  int
	code    string
	message string
}

func (e *runScopeError) Error() string { return e.message }

// resolveRunItems 统一检查项的两种入口。
//
// 旧客户端（含首检引导）只发 {nodeIds, speedTest}：它没有 checkItems，
// 但 speedTest:true 是一次**显式**的测速请求，不能被「默认三项」静默吃掉
// （返工项 B2）。新客户端发 checkItems，两者同时出现且互相矛盾时明确报错，
// 而不是替用户猜一个。
func resolveRunItems(req runRequest) ([]string, error) {
	explicit := len(req.CheckItems) > 0
	items, err := check.NormalizeCheckItems(req.CheckItems)
	if err != nil {
		return nil, err
	}
	if req.SpeedTest == nil {
		return items, nil
	}
	wantsSpeed := *req.SpeedTest
	hasSpeed := false
	for _, item := range items {
		if item == check.ItemSpeed {
			hasSpeed = true
			break
		}
	}
	if explicit {
		if wantsSpeed != hasSpeed {
			return nil, fmt.Errorf("checkItems 与 speedTest 矛盾：checkItems=%v、speedTest=%v", items, wantsSpeed)
		}
		return items, nil
	}
	if wantsSpeed && !hasSpeed {
		// 旧口径的 speedTest 等价于「默认三项 + 测速」。
		items = append(items, check.ItemSpeed)
	}
	return items, nil
}

// scopeFromRequest 把请求体收窄成 check.Scope：
// 显式 scope 优先；只给 nodeIds 时按「手动选择」；两者都没有则落默认「全部节点」。
func scopeFromRequest(req runRequest) (check.Scope, error) {
	if req.Scope != nil {
		scope := check.Scope{
			Kind:           check.ScopeKind(req.Scope.Kind),
			SubscriptionID: req.Scope.SubscriptionID,
			Regions:        req.Scope.Regions,
			NodeIDs:        req.Scope.NodeIDs,
		}
		if len(req.NodeIDs) > 0 && scope.Kind == check.ScopeManual && !sameIDs(req.NodeIDs, scope.NodeIDs) {
			return check.Scope{}, errors.New("检查范围是「手动选择」，但 nodeIds 与 scope.nodeIds 不一致")
		}
		return scope.Normalize()
	}
	if len(req.NodeIDs) > 0 {
		return check.Scope{Kind: check.ScopeManual, NodeIDs: req.NodeIDs}.Normalize()
	}
	return check.DefaultScope(), nil
}

// resolveRunScope 把范围口径解析成真实节点清单。
//
// 「按地区」当前无法解析：节点库没有地区字段（表14 的地区多选需要节点画像里的
// 地区），这里如实返回 422 而不是悄悄退回全部节点——静默放宽范围会让用户以为
// 只跑了某个地区。
func (s *Server) resolveRunScope(ctx context.Context, scope check.Scope) ([]check.NodeRef, check.Scope, *runScopeError) {
	switch scope.Kind {
	case check.ScopeManual:
		nodes, err := s.nodeRefs(ctx, scope.NodeIDs)
		if err != nil {
			return nil, scope, &runScopeError{http.StatusInternalServerError, "STORE_ERROR", "读取节点失败"}
		}
		if len(nodes) == 0 {
			return nil, scope, &runScopeError{http.StatusUnprocessableEntity, "NO_VALID_NODES", "选中的节点不存在或不可用"}
		}
		return nodes, scope, nil
	case check.ScopeRegion:
		// 按地区是「正向筛选」：只保留地区代码命中的节点，绝不因为一个都没命中
		// 就退回全部节点。地区来源是节点名里的旗帜/地区词（subscription.RegionFromName），
		// 节点表没有地区时它为空——空地区不会被任何地区选中。
		if s.store == nil {
			return nil, scope, &runScopeError{http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪"}
		}
		all, err := s.store.ListAllNodes(ctx)
		if err != nil {
			return nil, scope, &runScopeError{http.StatusInternalServerError, "STORE_ERROR", "读取节点失败"}
		}
		wanted := make(map[string]bool, len(scope.Regions))
		for _, code := range scope.Regions {
			wanted[strings.ToUpper(code)] = true
		}
		ids := make([]string, 0, len(all))
		matched := make(map[string]bool, len(scope.Regions))
		for _, node := range all {
			code := strings.ToUpper(node.Region)
			if code == "" || !wanted[code] {
				continue
			}
			matched[code] = true
			ids = append(ids, node.ID)
		}
		missing := make([]string, 0, len(scope.Regions))
		for _, code := range scope.Regions {
			if !matched[strings.ToUpper(code)] {
				missing = append(missing, code)
			}
		}
		if len(missing) > 0 {
			// 部分地区没有节点也必须说清楚：静默只跑命中的那部分，等于悄悄改了分母。
			return nil, scope, &runScopeError{
				http.StatusUnprocessableEntity, "SCOPE_REGION_EMPTY",
				fmt.Sprintf("所选地区 %s 没有匹配的节点（地区来自节点名里的旗帜/地区词）", strings.Join(missing, "、")),
			}
		}
		nodes, err := s.nodeRefs(ctx, ids)
		if err != nil {
			return nil, scope, &runScopeError{http.StatusInternalServerError, "STORE_ERROR", "读取节点失败"}
		}
		if len(nodes) == 0 {
			return nil, scope, &runScopeError{http.StatusUnprocessableEntity, "NO_VALID_NODES", "所选地区没有可检查的节点"}
		}
		return nodes, scope, nil
	case check.ScopeAll, check.ScopeSubscription:
		if s.store == nil {
			return nil, scope, &runScopeError{http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪"}
		}
		all, err := s.store.ListAllNodes(ctx)
		if err != nil {
			return nil, scope, &runScopeError{http.StatusInternalServerError, "STORE_ERROR", "读取节点失败"}
		}
		ids := make([]string, 0, len(all))
		for _, node := range all {
			if scope.Kind == check.ScopeSubscription && node.SubscriptionID != scope.SubscriptionID {
				continue
			}
			ids = append(ids, node.ID)
		}
		if len(ids) == 0 {
			if scope.Kind == check.ScopeSubscription {
				return nil, scope, &runScopeError{http.StatusUnprocessableEntity, "SCOPE_EMPTY", "该订阅下没有可检查的节点"}
			}
			return nil, scope, &runScopeError{http.StatusUnprocessableEntity, "NO_VALID_NODES", "节点库里没有可检查的节点"}
		}
		nodes, err := s.nodeRefs(ctx, ids)
		if err != nil {
			return nil, scope, &runScopeError{http.StatusInternalServerError, "STORE_ERROR", "读取节点失败"}
		}
		if len(nodes) == 0 {
			return nil, scope, &runScopeError{http.StatusUnprocessableEntity, "NO_VALID_NODES", "没有可检查的节点"}
		}
		return nodes, scope, nil
	default:
		return nil, scope, &runScopeError{http.StatusBadRequest, "INVALID_SCOPE", "检查范围不认识"}
	}
}

// sameIDs 判断两组节点 id 是否同一集合（顺序无关，重复忽略）。
func sameIDs(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[string]bool, len(left))
	for _, id := range left {
		seen[id] = true
	}
	for _, id := range right {
		if !seen[id] {
			return false
		}
	}
	return true
}

// resolveSpecNodesAtStart 是检查开跑前的节点解析（check.Spec.ResolveAtStart）。
//
// 受理时解析的清单到开跑时可能已经过期：检查在订阅刷新的独占期里受理时只排队，刷新
// 成功后整体替换节点快照，受理时的节点 ID 已被删除。所以任务真正持有串行通道之后
// （此时不会再有刷新并发）、探测任何节点之前，按**受理时的范围**重新取一次快照：
//   - 全部 / 按订阅 / 按地区：按同一范围口径取当前节点，新快照里的新节点也在内；
//   - 手动选择（含定时任务「仅 AI 可用」的收窄清单）：只认受理时那批节点里仍存在的，
//     绝不扩大——选中的节点被刷新下线后，这次检查少跑它们，而不是改跑别的节点。
//
// 顺序沿用受理时的顺序，新出现的节点排在后面：清单没变时任务对外的 Total 与
// 结果顺序都不动。刷新失败时节点表没被改动，重新解析得到的仍是受理时的那批节点。
func (s *Server) resolveSpecNodesAtStart(ctx context.Context, spec check.Spec) ([]check.NodeRef, error) {
	if s.nodeRefs == nil {
		return nil, errors.New("本地数据库未就绪")
	}
	var resolved []check.NodeRef
	switch spec.Scope.Kind {
	case check.ScopeAll, check.ScopeSubscription, check.ScopeRegion:
		nodes, _, failure := s.resolveRunScope(ctx, spec.Scope)
		if failure != nil {
			return nil, errors.New(failure.message)
		}
		resolved = nodes
	default:
		ids := acceptedNodeIDs(spec.Nodes)
		if len(ids) == 0 {
			return nil, check.ErrNoNodes
		}
		nodes, err := s.nodeRefs(ctx, ids)
		if err != nil {
			return nil, err
		}
		if len(nodes) == 0 {
			return nil, fmt.Errorf("%w：选中的节点在排队期间已被移除（订阅刷新）", check.ErrNoNodes)
		}
		resolved = nodes
	}
	if len(resolved) == 0 {
		return nil, check.ErrNoNodes
	}
	return keepAcceptedOrder(spec.Nodes, resolved), nil
}

// acceptedNodeIDs 取受理时清单里的节点 id（去重、去空）。
func acceptedNodeIDs(nodes []check.NodeRef) []string {
	ids := make([]string, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		if node.ID == "" || seen[node.ID] {
			continue
		}
		seen[node.ID] = true
		ids = append(ids, node.ID)
	}
	return ids
}

// keepAcceptedOrder 让重新解析出的清单沿用受理时的顺序，新出现的节点排在后面。
func keepAcceptedOrder(accepted, resolved []check.NodeRef) []check.NodeRef {
	current := make(map[string]check.NodeRef, len(resolved))
	for _, node := range resolved {
		current[node.ID] = node
	}
	ordered := make([]check.NodeRef, 0, len(resolved))
	taken := make(map[string]bool, len(resolved))
	for _, node := range accepted {
		fresh, ok := current[node.ID]
		if !ok || taken[node.ID] {
			continue
		}
		ordered = append(ordered, fresh)
		taken[node.ID] = true
	}
	for _, node := range resolved {
		if !taken[node.ID] {
			ordered = append(ordered, node)
			taken[node.ID] = true
		}
	}
	return ordered
}

// handleNodeExitHistory 回答「这个节点上次出口是什么、这次有没有漂」。
//
// 表7 的「漂移」标记与 5.2.2④ 的「与上次检查一致」都要可查询，
// 所以这里直接给出最近两条已完成检查的出口对比，而不是让界面自己拼。
func (s *Server) handleNodeExitHistory(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "id")
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	records, err := s.store.ListNodeExits(r.Context(), nodeID, 10)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取出口记录失败", nil)
		return
	}
	response := map[string]any{"nodeId": nodeID, "items": records, "changed": false, "message": ""}
	if len(records) > 0 {
		response["current"] = records[0]
	}
	if len(records) > 1 {
		response["previous"] = records[1]
		changed := records[0].ExitIP != records[1].ExitIP
		response["changed"] = changed
		if changed {
			response["message"] = check.DriftMessageChanged
		} else {
			response["message"] = check.DriftMessageSame
		}
	}
	s.writeJSON(w, http.StatusOK, response)
}

// handleNodesLatestResults 按节点聚合最近一次有结果的检查（Word 表7 八类信息列：
// 出口 IP 与漂移、Google、AI 三徽标、纯净分、速度、整体状态都来自检查结果，
// ProxyNode 本身没有这些字段）。口径与出口基线一致：只统计终态任务——
// done 正常收尾；canceled/failed 按运行语义保留已有结果；同一节点最新优先。
// 没有任何检查历史时返回空 map：界面显示「未检测」，不编造数据。
func (s *Server) handleNodesLatestResults(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
		return
	}
	jobs := make([]check.Job, 0, 32)
	if s.runs != nil {
		jobs = append(jobs, s.runs.List()...)
	}
	known := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		known[job.ID] = true
	}
	persistedJobs, persistErr := s.persistedJobs(r.Context())
	if persistErr != nil {
		s.writeError(w, http.StatusInternalServerError, "HISTORY_UNAVAILABLE", "检查历史读取失败，请重试", nil)
		return
	}
	for _, job := range persistedJobs {
		if !known[job.ID] {
			jobs = append(jobs, job)
			known[job.ID] = true
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].CreatedAt.After(jobs[j].CreatedAt) })
	latest := make(map[string]check.NodeResult, 64)
	// 每条结果来自哪次任务的开始时刻：配置修订在这个时刻之后变化过，
	// 这条结果就可能是旧参数下跑出来的。
	references := make(map[string]time.Time, 64)
	for _, job := range jobs {
		switch job.Status {
		case check.StatusDone, check.StatusCanceled, check.StatusFailed, check.StatusInterrupted:
			// interrupted 也带上：强退后对账出来的那次运行，已完成节点的结果是真的，
			// 节点详情不该因为它没跑完就退回更旧的一条结论（与 canceled 同口径）。
		default:
			continue
		}
		for _, result := range job.Results {
			if _, seen := latest[result.NodeID]; !seen {
				latest[result.NodeID] = result
				references[result.NodeID] = resultReferenceTime(job)
			}
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generatedAt": time.Now().UTC().Format(time.RFC3339Nano),
		"results":     latest,
		// 参数修订变化后，旧结果仍如实返回（历史不可改写），但必须同时说明
		// 「这条结论跑在旧参数上，需重新体检」——不能让界面把它当现状。
		"configStale": s.staleConfigNodes(r.Context(), references),
	})
}

// jobFromPayload 把落库的任务 JSON 还原成与内存任务同构的 Job。
// 坏记录（不应出现）如实丢弃并返回 false，不伪造空任务。
func jobFromPayload(raw []byte) (check.Job, bool) {
	var job check.Job
	if err := json.Unmarshal(raw, &job); err != nil || job.ID == "" {
		return check.Job{}, false
	}
	normalizePersistedJob(&job)
	return job, true
}

// normalizePersistedJob 给历史任务补上 Word 表14 的默认口径。
//
// v6 之前落库的 payload 没有 runMode / scope / checkItems / speedVolumeMb：
// 不补默认值的话，报告里的「运行模式」是空字符串、「测速体积」是 0 MB，
// 看起来像数据坏了。补默认值等于如实说「那时候按增量 10 MB 跑的」。
func normalizePersistedJob(job *check.Job) {
	if job.RunMode == "" {
		job.RunMode = check.DefaultRunMode()
	}
	if job.Scope.Kind == "" {
		job.Scope = check.DefaultScope()
	}
	if len(job.CheckItems) == 0 {
		job.CheckItems = job.Options.Items()
		if len(job.CheckItems) == 0 {
			job.CheckItems = check.DefaultCheckItems()
		}
	}
	if job.SpeedVolumeMB == 0 {
		job.SpeedVolumeMB = check.SpeedVolumeDefaultMB
	}
}

// persistedJobs 读取落库的终态任务（重启后仍可查——退出确认里
// 「已完成的结果会保留」由此兑现）。读库失败时返回 (nil, error)：
// 调用方会据此判定历史不可用，不能冒充「历史都在」。
func (s *Server) persistedJobs(ctx context.Context) ([]check.Job, error) {
	if s.store == nil {
		return nil, nil
	}
	// Qoder v4：运行历史无静默删除上限——取全量（0 = 不限）。
	records, err := s.store.ListCheckRuns(ctx, 0)
	if err != nil {
		return nil, err
	}
	jobs := make([]check.Job, 0, len(records))
	for _, record := range records {
		if job, ok := jobFromPayload(record.Payload); ok {
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	items := s.runs.List()
	// 合并落库的终态任务：内存优先（同 id 以内存为准——它包含运行中的任务，
	// 也覆盖刚落库还没被淘汰的记录），不在内存里的历史任务补到后面，
	// 最后按创建时间倒序统一排序，保持「最新在前」的原有契约。
	// 落库读失败时返回 HTTP 500，不能冒充「零条历史」或「全在内存」。
	persistedJobs, persistErr := s.persistedJobs(r.Context())
	if persistErr != nil {
		s.writeError(w, http.StatusInternalServerError, "HISTORY_UNAVAILABLE", "检查历史读取失败，请重试", nil)
		return
	}

	known := make(map[string]bool, len(items))
	for _, job := range items {
		known[job.ID] = true
	}
	for _, job := range persistedJobs {
		if !known[job.ID] {
			items = append(items, job)
			known[job.ID] = true
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	job, err := s.runs.Get(id)
	if errors.Is(err, check.ErrNotFound) {
		// 内存没有（重启后或已被上限淘汰）→ 落库兜底。
		if s.store != nil {
			record, recordErr := s.store.GetCheckRun(r.Context(), id)
			if recordErr == nil {
				if persisted, ok := jobFromPayload(record.Payload); ok {
					s.writeJSON(w, http.StatusOK, persisted)
					return
				}
				// 载荷坏掉：记录存在但无法反序列化
				s.writeError(w, http.StatusInternalServerError, "RUN_CORRUPTED", "该检查记录已损坏无法读取", nil)
				return
			}
			if !errors.Is(recordErr, store.ErrNotFound) {
				// 数据库读取错误（非 not found）
				s.writeError(w, http.StatusInternalServerError, "HISTORY_READ_ERROR", "检查历史读取失败，请重试", nil)
				return
			}
			// 数据库也找不到 = 真的不存在
		}
		// 运行记录不存在统一用 RUN_NOT_FOUND：它是 PRD 5.4 的 run_not_found，
		// 界面据此显示「该检查记录已被清理」而不是一句泛泛的 404。
		s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "该检查记录不存在或已被清理", nil)
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "INTERNAL", "读取任务失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.runs.Cancel(id); err != nil {
		if errors.Is(err, check.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "该检查记录不存在或已被清理", nil)
			return
		}
		s.writeError(w, http.StatusConflict, "NOT_RUNNING", err.Error(), nil)
		return
	}
	job, _ := s.runs.Get(id)
	s.writeJSON(w, http.StatusAccepted, job)
}

// handleRetryRun 只尝试保存已完成任务的结果，避免重复执行节点检查。
func (s *Server) handleRetryRun(w http.ResponseWriter, r *http.Request) {
	job, err := s.runs.RetryPersist(chi.URLParam(r, "id"))
	switch {
	case err == nil:
		s.writeJSON(w, http.StatusOK, job)
	case errors.Is(err, check.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "该检查记录不存在或已被清理", nil)
	case errors.Is(err, check.ErrNotRetryable):
		s.writeError(w, http.StatusConflict, "NOT_RETRYABLE", "该任务没有待补写的结果", nil)
	case errors.Is(err, check.ErrRetryInProgress):
		s.writeError(w, http.StatusConflict, "RETRY_IN_PROGRESS", "该任务正在补写，请稍候", nil)
	case errors.Is(err, check.ErrRunnerClosed):
		s.writeError(w, http.StatusServiceUnavailable, "CHECKS_UNAVAILABLE", "检查队列正在关闭", nil)
	default:
		s.writeError(w, http.StatusInternalServerError, "PERSISTENCE_UNCONFIRMED", "补写失败，请稍候重试", nil)
	}
}

// handleRunEvents 是 SSE 进度流。
//
// 断线重连带 `Last-Event-ID` 请求头（或 `lastEventId` 查询参数）就能补齐错过的事件；
// 只推事件不推全量状态，前端因此不会把「旧任务的结果」当成当前结果。
func (s *Server) handleRunEvents(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	from := -1 // 哨兵值
	// Last-Event-ID 请求头优先；查询参数 lastEventId 仅在请求头缺失或非法时兜底。
	// 负数或非法值按 0 处理（重放全部历史），不报错也不 panic。
	if headerRaw := r.Header.Get("Last-Event-ID"); headerRaw != "" {
		from = nonNegativeAtoi(headerRaw, -1)
	}
	if from < 0 { // 请求头缺失或非法
		if queryRaw := r.URL.Query().Get("lastEventId"); queryRaw != "" {
			from = nonNegativeAtoi(queryRaw, 0)
		} else {
			from = 0
		}
	}
	events, cancel, err := s.runs.Subscribe(id, from)
	if err != nil {
		s.writeError(w, http.StatusNotFound, "RUN_NOT_FOUND", "该检查记录不存在或已被清理", nil)
		return
	}
	defer cancel()

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "当前连接不支持流式响应", nil)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// 重连间隔交给浏览器/客户端；客户端也应按 1s 退避。
	_, _ = fmt.Fprint(w, "retry: 1000\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			payload, err := json.Marshal(event)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.ID, event.Type, payload); err != nil {
				return
			}
			flusher.Flush()
			if event.Type == "finished" {
				return
			}
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
