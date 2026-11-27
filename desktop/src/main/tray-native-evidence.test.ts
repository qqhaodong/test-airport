import { describe, expect, it } from 'vitest'
import { evaluateNativeStillPending } from './tray-native-evidence'

/**
 * 「真对话框弹出后一直挂着」判定的反向回归（attempt2 / rework1 审查点）。
 *
 * 旧判据只看「应用进程没退出」，两个假阳性都被独立验收点名：
 *   1. 按钮真的被点过（settled 痕迹已写下）但应用还活着（优雅退出链进行中）
 *      → 不得判「仍挂着」；
 *   2. 进程被信号终止（SIGTERM/SIGKILL 下 exitCode 恒为 null，必须看
 *      signalCode）→ 不得判「仍挂着」。
 */
describe('evaluateNativeStillPending', () => {
  it('应用活着且 settled 不存在：真挂起，判 true', () => {
    expect(evaluateNativeStillPending({ appGone: false, settledExists: false })).toBe(true)
  })

  it('按钮已返回（settled 痕迹存在）：即使应用还活着也判 false', () => {
    expect(evaluateNativeStillPending({ appGone: false, settledExists: true })).toBe(false)
  })

  it('进程被信号终止：即使 exitCode 为 null 也判 false', () => {
    // appGone 的定义包含 signalCode !== null 的进程（exitCode 恒为 null 的假象）。
    expect(evaluateNativeStillPending({ appGone: true, settledExists: false })).toBe(false)
  })

  it('进程已退出且 settled 存在：判 false', () => {
    expect(evaluateNativeStillPending({ appGone: true, settledExists: true })).toBe(false)
  })
})
