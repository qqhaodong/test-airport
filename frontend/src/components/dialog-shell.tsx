import { useId } from 'react'
import { createPortal } from 'react-dom'
import type { ReactNode } from 'react'
import { IconClose } from '@ipcheck/ui'
import type { DialogFocus } from './use-dialog-focus'

export interface DialogShellProps {
  /** 弹窗标题（同时作为无障碍名称）。 */
  title: string
  /** 标题下的说明文字；可省略。 */
  subtitle?: ReactNode
  /** 关闭按钮的 aria-label；默认「关闭对话框」。 */
  closeLabel?: string
  /** 是否编辑态样式（app-dialog__panel--edit）。 */
  edit?: boolean
  /** data-testid；默认由调用方指定。 */
  testId?: string
  /** 弹窗面板的额外 className。 */
  panelClassName?: string
  /** 页面作用域样式类；portal 后由弹窗根节点继续承载。 */
  scopeClassName?: string
  /** useDialogFocus 的返回值：面板引用、被压住状态，以及所有关闭入口共用的 close。 */
  dialog: DialogFocus
  children: ReactNode
}

/**
 * 订阅类弹窗的公共外壳：portal 到 body、标题与关闭按钮、模态层与焦点的接线。
 * 遮罩、关闭按钮与弹窗内容里的取消 / 完成共用 dialog.close——先同步提交关闭，再回焦。
 *
 * 弹窗移出 app-body 的 inert 区：壳层把背景（含 app-body）整体 inert 后，仍留在原树里的
 * 弹窗也会一起被隔离；portal 到 body 后弹窗不在 inert 子树里，键盘与读屏都能到达。
 */
export function DialogShell({
  title,
  subtitle,
  closeLabel = '关闭对话框',
  edit = false,
  testId,
  panelClassName,
  scopeClassName,
  dialog,
  children,
}: DialogShellProps) {
  const titleId = useId()
  const subtitleId = useId()
  const { panelRef, busy, layerCovered, close } = dialog
  return createPortal(
    <div className={['app-dialog', scopeClassName].filter(Boolean).join(' ')} role="presentation">
      <div className="app-dialog__backdrop" onClick={close} />
      <div
        ref={panelRef}
        className={['app-dialog__panel', edit && 'app-dialog__panel--edit', panelClassName]
          .filter(Boolean)
          .join(' ')}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={subtitle ? subtitleId : undefined}
        data-testid={testId}
        {...(layerCovered ? { inert: true, 'aria-hidden': true } : {})}
      >
        <header className="app-dialog__head">
          <div>
            <h2 className="app-dialog__title" id={titleId}>
              {title}
            </h2>
            {subtitle ? (
              <p className="app-dialog__subtitle" id={subtitleId}>
                {subtitle}
              </p>
            ) : null}
          </div>
          <button
            type="button"
            className="app-icon-button"
            onClick={close}
            aria-label={closeLabel}
            disabled={busy}
          >
            <IconClose size={14} />
          </button>
        </header>
        {children}
      </div>
    </div>,
    document.body,
  )
}
