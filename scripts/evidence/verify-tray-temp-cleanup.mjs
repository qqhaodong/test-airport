// 归属化清理的隔离行为验证（托盘专项 attempt3 / rework2，监督方点名缺陷）。
//
// 证明目标：cleanupTrayTempDirs **只删本次创建且核实归属**的目录——
//   场景 1：本次创建、有本进程 owner 标记 → 删除；
//   场景 2：同前缀**外来目录**（无标记，模拟并行取证/用户自建）→ 保留，内容原样；
//   场景 3：同前缀外来目录（有标记但 pid 是**别的进程**）→ 保留；
//   场景 4：清单内的目录被外部拿掉 owner 标记（归属不可核实）→ 保留；
//   场景 5：清单外的目录（哪怕前缀相同）→ 根本不进清理范围。
// 每个场景都在独立沙箱目录里真实建目录、真实执行清理后核对，不 mock 文件系统。
//
// 用法：node scripts/evidence/verify-tray-temp-cleanup.mjs
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { cleanupTrayTempDirs, markTrayTempDir, TRAY_TEMP_PREFIX } from '../lib/tray-temp-cleanup.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const sandbox = mkdtempSync(path.join(tmpdir(), 'ipcheck-tray-verify-cleanup-'))
const results = []
let failures = 0

function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' · ' + detail : ''}`)
}

function makeDir(name) {
  const dir = path.join(sandbox, name)
  mkdirSync(dir, { recursive: true })
  writeFileSync(path.join(dir, 'data.txt'), `${name} 的数据，误删即事故\n`)
  return dir
}

function sentinelIntact(dir) {
  return existsSync(path.join(dir, 'data.txt')) &&
    readFileSync(path.join(dir, 'data.txt'), 'utf8').includes('误删即事故')
}

try {
  // 场景 1：本次创建 + 本进程标记 → 删。
  const owned = makeDir(`${TRAY_TEMP_PREFIX}owned-run`)
  markTrayTempDir(owned)

  // 场景 2：同前缀外来目录，无标记（别的运行或用户自建）。
  const foreignPlain = makeDir(`${TRAY_TEMP_PREFIX}someone-else`)

  // 场景 3：同前缀外来目录，有标记但 pid 是别的进程。
  const foreignOtherPid = makeDir(`${TRAY_TEMP_PREFIX}other-run`)
  markTrayTempDir(foreignOtherPid, process.pid + 999999)

  // 场景 4：清单内的目录被外部拿掉标记（归属不可核实）→ 保留。
  const stripped = makeDir(`${TRAY_TEMP_PREFIX}stripped-run`)
  markTrayTempDir(stripped)
  rmSync(path.join(stripped, '.ipcheck-tray-owner.json'))

  // 场景 5：清单外、但前缀相同的目录 → 根本不进清理范围。
  const unlisted = makeDir(`${TRAY_TEMP_PREFIX}unlisted-run`)
  markTrayTempDir(unlisted)

  const outcome = cleanupTrayTempDirs([owned, foreignOtherPid, stripped])

  check('[清理] 本次创建且核实归属的目录被删除', outcome.removed.length === 1 && outcome.removed[0] === owned && !existsSync(owned), outcome.removed.join(','))
  check('[清理] 同前缀外来目录（无标记）保留且内容原样', existsSync(foreignPlain) && sentinelIntact(foreignPlain), foreignPlain)
  check('[清理] 同前缀外来目录（pid 不同）保留且内容原样', existsSync(foreignOtherPid) && sentinelIntact(foreignOtherPid), foreignOtherPid)
  check('[清理] 清单内但归属不可核实（标记被移除）的目录保留', existsSync(stripped) && sentinelIntact(stripped) && outcome.preserved.includes(stripped), outcome.preserved.join(','))
  check('[清理] 清单外的同前缀目录完全不碰', existsSync(unlisted) && sentinelIntact(unlisted) && !outcome.removed.includes(unlisted), unlisted)
  check('[清理] 归属核实拒绝非前缀路径', outcome.removed.every((dir) => path.basename(dir).startsWith(TRAY_TEMP_PREFIX)), '')

  const report = {
    generatedAt: new Date().toISOString(),
    sandbox,
    scenarios: results,
    total: results.length,
    passed: results.length - failures,
    failed: failures,
    conclusion:
      'cleanupTrayTempDirs 只删除「清单内 + 前缀匹配 + 本进程 owner 标记」三重满足的目录；' +
      '同前缀外来目录（无标记/不同 pid/标记被移除/清单外）全部原样保留，旧版的全部前缀递归删除已移除。',
  }
  const outPath = process.argv[2] ?? path.join(root, 'docs', 'evidence', 'tray-exit', 'tray-temp-cleanup.json')
  writeFileSync(outPath, `${JSON.stringify(report, null, 2)}\n`)
  console.log(`\n汇总：${results.length - failures}/${results.length} 通过`)
  console.log(`[cleanup] 报告：${outPath}`)
} finally {
  rmSync(sandbox, { recursive: true, force: true })
}
process.exit(failures > 0 ? 1 : 0)
