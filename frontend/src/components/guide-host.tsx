import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { Button, IconAlert } from '@ipcheck/ui'
import { ChunkView, lazyChunk } from '../app/lazy-chunk'
import { useModalLayer, useOpenModalCount } from '../app/modal-layers'
import type { ModalLayerPosition } from '../app/modal-layers'
import {
  focusMainContent,
  isBackgroundIsolated,
  isFocusTarget,
  moveFocusTo,
  restoreFocusAfterClose,
} from '../app/focus-target'
import {
  completeGuide,
  onGuideChange,
  onGuideOpen,
  readGuideState,
  shouldAutoOpenGuide,
} from '../lib/guide'
import { clearGuideDeferred, isGuideDeferred, markGuideDeferred } from './guide-session'

/**
 * 首检引导的常驻宿主（表35 四态的**自动弹出策略**由这里兑现）。
 *
 * 为什么放在壳层而不是概览页：设置页也可能要求「重新打开引导」。如果引导只挂在
 * 概览页，从设置页发事件时页面未挂载，事件无人处理——按钮就变成了一句空提示。
 * 宿主常驻后，任何页面发 `requestGuideOpen()` 都能真正打开引导。
 *
 * 打开路径：
 * - 挂载时状态为「未完成（首次启动会自动弹出）」且本会话没有暂缓过 → 立即自动打开；
 * - 状态通知里状态是「未完成」且本会话没有暂缓过 → 立刻打开（设置「恢复自动提示」
 *   另会显式发打开事件，所以暂缓过也能打开）；
 * - 概览「开始首检」、设置「重新打开引导」发 `requestGuideOpen()` → 立即手动打开，
 *   并结束本会话的暂缓抑制。
 * 其余三态（已完成 / 不再提示 / 已跳过）都不自动弹出。
 *
 * 关闭路径有三条，只有第一条写持久状态：
 * - 「进入系统」：写 completed；
 * - 「暂缓，稍后再说」：只关闭，四态原样保留；未完成态的抑制只在本 renderer 的
 *   内存里（见 guide-session），完整重启后照常自动打开；
 * - 「关闭窗口」退出整个应用，状态不改写，未完成的首检下次启动继续。
 *
 * 打开态交给壳层持有：引导打开时壳层要把标题区、侧栏、主面板整体设为 inert，
 * 键盘与读屏都进不去背景。
 *
 * 完整引导（连同 antd）按需加载：宿主与打开态、模态层登记、回焦都留在首屏，只有引导本体
 * 在第一次真正打开时才取。块还在路上或没取到时，宿主先给出同一套整窗层（见 GuideLoadingLayer）：
 * 打开态照常成立，背景照常隔离，读屏读到的是这一层的状态，出口照常可用。
 */

/**
 * 入口条迟到的接力回焦：概览的入口条要等引擎计数，可能比关闭晚到。回焦那一刻焦点已经先
 * 退到主内容（不留在 body）；之后的每一拍只做一件事——焦点还停在主内容上（用户没有移走）
 * 且入口条出现了，就把焦点接过去。有界等待，不无限期抢焦点。
 */
const ENTRY_HANDOFF_ATTEMPTS = 6
const ENTRY_HANDOFF_INTERVAL_MS = 50

/** 暂缓后的优先落点：概览入口条的「开始首检」。 */
function deferLanding(): HTMLElement | null {
  return document.querySelector<HTMLElement>('[data-testid="first-run-entry-start"]')
}

export interface GuideHostState {
  open: boolean
  /** 「进入系统」：写 completed 并关闭引导。 */
  finish: () => void
  /** 「暂缓，稍后再说」：只关闭引导，不写任何持久状态；本会话内未完成态不再自动重开。 */
  defer: () => void
}

export function useGuideHost(): GuideHostState {
  const [open, setOpen] = useState(
    () => shouldAutoOpenGuide(readGuideState()) && !isGuideDeferred(),
  )
  // 关闭后还有一次回焦没做完：关闭已经提交，但背景还被隔离——上面还有别的模态层，或者引导
  // 自己的注销（在 layout effect 里生效）带来的「背景解除隔离」还没提交。记的是这次关闭的
  // 落点：暂缓优先回到概览入口条，完成后入口条已不再出现，直接落到主内容。
  const closeFocusPending = useRef<'defer' | 'finish' | null>(null)
  // 入口条迟到时的接力回焦定时器；宿主卸载时作废（引导重新打开由接力自己发现并停止）。
  const handoffTimer = useRef(0)
  // 暂缓后、入口条迟到的接力期间，用户是否已交互（点击、键盘）：初次程序回焦到主内容后，
  // 用户点击任何元素（即使是非可聚焦元素、焦点未移动）或按任意键，都算已交互，不再接力。
  const userInteractedAfterDefer = useRef(false)
  // 引导自己也是登记表里的一层：这里读到的是上一次提交之后的层数，引导注销后的下一次提交才会变。
  const openLayers = useOpenModalCount()

  useEffect(() => {
    const offOpen = onGuideOpen(() => {
      clearGuideDeferred()
      setOpen(true)
    })
    const offChange = onGuideChange((state) => {
      // 状态通知只在没有暂缓时才自动打开未完成态。
      setOpen(shouldAutoOpenGuide(state) && !isGuideDeferred())
    })
    return () => {
      offOpen()
      offChange()
      window.clearTimeout(handoffTimer.current)
    }
  }, [])

  // 检测用户交互以防止接力抢焦：在暂缓后、入口条迟到的接力等待期间，监听全局的鼠标、键盘和滚轮事件。
  // 任何点击（包括点击非可聚焦元素使焦点保持在 main-content 上）、键盘输入或滚轮滚动都标记为已交互。
  useEffect(() => {
    if (!open) {
      const markInteracted = () => {
        userInteractedAfterDefer.current = true
      }
      document.addEventListener('mousedown', markInteracted, { capture: true })
      document.addEventListener('keydown', markInteracted, { capture: true })
      document.addEventListener('wheel', markInteracted, { capture: true, passive: true })
      return () => {
        document.removeEventListener('mousedown', markInteracted, { capture: true })
        document.removeEventListener('keydown', markInteracted, { capture: true })
        document.removeEventListener('wheel', markInteracted, { capture: true })
      }
    }
  }, [open])

  /** 焦点已先退到主内容之后，有界地等入口条出现再接过去；见文件上方 ENTRY_HANDOFF_* 的说明。 */
  const handoffToEntry = useCallback(() => {
    let attempts = 0
    const tick = () => {
      const active = document.activeElement
      const main = document.getElementById('main-content')
      // 引导又开了，或用户已交互，或焦点已经不在主内容上（用户移走了，包括点非可聚焦元素后
      // 焦点退回 body——body 一概不再视为「我们放的」）：不再接力。
      const guideOpen =
        document.querySelector('[data-testid="first-run-guide"], [data-testid="first-run-guide-loading"]') !==
        null
      if (guideOpen || userInteractedAfterDefer.current || active !== main) return
      const entry = deferLanding()
      // 接力回焦使用 preventScroll 避免用户滚动后视口被重置。
      if (entry && isFocusTarget(entry) && moveFocusTo(entry, { preventScroll: true })) return
      attempts += 1
      if (attempts < ENTRY_HANDOFF_ATTEMPTS) {
        handoffTimer.current = window.setTimeout(tick, ENTRY_HANDOFF_INTERVAL_MS)
        return
      }
      focusMainContent()
    }
    handoffTimer.current = window.setTimeout(tick, 0)
  }, [])

  /**
   * 引导关闭后的回焦（「暂缓」与「进入系统」共用）：在关闭提交之后、背景隔离在 DOM 上解除的
   * 那一次提交里执行（layout effect，同一次任务内落到目标上）。不延到定时器——对话框移除后
   * 焦点会先落到 body，下一拍才回来。回焦口径与抽屉关闭共用（见 app/focus-target）。
   * 背景还被隔离时不进背景：上面还有别的模态层（例如叠在引导下面的抽屉，要等关闭触发的路由
   * 切换把它卸载），焦点属于那一层——已经持有焦点就不动，落空就交给仍在的最上层对话框；
   * 这次回焦挂起，隔离解除后的下一次提交再做。
   */
  useLayoutEffect(() => {
    if (open) {
      closeFocusPending.current = null
      return
    }
    const pending = closeFocusPending.current
    if (!pending) return
    if (isBackgroundIsolated()) {
      restoreFocusAfterClose(null)
      return
    }
    closeFocusPending.current = null
    const landed = restoreFocusAfterClose(pending === 'defer' ? deferLanding() : null)
    // 入口条还没出现（引擎计数未就绪）：焦点已在主内容上，等入口条出现再接过去。
    // 重置用户交互标记：这是首次程序回焦，用户尚未有机会操作。
    if (pending === 'defer' && (landed === 'main' || landed === 'nowhere')) {
      userInteractedAfterDefer.current = false
      handoffToEntry()
    }
  }, [open, openLayers, handoffToEntry])

  const finish = useCallback(() => {
    completeGuide()
    clearGuideDeferred()
    // 「进入系统」同样要回焦：引导卸载时焦点原本在「进入系统」按钮上，不接住就留在 body 上。
    closeFocusPending.current = 'finish'
    setOpen(false)
  }, [])

  const defer = useCallback(() => {
    // 不写任何持久状态：既不 completeGuide（写 completed）也不 skipGuide（写 skipped）。
    markGuideDeferred()
    closeFocusPending.current = 'defer'
    // 关闭随这次点击同步提交；回焦由上面的 layout effect 在提交之后完成。
    setOpen(false)
  }, [])

  return { open, finish, defer }
}

export interface GuideHostProps {
  open: boolean
  onFinish: () => void
  onDefer: () => void
}

/** 完整引导（连同 antd 与主题桥接）的按需加载块：第一次真正打开时才取。 */
const guideDialog = lazyChunk(() => import('./guide-dialog').then((module) => module.GuideDialog))

export function GuideHost({ open, onFinish, onDefer }: GuideHostProps) {
  const layer = useModalLayer(open)
  // 关闭即卸载（与引导本体一致）；关闭态不取引导块。
  if (!open) return null
  return (
    <ChunkView
      chunk={guideDialog}
      props={{ open, onFinish, onDefer, layer }}
      pending={<GuideLoadingLayer layer={layer} onDefer={onDefer} />}
      failed={(retry, error) => (
        <GuideLoadingLayer layer={layer} onDefer={onDefer} failure={{ retry, error }} />
      )}
    />
  )
}

const LAYER_FOCUSABLE = 'button:not([disabled]), [tabindex]:not([tabindex="-1"])'

interface GuideLoadingLayerProps {
  layer: ModalLayerPosition
  onDefer: () => void
  /** 有值即引导块没取到：说明原因并给出重试。 */
  failure?: { retry: () => void; error: unknown }
}

/**
 * 引导块还在路上 / 没取到时的整窗层：与引导本体同一套遮罩、拖拽区与对话框语义（role=dialog、
 * aria-modal、焦点到本层标题、Tab 留在层内、Esc 不跳过），背景由壳层按打开态隔离。
 * 出口与引导导入页一致：「暂缓，稍后再说」回概览、只关闭不写持久状态（宿主负责回焦与会话内抑制）；
 * 没取到时可以重试，重试会重新读取引导块。
 */
function GuideLoadingLayer({ layer, onDefer, failure }: GuideLoadingLayerProps) {
  const titleId = useId()
  const statusId = useId()
  const dialogRef = useRef<HTMLElement>(null)
  const headingRef = useRef<HTMLHeadingElement>(null)
  const failed = failure !== undefined

  // 出现时、以及「重试加载」随失败态一起消失后：焦点接到本层标题，不留在 body 或被隔离的背景里。
  // 焦点已经在层内（例如停在「暂缓」上）就不动；被更高的层压住时不抢。
  useLayoutEffect(() => {
    const dialog = dialogRef.current
    if (!dialog || dialog.closest('[inert]') || dialog.contains(document.activeElement)) return
    headingRef.current?.focus()
  }, [failed])

  // 被更高的模态层压住后回到栈顶：焦点原在刚关闭的那一层里，接回本层标题。
  const wasCovered = useRef(false)
  useEffect(() => {
    if (layer.covered) {
      wasCovered.current = true
    } else if (wasCovered.current) {
      wasCovered.current = false
      headingRef.current?.focus()
    }
  }, [layer.covered])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // 只有栈顶处理键盘；Esc 不跳过引导，这里只管 Tab 回环。
      if (!layer.isTop || event.key !== 'Tab') return
      const dialog = dialogRef.current
      if (!dialog) return
      const items = Array.from(dialog.querySelectorAll<HTMLElement>(LAYER_FOCUSABLE))
      const first = items[0]
      const last = items[items.length - 1]
      if (!first || !last) {
        event.preventDefault()
        return
      }
      const active = document.activeElement
      const inside = active instanceof HTMLElement && dialog.contains(active)
      if (!event.shiftKey && (!inside || active === last)) {
        event.preventDefault()
        first.focus()
      } else if (event.shiftKey && (!inside || active === first || active === headingRef.current)) {
        event.preventDefault()
        last.focus()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [layer.isTop])

  const defer = () => {
    onDefer()
  }

  return (
    <div
      className="app-guide-overlay"
      data-testid="first-run-guide-loading"
      data-state={failed ? 'failed' : 'pending'}
      {...(layer.covered ? { inert: true, 'aria-hidden': true } : {})}
    >
      <div className="app-guide-overlay__drag" aria-hidden="true" />
      <div className="app-guide-overlay__center">
        <section
          ref={dialogRef}
          className="app-guide"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          aria-describedby={statusId}
          aria-busy={failed ? undefined : true}
        >
          <header className="app-guide__head">
            <h2 id={titleId} ref={headingRef} className="app-guide__title" tabIndex={-1}>
              {failed ? '首检引导没有加载成功' : '正在打开首检引导'}
            </h2>
          </header>
          <div className="app-guide__body">
            {failed ? (
              <div className="app-guide-problem">
                <span className="app-guide-problem__icon" aria-hidden="true">
                  <IconAlert size={22} />
                </span>
                <p id={statusId} className="app-guide-problem__reason" role="alert">
                  引导界面没有读取成功，导入与检查都还没有开始。可以重试；也可以先暂缓，之后从概览「开始首检」再打开。
                </p>
                <p className="app-guide-problem__detail">
                  原因：{failure.error instanceof Error ? failure.error.message : String(failure.error)}
                </p>
              </div>
            ) : (
              <div className="app-guide-progress">
                <p id={statusId} className="app-guide-progress__status" role="status">
                  正在读取引导界面，读取完成后从「导入」开始。
                </p>
              </div>
            )}
          </div>
          <footer className="app-guide__footer">
            <Button size="lg" onClick={defer}>
              暂缓，稍后再说
            </Button>
            {failed && (
              <Button size="lg" variant="primary" onClick={failure.retry}>
                重试加载
              </Button>
            )}
          </footer>
        </section>
      </div>
    </div>
  )
}
