package api

import (
	"errors"
	"fmt"
	"net/http"
)

/*
 * PRD 5.4「请求错误码与返回值对照」在实现侧的落点。
 *
 * 为什么需要这一层：引擎内部的码是**实现码**（UPPER_SNAKE，如 CHECKS_BUSY、
 * QUEUE_FULL），PRD 的码是**契约码**（run_busy、parse_failed）。界面要按 PRD 的
 * 话术与四段结构（标题 / 原因 / 下一步 / 辅助入口）呈现错误，就必须有唯一一处
 * 换算，而不是每个页面各自猜「这个大写码到底算什么」。
 *
 * 口径（不得擅自更改）：
 *  1. 内部 code 原样保留——既有测试、桌面端与日志都按它断言；
 *  2. 额外下发 prdCode（PRD 码值，语义照录，不改动）与 advice（下一步动作）；
 *  3. PRD 未定义的**边缘码**（PRD 原文允许「后续实现可补边缘码」）只给 advice，
 *     不给 prdCode：绝不为了凑齐映射把语义不同的码硬对上。
 */

// prdError 是一行映射：PRD 码值（空=边缘码）与给用户看的下一步动作。
type prdError struct {
	code   string
	advice string
}

// prdErrorByCode 是内部码 → PRD 码值的唯一映射表。
//
// Task 6 之前，PRD 5.4 的 18 条码值在引擎里一条都没被使用：界面拿到的是
// CHECKS_BUSY 这种实现码，既不能照 PRD 文案呈现，也无法判断「这是不是要我
// 去改设置」。表中的 advice 就是 PRD「下一步」那一栏的落地。
var prdErrorByCode = map[string]prdError{
	// —— 订阅与节点（PRD 5.4 表一） ——
	"INVALID_BODY":   {"invalid_request", "检查表单里缺的字段或格式，改完再提交"},
	"INVALID_URL":    {"invalid_request", "确认订阅地址是完整的 http(s) 链接"},
	"INVALID_NAME":   {"invalid_request", "名称不能为空，也不要超过长度上限"},
	"INVALID_KIND":   {"invalid_request", "订阅来源只能是链接、粘贴或文件"},
	"TOO_LARGE":      {"invalid_request", "减小导入内容（订阅内容 / 备份文件）后重试"},
	"EMPTY_CONTENT":  {"invalid_request", "粘贴内容为空：换成真实订阅内容再试"},
	"FORBIDDEN_HOST": {"invalid_request", "订阅地址不能指向本机或内网地址"},
	"PARSE_FAILED":   {"parse_failed", "确认订阅地址返回的是 Clash / Base64 订阅内容，而不是网页"},
	"NO_NODES":       {"parse_failed", "订阅里没有可识别的节点：换订阅，或确认上游是否改了格式"},
	"FETCH_FAILED":   {"subscription_unreachable", "检查网络与订阅地址，或稍后重试"},
	"SUB_FETCH_TIMEOUT": {
		"subscription_unreachable", "订阅源响应超时：稍后重试，或换一个订阅地址",
	},
	"SUB_FETCH_STATUS": {
		"subscription_unreachable", "订阅源返回异常状态码：确认地址有效且没有过期",
	},
	// —— 阶段 A 订阅下载兼容（设计 §8；PRD 未定义这些码值，按边缘码给建议） ——
	"INVALID_REQUEST_PROFILE": {"invalid_request", "检查网络模式（system/direct）与请求配置（clash/generic/custom）的取值"},
	"SUB_TARGET_BLOCKED": {
		"", "目标实际指向禁止访问的本机/内网/保留地址：换一个公开可访问的订阅地址，或改用本地文件导入",
	},
	"SUB_DNS_VERIFY_FAILED": {
		"", "检测到代理虚拟 DNS 但无法完成公网目标校验：开启客户端后再试，或改用「直连」模式",
	},
	"SUB_PROXY_UNAVAILABLE": {
		"", "系统代理无法连接：确认客户端正在运行，或在订阅设置改用「直连」模式",
	},
	"SUB_PROXY_AUTH_REQUIRED": {
		"", "系统代理需要认证：当前版本不支持交互式代理认证，请改用无需认证的代理或「直连」模式",
	},
	"SUB_PROXY_UNSUPPORTED": {
		"", "当前代理类型尚不支持（仅支持 DIRECT / HTTP / HTTPS / SOCKS5）",
	},
	"SUB_NETWORK_CAPABILITY_UNAVAILABLE": {
		"", "系统代理解析服务不可用：更新应用后重试，或在订阅设置改用「直连」模式",
	},
	"SUB_TLS_FAILED": {
		"", "订阅服务器证书校验失败：确认订阅地址有效且站点证书正常",
	},
	"SUB_CONTENT_UNSUPPORTED": {
		"", "订阅源返回了登录页或 HTML 页面：换一个有效的订阅地址",
	},
	"NO_SOURCE_URL": {
		"", "该订阅来自粘贴或文件导入，没有可复制的订阅地址",
	},
	"TOKEN_GENERATION_FAILED": {
		"backend_error", "生成新令牌失败（系统随机源不可用），原令牌仍然有效：请重试或重启应用",
	},

	// —— 检查与报告（PRD 5.4 表二） ——
	"CHECKS_BUSY":   {"run_busy", "等当前任务结束再发起，或在「检查任务」页取消它"},
	"RUN_NOT_FOUND": {"run_not_found", "回到运行历史刷新列表；已被清理的记录不会恢复"},
	"INVALID_CRON":  {"invalid_cron", "Cron 需要 5 个字段（分 时 日 月 周），例如 0 9 * * *"},
	"PORT_EXHAUSTED": {
		"port_exhausted", "减少并发，或在「设置 · 检查端口」调整端口池起点后重试",
	},
	"INVALID_RUN_MODE":        {"invalid_request", "运行模式只能选增量 / 全量刷新 / 离线重算"},
	"INVALID_REQUEST_ID":      {"invalid_request", "检查请求编号无效，请返回并重新发起检查"},
	"IMPORT_REQUEST_CONFLICT": {"invalid_request", "导入内容已改变，请重新发起导入"},
	"INVALID_CHECK_ITEMS":     {"invalid_request", "检查项只能勾 AI / 流媒体 / 纯净度 / 测速"},
	"INVALID_SPEED_VOLUME":    {"invalid_request", "单节点下载量只能选 10 / 25 / 50 MB"},
	"INVALID_SCOPE":           {"invalid_request", "检查范围只能选手动选择 / 全部节点 / 按订阅 / 按地区"},
	"SCOPE_EMPTY":             {"invalid_request", "换一个还有节点的订阅，或先刷新这个订阅"},
	"SCOPE_REGION_EMPTY":      {"invalid_request", "换一个地区，或先在节点管理里确认节点名带地区"},
	"NO_VALID_NODES":          {"invalid_request", "先导入订阅，或在节点管理里确认选中的节点还存在"},

	// —— 导出与分发（PRD 5.4 表三；本表先登记码值，接线在导出专项） ——
	"EXPORT_LIMIT":    {"export_limit", "减少勾选：一次最多导出 500 个节点"},
	"WEIGHTS_NOT_100": {"weights_not_100", "把 AI 可用性 / 延迟 / 纯净度 / 速度四项权重调成合计 100"},
	"INVALID_TOKEN":   {"invalid_token", "在分发面板重新复制订阅地址（旧令牌已失效）"},
	"LAN_FORBIDDEN":   {"lan_forbidden", "到「设置 · 安全」打开局域网访问后重试"},
	"UNKNOWN_ENDPOINT": {
		"unknown_endpoint", "回「设置 · 检查端点」确认端点还在本机注册",
	},

	// —— 系统与壳层（PRD 5.4 表四） ——
	"KERNEL_INVALID": {"kernel_invalid", "重新安装内核（版本锁校验通过）后重启应用"},
	"READONLY_MODE": {
		"readonly_mode", "重新安装或校验内核后重启应用；只读期间不会写入任何数据",
	},
	"BACKEND_ERROR": {"backend_error", "重启本地服务；仍失败请查看日志目录里的 engine.log"},

	// —— 以下为通用实现码，按语义归入上表码值 ——
	"INTERNAL":                 {"backend_error", "重试一次；仍失败请查看日志目录里的 engine.log"},
	"STORE_ERROR":              {"backend_error", "重启本地服务；仍失败请检查数据目录是否可写"},
	"STORE_UNAVAILABLE":        {"backend_error", "重启本地服务，让本地数据库重新打开"},
	"CHECKS_UNAVAILABLE":       {"backend_error", "重启本地服务，让检查队列重新装配"},
	"ENGINE_NOT_READY":         {"backend_error", "等本地服务启动完成（界面顶部会显示状态）再重试"},
	"DISTRIBUTION_UNAVAILABLE": {"backend_error", "重启本地服务，让分发服务重新装配"},
	"START_FAILED":             {"backend_error", "重试一次；仍失败请查看日志目录里的 engine.log"},
	"STOP_FAILED":              {"backend_error", "退出并重新打开应用，确认没有残留进程"},
	"WRITE_FAILED":             {"backend_error", "确认数据目录可写后重试"},
	"EXPORT_FAILED":            {"backend_error", "重试一次；仍失败请检查导出目录是否可写"},
	"ENCODE_FAILED":            {"backend_error", "减少导出节点数后重试"},
	"RESTORE_FAILED":           {"backend_error", "确认备份文件完整且来自本应用"},
	"BACKUP_WRITE_FAILED":      {"backend_error", "检查数据目录剩余空间与写入权限"},
	"REFRESH_FAILED":           {"backend_error", "稍后重试；仍失败请查看日志目录里的 engine.log"},
	"SCHEDULE_RUN_FAILED":      {"backend_error", "稍后在定时任务页手动触发一次"},
	"CHECK_START_FAILED":       {"backend_error", "重试一次；仍失败请查看日志目录里的 engine.log"},
	"CONTENT_UNAVAILABLE":      {"backend_error", "重新刷新订阅后再看详情"},
	"INVALID_SETTINGS":         {"invalid_request", "逐项回填被标红的字段后重新保存"},
	"INVALID_THRESHOLDS":       {"invalid_request", "门槛必须是数字且在合法区间内"},
	"INVALID_TEMPLATE":         {"invalid_request", "从模板列表里重新选择一个导出模板"},
	"INVALID_PORT":             {"invalid_request", "端口取 1024–65535，并避开 7890 / 9090"},
	"INVALID_BACKUP":           {"invalid_request", "选择本应用导出的备份文件"},
	"DRAFT_EMPTY":              {"invalid_request", "先在推荐或节点页挑几个节点再导出"},
	"DRAFT_MISMATCH":           {"invalid_request", "重新打开推荐页，确认这次要导出的节点"},
	"VALIDATION_FAILED":        {"invalid_request", "按提示修正表单后重试"},

	// —— 检查历史读取（persistedJobs 相关错误） ——
	"HISTORY_UNAVAILABLE": {"backend_error", "重启本地服务；仍失败请查看日志目录里的 engine.log"},
	"HISTORY_READ_ERROR":  {"backend_error", "重启本地服务；仍失败请查看日志目录里的 engine.log"},
	"RUN_CORRUPTED":       {"backend_error", "重启本地服务后重试；仍失败请清空日志恢复"},

	// —— 持久化未确认重试（P3-002） ——
	"PERSISTENCE_UNCONFIRMED": {
		"persistence_unconfirmed", "存储短暂不可用，任务已保存在内存但未落库；存储恢复后可补写",
	},
	"PERSISTENCE_BACKLOG": {
		"persistence_backlog", "待补写快照已达上限：先重试保存失败的任务，或等当前任务结束",
	},
	"NOT_RETRYABLE":     {"retry_not_available", "请刷新任务状态，只有待补写的结果可以重试"},
	"RETRY_IN_PROGRESS": {"retry_in_progress", "该任务已在重试中，请稍候再试"},

	// —— PRD 未定义的边缘码：只给建议，不硬套 PRD 码值 ——
	"NOT_FOUND":          {"", "刷新列表后重试；被清理的记录不会恢复"},
	"QUEUE_FULL":         {"", "等当前任务结束或先取消它，再发起这次检查"},
	"NOT_RUNNING":        {"", "刷新任务列表：它可能已经结束"},
	"UNAUTHORIZED":       {"", "重启应用以刷新本地凭据"},
	"NO_SOURCE":          {"", "这类订阅没有可刷新地址，需要重新导入一次"},
	"METHOD_NOT_ALLOWED": {"", "这是界面内部接口，请在应用界面里操作"},
	"STREAM_UNSUPPORTED": {"", "重试一次；仍失败请重启应用"},
	"CONFIRM_REQUIRED":   {"", "按提示二次确认后重试"},
	"INVALID_SCHEDULE":   {"", "检查「检查频率」与「下次执行时间」是否合法"},
	"SCHEDULE_CONFLICT":  {"", "刷新定时任务列表后重试"},
	"EXPORT_NOT_FOUND":   {"", "回到导出页刷新历史列表"},
	"REFRESH_STALE":      {"", "订阅在刷新期间已被修改，本次刷新结果已丢弃；刷新列表查看最新状态"},
}

// prdMappingFor 返回内部码对应的 PRD 码值与动作建议。
// 未登记的码不编造：既不冒充 PRD 码，也不假装没有下一步。
func prdMappingFor(code string) (prdCode, advice string) {
	if mapping, ok := prdErrorByCode[code]; ok {
		return mapping.code, mapping.advice
	}
	return "", "重试一次；仍失败请查看日志目录里的 engine.log"
}

// ErrReadonlyMode 是只读拒绝的哨兵错误。
//
// HTTP 层的 requireWritable 只能拦住走 HTTP 的写入；调度器持有的是
// RefreshSubscription / StartScheduledCheck 这类**内部直调入口**，绕过中间件。
// 只读的语义是「无任何内部写路径」：所有绕过 HTTP 的写入口也必须用它拒绝，
// 调用方（与测试）据此可判定地识别只读拒绝，而不是拿到一条泛泛的错误。
var ErrReadonlyMode = errors.New("READONLY_MODE")

// readonlyGuard 是内部直调写入口共用的只读守卫：只读时返回可判定的
// ErrReadonlyMode（带 cause 与 reason），非只读返回 nil。
func (s *Server) readonlyGuard() error {
	if readonly, cause, reason := s.ReadonlyState(); readonly {
		return fmt.Errorf("%w: %s（%s）", ErrReadonlyMode, cause, reason)
	}
	return nil
}

// SetReadonly 让引擎进入只读降级（PRD 5.3.2(2)④）。
//
// 触发点是启动自检：内核校验未通过（安装体损坏或被安全软件改动）时，继续写入
// 只会在不可信的内核上产生更多数据。只读态下读取与退出照常，重启后重新自检。
func (s *Server) SetReadonly(cause, reason string) {
	s.readonlyMu.Lock()
	s.readonly = true
	s.readonlyCause = cause
	s.readonlyReason = reason
	s.readonlyMu.Unlock()
	s.logger.Error("引擎进入只读模式：写入接口将返回 readonly_mode", "cause", cause, "reason", reason)
}

// ReadonlyState 报告当前是否处于只读降级（装配层与测试用）。
func (s *Server) ReadonlyState() (readonly bool, cause, reason string) {
	s.readonlyMu.RLock()
	defer s.readonlyMu.RUnlock()
	return s.readonly, s.readonlyCause, s.readonlyReason
}

// requireWritable 拦住只读态下的写入。
//
// 只挡写入：读接口（历史、设置、报告）在只读态下必须照常可用，否则用户既不能
// 修复问题，也看不到自己已有的数据。退出通道 `/internal/shutdown` 也放行——
// 只读不是「不许关掉」。
func (s *Server) requireWritable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/internal/shutdown" {
			next.ServeHTTP(w, r)
			return
		}
		readonly, cause, reason := s.ReadonlyState()
		if !readonly {
			next.ServeHTTP(w, r)
			return
		}
		s.writeError(w, http.StatusForbidden, "READONLY_MODE",
			"内核校验未通过，当前为只读模式",
			map[string]any{"cause": cause, "reason": reason})
	})
}
