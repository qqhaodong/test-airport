import { Button } from '@ipcheck/ui'

/**
 * 概览顶部的首检入口条（历史「已跳过」状态保留它）。
 *
 * 单独成文件：概览是默认首屏，入口条只需要 @ipcheck/ui 的按钮；完整的三步引导（连同 antd）
 * 在 first-run-guide，由常驻宿主在引导真正打开时才按需加载，不随概览进入首屏。
 */

export interface FirstRunEntryBarProps {
  onStart: () => void
  /** 「稍后再说」＝跳过（skipped），入口条继续保留；不是「不再提示」。 */
  onSkip?: () => void
}

/** 屏 02/10：首检引导入口条。 */
export function FirstRunEntryBar({ onStart, onSkip }: FirstRunEntryBarProps) {
  /**
   * 无障碍（Task 16R）：`section` 带可访问名后成为 region 地标，VoiceOver 的「地标」
   * 列表能直接跳到这条入口条；标题与说明各自挂 id，读屏按「标题 → 说明 → 两个按钮」
   * 的原次序播报，不改变任何按钮与其行为。
   */
  return (
    <section
      className="app-entry-bar"
      data-testid="first-run-entry-bar"
      aria-labelledby="first-run-entry-title"
      aria-describedby="first-run-entry-desc"
    >
      <div className="app-entry-bar__text">
        <h2 className="app-entry-bar__title" id="first-run-entry-title">
          开始第一次节点体检
        </h2>
        <p className="app-entry-bar__desc" id="first-run-entry-desc">
          三步走完导入 → 检查 → 系统：体检只针对你自己的订阅节点，数据留在本机。
        </p>
      </div>
      <div className="app-entry-bar__actions">
        {/* 暂缓后的回焦落点：宿主按这个标记找到入口（见 guide-host）。 */}
        <Button variant="primary" onClick={onStart} data-testid="first-run-entry-start">
          开始首检
        </Button>
        {onSkip && (
          <Button variant="ghost" onClick={onSkip}>
            稍后再说
          </Button>
        )}
      </div>
    </section>
  )
}
