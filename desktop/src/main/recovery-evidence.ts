import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { BrowserWindow } from 'electron'
import type { AppConfig, EngineState } from '@ipcheck/contracts'
import type { EngineSupervisor } from './engine'

/**
 * 真实跨层恢复取证（仅由 `IPCHECK_RECOVERY_EVIDENCE=1` 启用）。
 *
 * 这里不做任何 mock：链路是 EngineSupervisor（托管模式 spawn 真实 Go 引擎）
 * → 引擎握手/健康检查 → IPC 事件广播 → 渲染进程 React → 可见 DOM。
 * 流程：初始 ready → SIGKILL 受管引擎 → 断言 UI 不再 ready 且 meta/能力清空
 * → 等自动重启到新端口 → 断言 UI 恢复 ready 且 meta 重新加载 → 正常退出。
 *
 * 输出：`<outDir>/recovery.json` + 各阶段截图 + `engine.log` 由 supervisor 自己写。
 * 断言失败只写进 `failures`，不修改产品行为，也不伪造通过。
 */

interface RenderProbe {
  pillStatus: string
  pillLabel: string
  pillVersion: string
  pillDetail: string
  engineCardStatus: string
  engineCardVersion: string
  bannerTitles: string[]
}

interface PhaseSample {
  phase: string
  at: string
  supervisor: EngineState
  apiBase: string
  tokenFingerprint: string
  render: RenderProbe
  screenshot?: string
}

interface TimelineEntry {
  at: string
  source: 'supervisor' | 'renderer'
  status: string
  apiBase?: string
}

const PROBE_SCRIPT = `(() => {
  const pill = document.querySelector('.ui-engine-pill')
  const match = pill ? /ui-engine-pill--([a-z]+)/.exec(pill.className) : null
  const card = document.querySelector('.app-engine-card')
  return {
    pillStatus: match ? match[1] : '',
    pillLabel: pill?.querySelector('.ui-engine-pill__label')?.textContent ?? '',
    pillVersion: pill?.querySelector('.ui-engine-pill__version')?.textContent ?? '',
    pillDetail: pill?.getAttribute('title') ?? '',
    engineCardStatus: card?.getAttribute('data-status') ?? '',
    engineCardVersion: card?.querySelector('.app-engine-card__version')?.textContent ?? '',
    bannerTitles: Array.from(document.querySelectorAll('.ui-banner__title')).map((el) => el.textContent ?? ''),
  }
})()`

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

function fingerprint(token: string): string {
  return createHash('sha256').update(token).digest('hex').slice(0, 12)
}

function portOf(apiBase: string): number | null {
  try {
    const port = new URL(apiBase).port
    return port ? Number(port) : null
  } catch {
    return null
  }
}

async function probe(window: BrowserWindow): Promise<RenderProbe> {
  return (await window.webContents.executeJavaScript(PROBE_SCRIPT)) as RenderProbe
}

async function waitFor(
  check: () => Promise<boolean> | boolean,
  timeoutMs: number,
  intervalMs = 100,
): Promise<{ ok: boolean; waitedMs: number }> {
  const started = Date.now()
  while (Date.now() - started < timeoutMs) {
    if (await check()) return { ok: true, waitedMs: Date.now() - started }
    await sleep(intervalMs)
  }
  return { ok: false, waitedMs: Date.now() - started }
}

export interface RecoveryEvidenceOptions {
  window: BrowserWindow
  supervisor: EngineSupervisor
  dataDir: string
  outDir: string
  electronArgs: string[]
}

export async function runRecoveryEvidence(options: RecoveryEvidenceOptions): Promise<void> {
  const { window, supervisor, dataDir, outDir, electronArgs } = options
  mkdirSync(outDir, { recursive: true })

  const timeline: TimelineEntry[] = []
  const phases: PhaseSample[] = []
  const failures: string[] = []
  const startedAt = new Date().toISOString()

  const recordSupervisor = (state: EngineState) => {
    timeline.push({
      at: new Date().toISOString(),
      source: 'supervisor',
      status: state.status,
      apiBase: supervisor.getConfig().apiBase,
    })
  }
  supervisor.on('state', recordSupervisor)

  let lastRendererStatus = ''
  let sampling = true
  const sampler = (async () => {
    while (sampling) {
      try {
        const sample = await probe(window)
        if (sample.pillStatus && sample.pillStatus !== lastRendererStatus) {
          lastRendererStatus = sample.pillStatus
          timeline.push({
            at: new Date().toISOString(),
            source: 'renderer',
            status: sample.pillStatus,
            apiBase: supervisor.getConfig().apiBase,
          })
        }
      } catch {
        // 页面正在切换时忽略采样失败，不伪造数据
      }
      await sleep(100)
    }
  })()

  const capture = async (phase: string): Promise<PhaseSample> => {
    const render = await probe(window)
    const config: AppConfig = supervisor.getConfig()
    const image = await window.webContents.capturePage()
    const screenshot = path.join(outDir, `${phase}.png`)
    writeFileSync(screenshot, image.toPNG())
    const sample: PhaseSample = {
      phase,
      at: new Date().toISOString(),
      supervisor: supervisor.getState(),
      apiBase: config.apiBase,
      tokenFingerprint: fingerprint(config.token),
      render,
      screenshot,
    }
    phases.push(sample)
    return sample
  }

  try {
    // ---- 阶段 1：初始 ready（真实引擎 + 真实 meta） ----
    const initialReady = await waitFor(
      () => supervisor.getState().status === 'ready' && portOf(supervisor.getConfig().apiBase) !== null,
      30000,
    )
    if (!initialReady.ok) failures.push('初始引擎未在 30 秒内就绪')
    const initialRender = await waitFor(async () => {
      const sample = await probe(window)
      return sample.pillStatus === 'ready' && sample.pillVersion !== ''
    }, 20000)
    if (!initialRender.ok) failures.push('初始界面未在 20 秒内显示 ready 且带版本号（meta 未加载）')
    const initial = await capture('01-initial-ready')
    const initialPort = portOf(initial.apiBase)

    if (initial.render.pillStatus !== 'ready') {
      failures.push(`初始渲染状态应为 ready，实际 ${initial.render.pillStatus || '(空)'}`)
    }
    if (!initial.render.pillVersion) failures.push('初始渲染未显示引擎版本（meta 未就绪）')
    if (initialPort === null) failures.push('初始 apiBase 解析不到端口')

    // ---- 阶段 2：杀掉受管引擎进程（真实 SIGKILL） ----
    const handshakePath = path.join(dataDir, 'engine.json')
    let crashedPid: number | null = null
    let handshakePort: number | null = null
    try {
      const info = JSON.parse(readFileSync(handshakePath, 'utf8')) as { pid?: number; port?: number }
      crashedPid = typeof info.pid === 'number' ? info.pid : null
      handshakePort = typeof info.port === 'number' ? info.port : null
    } catch (error) {
      failures.push(`读取握手文件失败：${error instanceof Error ? error.message : String(error)}`)
    }
    if (crashedPid === null) failures.push('握手文件里没有引擎 pid，无法执行真实崩溃')
    if (crashedPid !== null) {
      try {
        process.kill(crashedPid, 'SIGKILL')
      } catch (error) {
        failures.push(`kill 引擎进程失败：${error instanceof Error ? error.message : String(error)}`)
      }
    }
    const crashAt = new Date().toISOString()

    // ---- 阶段 3：断连瞬间 —— UI 不得显示 ready，meta 必须清空 ----
    const disconnected = await waitFor(async () => {
      const sample = await probe(window)
      return sample.pillStatus !== '' && sample.pillStatus !== 'ready'
    }, 15000)
    if (!disconnected.ok) failures.push('引擎被强杀后 15 秒内界面仍未脱离 ready')
    const down = await capture('02-engine-killed')

    if (down.render.pillStatus === 'ready') failures.push('断连阶段界面仍显示 ready')
    if (down.render.pillVersion !== '') {
      failures.push(`断连阶段仍显示引擎版本 ${down.render.pillVersion}（meta 未清空）`)
    }
    if (down.render.engineCardVersion !== '—') {
      failures.push(`断连阶段引擎卡版本应为「—」，实际 ${down.render.engineCardVersion}`)
    }
    if (down.supervisor.status === 'ready') failures.push('断连阶段 supervisor 仍报 ready')

    // ---- 阶段 4：自动重启到新端口并恢复 ----
    const recovered = await waitFor(() => {
      const config = supervisor.getConfig()
      const port = portOf(config.apiBase)
      return supervisor.getState().status === 'ready' && port !== null && port !== initialPort
    }, 40000)
    if (!recovered.ok) failures.push('引擎未在 40 秒内自动重启到新端口')
    const recoveryRender = await waitFor(async () => {
      const sample = await probe(window)
      return sample.pillStatus === 'ready' && sample.pillVersion !== ''
    }, 20000)
    if (!recoveryRender.ok) failures.push('重启后界面未在 20 秒内恢复 ready 与版本号')
    const up = await capture('03-recovered')

    const newPort = portOf(up.apiBase)
    if (up.supervisor.status !== 'ready') failures.push(`恢复阶段 supervisor 状态为 ${up.supervisor.status}`)
    if (newPort === null) failures.push('恢复后 apiBase 解析不到端口')
    if (newPort !== null && newPort === initialPort) failures.push(`恢复后端口未变化（仍是 ${newPort}）`)
    if (up.supervisor.restarts < 1) failures.push('恢复后 restarts 计数未增加')
    if (up.render.pillStatus !== 'ready') failures.push('恢复后界面未显示 ready')
    if (!up.render.pillVersion) failures.push('恢复后界面未重新显示引擎版本（meta 未恢复）')

    // ---- 汇总 ----
    const report = {
      startedAt,
      finishedAt: new Date().toISOString(),
      mode: 'managed-electron-supervisor',
      electronArgs,
      hostSandboxNote:
        electronArgs.includes('--no-sandbox')
          ? '当前宿主禁止 Chromium 建沙盒，本次真实运行显式传入 --no-sandbox；产品 webPreferences.sandbox 仍为 true，默认安全启动由宿主独立复测证据覆盖。'
          : '未传 --no-sandbox（默认安全启动）。',
      chain: [
        'EngineSupervisor(托管) spawn 真实 Go 引擎',
        '引擎握手文件 + /healthz',
        'supervisor 状态事件 → IPC app:engine-state → preload 监听',
        'EngineProvider 状态机 → 配置失效 → 重新拉取 /api/v1/meta',
        'React 渲染 .ui-engine-pill / .app-engine-card',
      ],
      crash: {
        at: crashAt,
        pid: crashedPid,
        handshakePort,
        signal: 'SIGKILL',
        initialPort,
        newPort,
        portChanged: initialPort !== null && newPort !== null && initialPort !== newPort,
        tokenFingerprintBefore: initial.tokenFingerprint,
        tokenFingerprintAfter: up.tokenFingerprint,
        tokenChanged: initial.tokenFingerprint !== up.tokenFingerprint,
        restarts: up.supervisor.restarts,
      },
      phases,
      timeline,
      failures,
      verdict: failures.length === 0 ? 'pass' : 'fail',
    }
    writeFileSync(path.join(outDir, 'recovery.json'), `${JSON.stringify(report, null, 2)}\n`)
    process.stdout.write(`[recovery] 阶段截图 ${phases.length} 张，时间线 ${timeline.length} 条\n`)
    process.stdout.write(`[recovery] 端口 ${initialPort} → ${newPort}，restarts=${up.supervisor.restarts}\n`)
    process.stdout.write(`[recovery] verdict=${report.verdict}\n`)
    if (failures.length > 0) {
      process.stdout.write(`[recovery] 失败项：\n- ${failures.join('\n- ')}\n`)
      process.exitCode = 1
    }
  } catch (error) {
    writeFileSync(
      path.join(outDir, 'recovery.json'),
      `${JSON.stringify({ startedAt, failures: [...failures, String(error)], verdict: 'error' }, null, 2)}\n`,
    )
    console.error('[recovery] 取证异常', error)
    process.exitCode = 1
  } finally {
    sampling = false
    await sampler
    supervisor.off('state', recordSupervisor)
  }
}
