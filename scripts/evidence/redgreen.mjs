#!/usr/bin/env node
/**
 * 「先失败后成功」的可追溯红绿证据发生器。
 *
 * 问题：审查上下文里的 RED_HISTORY 只是脚本里的固定文本，无法证明某条测试
 * 真的在缺陷版本上失败过；新增用例更是只有绿。
 *
 * 做法：对每个历史缺陷，把**对应的缺陷代码**临时打回当前源（精确字符串替换，
 * 必须唯一命中），跑同一份测试得到真实失败输出，再原样恢复并重跑得到通过输出。
 * 全过程记录：缺陷补丁、补丁前后源码 SHA256、两次运行的结构化结果、原始日志。
 *
 * 这既证明"测试能抓住这个缺陷"（不是空转），也证明"修复不是靠改测试"。
 * 补丁只存在于一次运行的瞬间，源码在 finally 中恢复并逐文件校验哈希。
 *
 * 运行：node scripts/evidence/redgreen.mjs [--only=<id>]
 */
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const outRoot = path.join(root, 'docs', 'evidence', 'm0gate-redgreen')
const onlyArg = process.argv.find((arg) => arg.startsWith('--only='))
const only = onlyArg ? onlyArg.slice('--only='.length) : null

// 只重新生成人读报告，不再次打补丁/跑测试
if (process.argv.includes('--report-only')) {
  const summaryPath = path.join(outRoot, 'summary.json')
  if (!existsSync(summaryPath)) {
    console.error('[redgreen] 缺少 summary.json，无法仅生成报告')
    process.exit(1)
  }
  writeSummaryMarkdown(JSON.parse(readFileSync(summaryPath, 'utf8')))
  process.stdout.write('[redgreen] 已从 summary.json 重新生成 SUMMARY.md\n')
  process.exit(0)
}

/**
 * 每个 case = 一个历史缺陷 + 一段能把它打回来的最小补丁 + 一条必须变红的测试。
 * `find` 必须与源码逐字符一致且唯一命中；命中失败会直接报错，不会静默跳过。
 */
const CASES = [
  {
    id: 'LG-01',
    title: '过期快照覆盖新事件（初始快照未取消）',
    file: 'frontend/src/api/engine-lifecycle.ts',
    testFile: 'frontend/src/api/engine-lifecycle-context.test.tsx',
    expectFailedTest: '事件先到、快照后到：过期快照不得把 unavailable 拉回 ready',
    find: `    case 'snapshot':
      if (!state.snapshotPending) return state
      return accept(state, action.state, false)`,
    replace: `    case 'snapshot':
      return accept(state, action.state, false)`,
    defectNote: '快照不再检查是否在途，晚到的旧快照会把 unavailable 拉回 ready',
  },
  {
    id: 'LG-02',
    title: '首个 ready 快照不触发配置重取（空配置永久 unavailable）',
    file: 'frontend/src/api/engine-lifecycle.ts',
    testFile: 'frontend/src/api/engine-lifecycle-context.test.tsx',
    expectFailedTest: '快照到达后必须重取配置并拿到当前 meta 恢复 ready，而不是永久 unavailable',
    find: `    pendingConfigReload: state.pendingConfigReload || (next.status === 'ready' && previous !== 'ready'),`,
    replace: `    pendingConfigReload: state.pendingConfigReload,`,
    defectNote: '进入 ready 不再置待重载标记，空配置启动后永远拿不到新配置',
  },
  {
    id: 'CFG-03',
    title: '配置缓存永久有效（换端口后不恢复）',
    file: 'frontend/src/api/client.ts',
    testFile: 'frontend/src/api/engine-lifecycle-context.test.tsx',
    expectFailedTest: '断连 → 重启到新端口：使用新地址与新令牌恢复',
    find: `export function invalidateRuntimeConfig(): void {
  cachedConfig = null
  cachedConfigEpoch = configGeneration + 1
  configGeneration += 1
}`,
    replace: `export function invalidateRuntimeConfig(): void {
  void 0
}`,
    defectNote: '失效变成空操作，引擎换端口后仍用旧地址与旧令牌',
  },
  {
    id: 'META-04',
    title: 'meta 有缓存/引擎自报 ready 即视为已连接（提前 ready）',
    file: 'frontend/src/api/engine-context.tsx',
    testFile: 'frontend/src/api/engine-lifecycle-context.test.tsx',
    expectFailedTest: '快照 ready 已到但 meta 响应被挂起：状态停留在连接中，meta 与能力为空',
    find: `  const instanceConnected = liveMeta && (engineStatus === undefined || engineStatus === 'ready')`,
    replace: `  const instanceConnected = Boolean(metaQuery.data) || engineStatus === 'ready'`,
    defectNote: '只要引擎自报 ready 就显示已连接，meta 挂起时提前 ready 并暴露能力',
  },
  {
    id: 'TO-05',
    title: '请求无有界超时（挂起请求永久停留）',
    file: 'frontend/src/api/client.ts',
    testFile: 'frontend/src/api/client-timeout.test.ts',
    expectFailedTest: '5000ms 超时：4999ms 仍挂起，5000ms 才以 ApiTimeoutError 结束',
    find: `  const deadline = startDeadline(path, timeoutMs, init.signal ?? null)`,
    replace: `  const deadline = {
    signal: init.signal ?? new AbortController().signal,
    reason: () => new DOMException('请求已取消', 'AbortError'),
    aborted: () => init.signal?.aborted ?? false,
    timedOut: () => false,
    finish: () => undefined,
  }`,
    defectNote: '去掉计时器：请求只可能由调用方取消结束，产品自身没有超时边界',
  },
  {
    id: 'IPC-06',
    title: '开发态来源用前缀匹配（端口伪装被信任）',
    file: 'desktop/src/shared/ipc-contract.ts',
    testFile: 'desktop/src/shared/ipc-contract.test.ts',
    expectFailedTest: '拒绝端口前缀伪装（startsWith 漏洞）',
    find: `  return parsed.protocol === dev.protocol && parsed.host === dev.host`,
    replace: `  return url.startsWith(devServerUrl)`,
    defectNote: '回到 startsWith：http://127.0.0.1:51730 被误判为可信来源',
  },
  {
    id: 'CH-07',
    title: '运行期 IPC 通道二次校验缺失',
    file: 'desktop/src/shared/ipc-contract.ts',
    testFile: 'desktop/src/shared/ipc-contract.test.ts',
    expectFailedTest: '运行期二次校验：非白名单通道在调用前直接抛错',
    find: `export function assertAllowedInvokeChannel(channel: string): void {
  if (!isAllowedInvokeChannel(channel)) {
    throw new Error(\`拒绝非白名单 IPC 通道：\${String(channel).slice(0, 64)}\`)
  }
}`,
    replace: `export function assertAllowedInvokeChannel(channel: string): void {
  void channel
}`,
    defectNote: '二次校验退化为空函数，非白名单通道不再在调用前被拒绝',
  },
  {
    id: 'PATH-08',
    title: '只做字符串前缀校验（符号链接逃逸）',
    file: 'desktop/src/main/protocol-path.ts',
    testFile: 'desktop/src/main/protocol-path.test.ts',
    expectFailedTest: '指向 dist 外的文件符号链接被拒绝',
    find: `  if (realCandidate === realRoot) return null
  if (!realCandidate.startsWith(realRoot + path.sep)) return null
  return realCandidate`,
    replace: `  if (candidate === root) return null
  if (!candidate.startsWith(root + path.sep)) return null
  return candidate`,
    defectNote: '不解析真实路径，dist 内指向外部的符号链接被放行',
  },
  {
    id: 'CSP-09',
    title: 'CSP 默认策略退化为 self',
    file: 'desktop/src/main/security.ts',
    testFile: 'desktop/src/main/security.test.ts',
    expectFailedTest: '默认全部拒绝，只按显式指令放行',
    find: `  "default-src 'none'",`,
    replace: `  "default-src 'self'",`,
    defectNote: "default-src 从 'none' 放宽到 'self'，默认拒绝原则失守",
  },
  {
    id: 'ARCH-10',
    title: '取证脚本用 process.arch 拼引擎目录（Intel 路径错误）',
    file: 'scripts/evidence/capture-m0gate-recovery.mjs',
    testFile: 'scripts/lib/target.test.mjs',
    expectFailedTest: '恢复取证脚本通过共享映射解析引擎路径',
    find: `const engineBinary = engineArtifactPath(root, process.platform, process.arch)`,
    replace:
      "const engineBinary = path.join(root, 'build', 'engine', `${process.platform}-${process.arch}`, 'ipcheck-engine')",
    defectNote: 'Intel 上解析成 darwin-x64，而产物在 darwin-amd64',
  },
]

const selected = only ? CASES.filter((item) => item.id === only) : CASES
if (selected.length === 0) {
  console.error(`[redgreen] 没有匹配的 case：${only}`)
  process.exit(1)
}

function sha256File(absolute) {
  return createHash('sha256').update(readFileSync(absolute)).digest('hex')
}

function runVitest(testFile, jsonPath) {
  const startedAt = new Date().toISOString()
  let stdout = ''
  let exitCode = 0
  try {
    stdout = execFileSync(
      'pnpm',
      ['exec', 'vitest', 'run', testFile, '--reporter=json', `--outputFile=${jsonPath}`],
      { cwd: root, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] },
    )
  } catch (error) {
    exitCode = typeof error.status === 'number' ? error.status : 1
    stdout = `${error.stdout ?? ''}${error.stderr ?? ''}`
  }
  const result = existsSync(jsonPath) ? JSON.parse(readFileSync(jsonPath, 'utf8')) : null
  const assertions = (result?.testResults ?? []).flatMap((suite) => suite.assertionResults ?? [])
  const failed = assertions.filter((item) => item.status === 'failed').map((item) => item.title)
  const passed = assertions.filter((item) => item.status === 'passed').map((item) => item.title)
  return { startedAt, finishedAt: new Date().toISOString(), exitCode, stdout, failed, passed }
}

mkdirSync(outRoot, { recursive: true })

// 上次运行如果被强杀，先把源码恢复，避免带着缺陷源码继续跑
const pendingPath = path.join(outRoot, 'PENDING.json')
if (existsSync(pendingPath)) {
  const pending = JSON.parse(readFileSync(pendingPath, 'utf8'))
  for (const [relative, backupRelative] of Object.entries(pending.files)) {
    const backup = path.join(outRoot, backupRelative)
    if (existsSync(backup)) {
      writeFileSync(path.join(root, relative), readFileSync(backup))
      process.stdout.write(`[redgreen] 恢复上次未完成运行的文件：${relative}\n`)
    }
  }
  rmSync(pendingPath, { force: true })
}

const summary = {
  startedAt: new Date().toISOString(),
  productRoot: root,
  cases: [],
}

for (const testCase of selected) {
  const absolute = path.join(root, testCase.file)
  const original = readFileSync(absolute, 'utf8')
  const originalSha = createHash('sha256').update(original).digest('hex')
  const occurrences = original.split(testCase.find).length - 1
  if (occurrences !== 1) {
    throw new Error(
      `[${testCase.id}] 补丁锚点命中 ${occurrences} 次（必须恰好 1 次）：${testCase.file}`,
    )
  }

  const caseDir = path.join(outRoot, testCase.id)
  const backupDir = path.join(caseDir, 'backup')
  mkdirSync(backupDir, { recursive: true })
  const backupFile = path.join(backupDir, path.basename(testCase.file))
  writeFileSync(backupFile, original)

  const patched = original.replace(testCase.find, testCase.replace)
  const patchedSha = createHash('sha256').update(patched).digest('hex')

  writeFileSync(
    pendingPath,
    `${JSON.stringify(
      { caseId: testCase.id, files: { [testCase.file]: path.relative(outRoot, backupFile) } },
      null,
      2,
    )}\n`,
  )

  let red
  let green
  try {
    writeFileSync(absolute, patched)
    red = runVitest(testCase.testFile, path.join(caseDir, 'red.json'))
    writeFileSync(path.join(caseDir, 'red.log'), red.stdout)

    writeFileSync(absolute, original)
    const restoredSha = sha256File(absolute)
    if (restoredSha !== originalSha) {
      throw new Error(`[${testCase.id}] 恢复后哈希不一致：${restoredSha} != ${originalSha}`)
    }
    green = runVitest(testCase.testFile, path.join(caseDir, 'green.json'))
    writeFileSync(path.join(caseDir, 'green.log'), green.stdout)
  } finally {
    // 无论成功失败都必须还原
    writeFileSync(absolute, original)
    rmSync(pendingPath, { force: true })
  }

  const redCaught = red.exitCode !== 0 && red.failed.includes(testCase.expectFailedTest)
  const greenPassed = green.exitCode === 0 && green.failed.length === 0

  const meta = {
    id: testCase.id,
    title: testCase.title,
    defectNote: testCase.defectNote,
    file: testCase.file,
    testFile: testCase.testFile,
    expectFailedTest: testCase.expectFailedTest,
    patch: { find: testCase.find, replace: testCase.replace },
    originalSha256: originalSha,
    patchedSha256: patchedSha,
    red: {
      exitCode: red.exitCode,
      failed: red.failed,
      passedCount: red.passed.length,
      caughtExpectedTest: redCaught,
      log: `docs/evidence/m0gate-redgreen/${testCase.id}/red.log`,
    },
    green: {
      exitCode: green.exitCode,
      failed: green.failed,
      passedCount: green.passed.length,
      log: `docs/evidence/m0gate-redgreen/${testCase.id}/green.log`,
    },
    verdict: redCaught && greenPassed ? 'traceable' : 'incomplete',
  }
  writeFileSync(path.join(caseDir, 'meta.json'), `${JSON.stringify(meta, null, 2)}\n`)
  summary.cases.push(meta)
  process.stdout.write(
    `[redgreen] ${testCase.id} red=${redCaught ? 'caught' : 'NOT-CAUGHT'} green=${greenPassed ? 'pass' : 'FAIL'}（红 ${red.failed.length} 项失败 / 绿 ${green.passed.length} 项通过）\n`,
  )
}

// 全部结束再核一次：任何被补丁过的文件都必须与开始时一致
summary.finishedAt = new Date().toISOString()
summary.complete = summary.cases.every((item) => item.verdict === 'traceable')
summary.verdict = summary.complete ? 'pass' : 'incomplete'
writeFileSync(path.join(outRoot, 'summary.json'), `${JSON.stringify(summary, null, 2)}\n`)

writeSummaryMarkdown(summary)

process.stdout.write(`\n[redgreen] verdict=${summary.verdict}\n`)
if (!summary.complete) process.exitCode = 1

function writeSummaryMarkdown(data) {
  const lines = [
    '# 历史缺陷红→绿证据汇总',
    '',
    `生成时间：${data.finishedAt ?? data.startedAt}`,
    '',
    '每条缺陷都把对应的**缺陷代码**临时打回当前源，跑同一份测试得到真实失败，再原样还原重跑得到通过。',
    '补丁只存在于一次运行的瞬间；运行结束会逐文件校验哈希（`PENDING.json` 用于中途被强杀时自动恢复）。',
    '',
    `总体判定：\`${data.verdict}\`（${data.cases.length} 条）`,
    '',
    '| 缺陷 | 缺陷描述 | 文件 | 干净 SHA256 | 打回后 SHA256 | 必须变红的测试 | 红（失败数） | 绿（通过数） |',
    '| --- | --- | --- | --- | --- | --- | --- | --- |',
  ]
  for (const item of data.cases) {
    lines.push(
      `| **${item.id}** ${item.title} | ${item.defectNote} | \`${item.file}\` | \`${item.originalSha256.slice(0, 16)}…\` | \`${item.patchedSha256.slice(0, 16)}…\` | ${item.expectFailedTest} | ${item.red.failed.length} | ${item.green.passedCount} |`,
    )
  }
  lines.push('')
  lines.push('每次运行的原始输出见同目录 `<id>/red.log`、`<id>/green.log`，结构化结果见 `<id>/red.json`、`<id>/green.json`。')
  writeFileSync(path.join(outRoot, 'SUMMARY.md'), `${lines.join('\n')}\n`)
}
