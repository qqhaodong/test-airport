/**
 * 首检引导状态（Word 表35「引导四态」）。
 *
 * 四态与文案一一对应：
 * - unfinished 未完成（首次启动会自动弹出）——唯一的自动弹出态
 * - completed 已完成（走完第三步）
 * - dismissed 已设为不再提示（关闭自动弹出策略）
 * - skipped 已跳过（关闭遮罩 / 稍后再说，概览顶部留有入口）
 *
 * 为什么放本地偏好而不是引擎设置：这是**本机界面偏好**，不随备份跨设备迁移，
 * 也不该让引擎为一条 UI 提示多做一张表。设置页与概览页通过同一模块读写，
 * 避免两边各自维护一份 localStorage 键。
 *
 * 状态迁移全部收敛到本文件的具名函数，避免「概览说不再提示却写 skipped」、
 * 「遮罩关闭什么也不写」这类四态与文案错配：只有「未完成」会自动弹出，
 * 关闭/跳过只写 skipped，且绝不把 completed/dismissed 降级。
 */
export type GuideState = 'unfinished' | 'completed' | 'dismissed' | 'skipped'

const GUIDE_STATE_KEY = 'ipcheck.guide.state'
const GUIDE_OPEN_EVENT = 'ipcheck:guide:open'

const VALID: readonly GuideState[] = ['unfinished', 'completed', 'dismissed', 'skipped']

export function readGuideState(): GuideState {
  try {
    const raw = window.localStorage.getItem(GUIDE_STATE_KEY)
    if (raw && (VALID as readonly string[]).includes(raw)) {
      return raw as GuideState
    }
  } catch {
    // 本地存储不可用时按「未完成」处理，不影响主流程
  }
  return 'unfinished'
}

export function writeGuideState(state: GuideState): void {
  try {
    window.localStorage.setItem(GUIDE_STATE_KEY, state)
  } catch {
    // 同上：只影响提示状态
  }
  // 同一窗口里的概览页/设置页需要立刻同步，不依赖刷新。
  window.dispatchEvent(new CustomEvent('ipcheck:guide:change', { detail: state }))
}

/** 表35：只有「未完成（首次启动会自动弹出）」允许自动弹出遮罩。 */
export function shouldAutoOpenGuide(state: GuideState): boolean {
  return state === 'unfinished'
}

/**
 * 关闭 / 跳过遮罩：写「已跳过」，概览顶部入口仍保留。
 * 已完成、已设为不再提示不能被关闭动作降级——从设置页重开再关掉时，
 * 不能把用户的「不再提示」或「已完成」事实抹掉。
 */
export function skipGuide(): void {
  const state = readGuideState()
  if (state === 'unfinished' || state === 'skipped') {
    writeGuideState('skipped')
  }
}

/** 走完第三步：写「已完成」，此后不再自动弹出。 */
export function completeGuide(): void {
  writeGuideState('completed')
}

/** 表35「不再提示」：关闭自动弹出策略。 */
export function dismissGuidePrompt(): void {
  writeGuideState('dismissed')
}

/**
 * 表35「恢复自动提示」：切回未完成态。
 * writeGuideState 会广播 change 事件，常驻 GuideHost 收到后**立即自动弹出遮罩**，
 * 而不是只改一个状态文字、下次启动才生效。
 *
 * 这是显式动作：本会话里暂缓过首检时，状态通知本身不会再自动打开，所以这里另外发一次
 * 打开事件，保证「恢复自动提示」一定把引导打开。
 */
export function restoreGuideAutoPrompt(): void {
  writeGuideState('unfinished')
  requestGuideOpen()
}

/** 设置页 / 概览页「重新打开引导」：通知常驻宿主打开 5.1.1（1）遮罩。 */
export function requestGuideOpen(): void {
  window.dispatchEvent(new CustomEvent(GUIDE_OPEN_EVENT))
}

export function onGuideOpen(handler: () => void): () => void {
  const listener = () => handler()
  window.addEventListener(GUIDE_OPEN_EVENT, listener)
  return () => window.removeEventListener(GUIDE_OPEN_EVENT, listener)
}

export function onGuideChange(handler: (state: GuideState) => void): () => void {
  const listener = (event: Event) => {
    const detail = (event as CustomEvent<GuideState>).detail
    handler(detail ?? readGuideState())
  }
  window.addEventListener('ipcheck:guide:change', listener)
  return () => window.removeEventListener('ipcheck:guide:change', listener)
}

/** 表35 四态文案（逐字）。 */
export function guideStateLabel(state: GuideState): string {
  switch (state) {
    case 'completed':
      return '已完成'
    case 'dismissed':
      return '已设为不再提示'
    case 'skipped':
      return '已跳过（概览顶部留有入口）'
    default:
      return '未完成（首次启动会自动弹出）'
  }
}
