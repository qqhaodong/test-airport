import { describe, expect, it } from 'vitest'
import { collectRunningEvidence, nodeLink, seedNodes, startEvidenceRun } from './tray-run-evidence'
import type { TraySnapshot } from './tray-menu'

/**
 * 「真跑任务时的托盘进度」取证逻辑（v1 审查问题 6）。
 *
 * 这里用假 fetch 打真实响应形状，断言的是三件事：导入走 paste（不触网）、
 * 起检查带的是真实 nodeIds、采样记录的是菜单上真正显示的那行字。
 */

const source = { baseUrl: 'http://127.0.0.1:53127', token: 'token-1' }

function respond(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function snapshot(completed: number, total: number): TraySnapshot {
  return {
    engine: { status: 'ready', restarts: 0 },
    runKnown: true,
    run: { id: 'run-live', total, completed },
    distribution: null,
    lastRun: null,
  }
}

describe('导入与起检查', () => {
  it('节点链接是合法 ss://（base64 里是 cipher:password），且不指向任何外网主机', () => {
    const link = nodeLink(3)
    expect(link.startsWith('ss://')).toBe(true)
    const [credentialPart, tail] = link.slice('ss://'.length).split('@')
    const decoded = Buffer.from(credentialPart ?? '', 'base64').toString('utf8')
    expect(decoded).toBe('aes-256-gcm:evidence-3')
    expect((tail ?? '').split('#')[0]).toBe('127.0.0.1:20003')
  })

  it('导入走 paste（本地内容），返回真实节点数', async () => {
    let body: { kind?: string; content?: string } = {}
    const result = await seedNodes(source, 4, async (_input, init) => {
      body = JSON.parse(String(init?.body ?? '{}'))
      return respond({ subscription: { id: 'sub-1' }, imported: 4 })
    })
    expect(body.kind).toBe('paste')
    expect(String(body.content).split('\n')).toHaveLength(4)
    expect(result).toEqual({ subscriptionId: 'sub-1', nodes: 4 })
  })

  it('导入失败时抛错，不返回一个「看起来成功」的空结果', async () => {
    await expect(
      seedNodes(source, 2, async () => respond({ error: { code: 'PARSE_FAILED' } }, 422)),
    ).rejects.toThrow(/422/)
  })

  it('起检查带真实 nodeIds 且关掉测速', async () => {
    let body: { nodeIds?: string[]; speedTest?: boolean } = {}
    const runId = await startEvidenceRun(source, ['n1', 'n2'], async (_input, init) => {
      body = JSON.parse(String(init?.body ?? '{}'))
      return respond({ id: 'run-9' }, 202)
    })
    expect(runId).toBe('run-9')
    expect(body.nodeIds).toEqual(['n1', 'n2'])
    expect(body.speedTest).toBe(false)
  })
})

describe('采样运行中的托盘状态', () => {
  it('逐帧记录菜单文案，进度前进与终态都如实落到报告里', async () => {
    const frames: TraySnapshot[] = [snapshot(0, 40), snapshot(8, 40), snapshot(27, 40), snapshot(40, 40)]
    let frameIndex = 0
    const statuses = ['running', 'running', 'running', 'done']
    let statusIndex = 0

    const report = await collectRunningEvidence(source, async () => {
      const value = frames[Math.min(frameIndex, frames.length - 1)] ?? snapshot(0, 40)
      frameIndex += 1
      return value
    }, {
      nodes: 40,
      windowMs: 5000,
      intervalMs: 0,
      wait: async () => undefined,
      fetchImpl: async (input) => {
        if (input.endsWith('/api/v1/subscriptions'))
          return respond({ subscription: { id: 'sub-1' }, imported: 40 })
        if (input.includes('/api/v1/nodes')) return respond({ items: [{ id: 'n1' }, { id: 'n2' }] })
        if (input.endsWith('/api/v1/runs')) return respond({ id: 'run-9' }, 202)
        const status = statuses[Math.min(statusIndex, statuses.length - 1)]
        statusIndex += 1
        return respond({ status })
      },
    })

    expect(report.seeded).toBe(40)
    expect(report.runId).toBe('run-9')
    expect(report.sawRunning).toBe(true)
    expect(report.sawProgress).toBe(true)
    expect(report.finalStatus).toBe('done')
    expect(report.error).toBeUndefined()
    // 记的是菜单上真正显示的那行字（菜单项 + 菜单栏标题），而不是另写一套口径。
    expect(report.samples[0]?.label).toBe('正在检查 0% · 第 0/40 个节点 ｜ 正在检查 0%')
    expect(report.samples.map((item) => item.completed)).toEqual([0, 8, 27, 40])
  })

  it('节点导入为空时如实报错，不假装跑过一次检查', async () => {
    const report = await collectRunningEvidence(source, async () => snapshot(0, 0), {
      nodes: 2,
      fetchImpl: async (input) =>
        input.endsWith('/api/v1/subscriptions')
          ? respond({ subscription: { id: 'sub-1' }, imported: 0 })
          : respond({}),
    })
    expect(report.seeded).toBe(0)
    expect(report.runId).toBe('')
    expect(report.error).toBe('导入后没有解析出任何节点')
    expect(report.samples).toHaveLength(0)
  })

  it('起检查被拒时把原因写进报告，不吞掉', async () => {
    const report = await collectRunningEvidence(source, async () => snapshot(0, 0), {
      nodes: 2,
      fetchImpl: async (input) => {
        if (input.endsWith('/api/v1/subscriptions'))
          return respond({ subscription: { id: 'sub-1' }, imported: 2 })
        if (input.includes('/api/v1/nodes')) return respond({ items: [{ id: 'n1' }] })
        return respond({ error: { code: 'CHECKS_BUSY' } }, 409)
      },
    })
    expect(report.error).toMatch(/409/)
    expect(report.runId).toBe('')
  })
})
