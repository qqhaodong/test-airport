// 托盘取证临时目录的**归属化清理**（托盘专项 attempt3 / rework2，监督方点名缺陷）。
//
// 缺陷：旧版脚本收尾时 `readdirSync(tmpdir())` 后按 `ipcheck-tray-` 前缀递归删除——
// 会把**其他运行**（并行取证、上次崩溃残留、乃至用户自己建的同名目录）的数据一并删掉。
//
// 新口径：只清理「本次创建 且 归属可核实」的目录，三重约束缺一不可：
//   1. 在本次运行记录的 created 清单里（mkdtempSync 的返回值，不靠模式匹配反推）；
//   2. 目录名以约定前缀开头；
//   3. 目录内有**本次进程**写入的 owner 标记（pid 匹配）——并行跑两个取证脚本时，
//      各自只删自己的，别人的原样保留。
// 任何一条不满足就保留原样，宁可泄漏也不误删。
import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'

export const TRAY_TEMP_PREFIX = 'ipcheck-tray-'
const OWNER_MARKER = '.ipcheck-tray-owner.json'

/** 在刚创建的临时目录里写 owner 标记（pid + 时间），作为归属凭证。 */
export function markTrayTempDir(dir, pid = process.pid) {
  writeFileSync(
    path.join(dir, OWNER_MARKER),
    `${JSON.stringify({ owner: 'capture-m5-tray', pid, createdAt: new Date().toISOString() })}\n`,
  )
}

/** 归属核实：前缀匹配 + owner 标记存在 + 标记里的 pid 与期望一致。 */
export function isOwnedTrayTempDir(dir, pid = process.pid) {
  if (path.basename(dir).indexOf(TRAY_TEMP_PREFIX) !== 0) return false
  try {
    const info = JSON.parse(readFileSync(path.join(dir, OWNER_MARKER), 'utf8'))
    return info.owner === 'capture-m5-tray' && info.pid === pid
  } catch {
    return false
  }
}

/**
 * 只清理 owned 清单中归属可核实的目录，返回删了什么、留了什么。
 * 不做任何全目录扫描删除：清单外的目录（含同前缀的外来目录）一律不碰。
 */
export function cleanupTrayTempDirs(ownedDirs, pid = process.pid) {
  const removed = []
  const preserved = []
  for (const dir of ownedDirs ?? []) {
    if (existsSync(dir) && isOwnedTrayTempDir(dir, pid)) {
      try {
        rmSync(dir, { recursive: true, force: true })
        removed.push(dir)
      } catch {
        // 删不掉（权限/占用）就如实保留，不影响结论
        preserved.push(dir)
      }
    } else {
      preserved.push(dir)
    }
  }
  return { removed, preserved }
}
