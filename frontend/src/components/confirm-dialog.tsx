import { useCallback, useEffect, useId, useRef, useState } from 'react'
import type { KeyboardEvent, ReactNode } from 'react'
import { Button, IconClose } from '@ipcheck/ui'

/**
 * 产品内受控确认对话框（PRD 5.1.6 的导出 / 授权 / 令牌重置确认，交互基线取
 * 5.3.1（4）退出确认弹窗）：警示对话框角色、初始焦点在「取消」、Esc 等价取消、
 * Tab 焦点圈定在层内、关闭后焦点归还触发按钮，危险动作按钮使用 danger 样式。
 *
 * 为什么不能继续用 window.confirm：同步原生确认框只有一个字符串，既写不清
 * 「凭据范围 / 失效影响 / 危险动作」三段，也无法保证焦点、Esc 与危险样式，
 * 在 macOS 上还会脱离应用外壳；而且它返回布尔值，取消与确认的分支容易写反。
 *
 * 这里用「钩子持有状态 + Promise 结算」把异步流程收成一句 `if (!(await confirm(...))) return`，
 * 调用点保持线性可读，取消时天然不发任何写请求。
 */

export interface ConfirmDialogOptions {
  /** 对话框标题（同时作为无障碍名称）。 */
  title: string
  /** 正文：写清范围、失效影响与危险动作，可用多段落。 */
  description: ReactNode
  /** 确认按钮文案，必须是具体动作而不是「确定」。 */
  confirmLabel: string
  /** 取消按钮文案，默认「取消」。 */
  cancelLabel?: string
  /** 测试定位用，默认 confirm-dialog。 */
  testId?: string
}

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export interface ConfirmDialogProps {
  options: ConfirmDialogOptions
  onConfirm: () => void
  onCancel: () => void
}

/** 纯展示的受控确认框：打开即渲染，关闭由调用方卸载（状态不残留）。 */
export function ConfirmDialog({ options, onConfirm, onCancel }: ConfirmDialogProps) {
  const panelRef = useRef<HTMLDivElement>(null)
  const restoreRef = useRef<HTMLElement | null>(null)
  const titleId = useId()
  const descriptionId = useId()

  useEffect(() => {
    // 记录触发元素，关闭时把焦点还回去（PRD 5.3.1（4）：焦点归还触发按钮）。
    const active = document.activeElement
    restoreRef.current = active instanceof HTMLElement ? active : null
    // 初始焦点落在「取消」：危险动作不能是默认回车目标。
    panelRef.current?.querySelector<HTMLElement>('[data-autofocus]')?.focus()
    return () => {
      const node = restoreRef.current
      if (node?.isConnected) node.focus()
    }
  }, [])

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Escape') {
      // 弹窗内的 Esc 只关闭自己，不再冒泡去触发外层快捷动作。
      event.stopPropagation()
      event.preventDefault()
      onCancel()
      return
    }
    if (event.key !== 'Tab') return
    const nodes = Array.from(
      panelRef.current?.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR) ?? [],
    )
    if (nodes.length === 0) return
    const active = document.activeElement as HTMLElement | null
    const index = active ? nodes.indexOf(active) : -1
    const target = event.shiftKey
      ? index <= 0
        ? nodes[nodes.length - 1]
        : nodes[index - 1]
      : index === -1 || index === nodes.length - 1
        ? nodes[0]
        : nodes[index + 1]
    if (!target) return
    // jsdom 与部分桌面壳不会自动搬运焦点，这里显式接管，保证 Tab 不逃出弹窗。
    event.preventDefault()
    target.focus()
  }

  return (
    <div className="app-dialog" role="presentation">
      <div className="app-dialog__backdrop" onClick={onCancel} />
      <div
        ref={panelRef}
        className="app-dialog__panel"
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={descriptionId}
        data-testid={options.testId ?? 'confirm-dialog'}
        onKeyDown={handleKeyDown}
      >
        <header className="app-dialog__head">
          <h2 className="app-dialog__title" id={titleId}>
            {options.title}
          </h2>
          <button
            type="button"
            className="app-icon-button"
            onClick={onCancel}
            aria-label="关闭确认对话框"
          >
            <IconClose size={14} />
          </button>
        </header>
        <div className="app-dialog__body" id={descriptionId}>
          {options.description}
        </div>
        <footer className="app-dialog__foot">
          <Button data-autofocus="true" onClick={onCancel}>
            {options.cancelLabel ?? '取消'}
          </Button>
          <Button variant="danger" onClick={onConfirm}>
            {options.confirmLabel}
          </Button>
        </footer>
      </div>
    </div>
  )
}

interface PendingConfirm {
  options: ConfirmDialogOptions
  resolve: (confirmed: boolean) => void
}

export interface ConfirmDialogController {
  /** 打开确认框并按用户选择结算；取消、Esc、点遮罩都结算为 false。 */
  confirm: (options: ConfirmDialogOptions) => Promise<boolean>
  /** 需要渲染到页面里的受控对话框节点。 */
  dialog: ReactNode
}

export function useConfirmDialog(): ConfirmDialogController {
  const [pending, setPending] = useState<PendingConfirm | null>(null)
  const pendingRef = useRef<PendingConfirm | null>(null)

  const settle = useCallback((confirmed: boolean) => {
    const current = pendingRef.current
    pendingRef.current = null
    setPending(null)
    // 先清状态再结算，避免 Promise 回调里的同步分支再打开新确认框时被误清。
    current?.resolve(confirmed)
  }, [])

  const confirm = useCallback((options: ConfirmDialogOptions) => {
    // 同一时刻只允许一个确认框：后到的请求先把前一个按取消结算，
    // 否则旧 Promise 会一直悬着，把上一枚按钮的 await 永久卡住。
    const previous = pendingRef.current
    if (previous) previous.resolve(false)
    return new Promise<boolean>((resolve) => {
      const next: PendingConfirm = { options, resolve }
      pendingRef.current = next
      setPending(next)
    })
  }, [])

  // 页面卸载（切路由等）时把未结算的确认按取消收尾，避免调用点永远等下去。
  useEffect(
    () => () => {
      const current = pendingRef.current
      pendingRef.current = null
      current?.resolve(false)
    },
    [],
  )

  const dialog = pending ? (
    <ConfirmDialog
      options={pending.options}
      onConfirm={() => settle(true)}
      onCancel={() => settle(false)}
    />
  ) : null

  return { confirm, dialog }
}
