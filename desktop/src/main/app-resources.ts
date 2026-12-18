import path from 'node:path'

interface AppResourceOptions {
  isPackaged: boolean
  appPath: string
  resourcesPath: string
  qaResourcesPath?: string
}

export function resolveAppResourcePaths(options: AppResourceOptions) {
  // A QA launcher can load the app from a separate bundle using an unpackaged Electron runtime.
  const qaResources = options.qaResourcesPath && path.resolve(options.qaResourcesPath)
  const resources = options.isPackaged ? options.resourcesPath : qaResources
  const iconRoot = resources || path.join(options.appPath, 'assets')
  return {
    frontend: resources
      ? path.join(resources, 'frontend')
      : path.join(options.appPath, '..', 'frontend', 'dist'),
    png: path.join(iconRoot, 'icon.png'),
    icns: path.join(iconRoot, 'icon.icns'),
  }
}
