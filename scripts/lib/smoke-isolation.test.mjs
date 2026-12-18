import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SMOKE_DIR_PREFIX,
  electronEnvFromPlan,
  engineEnvFromPlan,
  isInsideRunRoot,
  isOwnedRunRoot,
  planStartupIsolation,
  removeRunRoot,
} from './smoke-isolation.mjs'

/**
 * task 18a9637ac9f0e82f8d67eb34：冒烟启动必须与既有用户目录、共享开发数据隔离。
 *
 * 现场事实：验收器删掉继承的 IPCHECK_* 后运行 `IPCHECK_SMOKE=1 pnpm dev`，旧 dev.mjs
 * 让引擎落在共享的 `<tmp>/ipcheck-dev-data/data`，并且不给 Electron 设 IPCHECK_USER_DATA，
 * 主进程于是写入了真实的 `~/Library/Application Support/IPCheck`。
 *
 * 这些用例只用本测试自己创建的临时根目录（带冒烟前缀、位于系统 tmp 下），
 * 不触碰真实 IPCheck 用户目录、不启动 Electron、不访问网络与订阅。
 */

const projectRoot = '/test-project/ipcheck-desktop'
let tmpRoot

beforeEach(() => {
  tmpRoot = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-isolation-test-'))
})

afterEach(() => {
  // 只删本测试自己建的根目录；用例中断言的调用方目录由各用例自行清理。
  rmSync(tmpRoot, { recursive: true, force: true })
})

function plan(env, extra = {}) {
  return planStartupIsolation(env, { root: projectRoot, tmpRoot, ...extra })
}

function makeCallerDir(name) {
  const dir = path.join(tmpRoot, name)
  mkdirSync(dir, { recursive: true })
  return dir
}

describe('普通 pnpm dev：既有契约逐字不变', () => {
  it('默认仍用 <tmp>/ipcheck-dev-data，且不创建任何临时目录、不给 Electron 设 userData', () => {
    const makeTempDir = vi.fn(() => {
      throw new Error('普通开发不应创建冒烟临时目录')
    })
    const p = plan({}, { makeTempDir })

    expect(p.smoke).toBe(false)
    expect(p.devDataRoot).toBe(path.join(tmpRoot, 'ipcheck-dev-data'))
    expect(p.engineBinDir).toBe(path.join(tmpRoot, 'ipcheck-dev-data', 'bin'))
    expect(p.engineDataDir).toBe(path.join(tmpRoot, 'ipcheck-dev-data', 'data'))
    expect(p.userDataDir).toBeUndefined()
    expect(p.runRoot).toBeUndefined()
    expect(p.createdDirs).toEqual([])
    expect(makeTempDir).not.toHaveBeenCalled()
    expect(existsSync(path.join(tmpRoot, 'ipcheck-dev-data'))).toBe(false)
  })

  it('显式 IPCHECK_DEV_DATA_DIR 原样使用，不拼子目录、不建临时目录', () => {
    const caller = makeCallerDir('dev-data')
    const p = plan({ IPCHECK_DEV_DATA_DIR: caller })

    expect(p.devDataRoot).toBe(caller)
    expect(p.engineBinDir).toBe(path.join(caller, 'bin'))
    expect(p.engineDataDir).toBe(path.join(caller, 'data'))
    expect(p.userDataDir).toBeUndefined()
    expect(p.createdDirs).toEqual([])
    expect(p.cleanup()).toEqual([])
    expect(existsSync(caller)).toBe(true)
  })

  it('显式 IPCHECK_DATA_DIR / IPCHECK_USER_DATA 原样传给引擎与 Electron，且退出不清理', () => {
    const dataDir = makeCallerDir('caller-data')
    const userData = makeCallerDir('caller-user-data')
    const p = plan({ IPCHECK_DATA_DIR: dataDir, IPCHECK_USER_DATA: userData })

    expect(p.engineDataDir).toBe(dataDir)
    expect(p.userDataDir).toBe(userData)
    expect(engineEnvFromPlan(p, {}).IPCHECK_DATA_DIR).toBe(dataDir)
    expect(electronEnvFromPlan(p, {}).IPCHECK_USER_DATA).toBe(userData)
    expect(p.cleanup()).toEqual([])
    expect(existsSync(dataDir)).toBe(true)
    expect(existsSync(userData)).toBe(true)
  })

  it('空字符串仍按既有 `??` 语义视为显式提供（锁定老行为，防止无意改契约）', () => {
    const p = plan({ IPCHECK_DEV_DATA_DIR: '' })
    expect(p.devDataRoot).toBe('')
    expect(p.engineDataDir).toBe('data')
  })

  it('普通开发没有 IPCHECK_USER_DATA 时不写入该键，Electron 继续用系统默认 userData', () => {
    const env = electronEnvFromPlan(plan({}), { IPCHECK_TOKEN: 'dev-token' })
    expect('IPCHECK_USER_DATA' in env).toBe(false)
    expect(env.IPCHECK_TOKEN).toBe('dev-token')
  })
})

describe('冒烟默认：每次独立、位于项目外，引擎与 Electron 各用各的目录', () => {
  it('两次冒烟得到不同临时根目录，均带前缀、位于 tmp 根下、不在项目内', () => {
    const first = plan({ IPCHECK_SMOKE: '1' })
    const second = plan({ IPCHECK_SMOKE: '1' })

    expect(first.smoke).toBe(true)
    expect(first.runRoot).toBeTruthy()
    expect(second.runRoot).toBeTruthy()
    expect(first.runRoot).not.toBe(second.runRoot)
    expect(path.dirname(first.runRoot)).toBe(path.resolve(tmpRoot))
    expect(path.basename(first.runRoot).startsWith(SMOKE_DIR_PREFIX)).toBe(true)
    expect(first.createdDirs).toEqual([first.runRoot])

    for (const dir of [first.runRoot, first.engineDataDir, first.userDataDir]) {
      expect(dir.startsWith(projectRoot + path.sep)).toBe(false)
    }
    // 决策层只创建临时根目录本身；引擎/userData 子目录由启动脚本按 isInsideRunRoot 预建。
    expect(existsSync(first.runRoot)).toBe(true)
    expect(isInsideRunRoot(first, first.engineDataDir)).toBe(true)
    expect(isInsideRunRoot(first, first.userDataDir)).toBe(true)
    expect(first.engineDataDir).not.toBe(second.engineDataDir)
    expect(first.userDataDir).not.toBe(second.userDataDir)
  })

  it('引擎数据目录与 Electron userData 互不相同、互不包含，也不指向共享 dev 数据', () => {
    const p = plan({ IPCHECK_SMOKE: '1' })

    expect(p.engineDataDir).not.toBe(p.userDataDir)
    expect(p.userDataDir.startsWith(p.engineDataDir + path.sep)).toBe(false)
    expect(p.engineDataDir.startsWith(p.userDataDir + path.sep)).toBe(false)
    expect(isInsideRunRoot(p, p.engineDataDir)).toBe(true)
    expect(isInsideRunRoot(p, p.userDataDir)).toBe(true)
    expect(p.engineDataDir).not.toContain(path.join('ipcheck-dev-data', 'data'))
    expect(p.userDataDir).not.toContain('Library/Application Support/IPCheck')
  })

  it('引擎子进程只拿到隔离的 IPCHECK_DATA_DIR，Electron 子进程只拿到隔离的 IPCHECK_USER_DATA', () => {
    const p = plan({ IPCHECK_SMOKE: '1' })
    const engineEnv = engineEnvFromPlan(p, { PATH: '/usr/bin' }, { IPCHECK_TOKEN: 'dev-token' })
    const electronEnv = electronEnvFromPlan(p, { PATH: '/usr/bin' }, { IPCHECK_TOKEN: 'dev-token' })

    expect(engineEnv.IPCHECK_DATA_DIR).toBe(p.engineDataDir)
    expect(engineEnv.IPCHECK_USER_DATA).toBeUndefined()
    expect(engineEnv.IPCHECK_TOKEN).toBe('dev-token')
    expect(engineEnv.PATH).toBe('/usr/bin')

    expect(electronEnv.IPCHECK_USER_DATA).toBe(p.userDataDir)
    expect(electronEnv.IPCHECK_DATA_DIR).toBeUndefined()
    expect(electronEnv.IPCHECK_TOKEN).toBe('dev-token')
  })

  it('引擎二进制缓存也落在本次临时根目录内（不写共享 bin）', () => {
    const p = plan({ IPCHECK_SMOKE: '1' })
    expect(isInsideRunRoot(p, p.engineBinDir)).toBe(true)
    expect(p.engineBinDir).toBe(path.join(p.devDataRoot, 'bin'))
  })
})

describe('显式覆盖：按既有契约使用且绝不删除调用方目录', () => {
  it('三处都显式时不建临时目录，路径原样，退出不删任何东西', () => {
    const devData = makeCallerDir('explicit-dev-data')
    const dataDir = makeCallerDir('explicit-data')
    const userData = makeCallerDir('explicit-user-data')
    mkdirSync(path.join(userData, 'Session Storage'), { recursive: true })
    const marker = path.join(userData, 'Session Storage', 'marker')

    writeMarker(marker)
    const makeTempDir = vi.fn()
    const p = plan(
      {
        IPCHECK_SMOKE: '1',
        IPCHECK_DEV_DATA_DIR: devData,
        IPCHECK_DATA_DIR: dataDir,
        IPCHECK_USER_DATA: userData,
      },
      { makeTempDir },
    )

    expect(p.runRoot).toBeUndefined()
    expect(p.createdDirs).toEqual([])
    expect(makeTempDir).not.toHaveBeenCalled()
    expect(p.engineDataDir).toBe(dataDir)
    expect(p.userDataDir).toBe(userData)
    expect(p.engineBinDir).toBe(path.join(devData, 'bin'))
    expect(p.cleanup()).toEqual([])
    expect(existsSync(devData)).toBe(true)
    expect(existsSync(dataDir)).toBe(true)
    expect(existsSync(marker)).toBe(true)
  })

  it('只显式 userData 时，引擎侧新建临时根目录，退出只删自己建的、显式 userData 原样保留', () => {
    const userData = makeCallerDir('only-user-data')
    const marker = path.join(userData, 'Preferences')
    writeMarker(marker)

    const p = plan({ IPCHECK_SMOKE: '1', IPCHECK_USER_DATA: userData })

    expect(p.userDataDir).toBe(userData)
    expect(p.runRoot).toBeTruthy()
    expect(isInsideRunRoot(p, p.engineDataDir)).toBe(true)

    const removed = p.cleanup()
    expect(removed).toEqual([p.runRoot])
    expect(existsSync(p.runRoot)).toBe(false)
    expect(existsSync(userData)).toBe(true)
    expect(existsSync(marker)).toBe(true)
  })

  it('只显式 IPCHECK_DEV_DATA_DIR 时引擎数据仍按 <dev>/data，仅 userData 走临时根目录', () => {
    const devData = makeCallerDir('only-dev-data')
    const p = plan({ IPCHECK_SMOKE: '1', IPCHECK_DEV_DATA_DIR: devData })

    expect(p.devDataRoot).toBe(devData)
    expect(p.engineDataDir).toBe(path.join(devData, 'data'))
    expect(p.runRoot).toBeTruthy()
    expect(isInsideRunRoot(p, p.userDataDir)).toBe(true)

    expect(p.cleanup()).toEqual([p.runRoot])
    expect(existsSync(devData)).toBe(true)
    expect(existsSync(p.runRoot)).toBe(false)
  })

  it('只显式 IPCHECK_DATA_DIR 时引擎数据原样，其余走临时根目录', () => {
    const dataDir = makeCallerDir('only-data')
    const p = plan({ IPCHECK_SMOKE: '1', IPCHECK_DATA_DIR: dataDir })

    expect(p.engineDataDir).toBe(dataDir)
    expect(isInsideRunRoot(p, p.userDataDir)).toBe(true)
    expect(p.cleanup()).toEqual([p.runRoot])
    expect(existsSync(dataDir)).toBe(true)
  })

  it('userData 与 IPCHECK_DATA_DIR 显式、dev-data 缺省时仍需临时根目录放引擎二进制', () => {
    const userData = makeCallerDir('ud-with-data')
    const dataDir = makeCallerDir('data-with-ud')
    const p = plan({
      IPCHECK_SMOKE: '1',
      IPCHECK_USER_DATA: userData,
      IPCHECK_DATA_DIR: dataDir,
    })

    expect(p.userDataDir).toBe(userData)
    expect(p.engineDataDir).toBe(dataDir)
    expect(p.runRoot).toBeTruthy()
    expect(isInsideRunRoot(p, p.engineBinDir)).toBe(true)
    expect(p.cleanup()).toEqual([p.runRoot])
    expect(existsSync(userData)).toBe(true)
    expect(existsSync(dataDir)).toBe(true)
  })

  it('userData 与 IPCHECK_DEV_DATA_DIR 显式、IPCHECK_DATA_DIR 缺省时沿用 <dev>/data 且不建临时目录', () => {
    const userData = makeCallerDir('ud-with-devdata')
    const devData = makeCallerDir('devdata-with-ud')
    const p = plan({
      IPCHECK_SMOKE: '1',
      IPCHECK_USER_DATA: userData,
      IPCHECK_DEV_DATA_DIR: devData,
    })

    expect(p.runRoot).toBeUndefined()
    expect(p.createdDirs).toEqual([])
    expect(p.userDataDir).toBe(userData)
    expect(p.engineDataDir).toBe(path.join(devData, 'data'))
    expect(p.cleanup()).toEqual([])
    expect(existsSync(userData)).toBe(true)
    expect(existsSync(devData)).toBe(true)
  })
})

describe('异常退出：只删本次创建、通过所有权校验的目录', () => {
  it('无前缀目录、项目根、tmp 根本身、二级子目录、外部路径都拒绝删除', () => {
    const noPrefix = makeCallerDir('plain-dir')
    const nested = path.join(tmpRoot, `${SMOKE_DIR_PREFIX}nested`, 'child')
    mkdirSync(nested, { recursive: true })

    const guarded = [noPrefix, tmpRoot, projectRoot, nested, '/tmp/not-ours-please-ignore']
    for (const dir of guarded) {
      expect(isOwnedRunRoot(dir, { tmpRoot, projectRoot })).toBe(false)
      expect(removeRunRoot(dir, { tmpRoot, projectRoot })).toBe(false)
    }

    expect(existsSync(noPrefix)).toBe(true)
    expect(existsSync(nested)).toBe(true)
    expect(existsSync(tmpRoot)).toBe(true)
  })

  it('符合前缀的本次目录才允许删除', () => {
    const owned = mkdtempSync(path.join(tmpRoot, SMOKE_DIR_PREFIX))
    expect(isOwnedRunRoot(owned, { tmpRoot, projectRoot })).toBe(true)
    expect(removeRunRoot(owned, { tmpRoot, projectRoot })).toBe(true)
    expect(existsSync(owned)).toBe(false)
  })

  it('cleanup 幂等：重复调用不抛错、第二次无删除', () => {
    const p = plan({ IPCHECK_SMOKE: '1' })
    expect(p.cleanup()).toEqual([p.runRoot])
    expect(() => p.cleanup()).not.toThrow()
    expect(p.cleanup()).toEqual([])
  })

  it('目录已被外部删除时 cleanup 不抛错', () => {
    const p = plan({ IPCHECK_SMOKE: '1' })
    rmSync(p.runRoot, { recursive: true, force: true })
    expect(() => p.cleanup()).not.toThrow()
    expect(p.cleanup()).toEqual([])
  })

  it('普通开发的 cleanup 是空操作，即使显式目录存在也不动', () => {
    const userData = makeCallerDir('dev-user-data')
    const p = plan({ IPCHECK_USER_DATA: userData })
    expect(p.cleanup()).toEqual([])
    expect(existsSync(userData)).toBe(true)
  })
})

function writeMarker(file) {
  mkdirSync(path.dirname(file), { recursive: true })
  // 只写一个空文件，用于断言调用方目录内容未被删除或改写。
  writeFileSync(file, '')
}
