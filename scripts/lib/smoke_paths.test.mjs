import path from 'node:path'
import { describe, expect, it } from 'vitest'
import { resolveSmokePaths } from './smoke_paths.mjs'

const OUTSIDE_DIR = process.platform === 'win32' ? 'D:\\outside\\a7' : '/outside/a7'
const OUTSIDE_USER = process.platform === 'win32' ? 'D:\\outside\\user-data' : '/outside/user-data'

/**
 * Task 10 attempt2（Qoder revise P3）：pnpm smoke 的运行时状态与证据输出
 * 必须能被隔离到产品树之外——此前截图/JSON 固定写 docs/evidence/、userData
 * 固定写 .dev-data/，每次门禁都重写已跟踪证据并留下 57 个运行时文件。
 * resolveSmokePaths 是唯一的路径决策点：默认进 build/（产物目录），环境变量
 * 可重定向到项目外；docs/evidence 与 .dev-data 不再是 smoke 的输出目标。
 */

describe('resolveSmokePaths：默认输出进 build/，不再覆盖 docs/evidence 与 .dev-data', () => {
  it('默认：证据与 userData 都在 build/smoke-* 下', () => {
    const p = resolveSmokePaths({}, '/repo')
    expect(p.evidenceDir).toBe(path.join('/repo', 'build', 'smoke-evidence'))
    expect(p.screenshot).toBe(path.join('/repo', 'build', 'smoke-evidence', 'm0-overview.png'))
    expect(p.report).toBe(path.join('/repo', 'build', 'smoke-evidence', 'm0-overview.json'))
    expect(p.userData).toBe(path.join('/repo', 'build', 'smoke-user-data'))
    expect(p.evidenceDir).not.toContain('docs/evidence')
    expect(p.userData).not.toContain('.dev-data')
  })

  it('SMOKE_EVIDENCE_DIR 重定向证据目录（官方验收指向项目外）', () => {
    const p = resolveSmokePaths({ SMOKE_EVIDENCE_DIR: OUTSIDE_DIR }, '/repo')
    expect(p.evidenceDir).toBe(OUTSIDE_DIR)
    expect(p.screenshot).toBe(path.join(OUTSIDE_DIR, 'm0-overview.png'))
    expect(p.report).toBe(path.join(OUTSIDE_DIR, 'm0-overview.json'))
  })

  it('SMOKE_USER_DATA 重定向 userData', () => {
    const p = resolveSmokePaths({ SMOKE_USER_DATA: OUTSIDE_USER }, '/repo')
    expect(p.userData).toBe(OUTSIDE_USER)
  })

  it('不读取 IPCHECK_SMOKE_OUT/JSON：输出文件名固定由本模块决定，避免调用方再写回产品树', () => {
    const p = resolveSmokePaths(
      { IPCHECK_SMOKE_OUT: '/repo/docs/evidence/evil.png', IPCHECK_SMOKE_JSON: '/x.json' },
      '/repo',
    )
    expect(p.screenshot).toBe(path.join('/repo', 'build', 'smoke-evidence', 'm0-overview.png'))
    expect(p.report).toBe(path.join('/repo', 'build', 'smoke-evidence', 'm0-overview.json'))
  })
})
