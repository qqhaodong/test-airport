/**
 * @vitest-environment node
 */
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import { resolveAppResourcePaths } from './app-resources'

describe('desktop resource paths', () => {
  it('uses the source checkout in development', () => {
    const project = path.resolve('project')
    const appPath = path.join(project, 'desktop')
    expect(resolveAppResourcePaths({
      isPackaged: false,
      appPath,
      resourcesPath: path.resolve('electron', 'Resources'),
    })).toEqual({
      frontend: path.join(project, 'frontend', 'dist'),
      png: path.join(appPath, 'assets', 'icon.png'),
      icns: path.join(appPath, 'assets', 'icon.icns'),
    })
  })

  it('uses Electron resources in a packaged app', () => {
    const resourcesPath = path.resolve('IPCheck.app', 'Contents', 'Resources')
    expect(resolveAppResourcePaths({
      isPackaged: true,
      appPath: path.join(resourcesPath, 'app'),
      resourcesPath,
      qaResourcesPath: path.resolve('unrelated-qa'),
    })).toEqual({
      frontend: path.join(resourcesPath, 'frontend'),
      png: path.join(resourcesPath, 'icon.png'),
      icns: path.join(resourcesPath, 'icon.icns'),
    })
  })

  it('uses the launcher bundle resources with external Electron', () => {
    const qaResourcesPath = path.resolve('Intel QA.app', 'Contents', 'Resources')
    expect(resolveAppResourcePaths({
      isPackaged: false,
      appPath: path.join(qaResourcesPath, 'app'),
      resourcesPath: path.resolve('electron', 'Resources'),
      qaResourcesPath,
    })).toEqual({
      frontend: path.join(qaResourcesPath, 'frontend'),
      png: path.join(qaResourcesPath, 'icon.png'),
      icns: path.join(qaResourcesPath, 'icon.icns'),
    })
  })
})
