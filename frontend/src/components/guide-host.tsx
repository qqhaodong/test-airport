import { useEffect, useState } from 'react'
import { FirstRunGuide } from './first-run-guide'
import {
  completeGuide,
  onGuideChange,
  onGuideOpen,
  readGuideState,
  shouldAutoOpenGuide,
  skipGuide,
} from '../lib/guide'

/**
 * 首检引导的常驻宿主（表35 四态的**自动弹出策略**由这里兑现）。
 *
 * 为什么放在壳层而不是概览页：设置页也可能要求「重新打开引导」。如果遮罩只挂在
 * 概览页，从设置页发事件时页面未挂载，事件无人处理——按钮就变成了一句空提示。
 * 宿主常驻后，任何页面发 `requestGuideOpen()` 都能真正打开遮罩。
 *
 * 两条打开路径：
 * - 挂载时状态为「未完成（首次启动会自动弹出）」→ 立即自动打开；
 * - 状态被写回 unfinished（设置页「恢复自动提示」）→ change 事件让遮罩立刻打开。
 * 其余三态（已完成 / 不再提示 / 已跳过）都不自动弹出，也不在关闭时互相覆盖。
 */
export function GuideHost() {
  const [open, setOpen] = useState(() => shouldAutoOpenGuide(readGuideState()))

  useEffect(() => {
    const offOpen = onGuideOpen(() => setOpen(true))
    const offChange = onGuideChange((state) => {
      setOpen(shouldAutoOpenGuide(state))
    })
    return () => {
      offOpen()
      offChange()
    }
  }, [])

  const close = () => {
    // 关闭遮罩 = 跳过；已完成 / 不再提示保持原状，不被降级。
    skipGuide()
    setOpen(false)
  }

  return (
    <FirstRunGuide
      open={open}
      onClose={close}
      onFinish={completeGuide}
    />
  )
}
