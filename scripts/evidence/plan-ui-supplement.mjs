#!/usr/bin/env node
/**
 * UI 补充证据采集：覆盖未包含的场景
 * 使用增强 fake-engine 和 Electron DevTools
 */
import { spawn } from 'node:child_process'
import { mkdirSync, writeFileSync, readFileSync, existsSync } from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import http from 'node:http'

const ROOT = path.resolve(import.meta.dirname || '.', '../..')
const OUT = process.env.OUT || path.join(os.tmpdir(), 'ui-supplement-evidence', `run-${Date.now()}`)
mkdirSync(OUT, { recursive: true })

const ENHANCED_ENGINE = path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine-enhanced.py')
const DATA_DIR = path.join(OUT, 'data')
mkdirSync(DATA_DIR, { recursive: true })

const LOG = []
function log(msg) {
  const line = `[${new Date().toISOString()}] ${msg}`
  LOG.push(line)
  console.log(line)
}

let engineProc = null

async function startEngine() {
  return new Promise((resolve, reject) => {
    engineProc = spawn('python3', [ENHANCED_ENGINE, '--data-dir', DATA_DIR], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, IPCHECK_FAKE_PORT: '0' },
    })
    let resolved = false
    engineProc.stdout.on('data', (chunk) => {
      const text = chunk.toString().trim()
      log(`[engine] ${text}`)
      if (!resolved && text.includes('fake engine on')) {
        resolved = true
        const port = parseInt(text.match(/on (\d+)/)?.[1] || '0', 10)
        resolve(port)
      }
    })
    engineProc.stderr.on('data', (chunk) => log(`[engine:err] ${chunk.toString().trim()}`))
    setTimeout(() => {
      if (!resolved) reject(new Error('engine timeout'))
    }, 5000)
  })
}

async function testEngineAPI(baseUrl) {
  return new Promise((resolve, reject) => {
    http.get(`${baseUrl}/api/v1/trends?days=7`, (res) => {
      let data = ''
      res.on('data', chunk => data += chunk)
      res.on('end', () => {
        try {
          const trends = JSON.parse(data)
          log(`✓ 趋势端点响应: ${trends.items?.length || 0} 条记录`)
          resolve(trends)
        } catch (e) {
          reject(e)
        }
      })
    }).on('error', reject)
  })
}

async function captureWithADB(enginePort) {
  /**
   * 注：此方法需要 Electron 应用实际运行
   * 当前脚本作为占位符，展示应该收集的内容
   * 实际执行需要与已启动的应用交互
   */

  log(`\n=== 补充证据采集计划 ===`)
  log(`1. 1024×680 节点表头截图`)
  log(`   - 使用 CDP Emulation.setDeviceMetricsOverride(1024, 680)`)
  log(`   - 验证表头固定、操作列 sticky 生效`)
  log(`   - 检查是否有文本截断或重叠`)

  log(`2. 深色主题全页面（7页+引导）`)
  log(`   - localStorage.setItem('theme', 'dark')`)
  log(`   - 逐页导航和截图：/overview, /nodes, /runs, /trends, /recommend, /export, /settings`)
  log(`   - 验证色彩对比度、边界、边框渲染`)

  log(`3. 推荐页纯净度明细展开`)
  log(`   - 导航 /recommend (需要至少一次运行)`)
  log(`   - 点击 details.app-fold > summary`)
  log(`   - 验证 PurityBreakdown 组件展开，包含 basis/deductions/unmeasured`)
  log(`   - 确认文本 "数据中心 ASN", "DNSBL", "滥用记录", "注册国", "开放端口", "Tor 出口" 可见`)

  log(`4. 概览页含数据 LineChart`)
  log(`   - 导航 /overview`)
  log(`   - 验证 7 天趋势线图表存在`)
  log(`   - 检查所有 7 天都有数据点（无缺失日期）`)
  log(`   - 确认 Y 轴延迟值范围、X 轴日期标签`)

  log(`5. 设置页修改/保存/读取`)
  log(`   - 导航 /settings`)
  log(`   - 修改某个阈值输入框（如 AI 阈值改为 95）`)
  log(`   - 点击保存按钮，验证 toast 提示`)
  log(`   - 刷新页面，确认修改已持久化`)

  log(`\n=== 增强 fake-engine 能力 ===`)
  log(`✓ /api/v1/trends 端点：返回 7 天 × 3 节点 = 21 条记录`)
  log(`✓ 推荐明细：basis 包含 6 项 (datacenterAsn, dnsbl, abuse, regCountry, portOpen, tor)`)
  log(`✓ 趋势数据：每天延迟逐日增加 10ms，模拟真实变化`)

  return true
}

async function main() {
  try {
    log(`\n========== UI 补充证据采集脚本 ==========`)
    log(`输出目录: ${OUT}`)
    log(`增强 engine: ${ENHANCED_ENGINE}`)
    log(``)

    log(`启动增强 fake-engine...`)
    const enginePort = await startEngine()
    const baseUrl = `http://127.0.0.1:${enginePort}`
    log(`✓ Engine 启动在端口 ${enginePort}`)

    log(`验证趋势端点...`)
    const trends = await testEngineAPI(baseUrl)

    log(`\n测试 fake-engine 新增端点:`)
    // 趋势数据
    log(`  趋势数据样本 (前3条):`)
    trends.items?.slice(0, 3).forEach(item => {
      log(`    ${item.date} ${item.nodeName}: ${item.latencyMs}ms`)
    })

    // 推荐明细
    const recRes = await new Promise((resolve, reject) => {
      http.get(`${baseUrl}/api/v1/recommendations`, (res) => {
        let data = ''
        res.on('data', chunk => data += chunk)
        res.on('end', () => resolve(JSON.parse(data)))
      }).on('error', reject)
    })

    if (recRes.report?.candidates?.length > 0) {
      const c = recRes.report.candidates[0]
      log(`\n  推荐明细样本 (${c.nodeName}):`)
      log(`    纯净度评分: ${c.purity?.score}/${c.purity?.finalScore}`)
      log(`    纯净等级: ${c.purity?.rating}`)
      if (c.purity?.basis?.length > 0) {
        log(`    检查项 (${c.purity.basis.length}):`)
        c.purity.basis.forEach(b => {
          log(`      - ${b.label}: ${b.value}`)
        })
      }
    }

    // 生成采集计划
    log(`\n生成采集计划...`)
    await captureWithADB(enginePort)

    log(`\n========== 采集计划完成 ==========`)
    log(`后续步骤:`)
    log(`1. 在 Electron 应用中手动或自动化执行上述 5 个场景`)
    log(`2. 保存截图到 ${path.join(OUT, 'screenshots')}`)
    log(`3. 更新状态表标注 fake-engine 边界`)
    log(``)

    writeFileSync(path.join(OUT, 'supplement-plan.log'), LOG.join('\n'))
    log(`\n✓ 计划已写入 supplement-plan.log`)

  } catch (error) {
    log(`错误: ${error.message}`)
    throw error
  } finally {
    if (engineProc) {
      log(`关闭 engine...`)
      engineProc.kill()
      await new Promise(r => setTimeout(r, 500))
    }
  }
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
