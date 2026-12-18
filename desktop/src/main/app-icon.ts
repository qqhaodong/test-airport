export interface NativeIcon {
  isEmpty(): boolean
}

export interface DockIcon<TImage> {
  setIcon(image: TImage): void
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
