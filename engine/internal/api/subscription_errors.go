package api

import (
	"errors"
	"net/http"
	"strings"

	"ipcheck/engine/internal/subscription"
)

/*
 * 订阅下载失败 → 稳定结构化错误的唯一换算点（设计 §8 / PRD 首检导入异常场景）。
 *
 * 为什么需要这一层：下载器只知道「失败发生在哪一层」，但对用户要说清
 * 「这是安全拒绝、代理问题、证书问题，还是源站问题」——不同类别对应不同的
 * 出路按钮，且安全拒绝绝不能提供无意义的重试。把换算集中在这里，
 * 导入、手动刷新、定时刷新三条路径才不会各说一套。
 *
 * 口径（不得擅自更改）：
 *  1. 码值原样保留下载器的稳定码（SUB_*），既有测试与界面都按它断言；
 *  2. 目标被拒的文案对「首跳」与「重定向后的目标」保持跳数中性：下载器在
 *     classifyTransportError 里已把 url.Error 包装剥离，接口层拿不到可信的
 *     跳数信号；而把用户输入的地址误报成「重定向」会引导用户去改一个本身
 *     合法的地址。因此只说「目标属于本机/内网/保留网段」，不声称发生过跳转；
 *  3. Fake-IP / DoH 校验失败保持下载器的原文（它明确说「代理虚拟 DNS」），
 *     绝不改写成「内网/私网」；
 *  4. 文案永不包含订阅 URL、路径、token、代理认证或节点凭据。
 */

// targetBlockedMessage 是 SUB_TARGET_BLOCKED 的唯一用户可见原因。
// 不提「重定向」：同一码值同时覆盖首跳与跳转目标，声称跳转会对首跳场景误报。
const targetBlockedMessage = "订阅目标属于本机、内网或保留网段，已按安全策略拒绝"

// subscriptionFetchProblem 是一次拉取失败对外的稳定口径。
type subscriptionFetchProblem struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

// describeSubscriptionFetchFailure 把下载器错误换算成对外响应。
// 未知错误只给固定文案，绝不回显错误原文——url.Error 的原文里带着完整 URL
// 与查询串。
func describeSubscriptionFetchFailure(err error) subscriptionFetchProblem {
	var de *subscription.DownloadError
	if !errors.As(err, &de) {
		return subscriptionFetchProblem{
			Status:  http.StatusBadGateway,
			Code:    "FETCH_FAILED",
			Message: "拉取订阅失败：网络不可达或地址无效",
		}
	}
	message := strings.TrimSpace(de.Message)
	if de.Code == subscription.CodeTargetBlocked {
		return subscriptionFetchProblem{
			Status:  downloadRefreshStatus(de.Code),
			Code:    de.Code,
			Message: targetBlockedMessage,
		}
	}
	if message == "" {
		message = "拉取订阅失败：网络不可达或地址无效"
	}
	var details map[string]any
	if de.Code == subscription.CodeFetchStatus && de.HTTPStatus > 0 {
		// 真实状态码是界面的可判定信息（过期 403/404 与临时 5xx 的出路不同）。
		details = map[string]any{"httpStatus": de.HTTPStatus}
	}
	return subscriptionFetchProblem{
		Status:  downloadRefreshStatus(de.Code),
		Code:    de.Code,
		Message: message,
		Details: details,
	}
}
