/** 主窗口尺寸契约（逻辑像素）：默认 1280×800，原生最小 1024×680。 */
export const STANDARD_WINDOW_SIZE = { width: 1280, height: 800 } as const
export const MINIMUM_WINDOW_SIZE = { width: 1024, height: 680 } as const

export interface WindowSize {
  width: number
  height: number
}

function fitAxis(target: number, minimum: number, available: number): number {
  return Math.max(minimum, Math.min(target, available))
}

/**
 * 首次启动的窗口外框：工作区容得下标准尺寸就直接用标准尺寸；
 * 更小的工作区逐轴收缩到可用值，但不低于原生最小尺寸（此时窗口可能略超出工作区，
 * 用户仍可手动调整或最大化）。不再额外扣边距：1440×853 的工作区本就放得下 1280×800。
 */
export function resolveInitialWindowSize(workArea: WindowSize): WindowSize {
  return {
    width: fitAxis(STANDARD_WINDOW_SIZE.width, MINIMUM_WINDOW_SIZE.width, workArea.width),
    height: fitAxis(STANDARD_WINDOW_SIZE.height, MINIMUM_WINDOW_SIZE.height, workArea.height),
  }
}
