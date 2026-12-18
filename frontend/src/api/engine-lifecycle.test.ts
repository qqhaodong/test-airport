import { describe, expect, it } from 'vitest'
import type { EngineState } from '@ipcheck/contracts'
import {
  initialLifecycleState,
  lifecycleReducer,
  type LifecycleAction,
  type LifecycleState,
} from './engine-lifecycle'

/**
 * 生命周期状态机的确定性时序矩阵。
 *
 * 这些用例锁定 M0 总闸门的核心要求：初始快照与运行期事件必须经过**同一个**
 * 状态接收入口（`accept`），而不是在快照分支上再补一个 `if`。
 * 因此每个用例都同时断言三件事：状态、版本、配置是否需要失效。
 */

const ready: EngineState = { status: 'ready', restarts: 0 }
const starting: EngineState = { status: 'starting', restarts: 0 }
const restarting: EngineState = { status: 'restarting', restarts: 1, detail: '引擎退出，1 秒后重启' }
const unavailable: EngineState = { status: 'unavailable', restarts: 1, detail: '引擎退出' }

function run(
  actions: LifecycleAction[],
  from: LifecycleState = initialLifecycleState,
): LifecycleState {
  return actions.reduce(lifecycleReducer, from)
}

describe('统一状态接收：快照路径', () => {
  it('首个有效 ready 快照必须置待失效标记（旧实现只记录 previous，配置永不刷新）', () => {
    const state = run([{ type: 'request-snapshot' }, { type: 'snapshot', state: ready }])

    expect(state.engineState).toEqual(ready)
    expect(state.version).toBe(1)
    expect(state.pendingConfigReload).toBe(true)
  })

  it('非 ready 快照同样经同一入口推进版本，但不触发配置失效', () => {
    const state = run([{ type: 'request-snapshot' }, { type: 'snapshot', state: unavailable }])

    expect(state.engineState).toEqual(unavailable)
    expect(state.version).toBe(1)
    expect(state.pendingConfigReload).toBe(false)
  })

  it('未请求过的快照直接丢弃', () => {
    const state = run([{ type: 'snapshot', state: ready }])

    expect(state).toBe(initialLifecycleState)
  })

  it('快照已被接受后，重复到达的同一份快照不得再次推进版本', () => {
    const state = run([
      { type: 'request-snapshot' },
      { type: 'snapshot', state: ready },
      { type: 'snapshot', state: starting },
    ])

    expect(state.version).toBe(1)
    expect(state.engineState).toEqual(ready)
  })
})

describe('统一状态接收：事件路径', () => {
  it('首个 ready 事件同样置待失效标记', () => {
    const state = run([{ type: 'event', state: ready }])

    expect(state.engineState).toEqual(ready)
    expect(state.version).toBe(1)
    expect(state.pendingConfigReload).toBe(true)
  })

  it('starting → ready 视为一次恢复，需要失效配置', () => {
    const state = run([{ type: 'event', state: starting }, { type: 'event', state: ready }])

    expect(state.version).toBe(2)
    expect(state.pendingConfigReload).toBe(true)
  })

  it('restarting → ready 换端口恢复，需要失效配置', () => {
    const state = run([
      { type: 'event', state: ready },
      { type: 'consumed' },
      { type: 'event', state: restarting },
      { type: 'event', state: ready },
    ])

    expect(state.version).toBe(3)
    expect(state.pendingConfigReload).toBe(true)
  })

  it('已消费后再次收到 ready（心跳/重复上报）不得重复失效，避免请求风暴', () => {
    const state = run([
      { type: 'event', state: ready },
      { type: 'consumed' },
      { type: 'event', state: ready },
    ])

    expect(state.version).toBe(2)
    expect(state.pendingConfigReload).toBe(false)
  })
})

describe('快照与事件的先后顺序', () => {
  it('事件先到、快照后到：过期快照不得覆盖新事件', () => {
    const state = run([
      { type: 'request-snapshot' },
      { type: 'event', state: unavailable },
      { type: 'snapshot', state: ready },
    ])

    expect(state.engineState).toEqual(unavailable)
    expect(state.version).toBe(1)
    expect(state.pendingConfigReload).toBe(false)
  })

  it('快照先到、事件后到：事件如实覆盖', () => {
    const state = run([
      { type: 'request-snapshot' },
      { type: 'snapshot', state: ready },
      { type: 'event', state: unavailable },
    ])

    expect(state.engineState).toEqual(unavailable)
    expect(state.version).toBe(2)
    expect(state.pendingConfigReload).toBe(true)
  })
})

describe('配置失效标记的消费', () => {
  it('消费一次即清空，且不改变状态与版本', () => {
    const accepted = run([{ type: 'event', state: ready }])
    const consumed = lifecycleReducer(accepted, { type: 'consumed' })

    expect(consumed.pendingConfigReload).toBe(false)
    expect(consumed.engineState).toEqual(accepted.engineState)
    expect(consumed.version).toBe(accepted.version)
  })

  it('消费后再进入 ready 仍会重新置标记', () => {
    const state = run([
      { type: 'event', state: ready },
      { type: 'consumed' },
      { type: 'event', state: restarting },
      { type: 'event', state: ready },
    ])

    expect(state.pendingConfigReload).toBe(true)
  })

  it('没有待失效标记时消费是空操作', () => {
    const base = run([{ type: 'event', state: starting }])
    const consumed = lifecycleReducer(base, { type: 'consumed' })

    expect(consumed.pendingConfigReload).toBe(false)
    expect(consumed.version).toBe(base.version)
    expect(consumed.engineState).toEqual(base.engineState)
  })
})

describe('两条路径的等价性', () => {
  it('同一份 ready 状态，走快照与走事件得到相同的状态与失效结论', () => {
    const viaSnapshot = run([{ type: 'request-snapshot' }, { type: 'snapshot', state: ready }])
    const viaEvent = run([{ type: 'event', state: ready }])

    expect(viaSnapshot.engineState).toEqual(viaEvent.engineState)
    expect(viaSnapshot.pendingConfigReload).toBe(viaEvent.pendingConfigReload)
    expect(viaSnapshot.version).toBe(viaEvent.version)
  })

  it('同一份 unavailable 状态，两条路径都不触发失效', () => {
    const viaSnapshot = run([{ type: 'request-snapshot' }, { type: 'snapshot', state: unavailable }])
    const viaEvent = run([{ type: 'event', state: unavailable }])

    expect(viaSnapshot.engineState).toEqual(viaEvent.engineState)
    expect(viaSnapshot.pendingConfigReload).toBe(false)
    expect(viaEvent.pendingConfigReload).toBe(false)
  })
})
