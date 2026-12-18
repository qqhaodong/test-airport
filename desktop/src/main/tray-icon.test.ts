import { describe, expect, it } from 'vitest'
import { isAllowedAppRoute } from '../shared/ipc-contract'
import { drawTrayGlyph, encodePng, trayIconPng } from './tray-icon'

/**
 * 托盘图标是运行时画出来的 22×22 模板图，这里核对三件事：
 * 它确实是合法 PNG、尺寸对、既有透明也有实心像素（不然菜单栏上是个空白）。
 */

describe('托盘图标', () => {
  it('生成合法 PNG：签名、IHDR 尺寸、RGBA 色型', () => {
    const png = trayIconPng(22)
    expect(png.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a')
    // 紧跟签名的是 IHDR 长度与其类型
    expect(png.readUInt32BE(8)).toBe(13)
    expect(png.subarray(12, 16).toString('ascii')).toBe('IHDR')
    expect(png.readUInt32BE(16)).toBe(22)
    expect(png.readUInt32BE(20)).toBe(22)
    expect(png[24]).toBe(8) // bit depth
    expect(png[25]).toBe(6) // truecolor + alpha
    expect(png.subarray(-8, -4).toString('ascii')).toBe('IEND')
  })

  it('像素既有实心也有留白：不是空白图，也不是整块黑', () => {
    const size = 22
    const pixels = drawTrayGlyph(size)
    let opaque = 0
    let transparent = 0
    for (let index = 3; index < pixels.length; index += 4) {
      if (pixels[index] === 255) opaque += 1
      if (pixels[index] === 0) transparent += 1
    }
    expect(opaque).toBeGreaterThan(60)
    expect(opaque).toBeLessThan(size * size * 0.5)
    expect(transparent).toBeGreaterThan(size * size * 0.5)
    // 实心像素是纯黑，交给 macOS 按主题着色（模板图只看 alpha）。
    const firstOpaque = pixels.findIndex((_, index) => index % 4 === 3 && pixels[index] === 255)
    expect(pixels[firstOpaque - 3]).toBe(0)
    expect(pixels[firstOpaque - 2]).toBe(0)
    expect(pixels[firstOpaque - 1]).toBe(0)
  })

  it('编码不同尺寸也不串行：宽高写进 IHDR 的是传入值', () => {
    const png = encodePng(16, drawTrayGlyph(16))
    expect(png.readUInt32BE(16)).toBe(16)
    expect(png.readUInt32BE(20)).toBe(16)
  })
})

describe('托盘切页的页面白名单', () => {
  it('只放行产品内固定路由', () => {
    expect(isAllowedAppRoute('/overview')).toBe(true)
    expect(isAllowedAppRoute('/runs')).toBe(true)
    expect(isAllowedAppRoute('/settings/schedule')).toBe(true)
  })

  it('挡掉外部地址、相对路径与伪造前缀', () => {
    expect(isAllowedAppRoute('https://evil.example.com')).toBe(false)
    expect(isAllowedAppRoute('//evil.example.com/overview')).toBe(false)
    expect(isAllowedAppRoute('/overview/../../etc/passwd')).toBe(false)
    expect(isAllowedAppRoute('/runs-evil')).toBe(false)
    expect(isAllowedAppRoute('/settings')).toBe(false)
    expect(isAllowedAppRoute(undefined)).toBe(false)
    expect(isAllowedAppRoute(42)).toBe(false)
  })
})
