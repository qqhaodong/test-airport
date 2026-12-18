import { Button, IconAlert } from '@ipcheck/ui'
import type {
  SubscriptionFailure,
  SubscriptionFailureActionKind,
} from '../api/subscription-errors'

export interface SubscriptionFailureNoticeProps {
  failure: SubscriptionFailure
  /** 各界面沿用既有的定位标识（弹窗/首检各自一套），行为与文案完全一致。 */
  testId: string
  onAction: (action: SubscriptionFailureActionKind) => void
  /** 本次失败后界面停在哪里（弹窗保持打开 / 向导停留在第 1 步）。 */
  note: string
}

/**
 * 订阅导入失败的统一呈现：标题 + 原因 + 细节 + 就地出路。
 *
 * 导入弹窗与首检第 1 步共用本组件，避免同一错误在两个入口说两套话；
 * 安全阻断（目标被拒 / 证书失败 / 代理认证）由分类层决定「不给重试」，
 * 这里只按分类结果渲染，不再自行判断按钮。
 */
export function SubscriptionFailureNotice({
  failure,
  testId,
  onAction,
  note,
}: SubscriptionFailureNoticeProps) {
  return (
    <div
      className="app-import-failure"
      role="alert"
      tabIndex={-1}
      data-testid={testId}
      data-failure-code={failure.code || 'unknown'}
      data-failure-severity={failure.severity}
    >
      <p className="app-import-failure__title">
        <IconAlert size={14} /> {failure.title}
      </p>
      <p className="app-import-failure__reason">{failure.reason}</p>
      {failure.detail && <p className="app-muted mono">{failure.detail}</p>}
      {failure.advice && <p className="app-muted">下一步：{failure.advice}</p>}
      {failure.actions.length > 0 && (
        <div className="app-row">
          {failure.actions.map((item) => (
            <Button key={item.action} size="sm" onClick={() => onAction(item.action)}>
              {item.label}
            </Button>
          ))}
        </div>
      )}
      <p className="app-muted">{note}</p>
    </div>
  )
}
