package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

const (
	maxSubscriptionBytes = 4 << 20 // 4 MiB，足够一份大订阅，也避免把内存打满
	maxImportURLLength   = 2048
	// 导入请求体上限：4 MiB 内容经 JSON 转义（换行、引号各占两个字节）后会变大，
	// 按内容上限的两倍再加 64 KiB 字段余量放行；内容本身仍按 maxSubscriptionBytes 判定。
	maxImportBodyBytes = 2*maxSubscriptionBytes + 64<<10
)

type importRequest struct {
	ClientRequestID string `json:"clientRequestId,omitempty"`
	Kind            string `json:"kind"`    // url | paste | file
	Name            string `json:"name"`    // 可选显示名
	URL             string `json:"url"`     // kind=url
	Content         string `json:"content"` // kind=paste|file
	// 阶段 A 请求配置（可选；空值回落默认 system + clash）。
	NetworkMode    string `json:"networkMode,omitempty"`
	RequestProfile string `json:"requestProfile,omitempty"`
	CustomUA       string `json:"customUA,omitempty"`
}

// requestProfileFromImport 从导入请求构造已校验的请求配置。
func requestProfileFromImport(req importRequest) (subscription.RequestProfile, error) {
	profile := subscription.DefaultRequestProfile()
	if req.NetworkMode != "" {
		profile.NetworkMode = subscription.NetworkMode(req.NetworkMode)
	}
	if req.RequestProfile != "" {
		profile.Profile = subscription.ProfileKind(req.RequestProfile)
	}
	profile.CustomUA = req.CustomUA
	return profile.Normalize()
}

type importResponse struct {
	Subscription subscriptionView `json:"subscription"`
	Imported     int              `json:"imported"`
	Duplicated   int              `json:"duplicated"`
	SourceCount  int              `json:"sourceCount"`
	Skipped      int              `json:"skipped"`
	// 解析重复与存储侧重复分列统计；duplicated = 两者之和（设计 §6 账目）。
	ParsedDuplicates int                  `json:"parsedDuplicates"`
	StoredDuplicates int                  `json:"storedDuplicates"`
	Issues           []subscription.Issue `json:"issues"`
	Nodes            []store.Node         `json:"nodes"`
	ParsedKinds      map[string]int       `json:"parsedKinds"`
	SourceKinds      map[string]int       `json:"sourceKinds"`
	// AccountingDegraded 为 true 表示「库中已有配置」对比失败（导入路径
	// 恒为 false：新订阅库为空，无需对比）。前端必须显式提示降级口径。
	AccountingDegraded bool              `json:"accountingDegraded"`
	Source             map[string]string `json:"source"`
	Diagnostics        map[string]any    `json:"diagnostics,omitempty"`
}

// requireStore 在数据库未就绪时明确返回 503，避免用空数据冒充成功。
func (s *Server) requireStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.store == nil {
			s.writeError(w, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "本地数据库未就绪", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// subscriptionView 是对外响应的订阅视图：脱敏订阅 + 已保存请求配置。
// 内嵌平铺不改变既有字段；请求配置从 KV settings 读取。
// 对于 paste/file 类型，requestProfile/networkMode/customUA 省略（omitempty），
// 因为它们没有网络请求，不涉及请求配置。
type subscriptionView struct {
	store.Subscription
	NetworkMode    string `json:"networkMode,omitempty"`
	RequestProfile string `json:"requestProfile,omitempty"`
	CustomUA       string `json:"customUA,omitempty"`
}

// subscriptionViewFor 生成带请求配置的脱敏视图；读取失败回落默认口径。
// 对于 paste/file 类型的订阅，省略请求配置字段（不适用网络请求）。
func (s *Server) subscriptionViewFor(ctx context.Context, item store.Subscription) subscriptionView {
	// paste/file 没有 URL 下载，不涉及请求配置，直接返回脱敏订阅
	if item.Kind == "paste" || item.Kind == "file" {
		return subscriptionView{
			Subscription: sanitizeSubscription(item),
		}
	}
	profile, err := s.loadSubscriptionProfile(ctx, item.ID)
	if err != nil {
		profile = subscription.DefaultRequestProfile()
	}
	return subscriptionView{
		Subscription:   sanitizeSubscription(item),
		NetworkMode:    string(profile.NetworkMode),
		RequestProfile: string(profile.Profile),
		CustomUA:       profile.CustomUA,
	}
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListSubscriptions(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取订阅列表失败", nil)
		return
	}
	safe := make([]subscriptionView, 0, len(items))
	for _, item := range items {
		safe = append(safe, s.subscriptionViewFor(r.Context(), item))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": safe, "total": len(safe)})
}

func (s *Server) handleGetSubscription(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	item, err := s.store.GetSubscription(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "NOT_FOUND", "订阅不存在", nil)
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取订阅失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, s.subscriptionViewFor(r.Context(), item))
}

// handleGetSubscriptionSourceURL 只在用户显式复制时返回库里的原始订阅地址。
// 列表/详情/创建/刷新/编辑响应一律脱敏；这里是唯一的明文出口，仍要求鉴权且只读可用。
func (s *Server) handleGetSubscriptionSourceURL(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	item, err := s.store.GetSubscription(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "NOT_FOUND", "订阅不存在", nil)
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取订阅失败", nil)
		return
	}
	if item.Kind != "url" || strings.TrimSpace(item.URL) == "" {
		s.writeError(w, http.StatusBadRequest, "NO_SOURCE_URL", "该订阅来自粘贴或文件，没有可复制的订阅地址", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"url": item.URL})
}

func (s *Server) handleCreateSubscription(w http.ResponseWriter, r *http.Request) {
	var req importRequest
	// 不能用通用 decodeJSON：它的 1 MiB 截断会把 1–4 MiB 的文件/粘贴内容截成半截 JSON，
	// 与本路由的 4 MiB 内容上限和界面提示矛盾。
	if err := decodeJSONLimit(w, r, &req, maxImportBodyBytes); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "订阅内容超过 4 MiB", nil)
			return
		}
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	var requestHash string
	if req.ClientRequestID != "" {
		if len(req.ClientRequestID) > 128 || strings.TrimSpace(req.ClientRequestID) != req.ClientRequestID {
			s.writeError(w, http.StatusBadRequest, "INVALID_REQUEST_ID", "clientRequestId 格式不正确", nil)
			return
		}
		requestBytes, err := json.Marshal(req)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
			return
		}
		requestHash = fmt.Sprintf("%x", sha256.Sum256(requestBytes))
		response, err := s.store.FindSubscriptionImport(r.Context(), req.ClientRequestID, requestHash)
		if err == nil {
			s.writeImportResponseSnapshot(w, response)
			return
		}
		if errors.Is(err, store.ErrImportRequestConflict) {
			s.writeError(w, http.StatusConflict, "IMPORT_REQUEST_CONFLICT", "导入请求编号已用于其他内容，请重新发起导入", nil)
			return
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取导入记录失败，请重试", nil)
			return
		}
	}
	kind := strings.TrimSpace(req.Kind)
	switch kind {
	case "url", "paste", "file":
	default:
		s.writeError(w, http.StatusBadRequest, "INVALID_KIND", "导入方式必须是 url / paste / file", nil)
		return
	}

	var body []byte
	displayURL := ""
	var diagnostics map[string]any
	var profile subscription.RequestProfile
	if kind == "url" {
		parsed, err := s.validateImportURL(req.URL)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_URL", err.Error(), nil)
			return
		}
		// 阶段 A：请求配置先校验再下载；落库后三路径共用同一份。
		profile, err = requestProfileFromImport(req)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_REQUEST_PROFILE", err.Error(), nil)
			return
		}
		// 落库保留原始地址：刷新必须能带上令牌，否则带 token 的订阅永远刷不动。
		// 对外一律经 sanitizeSubscription 脱敏，明文不出接口。
		displayURL = parsed.String()
		fetched, diag, fetchErr := s.fetchSubscription(r.Context(), parsed, profile)
		if fetchErr != nil {
			s.writeSubFetchError(w, fetchErr)
			return
		}
		body = fetched
		diagnostics = diagnosticsMap(diag)
	} else {
		if strings.TrimSpace(req.Content) == "" {
			s.writeError(w, http.StatusBadRequest, "EMPTY_CONTENT", "订阅内容为空", nil)
			return
		}
		if len(req.Content) > maxSubscriptionBytes {
			s.writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "订阅内容超过 4 MiB", nil)
			return
		}
		body = []byte(req.Content)
		// paste/file 没有网络请求，不涉及请求配置，profile 保持零值
		// subscriptionViewFor 会对这些类型省略请求配置字段
	}

	nodes, issues, stats, err := subscription.ParsePayloadWithStats(body)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, "PARSE_FAILED", err.Error(), nil)
		return
	}
	if len(nodes) == 0 {
		s.writeError(w, http.StatusUnprocessableEntity, "NO_NODES", "没有解析出任何可用节点", map[string]any{"issues": issues})
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = defaultSubscriptionName(kind, displayURL)
	}
	records := nodeRecordsFromParsed(nodes)
	accounting := accountingWithComparison(nodes, stats, nil, nil)
	if req.ClientRequestID != "" {
		profilePayload, err := json.Marshal(profile)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "保存导入配置失败", nil)
			return
		}
		if issues == nil {
			issues = []subscription.Issue{}
		}
		payload, err := s.store.CreateSubscriptionImport(r.Context(), req.ClientRequestID, requestHash,
			store.Subscription{Name: name, Kind: kind, URL: displayURL, Enabled: true}, records, string(profilePayload),
			func(updated store.Subscription, nodeList []store.Node) ([]byte, error) {
				// 路径、任意查询参数和用户信息都可能包含凭据，不复制进重放记录。
				updated.URL = sanitizeDisplayURL(updated.URL)
				// 在事务回调中不能调用 subscriptionViewFor（会导致死锁），使用已知的 profile 信息
				view := subscriptionView{
					Subscription:   updated,
					NetworkMode:    string(profile.NetworkMode),
					RequestProfile: string(profile.Profile),
					CustomUA:       profile.CustomUA,
				}
				return json.Marshal(importResponse{
					Subscription: view, Imported: accounting.Imported,
					Duplicated: accounting.Duplicated, SourceCount: accounting.SourceCount, Skipped: accounting.Skipped,
					ParsedDuplicates: accounting.ParsedDuplicates, StoredDuplicates: accounting.StoredDuplicates,
					Issues: issues, Nodes: nodeList, ParsedKinds: accounting.ParsedKinds, SourceKinds: accounting.SourceKinds,
					AccountingDegraded: accounting.ComparisonDegraded,
					Source:             map[string]string{"kind": kind, "url": sanitizeDisplayURL(displayURL)}, Diagnostics: diagnostics,
				})
			})
		if errors.Is(err, store.ErrImportRequestConflict) {
			s.writeError(w, http.StatusConflict, "IMPORT_REQUEST_CONFLICT", "导入请求编号已用于其他内容，请重新发起导入", nil)
			return
		}
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "保存导入结果失败，请重试", nil)
			return
		}
		s.writeImportResponseSnapshot(w, payload)
		return
	}
	created, err := s.store.CreateSubscription(r.Context(), store.Subscription{
		Name:    name,
		Kind:    kind,
		URL:     displayURL,
		Enabled: true,
	})
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "创建订阅失败", nil)
		return
	}

	// 规范运行配置按条目一对一配对写入私密列；写不出来的节点由 store 标成
	// 「本次未生成完整参数」，界面据此要求重新导入。
	// 源条目账目（设计 §6）：新订阅库为空，完整条目全部算新增。
	// sourceCount = imported + duplicated + skipped 在此恒成立；
	// 无需与库中已有配置对比，账目对比不降级。
	if _, _, err := s.store.ReplaceNodes(r.Context(), created.ID, records); err != nil {
		_ = s.store.DeleteSubscription(r.Context(), created.ID)
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "写入节点失败", nil)
		return
	}
	// 请求配置与订阅绑定落库（KV settings，不改 store 表结构）：
	// 手动刷新与定时刷新读取同一份，保证三路径口径一致。
	// 对所有类型保存 profile（包括 paste/file，虽然它们不会用到，但保持数据一致性）。
	if saveErr := s.saveSubscriptionProfile(r.Context(), created.ID, profile); saveErr != nil {
		s.logger.Warn("保存订阅请求配置失败", "subscription_id", created.ID, "error", saveErr)
	}
	_ = s.store.MarkRefreshed(r.Context(), created.ID)
	updated, err := s.store.GetSubscription(r.Context(), created.ID)
	if err != nil {
		updated = created
	}

	nodeList, _ := s.store.ListNodes(r.Context(), store.NodeFilter{SubscriptionID: created.ID, Limit: 500})
	if issues == nil {
		issues = []subscription.Issue{}
	}
	s.writeJSON(w, http.StatusCreated, importResponse{
		Subscription:       s.subscriptionViewFor(r.Context(), updated),
		Imported:           accounting.Imported,
		Duplicated:         accounting.Duplicated,
		SourceCount:        accounting.SourceCount,
		Skipped:            accounting.Skipped,
		ParsedDuplicates:   accounting.ParsedDuplicates,
		StoredDuplicates:   accounting.StoredDuplicates,
		Issues:             issues,
		Nodes:              nodeList,
		ParsedKinds:        accounting.ParsedKinds,
		SourceKinds:        accounting.SourceKinds,
		AccountingDegraded: accounting.ComparisonDegraded,
		Source:             map[string]string{"kind": kind, "url": sanitizeDisplayURL(displayURL)},
		Diagnostics:        diagnostics,
	})
}

// writeImportResponseSnapshot 用当前规则脱敏历史幂等响应。导入开始时查到旧
// 响应，或完成下载后在事务内查到同键响应，都经过这里。
func (s *Server) writeImportResponseSnapshot(w http.ResponseWriter, payload []byte) {
	var response *importResponse
	if err := json.Unmarshal(payload, &response); err != nil || response == nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取导入记录失败，请重试", nil)
		return
	}
	// subscriptionView 已在序列化时包含脱敏 URL，无需再次脱敏
	if raw := response.Source["url"]; raw != "" {
		response.Source["url"] = sanitizeDisplayURL(raw)
	}
	s.writeJSON(w, http.StatusCreated, response)
}

func (s *Server) handleUpdateSubscription(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Name       *string `json:"name"`
		URL        *string `json:"url"`
		Enabled    *bool   `json:"enabled"`
		UpdateCron *string `json:"updateCron"`
		AutoCheck  *bool   `json:"autoCheck"`
		// 阶段 A：请求配置可随编辑保存（与导入/刷新同一落库位置）。
		NetworkMode    *string `json:"networkMode"`
		RequestProfile *string `json:"requestProfile"`
		CustomUA       *string `json:"customUA"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求体不是合法 JSON", nil)
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		s.writeError(w, http.StatusBadRequest, "INVALID_NAME", "订阅名称不能为空", nil)
		return
	}
	// 频率必须在写任何字段之前校验：表29/30 的保存不允许「名字改了、频率没改成」。
	if req.UpdateCron != nil && strings.TrimSpace(*req.UpdateCron) != "" {
		if _, err := cron.Parse(strings.TrimSpace(*req.UpdateCron)); err != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_CRON",
				"Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *", nil)
			return
		}
	}
	if req.URL != nil {
		value := strings.TrimSpace(*req.URL)
		parsed, parseErr := s.validateImportURL(value)
		if parseErr != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_URL", parseErr.Error(), nil)
			return
		}
		normalized := parsed.String()
		req.URL = &normalized
	}
	// 阶段 A：请求配置有任一字段出现时，按「读改写」保存到 KV。
	// 问题 04 修复：使用事务式更新，确保订阅本体与请求配置在同一个事务中提交。
	var pendingProfile *subscription.RequestProfile
	if req.NetworkMode != nil || req.RequestProfile != nil || req.CustomUA != nil {
		current, profileErr := s.loadSubscriptionProfile(r.Context(), id)
		if profileErr != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取订阅请求配置失败", nil)
			return
		}
		if req.NetworkMode != nil {
			current.NetworkMode = subscription.NetworkMode(*req.NetworkMode)
		}
		if req.RequestProfile != nil {
			current.Profile = subscription.ProfileKind(*req.RequestProfile)
		}
		if req.CustomUA != nil {
			current.CustomUA = *req.CustomUA
		}
		normalized, normalizeErr := current.Normalize()
		if normalizeErr != nil {
			s.writeError(w, http.StatusBadRequest, "INVALID_REQUEST_PROFILE", normalizeErr.Error(), nil)
			return
		}
		pendingProfile = &normalized
	}
	// 问题 04 修复：使用事务式更新，将请求配置与订阅本体一起提交。
	var updated store.Subscription
	var err error
	if pendingProfile != nil {
		payload, marshalErr := json.Marshal(*pendingProfile)
		if marshalErr != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "序列化请求配置失败", nil)
			return
		}
		settingsUpdates := map[string]string{
			subscriptionProfileKey(id): string(payload),
		}
		updated, err = s.store.UpdateSubscriptionWithSettings(r.Context(), id, req.Name, req.URL, req.Enabled, req.UpdateCron, req.AutoCheck, settingsUpdates)
	} else {
		updated, err = s.store.UpdateSubscriptionFull(r.Context(), id, req.Name, req.URL, req.Enabled, req.UpdateCron, req.AutoCheck)
	}
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "NOT_FOUND", "订阅不存在", nil)
		return
	}
	if err != nil {
		// 问题 01 相关：如果是掩码拒绝错误，传递具体错误信息而不是通用包装
		errMsg := err.Error()
		if strings.Contains(errMsg, "脱敏") || strings.Contains(errMsg, "***") || strings.Contains(errMsg, "编码形式") {
			s.writeError(w, http.StatusBadRequest, "INVALID_URL", errMsg, nil)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "更新订阅失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, s.subscriptionViewFor(r.Context(), updated))
}

func (s *Server) handleDeleteSubscription(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	err := s.store.DeleteSubscription(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "NOT_FOUND", "订阅不存在", nil)
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "删除订阅失败", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// refreshError 是订阅刷新失败的可判定口径（HTTP 状态 + 错误码 + 人话）。
type refreshError struct {
	status  int
	code    string
	message string
	details map[string]any
	cause   error
}

func (e *refreshError) Error() string { return e.message }

// Unwrap 让调用方（调度器）能按 errors.Is 识别「队列忙」等底层原因。
func (e *refreshError) Unwrap() error { return e.cause }

// refreshSubscription 是手动刷新与调度器共用的执行体：拉取、解析、写节点。
// 返回的 map 就是 /refresh 的响应体；调度器只关心 error。
//
// 刷新会整体替换节点快照与运行配置，必须与检查任务串行（P1-001）：
// 拉取到写库整段占用检查队列的串行通道；有检查在跑或排队时直接返回
// 409 CHECKS_BUSY（cause=check.ErrBusy），由调度器把这次刷新留到下一个 tick。
// 「更新后自动检查」在释放通道之前优先入队，保证它紧跟这次刷新执行。
func (s *Server) refreshSubscription(ctx context.Context, id string) (map[string]any, error) {
	opCtx := ctx
	release := func() {}
	if s.runs != nil {
		acquired, releaseFn, err := s.runs.AcquireExclusive(ctx, "subscription-refresh")
		switch {
		case errors.Is(err, check.ErrRunnerClosed):
			return nil, &refreshError{status: http.StatusServiceUnavailable, code: "ENGINE_NOT_READY",
				message: "本地服务正在退出，本次订阅更新未执行", cause: err}
		case err != nil:
			return nil, &refreshError{status: http.StatusConflict, code: "CHECKS_BUSY",
				message: "检查任务正在运行或排队，订阅更新需等它结束后再执行", cause: err}
		}
		opCtx, release = acquired, releaseFn
	}
	defer release()
	payload, updated, err := s.refreshSubscriptionLocked(opCtx, id)
	if err != nil {
		return nil, err
	}
	// 表30「关联体检」：刷新成功后按订阅范围发起 AI + 纯净度检查。
	// 失败只影响这次自动体检，不影响刷新结果本身（刷新已经写库成功），
	// 但结果必须回给界面——静默吞掉等于让用户以为体检也在跑。这里在释放
	// 独占通道前入队，保证并发到达的手动检查不会插到这次联动检查前面。
	payload["autoCheck"] = s.maybeAutoCheckExclusive(opCtx, updated)
	return payload, nil
}

func (s *Server) recordRefreshFailure(ctx context.Context, id, message string, guard store.Subscription) error {
	if err := s.store.MarkRefreshFailed(ctx, id, message, guard); err != nil {
		if errors.Is(err, store.ErrSubscriptionStale) {
			// CAS 未命中：刷新期间订阅已被编辑，旧失败状态已过期
			return err
		}
		// 存储写失败
		s.logger.Warn("保存订阅刷新失败状态失败", "subscription_id", id, "error", err)
		return fmt.Errorf("STORE_ERROR: %w", err)
	}
	return nil
}

// refreshSubscriptionLocked 是持有串行通道时执行的拉取 + 写库部分。
func (s *Server) refreshSubscriptionLocked(ctx context.Context, id string) (map[string]any, store.Subscription, error) {
	item, err := s.store.GetSubscription(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, store.Subscription{}, &refreshError{status: http.StatusNotFound, code: "NOT_FOUND", message: "订阅不存在"}
	}
	if err != nil {
		return nil, store.Subscription{}, &refreshError{status: http.StatusInternalServerError, code: "STORE_ERROR", message: "读取订阅失败"}
	}
	// ENG-01 修复：捕获刷新开始时的快照（URL、enabled、revision），用于写回时的 CAS 保护
	snapshot := item
	if item.URL == "" {
		return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "NO_SOURCE", message: "该订阅来自粘贴或文件，没有可刷新的地址"}
	}
	parsed, err := s.validateImportURL(item.URL)
	if err != nil {
		return nil, store.Subscription{}, &refreshError{status: http.StatusBadRequest, code: "INVALID_URL", message: err.Error()}
	}
	// 阶段 A：刷新与导入使用同一份已保存请求配置（读不到时回落默认）。
	profile, err := s.loadSubscriptionProfile(ctx, id)
	if err != nil {
		return nil, store.Subscription{}, &refreshError{status: http.StatusInternalServerError, code: "STORE_ERROR", message: "读取订阅请求配置失败"}
	}
	body, diag, err := s.fetchSubscription(ctx, parsed, profile)
	if err != nil {
		// 落库的 last_error 与响应同源：统一用脱敏后的稳定文案，
		// 不让 err.Error() 里的完整 URL / 查询串进入数据库与界面。
		if recordErr := s.recordRefreshFailure(ctx, id, describeSubscriptionFetchFailure(err).Message, snapshot); recordErr != nil {
			if errors.Is(recordErr, store.ErrSubscriptionStale) {
				return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "REFRESH_STALE",
					message: "刷新期间订阅已被修改，本次刷新结果已丢弃", cause: recordErr}
			}
			// last_error 落库失败（非 stale）：recordRefreshFailure 已记日志，
			// 这里仍返回原下载错误，不把「下载失败 + 顺手记失败状态也失败」
			// 误报成 STORE_ERROR；recordErr 不进入响应错误码（P3-01）。
		}
		return nil, store.Subscription{}, downloadRefreshFailure(err)
	}
	// 设计 §6：真正 HTML/登录页返回 SUB_CONTENT_UNSUPPORTED，不把页面原文写进错误。
	if looksLikeHTMLPage(body) {
		if recordErr := s.recordRefreshFailure(ctx, id, "订阅源返回了 HTML 页面而非订阅内容", snapshot); recordErr != nil {
			if errors.Is(recordErr, store.ErrSubscriptionStale) {
				return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "REFRESH_STALE",
					message: "刷新期间订阅已被修改，本次刷新结果已丢弃", cause: recordErr}
			}
			// last_error 落库失败（非 stale）：已记日志，仍返回原始 HTML 页语义，
			// 不误报 STORE_ERROR（P3-01）。
		}
		return nil, store.Subscription{}, &refreshError{status: http.StatusUnprocessableEntity, code: "SUB_CONTENT_UNSUPPORTED",
			message: "订阅源返回了登录页或 HTML 页面，不是可解析的订阅内容"}
	}
	nodes, issues, stats, err := subscription.ParsePayloadWithStats(body)
	if err != nil {
		if recordErr := s.recordRefreshFailure(ctx, id, err.Error(), snapshot); recordErr != nil {
			if errors.Is(recordErr, store.ErrSubscriptionStale) {
				return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "REFRESH_STALE",
					message: "刷新期间订阅已被修改，本次刷新结果已丢弃", cause: recordErr}
			}
			// last_error 落库失败（非 stale）：已记日志，仍返回原始解析失败语义，
			// 不误报 STORE_ERROR（P3-01）。
		}
		return nil, store.Subscription{}, &refreshError{status: http.StatusUnprocessableEntity, code: "PARSE_FAILED", message: err.Error()}
	}
	if issues == nil {
		issues = []subscription.Issue{}
	}
	// 解析成功但 0 个可用节点：这既不是「刷新成功」，也不是「上游把节点删光了」。
	// store 对空输入是防御性 no-op（不删库），所以绝不能继续往下走 MarkRefreshed——
	// 否则旧节点原样留在库里，界面却看到 200 +「刷新成功」，与订阅真实快照不一致，
	// 调度器还会把这次刷新记为成功。口径与导入一致：422 NO_NODES + 记录 last_error，
	// 节点表、node_count、last_refreshed_at 全部不动，也不发起自动检查。
	if len(nodes) == 0 {
		message := "订阅解析后没有可用节点"
		detail := message
		if len(issues) > 0 {
			detail = fmt.Sprintf("%s（%d 条解析问题）", message, len(issues))
		}
		if recordErr := s.recordRefreshFailure(ctx, id, detail, snapshot); recordErr != nil {
			if errors.Is(recordErr, store.ErrSubscriptionStale) {
				return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "REFRESH_STALE",
					message: "刷新期间订阅已被修改，本次刷新结果已丢弃", cause: recordErr}
			}
			// last_error 落库失败（非 stale）：已记日志，仍按原始语义返回 NO_NODES，
			// 不误报 STORE_ERROR（P3-01）。
		}
		return nil, store.Subscription{}, &refreshError{
			status:  http.StatusUnprocessableEntity,
			code:    "NO_NODES",
			message: message,
			details: map[string]any{"issues": issues},
		}
	}
	// 规范运行配置一并写入私密列：刷新是「按快照替换」，同一份参数重新导入
	// 不会推进配置修订时刻，真变了才让当前结果与推荐失效。
	records := nodeRecordsFromParsed(nodes)
	// 源条目账目（设计 §6）：替换前先取库中已有配置修订集合——完整条目里
	// 「库中已有同配置」的算存储侧重复，其余算新增；不完整条目恒算 skipped。
	// 读取失败时导入行为不变（完整条目全部送存储），但账目显式降级：
	// accountingDegraded=true 让界面如实说明「无法区分存储重复」，
	// 绝不静默把所有完整条目冒充成真实新增。
	existing, compareErr := s.existingRevisionSet(ctx, id)
	accounting := accountingWithComparison(nodes, stats, existing, compareErr)
	// 按快照做差集：新增写进去、同指纹更新、快照里没有的删掉（同一个事务）。
	// removed 必须如实回给界面：上游下线节点是用户要看见的事实，不能静默。
	// ENG-01 修复：传递刷新开始时的快照用于 CAS 保护；条件不匹配时整体回滚并返回错误
	result, updated, err := s.store.RefreshSubscriptionNodes(ctx, id, records, snapshot)
	if err != nil {
		if errors.Is(err, store.ErrSubscriptionStale) {
			// CAS 失败：刷新期间订阅已被编辑或删除，旧响应已丢弃
			// 保留 cause: err 以便 scheduler 用 errors.Is(store.ErrSubscriptionStale) 识别
			s.logger.Info("刷新快照已过期，已丢弃旧响应", "subscription_id", id)
			return nil, store.Subscription{}, &refreshError{status: http.StatusConflict, code: "REFRESH_STALE",
				message: "刷新期间订阅已被修改，本次刷新结果已丢弃", cause: err}
		}
		return nil, store.Subscription{}, &refreshError{status: http.StatusInternalServerError, code: "STORE_ERROR", message: "写入节点失败"}
	}
	return map[string]any{
		"subscription":       sanitizeSubscription(updated),
		"imported":           accounting.Imported,
		"duplicated":         accounting.Duplicated,
		"removed":            result.Removed,
		"sourceCount":        accounting.SourceCount,
		"skipped":            accounting.Skipped,
		"parsedDuplicates":   accounting.ParsedDuplicates,
		"storedDuplicates":   accounting.StoredDuplicates,
		"sourceKinds":        accounting.SourceKinds,
		"parsedKinds":        accounting.ParsedKinds,
		"accountingDegraded": accounting.ComparisonDegraded,
		"issues":             issues,
		"diagnostics":        diagnosticsMap(diag),
	}, updated, nil
}

// autoCheckResult 是「更新后自动检查」这次附带动作的真实结果。
//
// 为什么要有它：自动检查是刷新成功后的**附带动作**，它失败不能让刷新报错，
// 但也不能只写一行日志——用户看到「订阅已更新」，会默认体检已经跑起来了。
// 于是把结果结构化回给界面：started=true 带 runId；false 带可判定的 code、
// 一句原因和一句动作建议。
type autoCheckResult struct {
	Started bool   `json:"started"`
	RunID   string `json:"runId,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Advice  string `json:"advice,omitempty"`
}

// maybeAutoCheck 在订阅刷新成功后按「更新后自动检查」发起一次检查。
//
// 范围必须是**整份订阅**：ListNodes 会把 limit>500 钳到 200，超过 500 个节点的
// 订阅会被静默截断。这里走 ListAllNodesForSubscription（单事务分页全量读取），
// 且 NodeRefs 按批查询，保证 500+ 节点全部进入这次 AI + 纯净度检查。
func (s *Server) maybeAutoCheck(ctx context.Context, sub store.Subscription) autoCheckResult {
	return s.queueAutoCheck(ctx, sub, func(spec check.Spec) (check.Job, error) {
		return s.runs.StartSpec(spec)
	})
}

func (s *Server) maybeAutoCheckExclusive(ctx context.Context, sub store.Subscription) autoCheckResult {
	return s.queueAutoCheck(ctx, sub, func(spec check.Spec) (check.Job, error) {
		return s.runs.StartSpecPriority(spec)
	})
}

func (s *Server) queueAutoCheck(ctx context.Context, sub store.Subscription, start func(check.Spec) (check.Job, error)) autoCheckResult {
	if !sub.AutoCheck {
		return autoCheckResult{Code: "auto_check_disabled", Message: "该订阅未开启「更新后自动检查」"}
	}
	if s.runs == nil || s.store == nil || s.nodeRefs == nil {
		return autoCheckResult{
			Code:    "checks_unavailable",
			Message: "检查队列或本地数据库未就绪，本次联动检查未发起",
			Advice:  "重启本地服务后，在「检查任务」页手动发起一次检查",
		}
	}
	nodes, err := s.store.ListAllNodesForSubscription(ctx, sub.ID)
	if err != nil {
		s.logger.Warn("读取订阅节点失败，联动检查未发起", "subscription_id", sub.ID, "error", err)
		return autoCheckResult{
			Code:    "store_error",
			Message: "读取该订阅的节点失败，本次联动检查未发起",
			Advice:  "稍后在「检查任务」页手动发起一次检查",
		}
	}
	if len(nodes) == 0 {
		return autoCheckResult{
			Code:    "no_nodes",
			Message: "该订阅当前没有可检查的节点，本次联动检查未发起",
			Advice:  "刷新订阅确认节点已写入后再手动发起检查",
		}
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	refs, err := s.nodeRefs(ctx, ids)
	if err != nil || len(refs) == 0 {
		s.logger.Warn("解析订阅节点失败，联动检查未发起", "subscription_id", sub.ID, "error", err)
		return autoCheckResult{
			Code:    "store_error",
			Message: "解析该订阅的节点失败，本次联动检查未发起",
			Advice:  "稍后在「检查任务」页手动发起一次检查",
		}
	}
	job, startErr := start(check.Spec{
		Nodes: refs,
		Options: check.Options{
			AI:     true,
			Purity: true,
		},
		Scope:          check.Scope{Kind: check.ScopeSubscription, SubscriptionID: sub.ID},
		CheckItems:     []string{check.ItemAI, check.ItemPurity},
		SpeedVolumeMB:  check.SpeedVolumeDefaultMB,
		QueuedBy:       "subscription-auto-check",
		ResolveAtStart: s.resolveSpecNodesAtStart,
	})
	if startErr != nil {
		code, message, advice := autoCheckFailure(startErr)
		// 失败要留痕：日志 + 响应双通道，任何一边缺失都算静默吞错。
		s.logger.Warn("联动检查未发起", "subscription_id", sub.ID, "code", code, "error", startErr)
		return autoCheckResult{Code: code, Message: message, Advice: advice}
	}
	return autoCheckResult{Started: true, RunID: job.ID}
}

// autoCheckFailure 把入队失败翻成可判定的原因与动作建议。
func autoCheckFailure(err error) (code, message, advice string) {
	switch {
	case errors.Is(err, check.ErrQueueFull):
		return "queue_full",
			"检查队列已满（正在跑 1 个 + 排队已达上限），本次联动检查未发起",
			"等当前任务结束后，在「检查任务」页手动发起一次检查"
	case errors.Is(err, check.ErrBusy):
		return "run_busy", "已有检查任务在运行，本次联动检查未发起", "等当前任务结束后再手动发起检查"
	case errors.Is(err, check.ErrRunnerClosed):
		return "engine_shutting_down", "本地服务正在退出，本次联动检查未发起", "重新打开应用后再手动发起检查"
	case errors.Is(err, check.ErrNoNodes):
		return "no_nodes", "该订阅没有可检查的节点，本次联动检查未发起", "刷新订阅确认节点后再手动发起检查"
	}
	return "check_start_failed", "发起联动检查失败：" + err.Error(), "稍后在「检查任务」页手动发起一次检查"
}

// RefreshSubscription 实现 scheduler.RefreshFunc（订阅更新队列的执行体）。
//
// 这是内部直调入口，不走 HTTP 的 requireWritable 中间件——只读态下调度器的
// 后台更新循环仍会到点触发，必须在这里同样拒绝，否则会在不可信内核上继续写库。
func (s *Server) RefreshSubscription(ctx context.Context, id string) error {
	if err := s.readonlyGuard(); err != nil {
		return err
	}
	// 队列忙时返回的 refreshError 经 Unwrap 暴露 check.ErrBusy：
	// 调度器据此保留到期状态，下一个 tick 再试，而不是当作失败推进下次时间。
	_, err := s.refreshSubscription(ctx, id)
	return err
}

func (s *Server) handleRefreshSubscription(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	payload, err := s.refreshSubscription(r.Context(), id)
	if err != nil {
		var failure *refreshError
		if errors.As(err, &failure) {
			s.writeError(w, failure.status, failure.code, failure.message, failure.details)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "REFRESH_FAILED", "刷新订阅失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.NodeFilter{
		Query:          query.Get("query"),
		Protocol:       query.Get("protocol"),
		SubscriptionID: query.Get("subscriptionId"),
		Limit:          atoiDefault(query.Get("limit"), 200),
		Offset:         atoiDefault(query.Get("offset"), 0),
	}
	if query.Get("snapshot") == "1" {
		nodes, total, err := s.store.ListNodesSnapshot(r.Context(), filter)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取节点失败", nil)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{
			"items":    nodes,
			"total":    total,
			"matched":  len(nodes),
			"snapshot": true,
		})
		return
	}
	nodes, err := s.store.ListNodes(r.Context(), filter)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取节点失败", nil)
		return
	}
	total, err := s.store.CountNodes(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取节点失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"items":   nodes,
		"total":   total,
		"matched": len(nodes),
	})
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	node, err := s.store.GetNode(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "NOT_FOUND", "节点不存在", nil)
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "读取节点失败", nil)
		return
	}
	s.writeJSON(w, http.StatusOK, node)
}

// subFetchError 区分订阅拉取失败的真实原因（Word 表11 导入失败提示的三类）：
// timeout=源站没有响应（等待 15 秒后超时）；status=返回了非 200；
// 其余（网络不可达 / 读取失败 / 超体积）归入 network。界面按 code 给出路按钮，
// 引擎只负责如实报告是哪一类，不替界面写文案。
type subFetchError struct {
	kind       string // timeout | status | network
	httpStatus int    // kind=status 时的真实 HTTP 状态码；其余为 0
	message    string
}

func (e *subFetchError) Error() string { return e.message }

// statusCode 与 errorCode 把类别映射成接口错误码；文案仍由 message 原样携带。
func (e *subFetchError) statusCode() int {
	if e.kind == "timeout" {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

func (e *subFetchError) errorCode() string {
	switch e.kind {
	case "timeout":
		return "SUB_FETCH_TIMEOUT"
	case "status":
		return "SUB_FETCH_STATUS"
	}
	return "FETCH_FAILED"
}

// writeSubFetchError 把拉取失败按真实类别写回响应（阶段 A 起统一识别
// subscription.DownloadError：码值即设计 §8 错误码，状态码与原因由
// describeSubscriptionFetchFailure 统一换算）。
func (s *Server) writeSubFetchError(w http.ResponseWriter, err error) {
	var de *subscription.DownloadError
	if errors.As(err, &de) {
		problem := describeSubscriptionFetchFailure(err)
		s.writeError(w, problem.Status, problem.Code, problem.Message, problem.Details)
		return
	}
	var fe *subFetchError
	if errors.As(err, &fe) {
		var details map[string]any
		if fe.kind == "status" {
			details = map[string]any{"httpStatus": fe.httpStatus}
		}
		s.writeError(w, fe.statusCode(), fe.errorCode(), fe.message, details)
		return
	}
	// 未知错误不回显 err.Error()：url.Error 的原文带完整订阅地址与查询串。
	s.writeError(w, http.StatusBadGateway, "FETCH_FAILED", "拉取订阅失败：网络不可达或地址无效", nil)
}

// isTimeoutSignal 判断 client/transport 层返回的错误是否携带超时信号：
// net.Error.Timeout()=true（url.Error 会向错误链透传），或错误链含
// context.DeadlineExceeded / os.ErrDeadlineExceeded。仅用于把「等不到响应」
// 与「连不上/读失败」区分开——后者才是 network 类。
func isTimeoutSignal(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// fetchSubscription 用统一下载器（阶段 A）按已保存请求配置抓取订阅：
// 导入、手动刷新、定时刷新三路径共用；超时/TLS/代理/Fake-IP 策略都在
// subscription.Downloader 内统一执行，本函数只负责 HTML 页面识别。
func (s *Server) fetchSubscription(ctx context.Context, target *url.URL, profile subscription.RequestProfile) ([]byte, *subscription.Diagnostics, error) {
	if s.downloader == nil {
		return nil, nil, &subscription.DownloadError{
			Code:    subscription.CodeCapabilityMissing,
			Message: "订阅下载器未装配",
		}
	}
	body, diag, err := s.downloader.Fetch(ctx, target, profile)
	if err != nil {
		return nil, diag, err
	}
	if looksLikeHTMLPage(body) {
		return nil, diag, &subscription.DownloadError{
			Code:    subscription.CodeContentUnsupported,
			Message: "订阅源返回了登录页或 HTML 页面，不是可解析的订阅内容",
		}
	}
	return body, diag, nil
}

// looksLikeHTMLPage 识别登录页/HTML 正文（只看开头，不读全文、不回显内容）。
func looksLikeHTMLPage(body []byte) bool {
	text := strings.TrimSpace(strings.TrimPrefix(string(body), "\xef\xbb\xbf"))
	lower := strings.ToLower(text)
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

// diagnosticsMap 把下载诊断转成响应字段；诊断本身已脱敏
// （不含完整 URL、原始正文、代理认证信息）。
func diagnosticsMap(diag *subscription.Diagnostics) map[string]any {
	if diag == nil {
		return nil
	}
	return map[string]any{
		"networkMode":    diag.NetworkMode,
		"requestProfile": diag.Profile,
		"proxyUsed":      diag.ProxyUsed,
		"dnsResolution":  diag.DNSResolution,
		"httpStatus":     diag.HTTPStatus,
		"contentType":    diag.ContentType,
		"elapsedMs":      diag.ElapsedMS,
	}
}

// downloadRefreshStatus 把下载错误码映射成 HTTP 状态。
func downloadRefreshStatus(code string) int {
	switch code {
	case subscription.CodeTargetBlocked:
		return http.StatusForbidden
	case subscription.CodeCapabilityMissing:
		return http.StatusServiceUnavailable
	case subscription.CodeContentUnsupported:
		return http.StatusUnprocessableEntity
	case subscription.CodeFetchTimeout:
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

// downloadRefreshFailure 把下载器错误转成刷新错误（含 HTTP 状态与错误码）。
// 与导入路径共用 describeSubscriptionFetchFailure，两条路径不得出现两种说法；
// 未知错误也走同一处兜底文案——err.Error() 可能带完整 URL，不能直接外发。
func downloadRefreshFailure(err error) *refreshError {
	problem := describeSubscriptionFetchFailure(err)
	return &refreshError{
		status:  problem.Status,
		code:    problem.Code,
		message: problem.Message,
		details: problem.Details,
	}
}

// ---- 阶段 A：每订阅请求配置（KV settings，不改 store 表结构） ----

// subscriptionProfileKeyPrefix 是请求配置在 settings 表里的键前缀。
const subscriptionProfileKeyPrefix = "subscription_profile:"

func subscriptionProfileKey(id string) string {
	return subscriptionProfileKeyPrefix + id
}

// loadSubscriptionProfile 读取已保存请求配置；无记录回落默认值。
func (s *Server) loadSubscriptionProfile(ctx context.Context, id string) (subscription.RequestProfile, error) {
	profile := subscription.DefaultRequestProfile()
	if s.store == nil {
		return profile, nil
	}
	raw, err := s.store.GetSetting(ctx, subscriptionProfileKey(id))
	if errors.Is(err, store.ErrSettingNotFound) {
		return profile, nil
	}
	if err != nil {
		return profile, err
	}
	var saved subscription.RequestProfile
	if json.Unmarshal([]byte(raw), &saved) != nil {
		// 记录损坏时回落默认（不阻塞下载），与「读不到时回落默认」一致。
		return profile, nil
	}
	return saved.Normalize()
}

// saveSubscriptionProfile 持久化请求配置。
func (s *Server) saveSubscriptionProfile(ctx context.Context, id string, profile subscription.RequestProfile) error {
	payload, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, subscriptionProfileKey(id), string(payload))
}

func (s *Server) validateImportURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("订阅地址不能为空")
	}
	if len(trimmed) > maxImportURLLength {
		return nil, errors.New("订阅地址过长")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, errors.New("订阅地址不是合法 URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("订阅地址只支持 http/https")
	}
	if parsed.Host == "" {
		return nil, errors.New("订阅地址缺少主机")
	}
	// 令牌等凭据只能走请求头，不允许塞进 URL（会进日志与历史记录）
	if parsed.User != nil {
		return nil, errors.New("订阅地址不能包含内嵌凭据")
	}
	// 列表/详情返回的是脱敏展示地址；把它原样提交回创建/导入/刷新会把占位符
	// 落库并变成不可用订阅。与更新路径同口径拒绝，而不是静默接受。
	if store.IsSanitizedPlaceholder(trimmed) {
		return nil, errors.New("订阅地址不能是脱敏占位符，请提供完整的真实地址")
	}
	// Task 9：明确白名单之外，禁止回环/私网目标（SSRF 门）。IP 字面量与
	// localhost 在导入时就能判定；其他主机名交给下载器拨号层守卫
	// （subscription.Downloader.guardedDial / preflightTarget）在解析后逐跳校验，
	// 覆盖 DNS rebinding、重定向与 fake-IP 路径。
	host := parsed.Hostname()
	if !hostInAllowlist(host, s.opts.SubscriptionPrivateAllowlist) {
		if ip := net.ParseIP(host); ip != nil {
			if isForbiddenSubscriptionIP(ip) {
				return nil, errors.New("订阅地址指向内网/回环地址，已按安全策略拒绝")
			}
		} else if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
			return nil, errors.New("订阅地址指向内网/回环地址，已按安全策略拒绝")
		}
	}
	return parsed, nil
}

// ---- Task 9：订阅 URL 的私网/回环防护（SSRF 门） ----

// hostInAllowlist 精确匹配主机名（大小写不敏感、去掉尾部点、不带端口）。
func hostInAllowlist(host string, allowlist []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, allowed := range allowlist {
		if strings.ToLower(strings.TrimSpace(allowed)) == host {
			return true
		}
	}
	return false
}

// isForbiddenSubscriptionIP 与下载层共用同一份判定（subscription.IsForbiddenTargetIP），
// 不再各维护一份 CIDR 表。
//
// 历史缺陷（Qoder 复审阻断）：导入门只列了 CGNAT / 0.0.0.0/8 / 基准测试段，
// 于是 RFC5737 文档段与 240.0.0.0/4 在导入校验阶段被判成「公网」，要靠下载层
// 二次拦截才返回 403——导入门自己漏判。IPv6 侧同样缺 2001:db8::/32 与
// 64:ff9b::/96。共用一个判定函数可以从根上避免两份清单再次漂移：
// 任何新增拒绝段只需改 netguard，导入门与拨号门同时生效。
//
// 说明：API 层只做「导入时的字面量/localhost 预判」这一步；逐跳解析校验、
// fake-IP 与 DoH、重定向、DNS rebinding 全部由订阅下载器一处执行。
// 曾经的第二套拨号守卫已删除，避免出现「未装配、规则与 netguard 漂移」的死代码。
func isForbiddenSubscriptionIP(ip net.IP) bool {
	return subscription.IsForbiddenTargetIP(ip)
}

// sanitizeURL 生成对外展示地址。路径、用户信息、片段和查询串都可能承载
// 凭据；有这些内容时只显示固定路径占位符，不回显任何路径或查询内容。
func sanitizeURL(parsed *url.URL) string {
	display := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path}
	path := parsed.EscapedPath()
	if (path != "" && path != "/") || parsed.User != nil || parsed.RawQuery != "" ||
		parsed.ForceQuery || parsed.Fragment != "" {
		display.Path = "/***"
		display.RawPath = "/***"
	}
	return display.String()
}

// sanitizeSubscription 生成对外副本，刷新继续使用库中保存的源地址。
func sanitizeSubscription(item store.Subscription) store.Subscription {
	item.URL = sanitizeDisplayURL(item.URL)
	return item
}

// sanitizeDisplayURL 仅保留 HTTP(S) 来源及安全的展示占位符。无法解析的旧值
// 不原样外发。
func sanitizeDisplayURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return ""
	}
	return sanitizeURL(parsed)
}

func defaultSubscriptionName(kind, displayURL string) string {
	if kind == "url" && displayURL != "" {
		if parsed, err := url.Parse(displayURL); err == nil && parsed.Host != "" {
			return parsed.Host
		}
	}
	if kind == "file" {
		return "文件导入"
	}
	return "粘贴导入"
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

// decodeJSONLimit 与 decodeJSON 同口径，但超限时返回 *http.MaxBytesError，
// 让调用方能如实回 413，而不是把被截断的请求体报成「不是合法 JSON」。
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, target any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func atoiDefault(value string, fallback int) int {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil {
		return fallback
	}
	return parsed
}

// nonNegativeAtoi 解析非负整数：负数、空白或非法值一律返回 fallback。
// 用于 SSE Last-Event-ID：事件序号不可能为负，负值只能是畸形输入，
// 按 fallback（通常为 0）重放而不是让 Subscribe 收到负 offset。
func nonNegativeAtoi(value string, fallback int) int {
	parsed := atoiDefault(value, fallback)
	if parsed < 0 {
		return fallback
	}
	return parsed
}
