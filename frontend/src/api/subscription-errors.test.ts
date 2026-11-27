import { describe, expect, it } from 'vitest'
import { ApiRequestError } from './client'
import {
  describeSubscriptionFailure,
  failureOffersRetry,
  redactSubscriptionText,
} from './subscription-errors'

/**
 * 订阅失败分类的单元回归（P1：订阅错误分类与首检导入出路）。
 *
 * 这些断言是「首检第 1 步与导入弹窗行为一致」的根：两个界面都只调用
 * describeSubscriptionFailure，因此这里钉住的标题 / 原因 / 出路就是两处的共同口径。
 * 全部使用合成 ApiRequestError，不涉及任何真实订阅地址或凭据。
 */

function apiFailure(status: number, code: string, message: string, advice?: string): ApiRequestError {
  return new ApiRequestError(status, code, message, advice ? { advice } : {})
}

describe('订阅失败分类：每个错误码都有中文说明与确定的用户动作', () => {
  const expectations: Array<[string, string, string[]]> = [
    ['SUB_TARGET_BLOCKED', 'blocked', ['file', 'paste']],
    ['SUB_DNS_VERIFY_FAILED', 'recoverable', ['retry', 'file']],
    ['SUB_PROXY_UNAVAILABLE', 'recoverable', ['retry', 'file']],
    ['SUB_PROXY_AUTH_REQUIRED', 'blocked', ['file', 'paste']],
    ['SUB_PROXY_UNSUPPORTED', 'blocked', ['file', 'paste']],
    ['SUB_NETWORK_CAPABILITY_UNAVAILABLE', 'recoverable', ['retry', 'file']],
    ['SUB_TLS_FAILED', 'blocked', ['file', 'paste']],
    ['SUB_CONTENT_UNSUPPORTED', 'blocked', ['paste', 'url']],
    ['SUB_FETCH_TIMEOUT', 'recoverable', ['retry', 'file']],
    ['SUB_FETCH_STATUS', 'recoverable', ['retry', 'url']],
    ['PARSE_FAILED', 'recoverable', ['paste', 'retry']],
    ['NO_NODES', 'recoverable', ['paste', 'retry']],
    ['FETCH_FAILED', 'recoverable', ['retry', 'file']],
    ['INVALID_URL', 'input', ['retry']],
    ['FORBIDDEN_HOST', 'input', ['retry']],
    ['INVALID_REQUEST_PROFILE', 'input', ['retry']],
    ['EMPTY_CONTENT', 'input', ['paste']],
    ['TOO_LARGE', 'input', ['file', 'paste']],
  ]

  it.each(expectations)('%s → %s，出路固定', (code, severity, actions) => {
    // 空消息：验证「引擎没给原因」时也有中文兜底，不出现空白说明。
    const failure = describeSubscriptionFailure(apiFailure(400, code, ''))
    expect(failure.code).toBe(code)
    expect(failure.severity).toBe(severity)
    expect(failure.actions.map((item) => item.action)).toEqual(actions)
    expect(failure.title.trim().length).toBeGreaterThan(0)
    expect(failure.reason.trim().length).toBeGreaterThan(0)
    expect(failure.title).not.toBe('导入失败')
  })
})

describe('订阅失败分类：安全阻断不给无意义重试', () => {
  const blockedCodes = [
    'SUB_TARGET_BLOCKED',
    'SUB_TLS_FAILED',
    'SUB_PROXY_AUTH_REQUIRED',
    'SUB_PROXY_UNSUPPORTED',
  ]

  it.each(blockedCodes)('%s 不提供「重试」，只给本地文件/粘贴出路', (code) => {
    const failure = describeSubscriptionFailure(apiFailure(403, code, '合成失败原因'))
    expect(failure.severity).toBe('blocked')
    expect(failureOffersRetry(failure)).toBe(false)
    expect(failure.actions.map((item) => item.action)).toContain('file')
    expect(failure.actions.map((item) => item.action)).toContain('paste')
    expect(failure.title.length).toBeGreaterThan(0)
    expect(failure.reason.length).toBeGreaterThan(0)
  })

  it('订阅目标被拒：标题与原因说明是安全策略，而非网络故障', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(403, 'SUB_TARGET_BLOCKED', '订阅目标属于本机、内网或保留网段，已按安全策略拒绝'),
    )
    expect(failure.title).toBe('订阅目标被安全策略拒绝')
    expect(failure.reason).toContain('内网')
    expect(failure.reason).toContain('安全策略')
  })

  it('目标被拒的原因不声称发生过重定向（首跳场景不能误报）', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(403, 'SUB_TARGET_BLOCKED', '订阅目标属于本机、内网或保留网段，已按安全策略拒绝'),
    )
    expect(failure.reason).not.toContain('重定向')
  })

  it('Fake-IP / DoH 校验失败与私网拒绝是两套说法，且不把虚拟 DNS 说成内网', () => {
    const dnsFailure = describeSubscriptionFailure(
      apiFailure(502, 'SUB_DNS_VERIFY_FAILED', '检测到代理虚拟 DNS，但无法完成公网目标校验'),
    )
    const blockedFailure = describeSubscriptionFailure(
      apiFailure(403, 'SUB_TARGET_BLOCKED', '订阅目标属于本机、内网或保留网段，已按安全策略拒绝'),
    )
    expect(dnsFailure.title).not.toBe(blockedFailure.title)
    expect(dnsFailure.reason).toContain('Fake-IP')
    expect(dnsFailure.reason).not.toContain('内网')
    expect(dnsFailure.reason).not.toContain('私网')
    // 需要用户先处理客户端状态，重试是有意义的。
    expect(failureOffersRetry(dnsFailure)).toBe(true)
  })
})

describe('订阅失败分类：既有三类出路不回退', () => {
  it('超时保留「重试 / 改用本地文件」与原原因', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(504, 'SUB_FETCH_TIMEOUT', '等待 15 秒后超时，订阅源没有响应'),
    )
    expect(failure.title).toBe('订阅源没有响应')
    expect(failure.reason).toContain('等待 15 秒后超时')
    expect(failure.actions.map((item) => item.label)).toEqual(['重试', '改用本地文件'])
  })

  it('HTTP 状态保留「重试 / 重新复制订阅地址」，细节带真实状态码', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(502, 'SUB_FETCH_STATUS', '订阅服务器返回 HTTP 403'),
    )
    expect(failure.title).toBe('订阅源返回异常')
    expect(failure.actions.map((item) => item.label)).toEqual(['重试', '重新复制订阅地址'])
    expect(failure.detail).toBe('订阅服务器返回 HTTP 403')
  })

  it.each(['PARSE_FAILED', 'NO_NODES'])('%s 保留「改用粘贴内容 / 重试」', (code) => {
    const failure = describeSubscriptionFailure(apiFailure(422, code, '订阅内容无法解析出节点'))
    expect(failure.title).toBe('订阅内容读不出节点')
    expect(failure.actions.map((item) => item.label)).toEqual(['改用粘贴内容', '重试'])
    expect(failure.detail).toBe('订阅内容无法解析出节点')
  })

  it('取消是正常控制流：不显示失败文案，可再次导入', () => {
    const failure = describeSubscriptionFailure(new DOMException('请求已取消', 'AbortError'))
    expect(failure.severity).toBe('cancelled')
    expect(failure.title).toBe('已取消导入')
    expect(failureOffersRetry(failure)).toBe(true)
  })

  it('未登记的码走兜底，不冒充任何已知安全码', () => {
    const failure = describeSubscriptionFailure(apiFailure(400, 'SUBSCRIPTION_INVALID', '合成未知失败'))
    expect(failure.title).toBe('导入失败')
    expect(failure.reason).toBe('合成未知失败')
    expect(failure.severity).toBe('recoverable')
  })
})

describe('展示文本脱敏：不泄漏订阅地址、token 与代理认证', () => {
  it('原因与建议里都不出现完整 URL 路径、token、代理认证或 Bearer 令牌', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(
        403,
        'SUB_TARGET_BLOCKED',
        '订阅目标 https://sub.example/private/path?token=synthetic-secret-9f2c 属于内网',
        '确认 Proxy-Authorization: Basic c3ludGhldGljOnBhc3M= 后重试；Bearer abc.def.ghi',
      ),
    )
    const rendered = [failure.title, failure.reason, failure.detail ?? '', failure.advice ?? ''].join(
      '\n',
    )
    for (const secret of [
      'synthetic-secret-9f2c',
      '/private/path',
      'c3ludGhldGljOnBhc3M=',
      'abc.def.ghi',
    ]) {
      expect(rendered).not.toContain(secret)
    }
    expect(rendered).toContain('https://sub.example/***')
    expect(rendered).toContain('Proxy-Authorization: ***')
    expect(rendered).toContain('Bearer ***')
  })

  it('HTTP 状态细节脱敏后再展示（真实状态码仍可见）', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(502, 'SUB_FETCH_STATUS', '订阅服务器返回 HTTP 403：https://sub.example/a/b?token=x'),
    )
    expect(failure.detail).toContain('HTTP 403')
    expect(failure.detail).not.toContain('/a/b')
    expect(failure.detail).not.toContain('token=x')
  })

  it('底层传输原文不直接展示', () => {
    const failure = describeSubscriptionFailure(
      apiFailure(502, 'FETCH_FAILED', 'Get "https://sub.example/x?token=y": dial tcp 10.0.0.1:443'),
    )
    expect(failure.reason).toBe('网络不可达或地址无效。检查网络后重试，或改用本地文件导入。')
    expect(failure.detail).toBeUndefined()
    expect(failure.reason).not.toContain('10.0.0.1')
  })

  it('纯文本脱敏只保留协议与主机', () => {
    expect(redactSubscriptionText('见 https://a.example/x/y?key=1 与 http://b.example:8080/z')).toBe(
      '见 https://a.example/*** 与 http://b.example:8080/***',
    )
  })
})
