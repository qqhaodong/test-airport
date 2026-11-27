import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'

/**
 * 冒烟启动的数据隔离决策点（task 18a9637ac9f0e82f8d67eb34）。
 *
 * 现场问题：独立验收器会先删除继承的 IPCHECK_* 变量，再运行 `IPCHECK_SMOKE=1 pnpm dev`。
 * 旧 dev.mjs 在这种情况下把引擎数据放在共享的 `<tmp>/ipcheck-dev-data/data`，并且完全
 * 没有给 Electron 设置 IPCHECK_USER_DATA——主进程于是回落到真实的
 * `~/Library/Application Support/IPCheck`，默认启动链因此写入了既有用户目录的缓存与
 * Session Storage。
 *
 * 本模块把「启动时该用哪些目录、哪些目录是本次运行自己创建的」收敛成纯决策：
 * - 非冒烟（普通 `pnpm dev`）：逐字保留既有契约——默认 `<tmp>/ipcheck-dev-data`，
 *   `IPCHECK_DEV_DATA_DIR` / `IPCHECK_DATA_DIR` / `IPCHECK_USER_DATA` 显式时原样使用，
 *   不改路径、不建临时目录、不做任何清理。
 * - 冒烟（`IPCHECK_SMOKE=1`）：只要调用方没有显式提供对应目录，就用 mkdtemp 创建
 *   **每次唯一、位于项目外** 的临时根目录，引擎数据与 Electron userData 各自落在其下
 *   互不相同的子目录；显式提供的目录继续按既有契约使用，且永远不进入清理名单。
 * - 清理只作用于本次运行确实由 mkdtemp 创建、且仍满足「tmp 根目录下的直接子目录 +
 *   固定前缀 + 不在项目内」三重校验的目录；其他任何路径一律拒绝删除。
 */

/** 冒烟临时根目录前缀：清理守卫靠它识别「本次运行创建」的目录。 */
export const SMOKE_DIR_PREFIX = 'ipcheck-smoke-'

const DEFAULT_DEV_DATA_NAME = 'ipcheck-dev-data'

function provided(env, key) {
  const value = env?.[key]
  return typeof value === 'string' && value.trim() !== '' ? value : undefined
}

function defaultMakeTempDir(tmpBase) {
  mkdirSync(tmpBase, { recursive: true })
  return mkdtempSync(path.join(tmpBase, SMOKE_DIR_PREFIX))
}

/**
 * 判断某个目录是否允许被本次冒烟运行删除。
 * 只接受：tmp 根目录的直接子目录、名字带冒烟前缀、且不在项目树内。
 */
export function isOwnedRunRoot(dir, options = {}) {
  if (typeof dir !== 'string' || dir.trim() === '') return false
  const tmpBase = path.resolve(options.tmpRoot ?? os.tmpdir())
  const target = path.resolve(dir)
  if (target === tmpBase) return false
  if (path.dirname(target) !== tmpBase) return false
  if (!path.basename(target).startsWith(SMOKE_DIR_PREFIX)) return false
  if (options.projectRoot) {
    const project = path.resolve(options.projectRoot)
    if (target === project || target.startsWith(project + path.sep)) return false
  }
  return true
}

/** 带守卫的删除：只删本次冒烟创建、且通过所有权校验的目录；失败不抛错。 */
export function removeRunRoot(dir, options = {}) {
  if (!isOwnedRunRoot(dir, options)) return false
  // 已不存在（被外部清理或重复调用）时视为「未被本次删除」，便于幂等调用方判读。
  if (!existsSync(dir)) return false
  try {
    rmSync(dir, { recursive: true, force: true, maxRetries: 3 })
    return true
  } catch {
    return false
  }
}

/**
 * 计算本次启动使用的目录。
 *
 * @param {Record<string, string | undefined>} env 进程环境（只读）
 * @param {{ root?: string, tmpRoot?: string, makeTempDir?: (tmpBase: string) => string }} [options]
 *   root 为项目根目录（仅用于清理守卫，临时目录永远不会落在其中）；
 *   tmpRoot / makeTempDir 只为测试注入，生产使用 os.tmpdir() 与 mkdtempSync。
 * @returns {{
 *   smoke: boolean,
 *   devDataRoot: string,
 *   engineBinDir: string,
 *   engineDataDir: string,
 *   userDataDir: string | undefined,
 *   runRoot: string | undefined,
 *   createdDirs: string[],
 *   cleanup: () => string[],
 * }}
 */
export function planStartupIsolation(env = {}, options = {}) {
  const tmpBase = options.tmpRoot ?? os.tmpdir()
  const projectRoot = options.root
  const makeTempDir = options.makeTempDir ?? defaultMakeTempDir
  const smoke = env.IPCHECK_SMOKE === '1'

  if (!smoke) {
    // 普通开发：与既有实现逐字一致（含 `??` 语义：空字符串也算显式提供）。
    const devDataRoot =
      env.IPCHECK_DEV_DATA_DIR !== undefined
        ? env.IPCHECK_DEV_DATA_DIR
        : path.join(tmpBase, DEFAULT_DEV_DATA_NAME)
    return {
      smoke: false,
      devDataRoot,
      engineBinDir: path.join(devDataRoot, 'bin'),
      engineDataDir:
        env.IPCHECK_DATA_DIR !== undefined ? env.IPCHECK_DATA_DIR : path.join(devDataRoot, 'data'),
      userDataDir: env.IPCHECK_USER_DATA !== undefined ? env.IPCHECK_USER_DATA : undefined,
      runRoot: undefined,
      createdDirs: [],
      cleanup: () => [],
    }
  }

  const explicitUserData = provided(env, 'IPCHECK_USER_DATA')
  const explicitDataDir = provided(env, 'IPCHECK_DATA_DIR')
  const explicitDevData = provided(env, 'IPCHECK_DEV_DATA_DIR')

  // 只要 userData 或引擎的 dev-data 根缺省，就需要一个本次唯一的根目录；
  // IPCHECK_DATA_DIR 单独显式（dev-data 仍缺省）时，引擎二进制缓存也要有落点，同样需要。
  const needsTempRoot = !explicitUserData || !explicitDevData
  const runRoot = needsTempRoot ? makeTempDir(tmpBase) : undefined

  const devDataRoot = explicitDevData ?? path.join(runRoot, 'dev-data')
  const userDataDir = explicitUserData ?? path.join(runRoot, 'user-data')

  if (userDataDir === undefined) {
    // 理论不可达：runRoot 为空等价于 userData 与 dev-data 都显式。留作防御而非静默回落。
    throw new Error('[smoke-isolation] 冒烟启动缺少 Electron userData 决策，拒绝回落到默认用户目录')
  }

  const createdDirs = runRoot ? [runRoot] : []
  const cleanupOptions = { tmpRoot: tmpBase, projectRoot }

  return {
    smoke: true,
    devDataRoot,
    engineBinDir: path.join(devDataRoot, 'bin'),
    engineDataDir: explicitDataDir ?? path.join(devDataRoot, 'data'),
    userDataDir,
    runRoot,
    createdDirs,
    cleanup() {
      const removed = []
      for (const dir of createdDirs) {
        if (removeRunRoot(dir, cleanupOptions)) removed.push(dir)
      }
      return removed
    },
  }
}

/** 目录是否落在本次运行创建的临时根目录内（用于决定是否由启动脚本预建）。 */
export function isInsideRunRoot(plan, dir) {
  if (typeof dir !== 'string' || plan.createdDirs.length === 0) return false
  const target = path.resolve(dir)
  return plan.createdDirs.some((created) => {
    const base = path.resolve(created)
    return target === base || target.startsWith(base + path.sep)
  })
}

/** 引擎子进程环境：只决定 IPCHECK_DATA_DIR，其余按键名从 baseEnv 继承。 */
export function engineEnvFromPlan(plan, baseEnv, overrides = {}) {
  return { ...baseEnv, IPCHECK_DATA_DIR: plan.engineDataDir, ...overrides }
}

/**
 * Electron 子进程环境：显式/冒烟决定 IPCHECK_USER_DATA。
 * 普通开发且调用方未提供时不写入该键，主进程继续使用系统默认 userData（行为不变）。
 */
export function electronEnvFromPlan(plan, baseEnv, overrides = {}) {
  const next = { ...baseEnv, ...overrides }
  if (plan.userDataDir !== undefined) next.IPCHECK_USER_DATA = plan.userDataDir
  else delete next.IPCHECK_USER_DATA
  return next
}
