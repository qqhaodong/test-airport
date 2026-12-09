import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState } from 'react'
import type { ReactNode } from 'react'

/**
 * 模态层登记表：壳层是背景隔离（inert / aria-hidden）的唯一属主。
 *
 * 每个整窗模态（首检引导、节点详情抽屉…）打开时在这里登记一层，关闭时注销。壳层据此
 * 决定背景是否整体 inert——只要还有任一层打开，关闭其中一层也不会撤掉其余层仍需要的
 * 隔离；模态组件自己不往壳层的背景区域写 inert。
 *
 * 层与层之间：
 *  - 只有栈顶响应 Esc 与 Tab，被压住的层不得把焦点拉回自己；
 *  - 被压住的层给自身面板设 inert 与 aria-hidden，回到栈顶时恢复。
 *
 * 登记在 layout effect 里完成：层的挂载/卸载与背景隔离在同一次提交内对齐，不闪帧。
 */

type LayerId = symbol

interface ModalLayersApi {
  push: (id: LayerId) => void
  pop: (id: LayerId) => void
}

/** 增减层的接口：身份稳定，供层组件在 effect 里依赖。 */
const ModalLayersApiContext = createContext<ModalLayersApi | null>(null)
/** 栈底 → 栈顶，只在层增减时变化。 */
const ModalLayersStateContext = createContext<readonly LayerId[]>([])

export function ModalLayersProvider({ children }: { children: ReactNode }) {
  const [layers, setLayers] = useState<readonly LayerId[]>([])
  const push = useCallback((id: LayerId) => {
    setLayers((prev) => (prev.includes(id) ? prev : [...prev, id]))
  }, [])
  const pop = useCallback((id: LayerId) => {
    setLayers((prev) => (prev.includes(id) ? prev.filter((layer) => layer !== id) : prev))
  }, [])
  const api = useMemo(() => ({ push, pop }), [pop, push])
  return (
    <ModalLayersApiContext.Provider value={api}>
      <ModalLayersStateContext.Provider value={layers}>{children}</ModalLayersStateContext.Provider>
    </ModalLayersApiContext.Provider>
  )
}

/** 仍打开的模态层数：壳层据此决定背景是否整体 inert。 */
export function useOpenModalCount(): number {
  return useContext(ModalLayersStateContext).length
}

export interface ModalLayerPosition {
  /** 是栈顶：由本层响应 Esc 与 Tab。 */
  isTop: boolean
  /** 被更高的层压住：自身面板 inert 并对辅助技术隐藏。 */
  covered: boolean
}

/**
 * 把调用方登记为一个模态层。`active` 为假时不占栈；没有登记表（单独渲染）时按唯一的
 * 一层处理。
 */
export function useModalLayer(active: boolean): ModalLayerPosition {
  const api = useContext(ModalLayersApiContext)
  const layers = useContext(ModalLayersStateContext)
  const [id] = useState(() => Symbol('modal-layer'))
  useLayoutEffect(() => {
    if (!active || !api) return
    api.push(id)
    return () => api.pop(id)
  }, [active, api, id])
  if (!active) return { isTop: false, covered: false }
  // 没有登记表（单独渲染）：按唯一的一层处理。
  if (!api) return { isTop: true, covered: false }
  const index = layers.indexOf(id)
  // 登记在 layout effect 里生效：提交完成前先按「未就位」处理，不抢栈顶。
  if (index === -1) return { isTop: false, covered: false }
  return { isTop: index === layers.length - 1, covered: index < layers.length - 1 }
}
