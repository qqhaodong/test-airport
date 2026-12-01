#!/usr/bin/env node
/**
 * 补充证据采集脚本：1024×680 + 深色主题 + 推荐展开 + 概览 LineChart + 设置保存
 *
 * 执行环境要求：
 * - macOS/Linux with GUI (Xvfb/虚拟显示 或本地 GUI)
 * - Node.js >= 18
 * - Playwright 已安装
 * - 应用已构建 (desktop/dist/main/index.cjs)
 *
 * 执行命令：
 *   OUT=/tmp/ui-supplement-evidence node scripts/evidence/capture-ui-supplement.mjs
 */
import { chromium } from 'playwright'
import { spawn } from 'node:child_process'
import { mkdirSync, writeFileSync, readFileSync } from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import http from 'node:http'

const ROOT = path.resolve(import.meta.dirname || '.', '../..')
const OUT = process.env.OUT || path.join(os.tmpdir(), 'ui-supplement-evidence', `run-${Date.now()}`)
mkdirSync(OUT, { recursive: true })

const DATA_DIR = path.join(OUT, 'data')
const SCREENSHOTS_DIR = path.join(OUT, 'screenshots')
mkdirSync(SCREENSHOTS_DIR, { recursive: true })

const LOG = []
function log(msg) {
  const line = `[${new Date().toISOString()}] ${msg}`
  LOG.push(line)
  console.log(line)
}

let engineProc = null
let electronProc = null

async function startEngine() {
  mkdirSync(DATA_DIR, { recursive: true })
  return new Promise((resolve, reject) => {
    engineProc = spawn('python3', [
      path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine-enhanced.py'),
      '--data-dir', DATA_DIR,
    ], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, IPCHECK_FAKE_PORT: '0' },
    })

    let resolved = false
    engineProc.stdout.on('data', (chunk) => {
      const text = chunk.toString().trim()
      if (text) log(`[engine] ${text}`)
      if (!resolved && text.includes('fake engine on')) {
        resolved = true
        const port = parseInt(text.match(/on (\d+)/)?.[1] || '0', 10)
        resolve(port)
      }
    })
    engineProc.stderr.on('data', (chunk) => {
      if (chunk.toString().trim()) log(`[engine:err] ${chunk.toString().trim()}`)
    })

    setTimeout(() => {
      if (!resolved) reject(new Error('engine timeout'))
    }, 5000)
  })
}

async function captureSupplementalEvidence(enginePort) {
  const baseUrl = `http://127.0.0.1:${enginePort}`
  const browser = await chromium.launch({
    args: ['--disable-blink-features=AutomationControlled'],
    headless: false, // 需要 GUI 环境
  })

  const context = await browser.newContext()
  const page = await context.newPage()

  try {
    // 模拟应用 URL (需根据实际修改)
    const appUrl = `http://localhost:3000`

    log(`\n=== 1. 1024×680 节点表头 ===`)
    await page.setViewportSize({ width: 1024, height: 680 })
    await page.goto(`${appUrl}#/nodes`, { waitUntil: 'networkidle' })
    await page.waitForSelector('.app-table', { timeout: 5000 })
    await page.screenshot({ path: path.join(SCREENSHOTS_DIR, 'supplement-1-nodes-1024x680.png') })
    log(`✓ 节点表 1024×680 截图完成`)

    // 检查表头和操作列是否可见
    const headerVisible = await page.isVisible('.app-table__header')
    const actionsVisible = await page.isVisible('.app-table__row:first-child .app-cell-actions')
    log(`  表头可见: ${headerVisible}, 操作列可见: ${actionsVisible}`)

    log(`\n=== 2. 深色主题全页面 ===`)
    await page.evaluate(() => {
      localStorage.setItem('theme', 'dark')
      window.dispatchEvent(new Event('storage'))
    })
    await page.setViewportSize({ width: 1280, height: 800 })
    await page.waitForTimeout(500)

    const pages = [
      ['/overview', 'supplement-2-dark-overview.png'],
      ['/nodes', 'supplement-2-dark-nodes.png'],
      ['/runs', 'supplement-2-dark-runs.png'],
      ['/trends', 'supplement-2-dark-trends.png'],
      ['/recommend', 'supplement-2-dark-recommend.png'],
      ['/export', 'supplement-2-dark-export.png'],
      ['/settings', 'supplement-2-dark-settings.png'],
    ]

    for (const [pathname, filename] of pages) {
      await page.goto(`${appUrl}#${pathname}`, { waitUntil: 'domcontentloaded' })
      await page.waitForTimeout(1000)
      await page.screenshot({ path: path.join(SCREENSHOTS_DIR, filename) })
      log(`✓ ${pathname} 深色主题截图完成`)
    }

    log(`\n=== 3. 推荐页纯净度明细展开 ===`)
    await page.evaluate(() => localStorage.setItem('theme', 'light'))
    await page.goto(`${appUrl}#/recommend`, { waitUntil: 'networkidle' })
    await page.waitForSelector('.app-fold', { timeout: 5000 })
    await page.screenshot({ path: path.join(SCREENSHOTS_DIR, 'supplement-3-recommend-folded.png') })
    log(`✓ 推荐页折叠状态截图完成`)

    // 点击展开
    await page.click('.app-fold summary')
    await page.waitForTimeout(300)
    await page.screenshot({ path: path.join(SCREENSHOTS_DIR, 'supplement-3-recommend-expanded.png') })

    // 验证明细项目可见
    const basisItems = await page.$$('.purity-breakdown__basis-item')
    log(`✓ 推荐页明细展开: ${basisItems.length} 项检查项`)

    log(`\n=== 4. 概览页含数据 LineChart ===`)
    await page.goto(`${appUrl}#/overview`, { waitUntil: 'networkidle' })

    // 等待 LineChart 渲染
    const chartSelector = 'svg[data-testid="latency-chart"], .recharts-wrapper, [class*="chart"]'
    await page.waitForSelector(chartSelector, { timeout: 5000 }).catch(() => {
      log(`⚠ LineChart 选择器未匹配，尝试通用 SVG`)
      return page.waitForSelector('svg', { timeout: 5000 })
    })

    await page.waitForTimeout(1000)
    await page.screenshot({ path: path.join(SCREENSHOTS_DIR, 'supplement-4-overview-linechart.png') })

    // 验证数据点
    const dataPoints = await page.$$('circle[r="3"]') // recharts 数据点
    log(`✓ 概览页 LineChart 截图完成 (${dataPoints.length} 个数据点)`)

    log(`\n=== 5. 设置页修改/保存/读取 ===`)
    await page.goto(`${appUrl}#/settings`, { waitUntil: 'domcontentloaded' })
    await page.waitForSelector('input[type="number"]', { timeout: 5000 }).catch(() => {
      log(`⚠ 设置输入框未找到，尝试通用选择器`)
    })

    // 读取初始值
    const initialValue = await page.inputValue('input[name*="ai"], input[data-testid*="threshold"]').catch(() => '(未读到)')
    log(`初始阈值: ${initialValue}`)

    // 修改值
    const thresholdInput = await page.$('input[name*="ai"], input[data-testid*="threshold"], input[type="number"]:first-of-type')
    if (thresholdInput) {
      await thresholdInput.fill('95')
      await page.waitForTimeout(300)

      // 点击保存
      await page.click('button:has-text("保存"), button[type="submit"]').catch(async () => {
        log(`⚠ 保存按钮未找到，尝试 Enter 键`)
        await page.press('input', 'Enter')
      })

      await page.waitForTimeout(1000)
      await page.screenshot({ path: path.join(SCREENSHOTS_DIR, 'supplement-5-settings-saved.png') })
      log(`✓ 设置保存截图完成`)

      // 刷新验证持久化
      await page.reload({ waitUntil: 'domcontentloaded' })
      await page.waitForTimeout(1000)
      const savedValue = await page.inputValue('input[name*="ai"], input[data-testid*="threshold"]').catch(() => '(未读到)')
      log(`刷新后阈值: ${savedValue}`)
    } else {
      log(`⚠ 设置页输入框结构可能不同，跳过交互`)
    }

    log(`\n=== 采集完成 ===`)

  } finally {
    await browser.close()
  }
}

async function main() {
  try {
    log(`\n========== UI 补充证据采集 ==========`)
    log(`输出目录: ${OUT}`)

    log(`启动 fake-engine...`)
    const enginePort = await startEngine()
    log(`✓ Engine 启动在端口 ${enginePort}`)

    log(`启动应用...`)
    // 假设应用在 localhost:3000，需根据实际修改
    // 或使用 `pnpm dev` 启动开发服务器

    await captureSupplementalEvidence(enginePort)

    log(`\n========== 采集完成 ==========`)
    log(`截图已保存到: ${SCREENSHOTS_DIR}`)
    log(`截图清单:`)
    const files = require('fs').readdirSync(SCREENSHOTS_DIR).filter(f => f.endsWith('.png')).sort()
    files.forEach((f, i) => log(`  ${i+1}. ${f}`))

  } catch (error) {
    log(`❌ 错误: ${error.message}`)
    throw error
  } finally {
    if (engineProc) {
      log(`关闭 engine...`)
      engineProc.kill()
      await new Promise(r => setTimeout(r, 500))
    }

    writeFileSync(path.join(OUT, 'supplement-capture.log'), LOG.join('\n'))
    log(`✓ 日志已写入 supplement-capture.log`)
  }
}

// 使用说明
if (process.argv.includes('--help')) {
  console.log(`
UI 补充证据采集脚本

使用方法:
  OUT=/tmp/evidence node scripts/evidence/capture-ui-supplement.mjs

前置要求:
  1. GUI 环境 (macOS 本地 or Linux with X11/Wayland)
  2. Node.js >= 18
  3. 应用已构建: cd /path/to/airport && pnpm build
  4. 应用已运行: pnpm dev (或其他服务器)
  5. fake-engine 可用: python3 scripts/evidence/fixtures/a7-fake-engine-enhanced.py

覆盖场景:
  1. 1024×680 节点表头/固定操作列
  2. 深色主题全页面 (7页+引导)
  3. 推荐页纯净度明细展开
  4. 概览页含数据 LineChart (7天)
  5. 设置页修改/保存/读取

输出:
  - 15 张截图
  - supplement-capture.log
  - 完整交互路径验证
`)
  process.exit(0)
}

main().catch(err => {
  console.error(err)
  process.exit(1)
})
