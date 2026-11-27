import { describe, expect, it } from 'vitest'
import type { RunJob, RunNodeResult } from '@ipcheck/contracts'
import { passRateOf } from './run-stats'

/**
 * 通过率口径（C3）：实际通过检查数 / 检查总数。
 *
 * - 分母是「真正跑出结果的检查」——节点级 error（跳过）不算一次检查；
 * - 运行中/排队中不发最终百分比，只给状态词；
 * - 没有任何结果时给「—」，不写 0%（0% 会被误读成「全挂了」）。
 */

function result(nodeId: string, status: RunNodeResult['status'], error?: string): RunNodeResult {
  return {
    nodeId,
    nodeName: nodeId,
    protocol: 'ss',
    status,
    durationMs: 10,
    ...(error ? { error } : {}),
  }
}

function run(status: RunJob['status'], results: RunNodeResult[]): Pick<RunJob, 'status' | 'results'> {
  return { status, results }
}

describe('passRateOf', () => {
  it('全成功 → 100%', () => {
    const rate = passRateOf(run('done', [result('a', 'ok'), result('b', 'ok'), result('c', 'ok')]))
    expect(rate).toMatchObject({ state: 'ready', passed: 3, total: 3, pct: 100, label: '100%' })
  })

  it('全失败 → 0%（真的是 0 通过，而不是没数据）', () => {
    const rate = passRateOf(run('done', [result('a', 'blocked'), result('b', 'unknown')]))
    expect(rate).toMatchObject({ state: 'ready', passed: 0, total: 2, pct: 0, label: '0%' })
  })

  it('部分通过 → 通过数 / 检查总数', () => {
    const results = [
      result('a', 'ok'),
      result('b', 'restricted'),
      result('c', 'ok'),
      result('d', 'blocked'),
    ]
    expect(passRateOf(run('done', results))).toMatchObject({
      state: 'ready',
      passed: 2,
      total: 4,
      pct: 50,
      label: '50%',
    })
  })

  it('跳过的节点不计入分母', () => {
    const results = [result('a', 'ok'), result('b', 'blocked'), result('c', 'unknown', '内核未安装')]
    expect(passRateOf(run('done', results))).toMatchObject({
      state: 'ready',
      passed: 1,
      total: 2,
      pct: 50,
      label: '50%',
    })
  })

  it('运行中/排队中不发最终百分比', () => {
    const running = passRateOf(run('running', [result('a', 'ok'), result('b', 'blocked')]))
    expect(running.pct).toBeNull()
    expect(running.state).toBe('pending')
    expect(running.label).toBe('进行中')

    const queued = passRateOf(run('queued', []))
    expect(queued.pct).toBeNull()
    expect(queued.state).toBe('pending')
    expect(queued.label).toBe('排队中')
  })

  it('中止/失败但已有结果时按已有结果算，不冒充全部', () => {
    const canceled = passRateOf(run('canceled', [result('a', 'ok'), result('b', 'blocked')]))
    expect(canceled).toMatchObject({ state: 'ready', passed: 1, total: 2, pct: 50 })
  })

  it('没有可用结果时显示「—」', () => {
    const failed = passRateOf(run('failed', []))
    expect(failed).toMatchObject({ state: 'empty', passed: 0, total: 0, pct: null, label: '—' })
  })
})
