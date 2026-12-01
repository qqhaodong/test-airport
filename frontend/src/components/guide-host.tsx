import { useCallback, useEffect, useState } from 'react'
import { FirstRunGuide } from './first-run-guide'
import { AntThemeProvider } from '../app/antd-theme'
import {
  completeGuide,
  onGuideChange,
  onGuideOpen,
  readGuideState,
  shouldAutoOpenGuide,
} from '../lib/guide'

/**
 * 首检引导的常驻宿主（表35 四态的**自动弹出策略**由这里兑现）。
 *
 * 为什么放在壳层而不是概览页：设置页也可能要求「重新打开引导」。如果引导只挂在
 * 概览页，从设置页发事件时页面未挂载，事件无人处理——按钮就变成了一句空提示。
 * 宿主常驻后，任何页面发 `requestGuideOpen()` 都能真正打开引导。
 *
 * 两条打开路径：
 * - 挂载时状态为「未完成（首次启动会自动弹出）」→ 立即自动打开；
 * - 状态被写回 unfinished（设置页「恢复自动提示」）→ change 事件让引导立刻打开。
 * 其余三态（已完成 / 不再提示 / 已跳过）都不自动弹出。
 *
 * 引导没有「关闭即跳过」：只有走完三步（「进入系统」记 completed）才会关闭；
 * 「关闭窗口」退出整个应用，状态不改写，未完成的首检下次启动继续。
 *
 * 打开态交给壳层持有：引导打开时壳层要把标题区、侧栏、主面板与状态条整体设为
 * inert，键盘与读屏都进不去背景。
 */
export function useGuideHost(): { open: boolean; finish: () => void } {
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

  const finish = useCallback(() => {
    completeGuide()
    setOpen(false)
  }, [])

  return { open, finish }
}

export interface GuideHostProps {
  open: boolean
  onFinish: () => void
}

export function GuideHost({ open, onFinish }: GuideHostProps) {
  return (
    <AntThemeProvider>
      <FirstRunGuide open={open} onFinish={onFinish} />
    </AntThemeProvider>
  )
}
