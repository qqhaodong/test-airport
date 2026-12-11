/**
 * @vitest-environment node
 */
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it, vi } from 'vitest'
import { applyMacDockIcon, resolveAppIconPaths } from './app-icon'

const iconSvg = readFileSync(
  fileURLToPath(new URL('../../assets/icon.svg', import.meta.url)),
  'utf8',
)

describe('app icon configuration', () => {
  it('clips the full icon artwork to a rounded-square mask', () => {
    expect(iconSvg).toMatch(/<clipPath id="app-icon-mask">\s*<rect[^>]*rx="112"/)
    expect(iconSvg).toContain('<g transform="translate(51.2 51.2) scale(0.8)">')
    expect(iconSvg).toContain('<g clip-path="url(#app-icon-mask)">')
    expect(iconSvg).toMatch(/<g transform="translate\(51\.2 51\.2\) scale\(0\.8\)">[\s\S]*<\/g>\s*<\/svg>\s*$/)
  })

  it('resolves source assets in development and resource assets in packaged apps', () => {
    expect(
      resolveAppIconPaths({
        isPackaged: false,
        appPath: '/project/desktop',
        resourcesPath: '/unused',
      }),
    ).toEqual({
      png: path.join('/project/desktop', 'assets', 'icon.png'),
      icns: path.join('/project/desktop', 'assets', 'icon.icns'),
    })

    expect(
      resolveAppIconPaths({
        isPackaged: true,
        appPath: '/unused',
        resourcesPath: '/Applications/IPCheck.app/Contents/Resources',
      }),
    ).toEqual({
      png: path.join('/Applications/IPCheck.app/Contents/Resources', 'icon.png'),
      icns: path.join('/Applications/IPCheck.app/Contents/Resources', 'icon.icns'),
    })
  })

  it('sets a non-empty icon on the macOS Dock only', () => {
    const image = { isEmpty: () => false }
    const dock = { setIcon: vi.fn() }

    expect(applyMacDockIcon('darwin', dock, image)).toBe(true)
    expect(dock.setIcon).toHaveBeenCalledWith(image)
    expect(applyMacDockIcon('win32', dock, image)).toBe(false)
    expect(dock.setIcon).toHaveBeenCalledTimes(1)
  })

  it('does not set an empty Dock image', () => {
    const dock = { setIcon: vi.fn() }
    const image = { isEmpty: () => true }

    expect(applyMacDockIcon('darwin', dock, image)).toBe(false)
    expect(dock.setIcon).not.toHaveBeenCalled()
  })
})
