import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 首检「关闭窗口」的主进程侧行为：受信页面调用 → 只调 app.quit()。
 *
 * 要盯死的不是「函数被调过」，而是退出走的是**整个应用**的退出链：
 * 只关 BrowserWindow 或收进托盘，在 macOS 上应用会继续驻留，引导与引擎都还活着。
 * app.quit() 触发的 before-quit（运行中确认 → 托盘销毁 → 停引擎）由 index.ts 负责。
 */

type Listener = (event: unknown, ...args: unknown[]) => unknown

const mocks = vi.hoisted(() => ({
  handlers: new Map<string, Listener>(),
  quit: vi.fn(),
  windowClose: vi.fn(),
  windowHide: vi.fn(),
  showItemInFolder: vi.fn(),
  existsSyncMock: vi.fn(),
}))

vi.mock('electron', () => ({
  ipcMain: {
    handle: (channel: string, listener: Listener) => {
      mocks.handlers.set(channel, listener)
    },
  },
  app: {
    quit: () => mocks.quit(),
    getVersion: () => '0.1.0',
  },
  BrowserWindow: {
    fromWebContents: () => ({
      close: () => mocks.windowClose(),
      hide: () => mocks.windowHide(),
      minimize() {},
      isMaximized: () => false,
      maximize() {},
      unmaximize() {},
    }),
  },
  shell: { openExternal: async () => undefined, showItemInFolder: (target: string) => mocks.showItemInFolder(target) },
}))

vi.mock('node:fs', async () => {
  // eslint-disable-next-line @typescript-eslint/consistent-type-imports
  const actual = await vi.importActual<typeof import('node:fs')>('node:fs')
  return {
    existsSync: (target: string) => mocks.existsSyncMock(target),
    realpathSync: actual.realpathSync,
    mkdtempSync: actual.mkdtempSync,
    mkdirSync: actual.mkdirSync,
    writeFileSync: actual.writeFileSync,
    symlinkSync: actual.symlinkSync,
    rmSync: actual.rmSync,
  }
})


import { registerIpc } from './ipc'
import { IPC } from '../shared/ipc-contract'
import { mkdirSync, mkdtempSync, writeFileSync, symlinkSync, rmSync } from 'node:fs'

const DEV = 'http://127.0.0.1:5173'

function senderEvent(url: string) {
  return { senderFrame: { url }, sender: {} }
}

beforeEach(() => {
  mocks.handlers.clear()
  mocks.quit.mockReset()
  mocks.windowClose.mockReset()
  mocks.windowHide.mockReset()
  registerIpc({
    supervisor: {} as never,
    devServerUrl: DEV,
    revealRoots: [],
  })
})

describe('quitApp：受信退出桥接', () => {
  it('注册在白名单通道 app:quit 上', () => {
    expect(mocks.handlers.has(IPC.quitApp)).toBe(true)
  })

  it('受信页面调用：调用 app.quit()，不只关窗口、也不收进托盘', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    await handler?.(senderEvent('app://ipcheck/overview'))
    expect(mocks.quit).toHaveBeenCalledTimes(1)
    expect(mocks.windowClose).not.toHaveBeenCalled()
    expect(mocks.windowHide).not.toHaveBeenCalled()
  })

  it('开发态 Vite 页面同样受信', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    await handler?.(senderEvent(`${DEV}/overview`))
    expect(mocks.quit).toHaveBeenCalledTimes(1)
  })

  it('非受信页面调用被拒绝，应用不会退出', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    expect(() => handler?.(senderEvent('https://example.com/phish'))).toThrow(/非受信页面/)
    expect(() => handler?.(senderEvent('http://127.0.0.1:51730/overview'))).toThrow(/非受信页面/)
    expect(mocks.quit).not.toHaveBeenCalled()
  })
})

describe('revealPath', () => {
  let testRoot: string | undefined
  let outsideDir: string | undefined
  let siblingDir: string | undefined

  beforeEach(async () => {
    vi.clearAllMocks()

    // eslint-disable-next-line @typescript-eslint/consistent-type-imports
    const actual = await vi.importActual<typeof import('node:fs')>('node:fs')
    mocks.existsSyncMock.mockImplementation((p: string) => actual.existsSync(p))

    const { tmpdir } = await import('node:os')
    const { join } = await import('node:path')

    const tmpBase = tmpdir()
    testRoot = mkdtempSync(join(tmpBase, 'ipc-root-'))
    writeFileSync(join(testRoot, 'allowed.yaml'), 'content')

    outsideDir = mkdtempSync(join(tmpBase, 'ipc-outside-'))
    writeFileSync(join(outsideDir, 'outside.txt'), 'content')

    siblingDir = `${testRoot}-sibling`
    mkdirSync(siblingDir, { recursive: true })
    writeFileSync(join(siblingDir, 'sibling.txt'), 'content')

    registerIpc({
      supervisor: {} as never,
      devServerUrl: DEV,
      revealRoots: [testRoot]
    })
  })

  afterEach(() => {
    mocks.existsSyncMock.mockReset()
    if (testRoot) {
      rmSync(testRoot, { recursive: true, force: true })
      testRoot = undefined
    }
    if (outsideDir) {
      rmSync(outsideDir, { recursive: true, force: true })
      outsideDir = undefined
    }
    if (siblingDir) {
      rmSync(siblingDir, { recursive: true, force: true })
      siblingDir = undefined
    }
  })

  it('root内允许的文件应通过并调用 showItemInFolder', async () => {
    const { join } = await import('node:path')
    const handler = mocks.handlers.get(IPC.revealPath)
    const allowedFile = join(testRoot!, 'allowed.yaml')
    const result = await handler?.(senderEvent('app://ipcheck/settings'), allowedFile)

    expect(result).toBe(true)
    expect(mocks.showItemInFolder).toHaveBeenCalledWith(allowedFile)
  })

  it('无关目录应被拒绝且不调用 showItemInFolder', async () => {
    const { join } = await import('node:path')
    const handler = mocks.handlers.get(IPC.revealPath)
    const outsideFile = join(outsideDir!, 'outside.txt')
    const result = await handler?.(senderEvent('app://ipcheck/settings'), outsideFile)

    expect(result).toBe(false)
    expect(mocks.showItemInFolder).not.toHaveBeenCalled()
  })

  it('路径穿越尝试应被拒绝', async () => {
    const handler = mocks.handlers.get(IPC.revealPath)
    // 直接拼接包含..的字符串，不要用join归一化
    const traversal = `${testRoot}/../../etc/passwd`
    // 确认输入包含..
    expect(traversal).toContain('..')
    const result = await handler?.(senderEvent('app://ipcheck/settings'), traversal)

    expect(result).toBe(false)
    expect(mocks.showItemInFolder).not.toHaveBeenCalled()
  })

  it('兄弟目录应被拒绝', async () => {
    const { join } = await import('node:path')
    const handler = mocks.handlers.get(IPC.revealPath)
    const siblingFile = join(siblingDir!, 'sibling.txt')
    const result = await handler?.(senderEvent('app://ipcheck/settings'), siblingFile)

    expect(result).toBe(false)
    expect(mocks.showItemInFolder).not.toHaveBeenCalled()
  })

  it('文件不存在时应被拒绝', async () => {
    const { join } = await import('node:path')
    const handler = mocks.handlers.get(IPC.revealPath)
    const nonexistent = join(testRoot!, 'nonexistent.yaml')
    const result = await handler?.(senderEvent('app://ipcheck/settings'), nonexistent)

    expect(result).toBe(false)
    expect(mocks.showItemInFolder).not.toHaveBeenCalled()
  })

  it('路径类型或长度无效时应被拒绝', async () => {
    const handler = mocks.handlers.get(IPC.revealPath)

    expect(await handler?.(senderEvent('app://ipcheck/settings'), '')).toBe(false)
    expect(await handler?.(senderEvent('app://ipcheck/settings'), 123 as unknown as string)).toBe(false)
    expect(await handler?.(senderEvent('app://ipcheck/settings'), 'a'.repeat(5000))).toBe(false)
    expect(mocks.showItemInFolder).not.toHaveBeenCalled()
  })

  it.skipIf(process.platform !== 'darwin')('Darwin: 别名(/tmp)与物理路径(/private/tmp)混用应允许', async () => {
    const { join } = await import('node:path')
    const tmpAlias = mkdtempSync('/tmp/ipc-test-')
    const fileInTmp = join(tmpAlias, 'file.yaml')
    writeFileSync(fileInTmp, 'content')

    try {
      registerIpc({
        supervisor: {} as never,
        devServerUrl: DEV,
        revealRoots: ['/private/tmp']
      })

      const handler = mocks.handlers.get(IPC.revealPath)
      const result = await handler?.(senderEvent('app://ipcheck/settings'), fileInTmp)

      expect(result).toBe(true)
      expect(mocks.showItemInFolder).toHaveBeenCalledWith(fileInTmp)
    } finally {
      rmSync(tmpAlias, { recursive: true, force: true })
    }
  })

  describe('真实文件系统边界测试', () => {
    it('根内symlink指向外部应被拒绝', async () => {
      const { join } = await import('node:path')
      const linkInRoot = join(testRoot!, 'link-to-outside')
      symlinkSync(outsideDir!, linkInRoot)

      const handler = mocks.handlers.get(IPC.revealPath)
      const targetViaLink = join(linkInRoot, 'outside.txt')
      const result = await handler?.(senderEvent('app://ipcheck/settings'), targetViaLink)

      expect(result).toBe(false)
      expect(mocks.showItemInFolder).not.toHaveBeenCalled()
    })

    it('根目录不存在应被拒绝', async () => {
      const { join } = await import('node:path')
      const { tmpdir } = await import('node:os')
      const nonexistentRoot = join(tmpdir(), 'nonexistent-root-999')
      registerIpc({
        supervisor: {} as never,
        devServerUrl: DEV,
        revealRoots: [nonexistentRoot]
      })

      const handler = mocks.handlers.get(IPC.revealPath)
      const result = await handler?.(senderEvent('app://ipcheck/settings'), join(nonexistentRoot, 'file.txt'))

      expect(result).toBe(false)
      expect(mocks.showItemInFolder).not.toHaveBeenCalled()
    })

    it.skipIf(process.platform !== 'darwin')('Darwin: 系统别名与物理路径等价，root物理target别名应允许', async () => {
      const { join } = await import('node:path')
      const tmpAlias = mkdtempSync('/tmp/ipc-test-')
      const tmpPhysical = tmpAlias.replace('/tmp/', '/private/tmp/')
      const fileAlias = join(tmpAlias, 'file.txt')
      writeFileSync(fileAlias, 'content')

      try {
        registerIpc({
          supervisor: {} as never,
          devServerUrl: DEV,
          revealRoots: [tmpPhysical]
        })

        const handler = mocks.handlers.get(IPC.revealPath)
        const result = await handler?.(senderEvent('app://ipcheck/settings'), fileAlias)

        expect(result).toBe(true)
        expect(mocks.showItemInFolder).toHaveBeenCalledWith(fileAlias)
      } finally {
        rmSync(tmpAlias, { recursive: true, force: true })
      }
    })

    it('目标文件不存在应被拒绝', async () => {
      const { join } = await import('node:path')
      const handler = mocks.handlers.get(IPC.revealPath)
      const nonexistent = join(testRoot!, 'nonexistent-file.txt')
      const result = await handler?.(senderEvent('app://ipcheck/settings'), nonexistent)

      expect(result).toBe(false)
      expect(mocks.showItemInFolder).not.toHaveBeenCalled()
    })
  })
})
