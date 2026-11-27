import { useQuery } from '@tanstack/react-query'
import type { NodesLatestResultsResponse } from '@ipcheck/contracts'
import { apiRequest } from './client'

/**
 * 按节点聚合的最近一次检查结果（Word 表7 八类信息列的数据源）。
 *
 * 引擎在 GET /api/v1/nodes/latest-results 里按「终态且带结果的任务」聚合：
 * done 正常收尾，canceled/failed 保留已有结果（与出口基线口径一致）。
 * 这里只负责真实读取——没有检查历史时 results 为空对象，
 * 界面必须显示「未检测」，不允许用占位数据冒充。
 */
export const NODES_LATEST_RESULTS_KEY = ['catalog', 'nodes-latest-results'] as const

export function fetchNodesLatestResults(signal?: AbortSignal): Promise<NodesLatestResultsResponse> {
  return apiRequest<NodesLatestResultsResponse>('/api/v1/nodes/latest-results', { signal })
}

export function useNodesLatestResults(enabled: boolean) {
  return useQuery<NodesLatestResultsResponse>({
    queryKey: NODES_LATEST_RESULTS_KEY,
    queryFn: ({ signal }) => fetchNodesLatestResults(signal),
    enabled,
    retry: 0,
    refetchOnWindowFocus: false,
  })
}
