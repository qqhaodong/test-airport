import { useCallback } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  ImportSubscriptionRequest,
  ImportSubscriptionResponse,
  ProxyNode,
  ProxyNodeListResponse,
  RefreshSubscriptionResponse,
  Subscription,
  SubscriptionListResponse,
  SubscriptionSourceUrlResponse,
  UpdateSubscriptionRequest,
} from '@ipcheck/contracts'
import { apiRequest } from './client'

/**
 * 订阅与节点：全部走真实的本地引擎接口，没有任何本地缓存副本。
 *
 * 所有请求都复用 `apiRequest`，带有界超时、引擎实例切换检测与 Bearer 令牌。
 * 导入和刷新需等待引擎下载订阅（上限 15 秒）及解析、落库，因此单独延长期限。
 */

export const CATALOG_SUBSCRIPTIONS_KEY = ['catalog', 'subscriptions'] as const
export const CATALOG_NODES_KEY = ['catalog', 'nodes'] as const
// useAllNodes 的独立键族（全量分页取回，Qoder v2）：第二段是 'nodes-all'，
// 不在 ['catalog','nodes'] 前缀下——失效节点目录时必须单独覆盖，否则
// 已挂载的消费者（首检向导/概览/任务页）会一直读到旧缓存。
export const CATALOG_NODES_ALL_KEY = ['catalog', 'nodes-all'] as const
export const CATALOG_NODE_KEY = ['catalog', 'node'] as const
export const ENGINE_META_KEY = ['engine', 'meta'] as const
const SUBSCRIPTION_WRITE_TIMEOUT_MS = 30_000

export interface NodeQuery {
  query?: string
  protocol?: string
  subscriptionId?: string
  limit?: number
  offset?: number
}

export function buildNodeSearch(query: NodeQuery): string {
  const params = new URLSearchParams()
  const keyword = query.query?.trim()
  if (keyword) params.set('query', keyword)
  if (query.protocol) params.set('protocol', query.protocol)
  if (query.subscriptionId) params.set('subscriptionId', query.subscriptionId)
  if (typeof query.limit === 'number') params.set('limit', String(query.limit))
  if (typeof query.offset === 'number' && query.offset > 0) {
    params.set('offset', String(query.offset))
  }
  const encoded = params.toString()
  return encoded ? `?${encoded}` : ''
}

export function listSubscriptions(signal?: AbortSignal): Promise<SubscriptionListResponse> {
  return apiRequest<SubscriptionListResponse>('/api/v1/subscriptions', { signal })
}

export function importSubscription(
  body: ImportSubscriptionRequest,
  signal?: AbortSignal,
): Promise<ImportSubscriptionResponse> {
  return apiRequest<ImportSubscriptionResponse>('/api/v1/subscriptions', {
    method: 'POST',
    body: JSON.stringify(body),
    signal,
  }, { timeoutMs: SUBSCRIPTION_WRITE_TIMEOUT_MS })
}

export function updateSubscription(
  id: string,
  patch: UpdateSubscriptionRequest,
  signal?: AbortSignal,
): Promise<Subscription> {
  return apiRequest<Subscription>(`/api/v1/subscriptions/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(patch),
    signal,
  })
}

/** 仅在用户显式复制订阅地址时取回库里的原始地址；常规响应一律脱敏。 */
export function getSubscriptionSourceUrl(
  id: string,
  signal?: AbortSignal,
): Promise<SubscriptionSourceUrlResponse> {
  return apiRequest<SubscriptionSourceUrlResponse>(`/api/v1/subscriptions/${encodeURIComponent(id)}/source-url`, { signal })
}

export function deleteSubscription(id: string, signal?: AbortSignal): Promise<void> {
  return apiRequest<void>(`/api/v1/subscriptions/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    signal,
  })
}

export function refreshSubscription(
  id: string,
  signal?: AbortSignal,
): Promise<RefreshSubscriptionResponse> {
  return apiRequest<RefreshSubscriptionResponse>(
    `/api/v1/subscriptions/${encodeURIComponent(id)}/refresh`,
    { method: 'POST', signal },
    { timeoutMs: SUBSCRIPTION_WRITE_TIMEOUT_MS },
  )
}

export function listNodes(query: NodeQuery = {}, signal?: AbortSignal): Promise<ProxyNodeListResponse> {
  return apiRequest<ProxyNodeListResponse>(`/api/v1/nodes${buildNodeSearch(query)}`, { signal })
}

/**
 * 分页取回全部节点（Qoder v2：OverviewPage/RunsPage 不得静默只取 200 条）。
 * 引擎 total 是全库计数、matched 仅是当前页计数，都不能用来判结束；
 * 按 500/页循环直到短页停止，用 Set 检测重复 ID 防御异常服务端死循环。
 */
export async function listAllNodes(
  query: NodeQuery = {},
  signal?: AbortSignal,
): Promise<{ items: ProxyNode[]; total: number }> {
  const pageSize = 500
  const items: ProxyNode[] = []
  const seenIds = new Set<string>()
  let total = 0
  type NodePageResponse = ProxyNodeListResponse & { snapshot?: boolean }
  for (let page = 0; ; page += 1) {
    const response: NodePageResponse = page === 0
      ? await apiRequest<NodePageResponse>(`/api/v1/nodes${buildNodeSearch({ ...query, limit: pageSize, offset: 0 })}&snapshot=1`, { signal })
      : await listNodes({ ...query, limit: pageSize, offset: page * pageSize }, signal)
    total = response.total || response.matched || total
    for (const item of response.items) {
      if (seenIds.has(item.id)) {
        throw new Error('节点列表返回了重复数据，请重试')
      }
      seenIds.add(item.id)
      items.push(item)
    }
    if (response.snapshot === true) break
    if (response.items.length < pageSize) break
  }
  return { items, total: total || items.length }
}

/** 分页取全的 React Query 绑定（全量口径与 listAllNodes 一致）。 */
export function useAllNodes(query: NodeQuery, enabled: boolean) {
  return useQuery<{ items: ProxyNode[]; total: number }>({
    queryKey: [...CATALOG_NODES_ALL_KEY, query],
    queryFn: ({ signal }) => listAllNodes(query, signal),
    enabled,
    retry: 0,
    refetchOnWindowFocus: false,
  })
}

export function getNode(id: string, signal?: AbortSignal): Promise<ProxyNode> {
  return apiRequest<ProxyNode>(`/api/v1/nodes/${encodeURIComponent(id)}`, { signal })
}

/**
 * 变更后统一失效：订阅、节点（分页）、全量节点、单节点详情，以及 meta
 * 里的真实计数。少失效任何一项，界面就会出现「导入成功但计数还是 0」
 * 这类假状态——首检向导第 2 步停留空列表就是这个缺口（回归见
 * catalog.test.ts 与 first-run-guide.test.tsx）。
 */
export function useInvalidateCatalog(): () => Promise<void> {
  const client = useQueryClient()
  return useCallback(async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: CATALOG_SUBSCRIPTIONS_KEY }),
      client.invalidateQueries({ queryKey: CATALOG_NODES_KEY }),
      client.invalidateQueries({ queryKey: CATALOG_NODES_ALL_KEY }),
      client.invalidateQueries({ queryKey: CATALOG_NODE_KEY }),
      client.invalidateQueries({ queryKey: ENGINE_META_KEY }),
    ])
  }, [client])
}

export function useSubscriptions(enabled: boolean) {
  return useQuery<SubscriptionListResponse>({
    queryKey: CATALOG_SUBSCRIPTIONS_KEY,
    queryFn: ({ signal }) => listSubscriptions(signal),
    enabled,
    retry: 0,
    refetchOnWindowFocus: false,
  })
}

export function useNodes(query: NodeQuery, enabled: boolean) {
  return useQuery<ProxyNodeListResponse>({
    queryKey: [...CATALOG_NODES_KEY, query],
    queryFn: ({ signal }) => listNodes(query, signal),
    enabled,
    retry: 0,
    // 翻页/改筛选时保留上一批结果，避免表格闪成空白
    placeholderData: keepPreviousData,
    refetchOnWindowFocus: false,
  })
}

export function useNode(id: string | null, enabled: boolean) {
  return useQuery<ProxyNode>({
    queryKey: [...CATALOG_NODE_KEY, id],
    queryFn: ({ signal }) => getNode(id as string, signal),
    enabled: enabled && Boolean(id),
    retry: 0,
    refetchOnWindowFocus: false,
  })
}

export function useImportSubscription() {
  const invalidate = useInvalidateCatalog()
  return useMutation<ImportSubscriptionResponse, Error, ImportSubscriptionRequest>({
    mutationFn: (body) => importSubscription(body),
    onSuccess: invalidate,
  })
}

export function useUpdateSubscription() {
  const invalidate = useInvalidateCatalog()
  return useMutation<Subscription, Error, { id: string; patch: UpdateSubscriptionRequest }>({
    mutationFn: ({ id, patch }) => updateSubscription(id, patch),
    onSuccess: invalidate,
  })
}

export function useDeleteSubscription() {
  const invalidate = useInvalidateCatalog()
  return useMutation<void, Error, string>({
    mutationFn: (id) => deleteSubscription(id),
    onSuccess: invalidate,
  })
}

export function useRefreshSubscription() {
  const invalidate = useInvalidateCatalog()
  return useMutation<RefreshSubscriptionResponse, Error, string>({
    mutationFn: (id) => refreshSubscription(id),
    onSuccess: invalidate,
  })
}
