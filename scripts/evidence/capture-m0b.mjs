#!/usr/bin/env node
/**
 * M0-B 原始集成证据：真实 Go 引擎进程「就绪 → 被杀 → 换端口/换令牌重启 → 恢复」。
 * 不使用 mock；所有 HTTP 状态、退出码、握手内容原样落盘到 docs/evidence/m0b-raw/。
 * 运行：node scripts/evidence/capture-m0b.mjs
 */
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync, openSync, closeSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { setTimeout as delay } from 'node:timers/promises'
import { engineArtifactPath } from '../lib/target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const outDir = path.join(root, 'docs/evidence/m0b-raw')
const binary = engineArtifactPath(root, process.platform, process.arch)
const dataDir = path.join(os.tmpdir(), `ipcheck-m0b-${process.pid}`)
mkdirSync(outDir, { recursive: true })
mkdirSync(dataDir, { recursive: true })

const lines = []
const log = (line) => {
  lines.push(line)
  process.stdout.write(`${line}\n`)
}

async function startEngine(port, token) {
  const out = openSync(path.join(outDir, `engine-${port}.log`), 'w')
  const child = spawn(binary, ['--dev', '--port', String(port)], {
    env: { ...process.env, IPCHECK_TOKEN: token, IPCHECK_DATA_DIR: dataDir, IPCHECK_LOG_LEVEL: 'info' },
    detached: true,
    stdio: ['ignore', out, out],
  })
  closeSync(out)
  const deadline = Date.now() + 15000
  while (Date.now() < deadline) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/healthz`, { signal: AbortSignal.timeout(500) })
      if (response.ok) return child
    } catch {
      // 还没起来
    }
    await delay(100)
  }
  throw new Error(`引擎未在端口 ${port} 就绪`)
}

async function probe(port, token) {
  try {
    const response = await fetch(`http://127.0.0.1:${port}/api/v1/meta`, {
      headers: { Authorization: `Bearer ${token}` },
      signal: AbortSignal.timeout(1500),
    })
    const body = await response.text()
    return { status: response.status, body }
  } catch (error) {
    return { status: 0, error: error instanceof Error ? error.message : String(error) }
  }
}

function handshake() {
  const file = path.join(dataDir, 'engine.json')
  if (!existsSync(file)) return null
  return JSON.parse(readFileSync(file, 'utf8'))
}

const portA = 8811
const portB = 8812
const tokenA = 'm0b-token-a'
const tokenB = 'm0b-token-b'
const records = []

log(`# M0-B 引擎重启恢复集成证据 · ${new Date().toISOString()}`)
log(`binary: ${binary}`)
log(`binary_exists: ${existsSync(binary)}`)
log(`data_dir: ${dataDir}`)

// 阶段 1：旧实例就绪
const engineA = await startEngine(portA, tokenA)
const hsA = handshake()
const metaA = await probe(portA, tokenA)
records.push({ phase: 'A-ready', port: portA, token: 'token-a', status: metaA.status, handshake: hsA })
log(`phase=A-ready port=${portA} status=${metaA.status} pid=${hsA?.pid}`)

// 阶段 2：杀掉旧实例，确认断连（不是 mock）
process.kill(-engineA.pid, 'SIGTERM')
await delay(600)
const afterKill = await probe(portA, tokenA)
const hsAfterKill = handshake()
records.push({ phase: 'B-disconnected', port: portA, status: afterKill.status, error: afterKill.error ?? null, handshake: hsAfterKill })
log(`phase=B-disconnected status=${afterKill.status} error=${afterKill.error ?? 'none'} handshake=${hsAfterKill ? 'present' : 'removed'}`)

// 阶段 3：新端口 + 新令牌重启
const engineB = await startEngine(portB, tokenB)
const hsB = handshake()
const metaB = await probe(portB, tokenB)
const oldTokenOnNew = await probe(portB, tokenA)
records.push({ phase: 'C-restarted', port: portB, token: 'token-b', status: metaB.status, old_token_status: oldTokenOnNew.status, handshake: hsB })
log(`phase=C-restarted port=${portB} status=${metaB.status} pid=${hsB?.pid} old_token_status=${oldTokenOnNew.status}`)

// 收尾
process.kill(-engineB.pid, 'SIGTERM')
await delay(600)
const finalHandshake = handshake()
log(`phase=D-cleanup handshake=${finalHandshake ? 'present' : 'removed'}`)

writeFileSync(path.join(outDir, 'integration-records.json'), `${JSON.stringify({ portA, portB, records, finalHandshake }, null, 2)}\n`)
writeFileSync(path.join(outDir, 'integration.log'), `${lines.join('\n')}\n`)
rmSync(dataDir, { recursive: true, force: true })
log('# 证据已写入 docs/evidence/m0b-raw/')
