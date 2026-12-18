import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * task 18a9637ac9f0e82f8d67eb34：入口脚本的接线契约。
 *
 * 真实启动链会拉起 Electron/Go/Vite，本轮不得执行；这里对 scripts/dev.mjs 做源码级
 * 接线核对，锁定三件事：
 *   1. 目录决策只来自 scripts/lib/smoke-isolation.mjs，dev.mjs 不得再自行兜底共享默认；
 *   2. 引擎与 Electron 子进程分别通过 engineEnvFromPlan / electronEnvFromPlan 取目录；
 *   3. 退出路径只在子进程全部停止后调用 startup.cleanup()，不会先删目录再收进程。
 * 目录语义本身（隔离/唯一/显式覆盖/异常退出）由 smoke-isolation.test.mjs 行为验证。
 */

const scriptsDir = path.dirname(fileURLToPath(import.meta.url))
const devSource = readFileSync(path.join(scriptsDir, 'dev.mjs'), 'utf8')
const viteLauncherSource = readFileSync(path.join(scriptsDir, 'dev-vite.mjs'), 'utf8')
const isolationSource = readFileSync(path.join(scriptsDir, 'lib', 'smoke-isolation.mjs'), 'utf8')

describe('scripts/dev.mjs 接线契约', () => {
  it('目录决策从 smoke-isolation 导入，入口不再自带共享默认目录', () => {
    expect(devSource).toMatch(/from '\.\/lib\/smoke-isolation\.mjs'/)
    expect(devSource).toMatch(/planStartupIsolation\(\s*process\.env/)
    // 共享默认目录只能作为字面量出现在决策模块里；dev.mjs 里连注释以外的引用都不该有。
    expect(devSource).not.toContain("'ipcheck-dev-data'")
    expect(devSource).not.toMatch(/path\.join\(\s*os\.tmpdir\(\)/)
    // 默认值搬进决策模块而不是消失：普通开发仍需落到 <tmp>/ipcheck-dev-data。
    expect(isolationSource).toContain("'ipcheck-dev-data'")
  })

  it('引擎与 Electron 分别通过决策模块派生环境', () => {
    expect(devSource).toMatch(/engineEnvFromPlan\(\s*startup,\s*process\.env/)
    expect(devSource).toMatch(/electronEnvFromPlan\(\s*startup,\s*process\.env/)
    expect(devSource).toMatch(/IPCHECK_TOKEN:\s*token/)
  })

  it('临时 userData 只在本次运行自有目录内预建，不碰调用方目录', () => {
    expect(devSource).toMatch(/isInsideRunRoot\(\s*startup,\s*startup\.userDataDir\s*\)/)
  })

  it('退出时先停全部子进程，再清理本次临时目录', () => {
    const killIndex = devSource.indexOf("terminate(child, 'SIGKILL')")
    const cleanupIndex = devSource.indexOf('startup.cleanup()')
    expect(killIndex).toBeGreaterThan(-1)
    expect(cleanupIndex).toBeGreaterThan(-1)
    expect(cleanupIndex).toBeGreaterThan(killIndex)
  })

  it('参数校验（非法端口直接退出）发生在创建冒烟临时目录之前，不留无人认领的目录', () => {
    const validateIndex = devSource.indexOf('IPCHECK_DEV_PORT 不合法')
    const planIndex = devSource.indexOf('planStartupIsolation(process.env')
    expect(validateIndex).toBeGreaterThan(-1)
    expect(planIndex).toBeGreaterThan(-1)
    expect(planIndex).toBeGreaterThan(validateIndex)
  })

  it('不引入 --no-sandbox，也不改动 Electron 沙箱参数顺序', () => {
    expect(devSource).not.toContain('--no-sandbox')
    expect(devSource).not.toContain('sandbox: false')
  })

  it('直接用 Node 启动 Vite 和 Electron，避免 pnpm PATH 解析项目路径', () => {
    expect(devSource).toContain("path.join(root, 'scripts', 'dev-vite.mjs')")
    expect(devSource).toContain("path.join(root, 'desktop', 'node_modules', 'electron', 'cli.js')")
    expect(devSource).not.toContain("start('frontend', 'pnpm'")
    expect(devSource).not.toContain("start('desktop', 'pnpm'")
    expect(viteLauncherSource).toMatch(/fs:\s*\{\s*strict:\s*false/s)
  })
})
