import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import type {
  AppConfig,
  EngineCapabilities,
  EngineMeta,
  EngineState,
} from '@ipcheck/contracts'
import type { EnginePillStatus } from '@ipcheck/ui'
import { apiRequest, errorMessage, invalidateRuntimeConfig, loadConfig } from '../api/client'
import { initialLifecycleState, lifecycleReducer } from './engine-lifecycle'
import type { LifecycleAction } from './engine-lifecycle'

interface EngineContextValue {
  config: AppConfig | null
  meta: EngineMeta | null
  status: EnginePillStatus
  engineState: EngineState | null
  error: string | null
  isLoading: boolean
  refresh: () => void
  /** 引擎自己还能不能救：自动恢复耗尽后为 true，界面据此给出重试入口。 */
  canRetry: boolean
  /** 真正重新拉起引擎（走主进程），不是重取配置。 */
  retryEngine: () => Promise<void>
  hasCapability: (key: keyof EngineCapabilities) => boolean
}

const EngineContext = createContext<EngineContextValue | null>(null)

export function EngineProvider({ children }: { children: ReactNode }) {
  /**
   * 引擎状态只有一个入口：初始快照与运行期事件都交给 `receive`，
   * 内部用 `lifecycleReducer` 决定是否接受、以及是否需要失效配置代际。
   * 失效与状态变更同一次同步执行，避免出现「状态已更新、配置还没失效」的窗口。
   */
  const [lifecycle, setLifecycle] = useState(initialLifecycleState)
  const lifecycleRef = useRef(lifecycle)
  const engineState = lifecycle.engineState
  /**
   * 配置代际：引擎重启会换端口（托管模式还会换令牌），
   * 递增后 configQuery/metaQuery 的 key 变化，强制重新取配置与元信息。
   */
  const [configEpoch, setConfigEpoch] = useState(0)

  /** 唯一状态接收入口：快照与事件都走这里，进入 ready 时同步失效配置缓存。 */
  const receive = useCallback((action: LifecycleAction) => {
    const current = lifecycleRef.current
    let next = lifecycleReducer(current, action)
    if (next === current) return
    if (next.pendingConfigReload) {
      // 必须在同一次同步执行里完成：新代际的查询不能再读到旧端口/旧令牌。
      invalidateRuntimeConfig()
      setConfigEpoch((epoch) => epoch + 1)
      next = lifecycleReducer(next, { type: 'consumed' })
    }
    lifecycleRef.current = next
    setLifecycle(next)
  }, [])

  const configQuery = useQuery({
    queryKey: ['app', 'config', configEpoch],
    queryFn: loadConfig,
    staleTime: 0,
    retry: false,
  })

  const config = configQuery.data ?? null
  const apiReady = Boolean(config?.apiBase)

  const metaQuery = useQuery({
    queryKey: ['engine', 'meta', config?.apiBase ?? 'none', configEpoch],
    // react-query 的取消信号必须真的传下去：替换 key / 卸载时会 abort，
    // 否则旧实例的挂起请求只能等到产品超时才释放。
    queryFn: ({ signal }) => apiRequest<EngineMeta>('/api/v1/meta', { signal }),
    enabled: apiReady,
    // retry 必须保持 0：meta 挂起到产品超时后要立即转入 unavailable，
    // 不给旧能力留一个被重试掩盖的「假 ready」窗口。
    // 恢复靠自适应轮询：没有成功数据（启动失败/断连）时 2 秒快速重试，
    // 拿到 meta 后回到 15 秒常规节拍——概览首检入口条等 counts 驱动的
    // 界面不会因一次启动期瞬时失败缺失整个 8 秒级窗口。
    retry: 0,
    refetchInterval: (query) => (query.state.data ? 15000 : 2000),
    refetchOnWindowFocus: false,
  })

  useEffect(() => {
    const bridge = window.ipcheck
    if (!bridge) return
    let disposed = false
    receive({ type: 'request-snapshot' })
    void bridge
      .getEngineState()
      .then((state) => {
        if (disposed) return
        // 期间若有更晚的状态事件到达，reducer 已取消在途快照，这份旧快照会被丢弃。
        receive({ type: 'snapshot', state })
      })
      .catch(() => {
        // 引擎状态事件失败不阻塞界面；meta 查询仍会给出真实状态
      })
    const dispose = bridge.onEngineState((state) => {
      receive({ type: 'event', state })
    })
    return () => {
      disposed = true
      dispose()
    }
  }, [receive])

  const refresh = useCallback(() => {
    invalidateRuntimeConfig()
    setConfigEpoch((epoch) => epoch + 1)
  }, [])

  /**
   * 手动重试：必须走主进程重新 spawn 引擎。
   *
   * 只 `refresh()`（重取配置与 meta）对已经退出的进程毫无意义——这正是旧版
   * 「重试连接」按钮点了没反应的原因。主进程会回一份最新状态，这里当作事件
   * 接收（reducer 统一处理时序），后续更细的进度仍由状态事件推送。
   */
  const retryEngine = useCallback(async () => {
    const bridge = window.ipcheck
    if (!bridge?.retryEngine) return
    try {
      const state = await bridge.retryEngine()
      // 旧主进程可能只回 void：拿到有效状态才当事件收，避免把状态写成 undefined。
      if (state) receive({ type: 'event', state })
    } catch {
      // 传输层失败不在这里造文案：真实原因由随后的状态事件与错误区给出。
    }
  }, [receive])

  /** 只有「本次查询确实成功」才承认元信息；失败后 react-query 会保留旧 data，不能当 ready。 */
  const liveMeta = metaQuery.status === 'success' && !metaQuery.isError
  const engineStatus = engineState?.status
  const engineDown = engineStatus === 'unavailable'
  const engineRestarting = engineStatus === 'restarting'
  /**
   * 当前实例是否真的连上：需要本次 meta 成功，且引擎自报 ready（尚无状态时先按 meta 判定）。
   * restarting / starting / stopped / unavailable 一律视为未连接，不能继续暴露旧 meta 与旧能力。
   */
  const instanceConnected = liveMeta && (engineStatus === undefined || engineStatus === 'ready')

  const status: EnginePillStatus = useMemo(() => {
    if (configQuery.isError) return 'unavailable'
    if (config && !apiReady) return 'unavailable'
    if (engineDown) return 'unavailable'
    if (engineRestarting) return 'restarting'
    if (instanceConnected) return 'ready'
    if (metaQuery.isError) return 'unavailable'
    // 引擎自报 ready 但本次 meta 尚未成功（首次加载或重启恢复中）时，
    // 不能直接显示 ready，必须停留在「连接中」。
    if (engineState?.status && engineState.status !== 'ready') return engineState.status
    return 'starting'
  }, [
    apiReady,
    config,
    configQuery.isError,
    engineDown,
    engineRestarting,
    engineState?.status,
    instanceConnected,
    metaQuery.isError,
  ])

  const error = useMemo(() => {
    if (configQuery.error) return errorMessage(configQuery.error)
    if (engineDown) return engineState?.detail ?? '本地引擎已断开，正在等待恢复。'
    if (instanceConnected) return null
    if (engineRestarting) return engineState?.detail ?? '引擎正在重启，请稍候。'
    if (metaQuery.error) return errorMessage(metaQuery.error)
    if (config && !apiReady) return '本地引擎尚未就绪，请查看日志。'
    return null
  }, [
    apiReady,
    config,
    configQuery.error,
    engineDown,
    engineRestarting,
    engineState?.detail,
    instanceConnected,
    metaQuery.error,
  ])

  const hasCapability = useCallback(
    (key: keyof EngineCapabilities) =>
      instanceConnected ? Boolean(metaQuery.data?.capabilities[key]) : false,
    [instanceConnected, metaQuery.data],
  )

  const value = useMemo<EngineContextValue>(
    () => ({
      config,
      meta: instanceConnected ? (metaQuery.data ?? null) : null,
      status,
      engineState,
      error,
      isLoading: configQuery.isLoading || (apiReady && metaQuery.isPending),
      refresh,
      canRetry: Boolean(engineState?.canRetry),
      retryEngine,
      hasCapability,
    }),
    [
      apiReady,
      config,
      configQuery.isLoading,
      engineState,
      error,
      hasCapability,
      instanceConnected,
      metaQuery.data,
      metaQuery.isPending,
      refresh,
      retryEngine,
      status,
    ],
  )

  return <EngineContext.Provider value={value}>{children}</EngineContext.Provider>
}

export function useEngine(): EngineContextValue {
  const value = useContext(EngineContext)
  if (!value) throw new Error('useEngine 必须在 EngineProvider 内使用')
  return value
}
