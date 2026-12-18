import { useEffect, useLayoutEffect, useRef } from 'react'
import { flushSync } from 'react-dom'
import type { RefObject } from 'react'
import { restoreFocusAfterClose } from '../app/focus-target'
import { useModalLayer } from '../app/modal-layers'

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * 只保留「可见且可操作」的焦点元素：sr-only 这类裁切隐藏的控件（如文件导入的
 * input[type=file]）虽然能被 querySelector 命中、浏览器也允许聚焦，但键盘 Tab
 * 落上去没有任何视觉反馈，读屏用户也无法确认焦点位置——一律排除。
 */
function isUsableFocusTarget(element: HTMLElement): boolean {
  if (element.tabIndex < 0) return false
  return !element.matches(':disabled, [hidden], [inert], .sr-only')
}

function focusableWithin(panel: HTMLElement): HTMLElement[] {
  return Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(isUsableFocusTarget)
}

export interface DialogFocusOptions {
  /** 打开时聚焦的元素；默认聚焦第一个可聚焦元素。 */
  initialFocus?: RefObject<HTMLElement | null>
  /**
   * 正在进行中的写入（导入 / 后置调度 / 保存）：为 true 时所有关闭入口都不得关闭。
   * close() 自身也以此为准，各入口只是把它再反映成 disabled。
   */
  busy?: boolean
}

export interface DialogFocus {
  /** 挂到弹窗面板元素上。 */
  panelRef: RefObject<HTMLDivElement | null>
  /** 写入进行中：面板内的关闭按钮据此 disabled。 */
  busy: boolean
  /** 被更高的模态层压住：面板自身 inert 并对辅助技术隐藏。 */
  layerCovered: boolean
  /** 唯一的关闭入口：Esc、遮罩、关闭按钮、取消、完成、保存成功都必须走它。 */
  close: () => void
}

/**
 * 订阅类弹窗共用的模态层接线（由弹窗内容组件调用，结果交给 DialogShell）：
 *  - 在 ModalLayersProvider 里登记为一层，壳层据此把背景（含 app-body）整体 inert / aria-hidden；
 *  - 打开时把焦点移进弹窗，Tab / Shift+Tab 在层内循环，Esc 只关闭栈顶且尊重 busy；
 *  - 关闭时先把关闭同步提交完，再把焦点归还原触发控件，不可用时退到主内容
 *    （与抽屉、引导同一套 focus-target 口径）。
 *
 * 回焦的顺序是关键：壳层是在模态层注销之后的**下一次**提交里才撤掉背景的 inert。如果在弹窗
 * 卸载的清理里回焦，那一刻背景还带着 inert，focus-target 只能拒绝，焦点就留在 body 上。
 * 所以触发元素必须在壳层隔离之前记下，回焦必须在 close() 的 flushSync 返回之后。
 *
 * 弹窗本体通过 portal 挂到 document.body：背景区域被 inert 后，仍留在原树里的弹窗
 * 也会一起被隔离，键盘与读屏都到不了它。
 */
export function useDialogFocus(onClose: () => void, options: DialogFocusOptions = {}): DialogFocus {
  const { initialFocus, busy = false } = options
  const layer = useModalLayer(true)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const triggerRef = useRef<HTMLElement | null>(null)

  // 打开：先记下触发元素，再把焦点移进弹窗。放在 layout effect 里——与模态层登记同一次提交，
  // 早于壳层据此给背景加 inert 的那次渲染：此刻 activeElement 还是触发控件。
  useLayoutEffect(() => {
    const panel = panelRef.current
    const active = document.activeElement
    // 焦点已经在弹窗里（开发态 StrictMode 重跑 effect）时不覆盖；没有触发控件（焦点在 body）就不记。
    if (panel && active instanceof HTMLElement && !panel.contains(active)) {
      triggerRef.current = active === document.body ? null : active
    }
    ;(initialFocus?.current ?? (panel ? focusableWithin(panel)[0] : undefined))?.focus()
  }, [initialFocus])

  // 唯一的关闭入口。flushSync 把关闭同步提交完：弹窗卸载、模态层注销，壳层对这次注销的
  // 渲染也在同一拍里提交（背景的 inert / aria-hidden 已撤），之后的回焦才不会被拒绝。
  const close = () => {
    if (busy) return
    const trigger = triggerRef.current
    triggerRef.current = null
    flushSync(() => {
      onClose()
    })
    restoreFocusAfterClose(trigger)
  }

  // 键盘监听只按「是否栈顶」注册一次；它读到的 close / busy 在 layout effect 里随提交同步，
  // 不在 passive effect 里同步：那会晚于提交，写入刚发起的一瞬 Esc 可能读到旧的 busy。
  const closeRef = useRef(close)
  const busyRef = useRef(busy)
  useLayoutEffect(() => {
    closeRef.current = close
    busyRef.current = busy
  })

  // 键盘：只有栈顶响应 Esc 与 Tab；被压住时不动。
  useEffect(() => {
    if (!layer.isTop) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (busyRef.current) return
        event.stopPropagation()
        event.preventDefault()
        closeRef.current()
        return
      }
      if (event.key !== 'Tab') return
      const panel = panelRef.current
      if (!panel) return
      const focusable = focusableWithin(panel)
      if (focusable.length === 0) {
        event.preventDefault()
        return
      }
      const first = focusable[0]!
      const last = focusable[focusable.length - 1]!
      const active = document.activeElement
      const inside = active instanceof HTMLElement && panel.contains(active)
      if (!event.shiftKey && (!inside || active === last)) {
        event.preventDefault()
        first.focus()
      } else if (event.shiftKey && (!inside || active === first)) {
        event.preventDefault()
        last.focus()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [layer.isTop])

  // 被更高的模态层压住后回到栈顶：焦点原在刚关闭的那一层里，接回弹窗内的可聚焦元素。
  const wasCovered = useRef(false)
  useEffect(() => {
    if (!layer.covered) {
      if (!wasCovered.current) return
      wasCovered.current = false
      const panel = panelRef.current
      ;(initialFocus?.current ?? (panel ? focusableWithin(panel)[0] : undefined))?.focus()
      return
    }
    wasCovered.current = true
  }, [layer.covered, initialFocus])

  return { panelRef, busy, layerCovered: layer.covered, close }
}
