import { describe, expect, it } from 'vitest'
import {
  INVOKE_CHANNELS,
  IPC,
  assertAllowedInvokeChannel,
  isAllowedInvokeChannel,
  isSafeExternalUrl,
  isTrustedRendererUrl,
  isWindowAction,
} from './ipc-contract'

describe('preload IPC 白名单', () => {
  it('只开放八个 invoke channel，且不含通用 invoke', () => {
    expect(INVOKE_CHANNELS).toHaveLength(8)
    expect(INVOKE_CHANNELS).not.toContain('ipc:invoke')
    expect(isAllowedInvokeChannel(IPC.getConfig)).toBe(true)
    // 引擎手动重试是 Task 6 新增的写操作通道：值固定、无参数，
    // 渲染层无法借它传任意指令。
    expect(isAllowedInvokeChannel(IPC.retryEngine)).toBe(true)
    // 首检「关闭窗口」的退出通道同样固定、无参数，只能触发 app.quit()。
    expect(IPC.quitApp).toBe('app:quit')
    expect(isAllowedInvokeChannel(IPC.quitApp)).toBe(true)
    expect(isAllowedInvokeChannel('app:exec')).toBe(false)
    expect(isAllowedInvokeChannel('app:exit')).toBe(false)
    expect(isAllowedInvokeChannel('shell:openPath')).toBe(false)
  })

  it('运行期二次校验：非白名单通道在调用前直接抛错', () => {
    expect(() => assertAllowedInvokeChannel(IPC.getConfig)).not.toThrow()
    expect(() => assertAllowedInvokeChannel('app:exec')).toThrow(/非白名单/)
    expect(() => assertAllowedInvokeChannel('')).toThrow(/非白名单/)
  })

  it('窗口操作只接受三个固定值', () => {
    expect(isWindowAction('minimize')).toBe(true)
    expect(isWindowAction('maximize')).toBe(true)
    expect(isWindowAction('close')).toBe(true)
    expect(isWindowAction('fullscreen')).toBe(false)
    expect(isWindowAction({ action: 'close' })).toBe(false)
  })
})

describe('外部链接边界', () => {
  it('只允许 https，且不带内嵌凭据', () => {
    expect(isSafeExternalUrl('https://example.com/docs')).toBe(true)
    expect(isSafeExternalUrl('http://example.com')).toBe(false)
    expect(isSafeExternalUrl('file:///etc/passwd')).toBe(false)
    expect(isSafeExternalUrl('javascript:alert(1)')).toBe(false)
    expect(isSafeExternalUrl('https://user:pass@example.com')).toBe(false)
    expect(isSafeExternalUrl('not a url')).toBe(false)
    expect(isSafeExternalUrl(null)).toBe(false)
  })
})

describe('渲染页面来源', () => {
  const dev = 'http://127.0.0.1:5173'

  it('只信任 app://ipcheck 与开发态 Vite', () => {
    expect(isTrustedRendererUrl('app://ipcheck/index.html')).toBe(true)
    expect(isTrustedRendererUrl('app://ipcheck/overview')).toBe(true)
    expect(isTrustedRendererUrl('app://evil/index.html')).toBe(false)
    expect(isTrustedRendererUrl('https://example.com')).toBe(false)
    expect(isTrustedRendererUrl(`${dev}/overview`, dev)).toBe(true)
    expect(isTrustedRendererUrl('http://127.0.0.1:5173/overview')).toBe(false)
  })

  it('拒绝端口前缀伪装（startsWith 漏洞）', () => {
    expect(isTrustedRendererUrl('http://127.0.0.1:51730/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('http://127.0.0.1:5173.evil.com/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('http://127.0.0.1:517/', dev)).toBe(false)
  })

  it('拒绝不同协议、主机与端口', () => {
    expect(isTrustedRendererUrl('https://127.0.0.1:5173/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('http://127.0.0.1:5174/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('http://localhost:5173/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('file:///Users/someone/index.html', dev)).toBe(false)
  })

  it('拒绝内嵌凭据与子域伪装', () => {
    expect(isTrustedRendererUrl('http://user:pass@127.0.0.1:5173/overview', dev)).toBe(false)
    expect(isTrustedRendererUrl('app://user:pass@ipcheck/index.html')).toBe(false)
    expect(isTrustedRendererUrl('app://ipcheck.evil.com/index.html')).toBe(false)
    expect(isTrustedRendererUrl('app://ipcheck:8080/index.html')).toBe(false)
    expect(isTrustedRendererUrl('http://evil-127.0.0.1:5173/overview', dev)).toBe(false)
  })

  it('开发态地址本身必须是回环的 http(s) 来源，否则整体不信任', () => {
    expect(isTrustedRendererUrl('http://10.0.0.5:5173/overview', 'http://10.0.0.5:5173')).toBe(
      false,
    )
    expect(isTrustedRendererUrl('ftp://127.0.0.1:5173/overview', 'ftp://127.0.0.1:5173')).toBe(
      false,
    )
    expect(isTrustedRendererUrl('http://127.0.0.1:5173/overview', 'not a url')).toBe(false)
  })

  it('路径、查询与哈希不影响来源判定', () => {
    expect(isTrustedRendererUrl(`${dev}/settings/security?tab=2#top`, dev)).toBe(true)
    expect(isTrustedRendererUrl(dev, `${dev}/`)).toBe(true)
  })
})
