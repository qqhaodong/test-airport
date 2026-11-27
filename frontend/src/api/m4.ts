import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  DISTRIBUTION_REAL_CREDENTIALS_SCOPE,
} from '@ipcheck/contracts'
import type {
  DistributionAuthorizeResponse,
  DistributionRevokeResponse,
  DistributionStatus,
  ExportCreateResponse,
  ExportDraft,
  ExportListResponse,
  ExportPreviewResponse,
  ExportRecord,
  ExportSaveResponse,
  PullRecordListResponse,
  RecommendationThresholds,
  RecommendationsResponse,
} from '@ipcheck/contracts'
import { apiRequest } from './client'

/**
 * M4：推荐、导出与本地分发。
 *
 * 与其它模块一样，请求全部走真实 `apiRequest`（超时、取消、Bearer、错误解析
 * 都由它负责）；这里只拼路径、管缓存键与失效关系。
 */

export const RECOMMENDATIONS_KEY = ['m4', 'recommendations'] as const
export const THRESHOLDS_KEY = ['m4', 'thresholds'] as const
export const EXPORT_DRAFT_KEY = ['m4', 'export-draft'] as const
export const EXPORTS_KEY = ['m4', 'exports'] as const
export const DISTRIBUTION_KEY = ['m4', 'distribution'] as const
export const PULLS_KEY = ['m4', 'pulls'] as const

export function getRecommendations(
  runId?: string,
  signal?: AbortSignal,
): Promise<RecommendationsResponse> {
  const query = runId ? `?runId=${encodeURIComponent(runId)}` : ''
  return apiRequest<RecommendationsResponse>(`/api/v1/recommendations${query}`, { signal })
}

/**
 * `enabled` 必须由调用方用引擎能力位门控：挂载瞬间引擎实例还没确认
 * （初始状态快照会把配置代际推进一格），此时发出的请求会被判为过期响应丢弃，
 * 而 retry=0 的查询不会自己重来，页面就永久停在错误态。等能力位就绪再发请求。
 */
export function useRecommendations(enabled: boolean, runId?: string) {
  return useQuery({
    queryKey: [...RECOMMENDATIONS_KEY, runId ?? 'latest'],
    queryFn: ({ signal }) => getRecommendations(runId, signal),
    enabled,
    staleTime: 15_000,
    // 推荐结论必须随最新检查刷新：页面挂载时强制重取，避免启动早期
    // （种子/历史数据落库之前）缓存的 hasRun:false 空报告卡住候选区。
    refetchOnMount: 'always',
  })
}

export function getThresholds(signal?: AbortSignal): Promise<RecommendationThresholds> {
  return apiRequest<RecommendationThresholds>('/api/v1/settings/thresholds', { signal })
}

export function saveThresholds(
  thresholds: RecommendationThresholds,
  signal?: AbortSignal,
): Promise<RecommendationThresholds> {
  return apiRequest<RecommendationThresholds>('/api/v1/settings/thresholds', {
    method: 'PUT',
    body: JSON.stringify(thresholds),
    signal,
  })
}

export function useSaveThresholds() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (thresholds: RecommendationThresholds) => saveThresholds(thresholds),
    onSuccess: (saved) => {
      client.setQueryData(THRESHOLDS_KEY, saved)
      // 门槛变了，推荐结论与 meta 里的门槛都要重新取。
      void client.invalidateQueries({ queryKey: RECOMMENDATIONS_KEY })
      void client.invalidateQueries({ queryKey: ['engine', 'meta'] })
    },
  })
}

export function getExportDraft(signal?: AbortSignal): Promise<ExportDraft> {
  return apiRequest<ExportDraft>('/api/v1/exports/draft', { signal })
}

export function saveExportDraft(draft: ExportDraft, signal?: AbortSignal): Promise<ExportDraft> {
  return apiRequest<ExportDraft>('/api/v1/exports/draft', {
    method: 'PUT',
    body: JSON.stringify(draft),
    signal,
  })
}

/** 同 `useRecommendations`：能力位就绪后才读草稿，避免挂载竞态被当作过期响应。 */
export function useExportDraft(enabled: boolean) {
  return useQuery({
    queryKey: EXPORT_DRAFT_KEY,
    queryFn: ({ signal }) => getExportDraft(signal),
    enabled,
    staleTime: 30_000,
  })
}

export function useSaveExportDraft() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (draft: ExportDraft) => saveExportDraft(draft),
    onSuccess: (saved) => {
      client.setQueryData(EXPORT_DRAFT_KEY, saved)
    },
  })
}

export function previewExport(
  draft: ExportDraft,
  signal?: AbortSignal,
): Promise<ExportPreviewResponse> {
  return apiRequest<ExportPreviewResponse>('/api/v1/exports/preview', {
    method: 'POST',
    body: JSON.stringify({ draft }),
    signal,
  })
}

export function createExport(
  draft: ExportDraft,
  confirmRealCredentials: boolean,
): Promise<ExportCreateResponse> {
  return apiRequest<ExportCreateResponse>('/api/v1/exports', {
    method: 'POST',
    body: JSON.stringify({ draft, confirmRealCredentials }),
  })
}

/**
 * 「仅下载预览」：同样由桌面端可信落盘路径保存（0600/0700 可核验），
 * 但不写导出历史。渲染层不再用 Blob 直接写文件。
 */
export function saveExport(
  draft: ExportDraft,
  confirmRealCredentials: boolean,
): Promise<ExportSaveResponse> {
  return apiRequest<ExportSaveResponse>('/api/v1/exports/save', {
    method: 'POST',
    body: JSON.stringify({ draft, confirmRealCredentials }),
  })
}

export function useCreateExport() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (input: { draft: ExportDraft; confirmRealCredentials: boolean }) =>
      createExport(input.draft, input.confirmRealCredentials),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: EXPORTS_KEY })
    },
  })
}

export function listExports(signal?: AbortSignal): Promise<ExportListResponse> {
  return apiRequest<ExportListResponse>('/api/v1/exports', { signal })
}

export function useExports(enabled: boolean) {
  return useQuery({
    queryKey: EXPORTS_KEY,
    queryFn: ({ signal }) => listExports(signal),
    enabled,
    staleTime: 10_000,
  })
}

export function getExportRecord(id: string, signal?: AbortSignal): Promise<{
  record: ExportRecord
  content: string
  fileName: string
}> {
  return apiRequest(`/api/v1/exports/${encodeURIComponent(id)}`, { signal })
}

export function getDistribution(signal?: AbortSignal): Promise<DistributionStatus> {
  return apiRequest<DistributionStatus>('/api/v1/distribution', { signal })
}

export function useDistribution(enabled: boolean) {
  return useQuery({
    queryKey: DISTRIBUTION_KEY,
    queryFn: ({ signal }) => getDistribution(signal),
    enabled,
    staleTime: 5_000,
    retry: false,
  })
}

export function startDistribution(port: number): Promise<DistributionStatus> {
  return apiRequest<DistributionStatus>('/api/v1/distribution/start', {
    method: 'POST',
    body: JSON.stringify({ port }),
  })
}

export function stopDistribution(): Promise<DistributionStatus> {
  return apiRequest<DistributionStatus>('/api/v1/distribution/stop', {
    method: 'POST',
  })
}

export function resetDistributionToken(): Promise<DistributionStatus> {
  return apiRequest<DistributionStatus>('/api/v1/distribution/token/reset', {
    method: 'POST',
  })
}

/**
 * 本地分发输出真实凭据的**唯一**授权入口：服务端还会校验 scope、显式确认、
 * 提交的草稿是否与当前持久化草稿逐字一致，以及分发服务是否在运行。
 * 授权绑定草稿指纹与实际渲染内容摘要，只存在于引擎内存中。
 */
export function authorizeDistribution(
  draft: ExportDraft,
  confirmRealCredentials: boolean,
): Promise<DistributionAuthorizeResponse> {
  return apiRequest<DistributionAuthorizeResponse>('/api/v1/distribution/authorize', {
    method: 'POST',
    body: JSON.stringify({
      draft,
      scope: DISTRIBUTION_REAL_CREDENTIALS_SCOPE,
      confirmRealCredentials,
    }),
  })
}

/** 撤销授权：下一次拉取立即回落占位凭据。 */
export function revokeDistribution(): Promise<DistributionRevokeResponse> {
  return apiRequest<DistributionRevokeResponse>('/api/v1/distribution/revoke', {
    method: 'POST',
  })
}

export function listPulls(signal?: AbortSignal): Promise<PullRecordListResponse> {
  return apiRequest<PullRecordListResponse>('/api/v1/distribution/pulls', { signal })
}

export function usePulls(enabled: boolean) {
  return useQuery({
    queryKey: PULLS_KEY,
    queryFn: ({ signal }) => listPulls(signal),
    enabled,
    staleTime: 5_000,
  })
}
