import path from 'node:path'

export interface AppIconPaths {
  png: string
  icns: string
}

export interface AppIconPathOptions {
  isPackaged: boolean
  appPath: string
  resourcesPath: string
}

export interface NativeIcon {
  isEmpty(): boolean
}

export interface DockIcon<TImage> {
  setIcon(image: TImage): void
}

export function resolveAppIconPaths(options: AppIconPathOptions): AppIconPaths {
  const assetRoot = options.isPackaged
    ? options.resourcesPath
    : path.join(options.appPath, 'assets')
  return {
    png: path.join(assetRoot, 'icon.png'),
    icns: path.join(assetRoot, 'icon.icns'),
  }
}

export function applyMacDockIcon<TImage extends NativeIcon>(
  platform: NodeJS.Platform,
  dock: DockIcon<TImage> | undefined,
  image: TImage,
): boolean {
  if (platform !== 'darwin' || !dock || image.isEmpty()) return false
  dock.setIcon(image)
  return true
}
