import { ApiRequestError, errorMessage } from './client'

/**
 * 订阅导入/刷新的失败分类（设计 §8 + PRD 首检导入异常场景）。
 *
 * 为什么要单独一层：导入弹窗与首检第 1 步必须给出一模一样的标题、原因与
 * 就地出路。以前两处各自拼文案——弹窗只认超时/状态/解析三类，其余一律
 * 「导入失败 + 重试」；首检则只显示一行红字。结果是安全拒绝（目标指向内网、
 * 代理要求认证、证书校验失败）也会出现「重试」，点了还是同样失败。
 *
 * 口径：
 *  1. 安全/策略性拒绝不给「重试」——重试同一个被拒目标只会再被拒一次；
 *     出路是改用本地文件或粘贴内容（不经过网络）。
 *  2. Fake-IP / DoH 校验失败与「目标指向内网」是两个不同的失败，文案不得混用。
 *  3. 任何展示文本都先脱敏：不出现完整订阅 URL、路径 token、代理认证或节点凭据。
 */

export type SubscriptionFailureActionKind = 'retry' | 'file' | 'paste' | 'url'

export interface SubscriptionFailureAction {
  action: SubscriptionFailureActionKind
  label: string
}

/**
 * blocked：安全/策略性拒绝，重试无意义，只给不经网络的出路。
 * recoverable：源站/代理/校验的临时失败，重试有意义。
 * input：表单或地址本身不合规，改完再提交。
 * cancelled：用户主动取消（保持既有行为：不报错、可重试）。
 */
export type SubscriptionFailureSeverity = 'blocked' | 'recoverable' | 'input' | 'cancelled'

export interface SubscriptionFailure {
  /** 稳定错误码；不是 ApiRequestError 时为空串。 */
  code: string
  title: string
  reason: string
  actions: SubscriptionFailureAction[]
  /** 技术细节（例如「订阅服务器返回 HTTP 403」），已脱敏。 */
  detail?: string
  /** 引擎下发的「下一步」；边缘码可能没有。 */
  advice?: string
  severity: SubscriptionFailureSeverity
}

interface FailureSpec {
  title: string
  severity: SubscriptionFailureSeverity
  actions: SubscriptionFailureActionKind[]
  /** 固定原因；缺省时用引擎返回的原因（已脱敏）。 */
  reason?: string
  /** 引擎没给原因时的兜底，避免出现空白说明。 */
  fallbackReason: string
  /** 原始传输文本不进界面（可能带内部地址与主机名），只保留固定原因。 */
  hideDetail?: boolean
}

const ACTION_LABELS: Record<SubscriptionFailureActionKind, string> = {
  retry: '重试',
  file: '改用本地文件',
  paste: '改用粘贴内容',
  url: '重新复制订阅地址',
}

const BLOCKED_ACTIONS: SubscriptionFailureActionKind[] = ['file', 'paste']

const SPEC_BY_CODE: Record<string, FailureSpec> = {
  // —— 安全与策略拒绝（设计 §8）：不给重试 ——
  SUB_TARGET_BLOCKED: {
    title: '订阅目标被安全策略拒绝',
    severity: 'blocked',
    actions: BLOCKED_ACTIONS,
    fallbackReason:
      '目标地址属于本机、内网或保留网段。为避免访问内网服务，引擎不会发出这次请求；请改用公开可访问的订阅地址，或改用本地文件 / 粘贴内容导入。',
  },
  SUB_TLS_FAILED: {
    title: '订阅服务器证书校验失败',
    severity: 'blocked',
    actions: BLOCKED_ACTIONS,
    fallbackReason:
      '订阅服务器的证书无法通过校验（可能过期、域名不匹配或被中间人替换）。请确认订阅地址正确；不要为了导入关闭证书校验。',
  },
  SUB_PROXY_AUTH_REQUIRED: {
    title: '系统代理需要认证',
    severity: 'blocked',
    actions: BLOCKED_ACTIONS,
    fallbackReason:
      '系统代理要求用户名/密码，当前版本不支持交互式代理认证。可在导入弹窗里把网络模式切换为「直连」，或改用本地文件 / 粘贴内容导入。',
  },
  SUB_PROXY_UNSUPPORTED: {
    title: '系统代理类型不受支持',
    severity: 'blocked',
    actions: BLOCKED_ACTIONS,
    fallbackReason:
      '当前只支持 DIRECT / HTTP / HTTPS / SOCKS5 代理。请在客户端里换一种代理模式，或改用本地文件 / 粘贴内容导入。',
  },
  SUB_CONTENT_UNSUPPORTED: {
    title: '订阅源返回的不是订阅内容',
    severity: 'blocked',
    actions: ['paste', 'url'],
    fallbackReason:
      '订阅源返回了登录页或 HTML 页面，不是可解析的订阅内容。请重新复制订阅地址，或改用粘贴内容导入。',
  },

  // —— 可恢复的下载/校验失败 ——
  SUB_DNS_VERIFY_FAILED: {
    title: '代理虚拟 DNS 无法完成公网校验',
    severity: 'recoverable',
    actions: ['retry', 'file'],
    // 与「目标指向内网」严格分开：Fake-IP 是代理的虚拟地址，不是私网判定。
    reason:
      '检测到代理的虚拟 DNS 地址（Fake-IP），需要用独立 DNS 校验确认真实公网目标；本次校验没有通过，因此没有下载。这与「地址被安全策略拒绝」是两类问题：先确认代理客户端状态后可重试。',
    fallbackReason:
      '检测到代理的虚拟 DNS 地址（Fake-IP），无法完成独立 DNS 公网校验，因此没有下载。',
  },
  SUB_PROXY_UNAVAILABLE: {
    title: '系统代理无法连接',
    severity: 'recoverable',
    actions: ['retry', 'file'],
    fallbackReason:
      '引擎没能连上系统代理。确认代理客户端正在运行后重试，或在导入弹窗里把网络模式切换为「直连」。',
  },
  SUB_NETWORK_CAPABILITY_UNAVAILABLE: {
    title: '系统代理解析能力不可用',
    severity: 'recoverable',
    actions: ['retry', 'file'],
    fallbackReason:
      '当前进程拿不到系统的代理解析能力。可重试一次；仍失败就把网络模式切换为「直连」重新导入，或改用本地文件导入。',
  },
  FETCH_FAILED: {
    title: '订阅拉取失败',
    severity: 'recoverable',
    actions: ['retry', 'file'],
    reason: '网络不可达或地址无效。检查网络后重试，或改用本地文件导入。',
    fallbackReason: '网络不可达或地址无效。检查网络后重试，或改用本地文件导入。',
    // 底层传输错误会带主机名与内网地址，不作为细节展示。
    hideDetail: true,
  },

  // —— 表11 既有三类：文案与出路保持不变 ——
  SUB_FETCH_TIMEOUT: {
    title: '订阅源没有响应',
    severity: 'recoverable',
    actions: ['retry', 'file'],
    reason: '等待 15 秒后超时，可能是机场域名被拦或源站繁忙。',
    fallbackReason: '等待 15 秒后超时，订阅源没有响应。',
  },
  SUB_FETCH_STATUS: {
    title: '订阅源返回异常',
    severity: 'recoverable',
    actions: ['retry', 'url'],
    reason: '不是 200（多为 403 / 404），通常是订阅地址过期或需要重新登录复制。',
    fallbackReason: '订阅源返回了非 200 状态码，通常是订阅地址过期。',
  },
  PARSE_FAILED: {
    title: '订阅内容读不出节点',
    severity: 'recoverable',
    actions: ['paste', 'retry'],
    reason:
      '返回的内容既不是链接列表，也不是 Clash / mihomo YAML，也不是可解码的 base64，可能是一段 HTML 页面或压缩包。',
    fallbackReason: '订阅内容无法解析出节点。',
  },
  NO_NODES: {
    title: '订阅内容读不出节点',
    severity: 'recoverable',
    actions: ['paste', 'retry'],
    reason:
      '返回的内容既不是链接列表，也不是 Clash / mihomo YAML，也不是可解码的 base64，可能是一段 HTML 页面或压缩包。',
    fallbackReason: '订阅里没有可识别的节点。',
  },

  // —— 表单/地址不合规：改完再提交 ——
  INVALID_URL: {
    title: '订阅地址不符合要求',
    severity: 'input',
    actions: ['retry'],
    fallbackReason: '订阅地址需要是完整的 http(s) 链接，且不能包含内嵌凭据。',
  },
  FORBIDDEN_HOST: {
    title: '订阅地址不符合要求',
    severity: 'input',
    actions: ['retry'],
    fallbackReason: '订阅地址不能指向本机或内网地址。',
  },
  INVALID_REQUEST_PROFILE: {
    title: '请求配置不合法',
    severity: 'input',
    actions: ['retry'],
    fallbackReason: '请检查网络模式与请求配置的取值后重新提交。',
  },
  EMPTY_CONTENT: {
    title: '订阅内容为空',
    severity: 'input',
    actions: ['paste'],
    fallbackReason: '粘贴内容为空，请换成真实订阅内容再试。',
  },
  TOO_LARGE: {
    title: '订阅内容超过上限',
    severity: 'input',
    actions: ['file', 'paste'],
    fallbackReason: '订阅内容超过 4 MiB，请精简后重试。',
  },
}

/** 未登记码的兜底：不冒充已知码，但也不给空白说明。 */
const FALLBACK_SPEC: FailureSpec = {
  title: '导入失败',
  severity: 'recoverable',
  actions: ['retry'],
  fallbackReason: '导入没有完成。请稍后重试；仍失败可改用本地文件导入。',
}

/**
 * 脱敏：订阅地址的路径与查询串、token、代理认证与 Bearer 令牌都不能出现在
 * 界面、日志或截图里。只保留协议与主机，足以让用户确认「是哪个站点」。
 */
export function redactSubscriptionText(text: string): string {
  if (!text) return ''
  return text
    .replace(/https?:\/\/[^\s"'<>）)]+/gi, (raw) => {
      try {
        const parsed = new URL(raw)
        return `${parsed.protocol}//${parsed.host}/***`
      } catch {
        return '订阅地址'
      }
    })
    .replace(/\b(token|key|access_token|auth|password|secret)=([^&\s]+)/gi, '$1=***')
    .replace(
      /\b(proxy-authorization|authorization)\s*[:=]\s*(?:basic|bearer|digest|negotiate)?\s*[^\s,;。]+/gi,
      '$1: ***',
    )
    .replace(/\bBearer\s+[A-Za-z0-9._~+/=-]+/gi, 'Bearer ***')
}

/** 取消是正常控制流，不是失败：保持「不报错、可再来一次」的既有行为。 */
export function isCancellation(error: unknown): boolean {
  // DOMException 在部分环境里不是 Error 的实例，按 name 判定而不是按原型链。
  return (
    typeof error === 'object' &&
    error !== null &&
    (error as { name?: unknown }).name === 'AbortError'
  )
}

/**
 * 把一次导入/刷新失败翻译成统一的标题、原因、细节与出路。
 * 弹窗与首检第 1 步都只调用这一处，保证两边说法一致。
 */
export function describeSubscriptionFailure(error: unknown): SubscriptionFailure {
  if (isCancellation(error)) {
    return {
      code: '',
      title: '已取消导入',
      reason: '本次导入已取消，没有创建订阅。',
      actions: [{ action: 'retry', label: ACTION_LABELS.retry }],
      severity: 'cancelled',
    }
  }

  const code = error instanceof ApiRequestError ? error.code : ''
  const spec = SPEC_BY_CODE[code] ?? FALLBACK_SPEC
  const rawMessage = redactSubscriptionText(errorMessage(error)).trim()
  const reason = spec.reason ?? (rawMessage || spec.fallbackReason)
  const detail =
    spec.reason && !spec.hideDetail && rawMessage && rawMessage !== reason ? rawMessage : undefined
  const advice =
    error instanceof ApiRequestError && error.advice
      ? redactSubscriptionText(error.advice)
      : undefined

  return {
    code,
    title: spec.title,
    reason,
    actions: spec.actions.map((action) => ({ action, label: ACTION_LABELS[action] })),
    ...(detail ? { detail } : {}),
    ...(advice ? { advice } : {}),
    severity: spec.severity,
  }
}

/** 该失败是否提供「重试」出路（安全阻断必须为 false）。 */
export function failureOffersRetry(failure: SubscriptionFailure): boolean {
  return failure.actions.some((item) => item.action === 'retry')
}
