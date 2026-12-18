import { describe, expect, it } from 'vitest'
import { ApiRequestError, errorBannerText, errorMessage } from './client'

/**
 * Task 6：错误码契约在界面上的落点。
 *
 * 引擎按 PRD 5.4 下发 prdCode 与 advice；界面要做的只有一件事：
 * 把「原因」和「下一步」一起显示出来，而不是让用户停在「操作未完成」。
 */
describe('错误文案带 PRD 的下一步', () => {
  it('有 advice 时拼在原因后面，并指向 PRD 的动作', () => {
    const error = new ApiRequestError(409, 'CHECKS_BUSY', '已有检查任务在运行，请等待或取消', {
      prdCode: 'run_busy',
      advice: '等当前任务结束再发起，或在「检查任务」页取消它',
    })
    expect(errorBannerText(error)).toBe(
      '已有检查任务在运行，请等待或取消 · 下一步：等当前任务结束再发起，或在「检查任务」页取消它',
    )
    // 契约码值原样保留，界面不必自己反查
    expect(error.prdCode).toBe('run_busy')
  })

  it('没有 advice（边缘码 / 网络层错误）时不编建议', () => {
    const edge = new ApiRequestError(429, 'QUEUE_FULL', '检查队列已满')
    expect(errorBannerText(edge)).toBe('检查队列已满')

    const plain = new Error('fetch failed')
    expect(errorBannerText(plain)).toBe('fetch failed')
    expect(errorMessage(plain)).toBe('fetch failed')
  })

  it('只读降级的 403 把用户引到「怎么离开只读」', () => {
    const readonly = new ApiRequestError(403, 'READONLY_MODE', '内核校验未通过，当前为只读模式', {
      prdCode: 'readonly_mode',
      advice: '重新安装或校验内核后重启应用；只读期间不会写入任何数据',
    })
    expect(readonly.status).toBe(403)
    expect(errorBannerText(readonly)).toContain('只读模式')
    expect(errorBannerText(readonly)).toContain('重新安装或校验内核')
  })
})
