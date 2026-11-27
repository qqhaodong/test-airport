#!/usr/bin/env node
/**
 * 把「宿主独立复测证据」与「当前产品源」的差异**如实**落成文档。
 *
 * 背景：宿主复测是在一份项目外干净副本上做的，那份副本的 82 个源文件哈希记录在
 * `docs/evidence/m0gate-host/source-sha256.json`。此后源码继续演进，因此
 * 「当前源 82/82 一致」不再成立。本脚本不试图掩盖这一点，而是：
 *   1. 逐文件重算哈希，输出匹配/差异/缺失；
 *   2. 对差异文件，用宿主副本现存文件生成 unified diff（副本仍在时）；
 *   3. 生成 `docs/evidence/m0gate-host/current-diff.md`，标注每个差异文件是否
 *      触及默认启动路径，以及宿主证据对当前源到底还能证明什么。
 *
 * 运行：node scripts/evidence/bind-host-evidence.mjs
 */
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const hostDir = path.join(root, 'docs', 'evidence', 'm0gate-host')
const sourceHashesPath = path.join(hostDir, 'source-sha256.json')
const manifestPath = path.join(hostDir, 'manifest.json')
const outPath = path.join(hostDir, 'current-diff.md')

if (!existsSync(sourceHashesPath)) {
  console.error(`[bind] 缺少 ${path.relative(root, sourceHashesPath)}`)
  process.exit(1)
}

const expected = JSON.parse(readFileSync(sourceHashesPath, 'utf8'))
const manifest = existsSync(manifestPath) ? JSON.parse(readFileSync(manifestPath, 'utf8')) : {}
const hostCopy = typeof manifest.copy === 'string' ? manifest.copy : null
const hostCopyAvailable = hostCopy ? existsSync(hostCopy) : false

/**
 * 差异文件对「默认安全启动」的影响判断。
 * 只有明确写在启动路径上的文件才算「启动相关」，其余如实标为无关。
 */
const IMPACT = {
  'desktop/src/main/index.ts': {
    startup: true,
    note: '主进程入口。差异仅为 IPCHECK_RECOVERY_EVIDENCE=1 时启用的取证钩子，不新增任何 Chromium 命令行开关，webPreferences 未改动。',
  },
  'desktop/src/main/security.ts': { startup: true, note: '会话加固与 CSP。' },
  'desktop/src/main/ipc.ts': { startup: true, note: 'IPC 注册与通道校验。' },
  'desktop/src/main/engine.ts': { startup: true, note: '引擎监督与重启。' },
  'desktop/src/preload/index.ts': { startup: true, note: '预加载桥，白名单转发。' },
  'desktop/src/shared/ipc-contract.ts': { startup: true, note: '来源判定与通道白名单。' },
  'frontend/src/api/client.ts': {
    startup: true,
    note: '渲染进程请求层。本轮新增有界超时（timer + AbortController）与取消信号，不涉及 Electron 沙盒配置。',
  },
  'frontend/src/api/engine-context.tsx': {
    startup: true,
    note: '渲染进程状态入口。本轮把 react-query 的取消信号下传给 apiRequest。',
  },
  'scripts/dev.mjs': { startup: true, note: 'dev 启动编排（是否注入 Electron 额外参数）。' },
  'package.json': { startup: true, note: '脚本入口。' },
}

function noteFor(relative) {
  const hit = IMPACT[relative]
  if (hit) return hit
  if (relative.includes('.test.')) return { startup: false, note: '测试文件，不参与运行时启动。' }
  if (relative.startsWith('docs/')) return { startup: false, note: '文档。' }
  if (relative.startsWith('scripts/evidence/') || relative === 'scripts/smoke.mjs')
    return { startup: false, note: '取证/冒烟脚本，不参与产品默认启动路径。' }
  return { startup: false, note: '与默认启动路径无关。' }
}

const rows = []
for (const [relative, expectedHash] of Object.entries(expected)) {
  const absolute = path.join(root, relative)
  if (!existsSync(absolute)) {
    rows.push({ relative, expected: expectedHash, actual: null, status: 'missing' })
    continue
  }
  const actual = createHash('sha256').update(readFileSync(absolute)).digest('hex')
  rows.push({
    relative,
    expected: expectedHash,
    actual,
    status: actual === expectedHash ? 'match' : 'mismatch',
  })
}

const matched = rows.filter((row) => row.status === 'match')
const mismatched = rows.filter((row) => row.status === 'mismatch')
const missing = rows.filter((row) => row.status === 'missing')
const startupAffected = mismatched.filter((row) => noteFor(row.relative).startup)

function diffFor(relative) {
  if (!hostCopyAvailable) return null
  const hostFile = path.join(hostCopy, relative)
  const currentFile = path.join(root, relative)
  if (!existsSync(hostFile)) return null
  try {
    return execFileSync('diff', ['-u', hostFile, currentFile], { encoding: 'utf8' })
  } catch (error) {
    // diff 用退出码 1 表示"有差异"，这是正常情况
    if (typeof error.stdout === 'string') return error.stdout
    return null
  }
}

const lines = []
lines.push('# 宿主独立复测证据 ↔ 当前产品源：差异说明')
lines.push('')
lines.push(`生成时间：${new Date().toISOString()}`)
lines.push('')
lines.push('## 结论（先说不成立的部分）')
lines.push('')
lines.push(
  `- 宿主复测快照 \`${manifest.snapshot_time ?? 'unknown'}\` 记录 ${rows.length} 个源文件哈希；**当前源与其中 ${matched.length} 个一致，${mismatched.length} 个已变化，${missing.length} 个缺失**。`,
)
lines.push(
  '- 因此 **「当前源 82/82 一致」不成立**，宿主复测的默认安全启动结论只对那份快照有效，不能自动继承到当前源。',
)
lines.push(
  `- 发生变化的文件中，有 **${startupAffected.length}** 个位于默认启动路径上（下表标 ✅）。`,
)
lines.push('- 本文件不声称当前源已通过默认安全启动复测；它只把差异、影响范围与仍需补的证据写清楚。')
lines.push('')
lines.push('## 逐文件对账')
lines.push('')
lines.push('| 文件 | 宿主快照 SHA256 | 当前 SHA256 | 状态 | 触及默认启动 | 说明 |')
lines.push('| --- | --- | --- | --- | --- | --- |')
for (const row of rows) {
  const info = noteFor(row.relative)
  const expectedShort = row.expected.slice(0, 12)
  const actualShort = row.actual ? row.actual.slice(0, 12) : '—'
  const statusText = row.status === 'match' ? '一致' : row.status === 'missing' ? '缺失' : '**已变化**'
  lines.push(
    `| \`${row.relative}\` | \`${expectedShort}…\` | \`${actualShort}…\` | ${statusText} | ${info.startup ? '✅' : '—'} | ${info.note} |`,
  )
}
lines.push('')

lines.push('## 变化文件的完整 diff')
lines.push('')
if (mismatched.length === 0) {
  lines.push('当前无差异文件。')
} else if (!hostCopyAvailable) {
  lines.push(
    `宿主干净副本已不在本机（\`${hostCopy ?? 'manifest.copy 未记录'}\`），无法生成逐行 diff；以下仅给出哈希对账。`,
  )
} else {
  lines.push(`宿主干净副本：\`${hostCopy}\`（仍存在，diff 由本脚本现场生成）。`)
  for (const row of mismatched) {
    lines.push('')
    lines.push(`### \`${row.relative}\``)
    lines.push('')
    const diff = diffFor(row.relative)
    if (!diff) {
      lines.push('（宿主副本中缺少该文件，无法生成 diff）')
      continue
    }
    lines.push('```diff')
    lines.push(diff.trimEnd())
    lines.push('```')
  }
}
lines.push('')

lines.push('## 这份证据能证明什么、不能证明什么')
lines.push('')
lines.push(
  `- **能证明**：在快照 \`${manifest.snapshot_time ?? 'unknown'}\` 那一版源码上，非受限宿主用默认参数（\`electron_extra_args: null\`）完成了启动，\`install_exit=${manifest.install_exit}\`、\`dev_exit=${manifest.dev_exit}\`，14 页明暗截图无失败项，退出后无残留进程、8787/5173 已释放。`,
)
lines.push('- **不能证明**：当前源的默认安全启动。当前源有文件已变化（见上表），必须重新复测。')
lines.push('- **不能替代**：本机（受限执行环境）无法完成默认参数启动，两次尝试均为 `env-blocked`，记录见 `docs/evidence/m0gate-startup/`。')
lines.push('')
lines.push('## 当前源默认参数启动的本机尝试（如实记录失败）')
lines.push('')
lines.push('| 运行标签 | 命令 | Electron 额外参数 | 退出码 | 判定 | 原始日志 |')
lines.push('| --- | --- | --- | --- | --- | --- |')
for (const label of ['sandboxed', 'unrestricted']) {
  const manifestPath2 = path.join(root, 'docs', 'evidence', 'm0gate-startup', label, 'manifest.json')
  if (!existsSync(manifestPath2)) continue
  const attempt = JSON.parse(readFileSync(manifestPath2, 'utf8'))
  lines.push(
    `| ${label} | \`pnpm dev\` | ${attempt.electronExtraArgs === null ? '无（未加 --no-sandbox）' : attempt.electronExtraArgs} | ${attempt.exitCode} | \`${attempt.verdict}\` | \`docs/evidence/m0gate-startup/${label}/dev.log\` |`,
  )
}
lines.push('')
lines.push(
  '两次尝试都在同一处失败：`sandbox initialization failed: Operation not permitted`（GPU 进程与 network service 无法初始化自身沙盒，页面加载 `ERR_FAILED`）。即外层执行环境不允许子进程建立 seatbelt 沙盒；**即使去掉外层沙盒隔离，结果相同**，说明限制来自宿主而非本轮命令参数。产品侧未关闭沙盒（`webPreferences.sandbox: true`，未注入 `--no-sandbox`）。',
)
lines.push('')
lines.push('## 仍需的动作')
lines.push('')
lines.push(
  `1. 在非受限宿主对**当前源**（上表 \`已变化\` 的 ${mismatched.length} 个文件哈希）重跑默认安全启动，命令与判定口径与 \`manifest.json\` 一致。`,
)
lines.push('2. 复测通过前，不得把本目录的旧快照证据当作当前源的默认安全启动证据。')
lines.push('')

writeFileSync(outPath, `${lines.join('\n')}\n`)
process.stdout.write(
  `[bind] total=${rows.length} matched=${matched.length} mismatched=${mismatched.length} missing=${missing.length} startupAffected=${startupAffected.length}\n`,
)
process.stdout.write(`[bind] 输出：${path.relative(root, outPath)}\n`)
