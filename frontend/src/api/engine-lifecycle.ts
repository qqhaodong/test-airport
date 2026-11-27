import type { EngineState } from '@ipcheck/contracts'

/**
 * 引擎生命周期状态机（唯一状态接收入口）。
 *
 * 初始快照与运行期事件都必须经过 `lifecycleReducer`，且共用同一个 `accept`：
 * - `request-snapshot` 登记「有一份快照在途」；
 * - 任何被接受的状态都会推进 `version`；事件会取消在途快照（快照内容已过期）；
 * - 没有在途快照时到达的快照一律丢弃，重复快照也丢弃；
 * - 进入 ready 且此前不是 ready 时置 `pendingConfigReload`，
 *   由 Provider 统一执行「配置失效 + 推进代际」，快照与事件行为完全一致。
 *
 * 这里刻意不保存「请求时的版本号」：版本比对需要调用方在 await 之前捕获变量，
 * 上一版正是在这条路径上漏掉了配置失效。改为由 reducer 自己记录在途快照，
 * 快照的接受/丢弃不再依赖任何外部时序状态。
 */
export interface LifecycleState {
  engineState: EngineState | null
  version: number
  pendingConfigReload: boolean
  snapshotPending: boolean
}

export const initialLifecycleState: LifecycleState = {
  engineState: null,
  version: 0,
  pendingConfigReload: false,
  snapshotPending: false,
}

export type LifecycleAction =
  | { type: 'request-snapshot' }
  | { type: 'snapshot'; state: EngineState }
  | { type: 'event'; state: EngineState }
  | { type: 'consumed' }

function accept(
  state: LifecycleState,
  next: EngineState,
  snapshotPending: boolean,
): LifecycleState {
  const previous = state.engineState?.status ?? null
  return {
    engineState: next,
    version: state.version + 1,
    pendingConfigReload: state.pendingConfigReload || (next.status === 'ready' && previous !== 'ready'),
    snapshotPending,
  }
}

export function lifecycleReducer(state: LifecycleState, action: LifecycleAction): LifecycleState {
  switch (action.type) {
    case 'consumed':
      return state.pendingConfigReload ? { ...state, pendingConfigReload: false } : state
    case 'request-snapshot':
      return state.snapshotPending ? state : { ...state, snapshotPending: true }
    case 'event':
      // 事件取消在途快照：快照描述的是这一刻之前的状态，不能再覆盖它。
      return accept(state, action.state, false)
    case 'snapshot':
      if (!state.snapshotPending) return state
      return accept(state, action.state, false)
  }
}
