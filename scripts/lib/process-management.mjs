/**
 * 共享的进程管理工具
 * 提供跨平台的进程树杀死和等待退出逻辑
 */

import { execSync } from 'node:child_process'

/**
 * 停止子进程（跨平台进程树杀死）
 * @param {ChildProcess} child - 子进程
 * @param {string} signal - 信号（默认 'SIGTERM'）
 */
export function stopChild(child, signal = 'SIGTERM') {
  if (child.exitCode !== null) return
  
  try {
    if (process.platform === 'win32') {
      // Windows: 使用 taskkill 杀掉进程树
      try {
        const flags = signal === 'SIGKILL' ? '/F' : ''
        execSync(`taskkill ${flags} /T /PID ${child.pid}`, { stdio: 'ignore' })
      } catch {
        // taskkill 失败时回退到 kill
        child.kill(signal)
      }
    } else if (typeof child.pid === 'number') {
      // macOS/Linux: 杀掉进程组
      process.kill(-child.pid, signal)
    } else {
      child.kill(signal)
    }
  } catch {
    // 进程可能已退出
  }
}

/**
 * 有界等待子进程退出
 * @param {ChildProcess} child - 子进程
 * @param {number} timeoutMs - 等待超时（毫秒）
 * @returns {Promise<boolean>} - true 表示进程已退出，false 表示超时
 */
export function waitForProcessExit(child, timeoutMs) {
  return new Promise((resolve) => {
    const checkInterval = 100 // 每 100ms 检查一次

    // 如果进程已经退出，立即返回
    if (child.exitCode !== null || child.signalCode !== null) {
      resolve(true)
      return
    }

    // 监听 exit 事件
    const onExit = () => {
      clearInterval(interval)
      clearTimeout(timeout)
      resolve(true)
    }
    child.once('exit', onExit)

    // 定期检查进程状态
    const interval = setInterval(() => {
      if (child.exitCode !== null || child.signalCode !== null) {
        clearInterval(interval)
        clearTimeout(timeout)
        child.removeListener('exit', onExit)
        resolve(true)
      }
    }, checkInterval)

    // 超时处理
    const timeout = setTimeout(() => {
      clearInterval(interval)
      child.removeListener('exit', onExit)
      resolve(false)
    }, timeoutMs)
  })
}

/**
 * 检查进程是否还在运行（跨平台）
 * @param {number} pid - 进程 ID
 * @returns {boolean} - true 表示进程还在运行
 */
export function isProcessRunning(pid) {
  try {
    if (process.platform === 'win32') {
      // Windows: 使用 tasklist 检查
      const output = execSync(`tasklist /FI "PID eq ${pid}" /NH`, { 
        encoding: 'utf8',
        stdio: 'pipe'
      })
      return output.includes(pid.toString())
    } else {
      // Unix: 使用 kill -0 检查（不实际发送信号，只检查进程是否存在）
      process.kill(pid, 0)
      return true
    }
  } catch {
    // 进程不存在或无权限
    return false
  }
}

/**
 * 杀死进程树并等待退出
 * @param {ChildProcess} child - 子进程
 * @param {string} signal - 信号（默认 'SIGKILL'）
 * @param {number} waitMs - 等待超时（毫秒，默认 2000）
 * @returns {Promise<{exited: boolean, warning: string | null}>}
 */
export async function killProcessTreeAndWait(child, signal = 'SIGKILL', waitMs = 2000) {
  // 执行 kill 操作
  stopChild(child, signal)
  
  // 有界等待确认进程退出
  const exited = await waitForProcessExit(child, waitMs)
  
  let warning = null
  if (!exited) {
    warning = `进程在 ${waitMs}ms 内未退出，可能存在僵尸进程`
    if (child.pid) {
      warning += ` (PID: ${child.pid})`
      
      // 验证进程是否真的还在运行
      if (isProcessRunning(child.pid)) {
        warning += ` - 确认仍在运行`
      } else {
        warning += ` - 已不在运行（可能是等待检测延迟）`
      }
    }
  }
  
  return { exited, warning }
}
