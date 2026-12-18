import { describe, expect, it } from 'vitest'
import {
  MINIMUM_WINDOW_SIZE,
  STANDARD_WINDOW_SIZE,
  resolveInitialWindowSize,
} from './window-size'

describe('resolveInitialWindowSize', () => {
  it('标准与最小尺寸是产品契约', () => {
    expect(STANDARD_WINDOW_SIZE).toEqual({ width: 1280, height: 800 })
    expect(MINIMUM_WINDOW_SIZE).toEqual({ width: 1024, height: 680 })
  })

  it('工作区放得下标准尺寸时直接用标准尺寸（13 寸 MacBook 1440×853）', () => {
    expect(resolveInitialWindowSize({ width: 1440, height: 853 })).toEqual({
      width: 1280,
      height: 800,
    })
  })

  it('大屏不放大：外接 4K 显示器仍是 1280×800', () => {
    expect(resolveInitialWindowSize({ width: 2560, height: 1415 })).toEqual({
      width: 1280,
      height: 800,
    })
  })

  it('工作区更紧时逐轴收缩', () => {
    expect(resolveInitialWindowSize({ width: 1200, height: 740 })).toEqual({
      width: 1200,
      height: 740,
    })
    expect(resolveInitialWindowSize({ width: 1600, height: 720 })).toEqual({
      width: 1280,
      height: 720,
    })
  })

  it('工作区小于原生最小尺寸时以最小尺寸为准', () => {
    expect(resolveInitialWindowSize({ width: 900, height: 640 })).toEqual({
      width: 1024,
      height: 680,
    })
  })
})
