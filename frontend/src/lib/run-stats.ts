import type { RunJob } from '@ipcheck/contracts'

/**
 * 通过率口径（C3）：实际通过检查数 / 检查总数。
 *
 * 三条约束，都是为了避免「数字看着像结论、其实不是」：
 *  - 分母是**真正跑出结果的检查**：节点级 error（内核未安装等）算跳过，不进分母，
 *    否则一次跑不动的任务会把通过率压成假低值；
 *  - 通过＝结果状态 ok，restricted / blocked / unknown 都不算通过；
 *  - 排队中/运行中**不发最终百分比**——只给状态词。中途的 completed/total 是进度，
 *    不是通过率，两者不能混用。
 *
 * 没有可用结果时给「—」而不是 0%：0% 会被读成「全都挂了」，与「还没测」是两件事。
 */
export type PassRateState = 'ready' | 'pending' | 'empty'

export interface PassRate {
  state: PassRateState
  passed: number
  total: number
  /** 仅 ready 时有值；pending / empty 一律 null。 */
  pct: number | null
  /** 直接可展示的文案：百分比、「进行中」/「排队中」或「—」。 */
  label: string
}

export function passRateOf(run: Pick<RunJob, 'status' | 'results'>): PassRate {
  if (run.status === 'queued' || run.status === 'running') {
    return {
      state: 'pending',
      passed: 0,
      total: 0,
      pct: null,
      label: run.status === 'queued' ? '排队中' : '进行中',
    }
  }
  const checkable = (run.results ?? []).filter((result) => !result.error)
  if (checkable.length === 0) {
    return { state: 'empty', passed: 0, total: 0, pct: null, label: '—' }
  }
  const passed = checkable.filter((result) => result.status === 'ok').length
  const pct = Math.round((passed / checkable.length) * 100)
  return { state: 'ready', passed, total: checkable.length, pct, label: `${pct}%` }
}
