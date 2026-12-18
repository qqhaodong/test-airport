import { useEffect, useSyncExternalStore } from 'react'
import type { ComponentType, ReactNode } from 'react'

/**
 * 按需加载的界面块（非默认页面、完整首检引导）。
 *
 * 不用 React.lazy + Suspense：导航由 React Router 包在 startTransition 里，已经显示内容的
 * Suspense 边界会停在上一页、不给任何加载态；换成新边界后 fallback 能出来，但 React 19 会把
 * 内容的揭示节流到 fallback 出现 300ms 之后。这里自己持有加载状态：
 *  - 块在路上时，调用方的等待界面同步渲染（导航高亮与标题立刻切过去），取到后立即换成真实组件；
 *  - 同一块只取一次，取到后之后的每次挂载都同步渲染，不再出现等待态；
 *  - 取不到时停在失败态，由调用方给出重试；重试、以及离开失败页后再回来，都会重新 import()。
 *    Electron 45（Chromium 156）的 app:// 下，读取失败的动态模块再次 import 会重新请求
 *    （404 与网络错误两种，本地探针验证过），所以重试是真实的恢复动作。
 * 块里的组件渲染出错与拆分前一样往上抛，不被说成加载失败。
 */

export type ChunkState<P> =
  | { status: 'idle' }
  | { status: 'pending' }
  | { status: 'loaded'; component: ComponentType<P> }
  | { status: 'failed'; error: unknown }

export interface LazyChunk<P extends object> {
  getState: () => ChunkState<P>
  subscribe: (listener: () => void) => () => void
  /** 开始加载；已在加载或已取到时不重复发起。返回的 Promise 不会失败，结果看 getState()。 */
  load: () => Promise<void>
  /** 失败态回到未加载：失败页卸载时调用，下次挂载重新加载，而不是先闪一下失败提示。 */
  forgetFailure: () => void
}

export function lazyChunk<P extends object>(
  importer: () => Promise<ComponentType<P>>,
): LazyChunk<P> {
  let state: ChunkState<P> = { status: 'idle' }
  let inflight: Promise<void> | null = null
  const listeners = new Set<() => void>()
  const set = (next: ChunkState<P>) => {
    state = next
    for (const listener of listeners) listener()
  }
  return {
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    load: () => {
      if (state.status === 'loaded') return Promise.resolve()
      if (!inflight) {
        set({ status: 'pending' })
        inflight = importer().then(
          (component) => {
            inflight = null
            set({ status: 'loaded', component })
          },
          (error: unknown) => {
            inflight = null
            // 没有界面在等（加载途中就离开了）：不留失败态，下次挂载直接重新加载。
            set(listeners.size > 0 ? { status: 'failed', error } : { status: 'idle' })
          },
        )
      }
      return inflight
    },
    forgetFailure: () => {
      if (state.status === 'failed') set({ status: 'idle' })
    },
  }
}

export interface ChunkViewProps<P extends object> {
  chunk: LazyChunk<P>
  props: P
  /** 块还在路上（含第一次渲染、重试中）。 */
  pending: ReactNode
  /** 块没取到；retry 重新 import()。 */
  failed: (retry: () => void, error: unknown) => ReactNode
}

/** 渲染一个按需加载的块：取到就是真实组件，否则是调用方给的等待 / 失败界面。 */
export function ChunkView<P extends object>({ chunk, props, pending, failed }: ChunkViewProps<P>) {
  const state = useSyncExternalStore(chunk.subscribe, chunk.getState)

  useEffect(() => {
    if (chunk.getState().status === 'idle') void chunk.load()
    return () => chunk.forgetFailure()
  }, [chunk])

  if (state.status === 'loaded') {
    const Loaded = state.component
    return <Loaded {...props} />
  }
  if (state.status === 'failed') return failed(() => void chunk.load(), state.error)
  return pending
}
