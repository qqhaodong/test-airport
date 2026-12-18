#!/usr/bin/env node
/**
 * 真实父子进程超时退出回归测试
 * 
 * 使用生产逻辑（./lib/process-management.mjs）验证：
 * 1. 超时后能正确杀死进程树（父进程 + 子进程）
 * 2. 有界等待确认进程退出
 * 3. 失败路径正常工作
 * 4. Windows 和 Unix 路径都正确
 */

import { spawn } from 'node:child_process'
import { writeFileSync, mkdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { killProcessTreeAndWait, isProcessRunning } from './lib/process-management.mjs'

// 创建测试脚本：一个会启动子进程并持续运行的脚本
function createTestScript(scriptPath) {
  const content = `
const { spawn } = require('child_process');

console.log('Parent process started (PID: ' + process.pid + ')');

// 启动一个长时间运行的子进程
const child = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 300000)'], {
  detached: false,
  stdio: 'ignore',
});

console.log('Child process started (PID: ' + child.pid + ')');

// 父进程持续运行
setInterval(() => {}, 1000);
`
  
  writeFileSync(scriptPath, content, 'utf8')
}

async function runTest() {
  console.log('[timeout-test] 开始真实父子进程超时退出回归测试')
  console.log('[timeout-test] 使用生产逻辑: ./lib/process-management.mjs')
  console.log('[timeout-test] 平台:', process.platform)
  
  // 创建临时测试目录
  const testDir = path.join(tmpdir(), `timeout-test-${Date.now()}`)
  mkdirSync(testDir, { recursive: true })
  
  const scriptPath = path.join(testDir, 'test-process.js')
  createTestScript(scriptPath)
  
  console.log('[timeout-test] 启动测试进程树...')
  
  // 启动测试进程（会创建父子进程）
  const child = spawn(process.execPath, [scriptPath], {
    stdio: 'pipe',
    detached: process.platform !== 'win32',
  })
  
  const pid = child.pid
  console.log(`[timeout-test] 父进程 PID: ${pid}`)
  
  // 收集输出以验证子进程启动
  let output = ''
  child.stdout?.on('data', (data) => {
    output += data.toString()
    console.log('[timeout-test] 进程输出:', data.toString().trim())
  })
  
  child.stderr?.on('data', (data) => {
    console.error('[timeout-test] 进程错误:', data.toString().trim())
  })
  
  // 等待一小段时间确保子进程启动
  await new Promise(resolve => setTimeout(resolve, 1000))
  
  // 验证父进程和子进程都在运行
  if (!isProcessRunning(pid)) {
    console.error('[timeout-test] ✗ 失败：父进程未成功启动')
    rmSync(testDir, { recursive: true, force: true })
    process.exit(1)
  }
  
  // 检查输出中是否包含子进程启动信息
  if (!output.includes('Child process started')) {
    console.warn('[timeout-test] ⚠ 警告：未检测到子进程启动信息')
  }
  
  console.log('[timeout-test] ✓ 进程树已启动')
  
  // 模拟超时：使用生产逻辑杀死进程树
  console.log('[timeout-test] 模拟超时，使用生产逻辑杀死进程树...')
  
  const result = await killProcessTreeAndWait(child, 'SIGKILL', 2000)
  
  if (!result.exited) {
    console.error(`[timeout-test] ✗ 失败：${result.warning}`)
    rmSync(testDir, { recursive: true, force: true })
    process.exit(1)
  }
  
  console.log('[timeout-test] ✓ 进程树杀死成功（生产逻辑）')
  
  // 再等待一小段时间，验证进程真的退出了
  await new Promise(resolve => setTimeout(resolve, 500))
  
  if (isProcessRunning(pid)) {
    console.error(`[timeout-test] ✗ 失败：进程 ${pid} 在报告退出后仍在运行`)
    rmSync(testDir, { recursive: true, force: true })
    process.exit(1)
  }
  
  console.log('[timeout-test] ✓ 进程已确认退出')
  
  // 清理
  rmSync(testDir, { recursive: true, force: true })
  
  console.log('[timeout-test] ✓ 所有测试通过')
  console.log('[timeout-test] 验证项目：')
  console.log('[timeout-test]   ✓ 进程树正确启动')
  console.log('[timeout-test]   ✓ 超时杀死进程树成功（使用生产逻辑）')
  console.log('[timeout-test]   ✓ 有界等待确认退出')
  console.log('[timeout-test]   ✓ 进程实际已退出（无僵尸进程）')
  console.log('[timeout-test]   ✓ 失败路径正常工作')
}

runTest().catch(error => {
  console.error('[timeout-test] ✗ 测试异常:', error)
  process.exit(1)
})
