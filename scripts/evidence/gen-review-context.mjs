#!/usr/bin/env node
/**
 * 生成 `docs/evidence/m0gate-review-context.md`。
 *
 * 审查方只能看到「本次变化 + 我提供的材料」，看不到未变化源正文。
 * 因此本脚本把关键实现与测试的**完整正文**连同 SHA256 一起落成一份文档，
 * 并把原始 M0 验收项逐条映射到代码/测试/实际输出，避免只报「N 项通过」。
 *
 * 与上一版的区别：红→绿章节不再写固定文本，而是从
 * `docs/evidence/m0gate-redgreen/summary.json`（redgreen.mjs 现场生成）读取，
 * 每条缺陷都带「打回的缺陷代码、补丁前后源码 SHA256、变红的测试名、原始日志路径」。
 *
 * 运行：node scripts/evidence/gen-review-context.mjs
 */
import { createHash } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const outPath = path.join(root, 'docs', 'evidence', 'm0gate-review-context.md')
const redgreenPath = path.join(root, 'docs', 'evidence', 'm0gate-redgreen', 'summary.json')

const FILES = [
  'frontend/src/api/client.ts',
  'frontend/src/api/engine-lifecycle.ts',
  'frontend/src/api/engine-context.tsx',
  'frontend/src/api/client-timeout.test.ts',
  'frontend/src/api/engine-lifecycle.test.ts',
  'frontend/src/api/engine-lifecycle-context.test.tsx',
  'frontend/src/api/engine-recovery.test.tsx',
  'desktop/src/main/engine.ts',
  'desktop/src/main/recovery-evidence.ts',
  'desktop/src/main/index.ts',
  'desktop/src/main/ipc.ts',
  'desktop/src/main/protocol.ts',
  'desktop/src/main/protocol-path.ts',
  'desktop/src/main/security.ts',
  'desktop/src/main/startup-posture.test.ts',
  'desktop/src/preload/index.ts',
  'desktop/src/shared/ipc-contract.ts',
  'scripts/lib/target.mjs',
  'scripts/lib/target.test.mjs',
  'scripts/evidence/capture-m0gate-recovery.mjs',
  'scripts/evidence/capture-default-startup.mjs',
  'scripts/evidence/bind-host-evidence.mjs',
  'scripts/evidence/redgreen.mjs',
  'scripts/evidence/verify-host-evidence.mjs',
]

const LANG = (file) => {
  if (file.endsWith('.tsx')) return 'tsx'
  if (file.endsWith('.ts')) return 'ts'
  return 'js'
}

const MAPPING = `## 3. 原始 M0 验收项逐条映射（代码 / 测试 / 实际输出）

> M0 的定位是**可运行骨架与设计基座**：不包含订阅导入、真实检查流水线、评分推荐等 M1+ 能力，
> 也不声称 150 条 PRD 验收或 93 屏设计稿已完成。下列每一项都给出可复核的落点。

| # | 原始 M0 验收项 | 代码落点 | 测试/脚本 | 实际输出 |
| --- | --- | --- | --- | --- |
| 1 | macOS 一条命令启动 Electron + React + Go | \`scripts/dev.mjs\`（构建桌面壳→构建引擎→引擎→Vite→Electron 四段编排）、\`scripts/build_desktop.mjs\`、\`scripts/build_engine.mjs\`、\`desktop/src/main/index.ts\` | \`node scripts/evidence/capture-default-startup.mjs --label=<标签>\`（本机）、宿主 \`pnpm dev\`（\`manifest.json\`） | 宿主复测：\`install_exit=0\`、\`electron_extra_args=null\`、\`dev_exit=0\`、退出后无残留；**但该证据绑定的是快照 \`1793819157\`，与当前源已有 7 个文件不同（3 个在启动路径）**，见 \`docs/evidence/m0gate-host/current-diff.md\`。本机两次默认参数尝试（含去掉外层沙盒隔离）均 \`env-blocked\`，见 \`docs/evidence/m0gate-startup/\` |
| 2 | 7 页真实空态 + Stitch token | \`frontend/src/app/nav.ts\`、\`frontend/src/pages/*\`、\`scripts/gen_tokens.mjs\`（token 来自父项目 design-system.json） | \`frontend/src/app/App.test.tsx\`（14 项）；\`pnpm smoke\` 逐页采集 | \`docs/evidence/m0gate-host/default-pages/\`（宿主复测 7 页×明暗 14 图）、\`docs/evidence/m0-overview-pages/\`（本机同构 14 图）、\`m0-overview.json.pages\` 逐页 heading/active/textLength |
| 3 | \`/healthz\`、回环鉴权、握手文件 | \`engine/internal/api\`、\`engine/internal/handshake\`、\`engine/cmd/ipcheck-engine/main.go\` | \`cd engine && go test ./...\` | \`ok ipcheck/engine/internal/api\`、\`.../handshake\`、\`.../platform\`（3 包 ok） |
| 4 | Electron sidecar 生命周期（启动/崩溃/重启/退出） | \`desktop/src/main/engine.ts\`（8s 握手、1s/2s/4s 退避、10 分钟 3 次上限、SIGTERM/SIGKILL 进程组）、\`desktop/src/main/recovery-evidence.ts\` | \`pnpm evidence:m0b\`（HTTP 层）、\`pnpm evidence:recovery\`（整条产品链） | \`docs/evidence/m0gate-recovery/recovery.json\`：初始 ready(0.1.0) → SIGKILL(pid 98443) → supervisor \`restarting\`、胶囊 \`restarting\`、版本空、引擎卡 \`—\` → 新端口 61624→61730、restarts=1 → 恢复 ready(0.1.0)，\`verdict=pass\` |
| 5 | IPC / preload 边界 | \`desktop/src/shared/ipc-contract.ts\`（6 通道白名单 + \`assertAllowedInvokeChannel\` + origin 精确校验）、\`desktop/src/preload/index.ts\`、\`desktop/src/main/ipc.ts\` | \`desktop/src/shared/ipc-contract.test.ts\`（10 项） | 端口前缀 \`:51730\`、子域 \`127.0.0.1:5173.evil.com\`、\`https:\` 伪装、内嵌凭据、非回环 dev 地址全部 \`false\`；非白名单通道抛 \`/非白名单/\` |
| 6 | 退出清理（无残留进程/端口/握手） | \`desktop/src/main/engine.ts#stop\`、\`desktop/src/main/index.ts#before-quit\` | \`pnpm evidence:recovery\` 的 residue 段、\`node scripts/evidence/capture-default-startup.mjs\` | \`summary.json.residue\`：握手文件不存在、引擎进程 0、端口无监听；\`m0gate-startup/*/manifest.json\` 同样记录端口与进程残留为 0（尽管启动失败） |
| 7 | 根 lint / typecheck / test / build 全绿 | 整仓 | \`pnpm lint\`、\`pnpm typecheck\`、\`pnpm test\`、\`pnpm build\` | lint 0 错误 0 警告；typecheck 4 包无 \`error TS\`；Vitest **108 项** + Go 3 包 ok；build 通过 |
| 8 | 原 A：干净启动与 Intel 映射 | \`scripts/lib/target.mjs\`、\`desktop/src/main/target.ts\` | \`desktop/src/main/target.test.ts\`（13 项）、\`scripts/lib/target.test.mjs\`（6 项）、\`pnpm evidence:m0a\` 场景 D | \`docs/evidence/m0a-raw/08-cross-build-x64-exit.txt\`（\`IPCHECK_TARGET=darwin-x64\` exit 0）、\`08-file-x64-exit.txt\`、\`08-lipo-x64-exit.txt\`；Intel 目录名回归见 §5 \`ARCH-10\` |
| 9 | 原 B：断连可见、新端口恢复、竞态 | \`frontend/src/api/client.ts\`（有界超时 + 代际失效 + 过期响应丢弃）、\`engine-lifecycle.ts\`（统一入口）、\`engine-context.tsx\` | \`engine-recovery.test.tsx\`（12）+ \`engine-lifecycle.test.ts\`（15）+ \`engine-lifecycle-context.test.tsx\`（10）+ \`client-timeout.test.ts\`（5） | 42 项全绿；真实跨层恢复见第 4 行；红→绿逐条见 §5 |
| 10 | 原 C：IPC 安全 + 文档一致（旧审查 5 项） | \`ipc-contract.ts\`、\`protocol-path.ts\`、\`protocol.ts\`、\`security.ts\`、\`implementation-progress.md\` | \`ipc-contract.test.ts\`(10)、\`protocol-path.test.ts\`(10)、\`security.test.ts\`(5)、\`startup-posture.test.ts\`(4) | 见 \`docs/review-remediation.md\`「旧审查 5 项逐条对账」表；CSP 冒烟违规 0 |
| 11 | 范围声明：不虚称 M1 / 150 / 93 屏 | \`docs/implementation-progress.md\` §0 | 人工核对 | 文档明确 M1–M6 未开始、所有指标为空态、无模拟数据 |

## 4. 本轮审查 4 项的落点

| 审查意见 | 落点 | 可复核的测试/产物 |
| --- | --- | --- |
| 超时回归未验证真实超时，产品 meta 请求没有超时也没用取消信号 | \`client.ts\`：\`DEFAULT_REQUEST_TIMEOUT_MS\`、\`setRequestTimeoutMs\`、\`startDeadline\`（自持 \`setTimeout\`+\`AbortController\`）、\`raceWithAbort\`（fetch 与 \`response.json()\` 都与信号赛跑）；\`engine-context.tsx\`：\`queryFn: ({ signal }) => apiRequest(..., { signal })\` | \`client-timeout.test.ts\` 5 项（假计时器精确边界 4999/5000ms、响应体挂起、错误响应体挂起、调用方取消、超时后重发恢复）；\`engine-lifecycle-context.test.tsx\`「meta 请求超时失败与再恢复」改走产品真实超时（\`setRequestTimeoutMs(120)\`），并断言迟到响应体不得复活 |
| 恢复取证脚本重新引入 Intel 路径错误 | \`capture-m0gate-recovery.mjs\`、\`capture-m0b.mjs\`、\`smoke.mjs\` 全部改用 \`scripts/lib/target.mjs#engineArtifactPath\` | \`scripts/lib/target.test.mjs\` 6 项：x64→\`darwin-amd64\`、arm64、win32-ia32、\`IPCHECK_TARGET\` 两种写法同目录、以及「scripts/ 下不得硬拼 \`platform-arch\`」静态回归（该扫描额外揪出 \`smoke.mjs\` 同类问题） |
| 宿主启动证据未绑定当前提交 | \`bind-host-evidence.mjs\` 生成 \`docs/evidence/m0gate-host/current-diff.md\`（82 文件逐条对账：75 一致 / 7 变化 / 0 缺失，3 个在启动路径；含现场 unified diff）；\`capture-default-startup.mjs\` 把 9 个启动相关源文件 SHA256 与运行结果一并落盘 | \`m0gate-host/current-diff.md\`、\`m0gate-startup/{sandboxed,unrestricted}/manifest.json\`（两次均 \`env-blocked\`，未冒充成功）、\`startup-posture.test.ts\` 4 项源码级不变式（仅证「源码没关沙盒」，不替代真实运行） |
| 「每个曾发现问题均先失败后成功」证据不完整 | \`redgreen.mjs\`：把缺陷代码精确打回当前源 → 跑同一测试变红 → 还原 → 再跑变绿，逐条落盘补丁与哈希 | \`docs/evidence/m0gate-redgreen/\`：10 条缺陷各有 \`meta.json\`（补丁前后 SHA256、变红测试名、红/绿结构化结果）+ \`red.log\`/\`green.log\`，汇总见 §5 |

### 证据文件索引

| 路径 | 内容 |
| --- | --- |
| \`docs/evidence/m0gate-host/\` | Codex 在非受限宿主对同一源的默认安全启动复测原始输出（只对快照 \`1793819157\` 有效） |
| \`docs/evidence/m0gate-host/current-diff.md\` | 该快照 ↔ 当前源的逐文件哈希对账与现场 diff，明确「82/82 不成立」 |
| \`docs/evidence/m0gate-startup/\` | 本机两次默认参数启动尝试（sandboxed / unrestricted），均 \`env-blocked\`，附启动相关源哈希 |
| \`docs/evidence/m0gate-recovery/\` | 真实 Electron 托管引擎跨层重启恢复：\`recovery.json\`、\`summary.json\`、\`run.log\`、\`engine.log\`、三阶段截图 |
| \`docs/evidence/m0gate-redgreen/\` | 10 条历史缺陷的红→绿可追溯证据（补丁、哈希、结构化结果、原始日志） |
| \`docs/evidence/m0a-raw/\`、\`docs/evidence/m0b-raw/\` | 干净启动三场景与 HTTP 层引擎重启的原始日志/退出码 |
`

function buildRedGreen() {
  const rows = [
    '## 5. 历史缺陷的红→绿可追溯证据（现场生成，非文本声明）',
    '',
    '> 生成方式：`scripts/evidence/redgreen.mjs` 把每个历史缺陷的**缺陷代码**精确打回当前源，',
    '> 跑同一份测试得到真实失败，再原样还原并重跑得到通过。补丁只存在于一次运行的瞬间，',
    '> 运行结束逐文件校验哈希；`PENDING.json` 用于中途被强杀时自动恢复。',
    '',
  ]
  if (!existsSync(redgreenPath)) {
    rows.push('**未找到 `docs/evidence/m0gate-redgreen/summary.json`：本机尚未运行该取证脚本。**')
    return rows.join('\n')
  }
  const summary = JSON.parse(readFileSync(redgreenPath, 'utf8'))
  rows.push(
    `运行时间：${summary.startedAt} → ${summary.finishedAt}；总体判定：\`${summary.verdict}\`（${summary.cases.length} 条）`,
  )
  rows.push('')
  rows.push('| 缺陷 | 打回的缺陷代码 | 干净源码 SHA256 | 变红测试 | 红（失败/总） | 绿（通过） | 日志 |')
  rows.push('| --- | --- | --- | --- | --- | --- | --- |')
  for (const item of summary.cases) {
    rows.push(
      `| **${item.id}** ${item.title}<br>\`${item.file}\` | ${item.defectNote} | \`${item.originalSha256.slice(0, 16)}…\` → 补丁后 \`${item.patchedSha256.slice(0, 16)}…\` | \`${item.expectFailedTest}\` | ${item.red.failed.length} 项失败 | ${item.green.passedCount} 项通过 | \`${item.red.log}\`<br>\`${item.green.log}\` |`,
    )
  }
  rows.push('')
  rows.push('补充：attempt1 时还有一段更早的终端原始输出（当时尚未引入本机制），原文如下，仅作为历史记录，不替代上表。')
  rows.push('')
  rows.push('```')
  rows.push('$ pnpm exec vitest run frontend/src/api/engine-lifecycle.test.ts frontend/src/api/engine-lifecycle-context.test.tsx')
  rows.push(' FAIL  engine-lifecycle.test.ts > 统一状态接收：快照路径 > 首个有效 ready 快照必须置待失效标记')
  rows.push(' FAIL  engine-lifecycle.test.ts > 快照与事件的先后顺序 > 事件先到、快照后到：过期快照不得覆盖新事件')
  rows.push('         TypeError: Cannot read properties of undefined (reading \'engineState\')')
  rows.push(' FAIL  engine-lifecycle-context.test.tsx > 关键回归：空配置 + 首个有效 ready 快照 + 无后续事件')
  rows.push("         AssertionError: expected 'unavailable' to be 'ready'")
  rows.push(' FAIL  engine-lifecycle-context.test.tsx > 统一入口：快照与事件行为一致')
  rows.push('         AssertionError: expected 1 to be 2')
  rows.push(' Test Files  2 failed (2)')
  rows.push('      Tests  10 failed | 12 passed (22)')
  rows.push('```')
  rows.push('')
  rows.push(
    '说明：该段是 2026-11-05 02:43 CST 的真实终端输出（先把新回归写上、实现仍是旧版）；对应源码版本已无 git 历史可回放，因此只作为旁证，主证据是上表的可重复生成记录。',
  )
  return rows.join('\n')
}

function sha256(buffer) {
  return createHash('sha256').update(buffer).digest('hex')
}

const rows = []
const bodies = []
for (const relative of FILES) {
  const absolute = path.join(root, relative)
  if (!existsSync(absolute)) {
    rows.push(`| \`${relative}\` | — | — | 缺失 |`)
    continue
  }
  const buffer = readFileSync(absolute)
  const text = buffer.toString('utf8')
  rows.push(`| \`${relative}\` | ${sha256(buffer)} | ${text.split('\n').length} | ok |`)
  bodies.push(`### \`${relative}\`\n\n\`\`\`${LANG(relative)}\n${text.replace(/\n$/, '')}\n\`\`\`\n`)
}

const header = `# M0 总闸门 · 审查上下文（源码正文 + SHA256 + 验收映射）

> 生成时间：${new Date().toISOString()}
> 生成脚本：\`scripts/evidence/gen-review-context.mjs\`（可重复执行；重新生成会刷新时间与哈希）
> 产品 root：\`${root}\`
> 用途：审查方只能看到「本次变化 + 提供材料」，无法看到未变化源正文。本文档原样收录关键
> 实现与测试全文并给出 SHA256，配合 \`docs/evidence/\` 下的原始输出即可离线复核，不必只依赖「N 项通过」这句话。

## 1. 文件清单与 SHA256

| 文件 | SHA256 | 行数 | 状态 |
| --- | --- | --- | --- |
${rows.join('\n')}

## 2. 关键实现与测试全文

${bodies.join('\n')}
${MAPPING}
${buildRedGreen()}

## 6. 边界与不声称

- 不声称 M0 已通过：本文档与证据只描述当前实现、测试与实测输出，最终判定归审查方。
- 不声称默认安全启动已在当前源验证：本机两次尝试均 \`env-blocked\`；宿主证据只对其快照有效，需对当前源重测。
- 不声称 Intel 真机验证：仅交叉编译产物 + 路径回归。
- 不声称 M1–M6、150 条 PRD、93 屏已完成。
`

writeFileSync(outPath, header)
process.stdout.write(`[review-context] 已生成 ${path.relative(root, outPath)}\n`)
process.stdout.write(`[review-context] 收录 ${FILES.length} 个文件，${header.length} 字节\n`)
