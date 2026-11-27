import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * 默认启动姿态的**源码级不变式**。
 *
 * 这条测试**不能**替代真实运行取证：它只保证"源码里没有把沙盒关掉"，
 * 真实启动是否成功仍需在能初始化 Chromium 沙盒的宿主上复测
 * （本机两次默认参数尝试均为 env-blocked，见 docs/evidence/m0gate-startup/）。
 *
 * 之所以要有它：`--no-sandbox` 一旦被写进启动参数，静态检查能立刻发现，
 * 不必等到某次人为检查漏看。
 */
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..')

function read(relative: string): string {
  return fs.readFileSync(path.join(root, relative), 'utf8')
}

function listSources(relativeDir: string): string[] {
  return fs
    .readdirSync(path.join(root, relativeDir), { recursive: true })
    .map((entry) => String(entry))
    .filter((entry) => entry.endsWith('.ts') || entry.endsWith('.tsx'))
    .map((entry) => path.posix.join(relativeDir, entry.split(path.sep).join('/')))
}

describe('默认启动姿态：窗口与命令行', () => {
  const mainEntry = read('desktop/src/main/index.ts')

  it('主窗口保持上下文隔离、沙盒、无 Node 集成与同源策略', () => {
    expect(mainEntry).toContain('contextIsolation: true')
    expect(mainEntry).toContain('sandbox: true')
    expect(mainEntry).toContain('nodeIntegration: false')
    expect(mainEntry).toContain('webSecurity: true')
    expect(mainEntry).toContain("preload: path.join(__dirname, '../preload/index.cjs')")
  })

  it('主进程不使用 appendSwitch 改写 Chromium 命令行', () => {
    expect(mainEntry).not.toContain('appendSwitch')
    for (const relative of listSources('desktop/src')) {
      if (relative.endsWith('.test.ts') || relative.endsWith('.test.tsx')) continue
      expect(read(relative), relative).not.toContain('appendSwitch')
    }
  })

  it('dev 编排只在显式设置 IPCHECK_ELECTRON_ARGS 时才追加参数', () => {
    const dev = read('scripts/dev.mjs')
    expect(dev).toContain("process.env.IPCHECK_ELECTRON_ARGS ?? ''")
    expect(dev).toContain('extraElectronArgs ? extraElectronArgs.split')
    // 默认路径不允许内置任何关闭沙盒的参数
    expect(dev).not.toContain('--no-sandbox')
    expect(read('package.json')).toContain('"dev": "node scripts/dev.mjs"')
  })

  it('主窗口尺寸：最小保持 1024×680、默认抬到 1360×860（Task D 全局尺度）', () => {
    // Task D 终态口径：**最小尺寸不抬**。1024×680 是 PRD / 验收矩阵点名的窗口，
    // 抬到 1120 等于用"禁止小窗"绕过密度问题（且 1024 那列无法在真实窗口取证）；
    // 节点表的宽度问题改在布局侧用**方案 C（列优先级）**解决：global.css「表7」段
    // ≤1120 整列隐藏第 3/7/9 列（协议 / 纯净分 / 状态），10 轨降为 7 轨、节点列下限仍
    // 170px、该档不改 padding/gap。真实窗口 1024×680 下轨道空间 701px 容下的是 **7 列**，
    // scrollWidth === clientWidth，无滚动条。
    expect(mainEntry).toContain('minWidth: 1024')
    expect(mainEntry).toContain('minHeight: 680')
    // 默认尺寸夹取：宽 1360 上限 / 1024 下限，高 860 上限 / 680 下限。
    expect(mainEntry).toContain('Math.min(1360, Math.max(1024, workAreaSize.width - 80))')
    expect(mainEntry).toContain('Math.min(860, Math.max(680, workAreaSize.height - 80))')
    // 高度上限仍低于 a7 取证链的 `initialViewport.h <= 900`，不破坏窗口链证据。
    expect(mainEntry).toContain('Math.min(860,')
  })

  it('产品源码里出现 --no-sandbox 只允许是注释或"记录已有参数"，不得用于构造启动参数', () => {
    const offenders: string[] = []
    for (const relative of listSources('desktop/src')) {
      if (relative.endsWith('.test.ts') || relative.endsWith('.test.tsx')) continue
      const lines = read(relative).split('\n')
      lines.forEach((line, index) => {
        if (!line.includes('--no-sandbox')) return
        const trimmed = line.trim()
        const isComment = trimmed.startsWith('*') || trimmed.startsWith('//') || trimmed.startsWith('/*')
        // 取证模块允许对"已经发生的参数"做如实判断与记录
        const isRecording = relative === 'desktop/src/main/recovery-evidence.ts'
        if (!isComment && !isRecording) offenders.push(`${relative}:${index + 1}: ${trimmed}`)
      })
    }
    expect(offenders).toEqual([])

    const evidence = read('desktop/src/main/recovery-evidence.ts')
    expect(evidence).toContain("electronArgs.includes('--no-sandbox')")
    expect(evidence).not.toContain("push('--no-sandbox')")
  })
})

/**
 * 桌面系统反馈的**无障碍**不变式（Task 16R）。
 *
 * 背景：`setApplicationMenu` 会整体替换 Electron 默认菜单，模板只留了「打开/新建检查 +
 * 编辑菜单」两项。菜单角色是 Electron 里缩放快捷键的唯一来源，删掉默认菜单后
 * Cmd+加号/减号/0 在应用内完全无效——低视力用户无法放大界面（WCAG 2.1 AA 1.4.4），
 * 键盘用户也没有 Cmd+M / Cmd+H 这类系统标准出口（2.1.1）。
 *
 * 这两条只约束「菜单角色」，不涉及产品入口：
 *  - 必须保留 editMenu（输入框剪贴板）与 zoom / window 标准角色；
 *  - 不得改用 viewMenu 角色（它会顺带暴露开发者工具与重新加载）。
 */
describe('桌面系统反馈：菜单层的键盘与缩放出口（Task 16R）', () => {
  const mainEntry = read('desktop/src/main/index.ts')

  it('保留编辑菜单，并提供缩放与窗口标准角色（Cmd+加号/减号/0、Cmd+M、Cmd+H）', () => {
    expect(mainEntry).toContain("{ role: 'editMenu' }")
    for (const role of ['zoomIn', 'zoomOut', 'resetZoom', 'togglefullscreen', 'minimize', 'front', 'hide', 'hideOthers', 'unhide', 'about']) {
      expect(mainEntry).toContain(`role: '${role}'`)
    }
  })

  it('缩放菜单用显式角色拼装，不引入 viewMenu（避免暴露开发者工具/重新加载）', () => {
    expect(mainEntry).not.toContain("role: 'viewMenu'")
    expect(mainEntry).not.toContain('toggleDevTools')
    expect(mainEntry).not.toContain("role: 'forceReload'")
  })
})
