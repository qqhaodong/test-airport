import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  BackupRestoreResponse,
  BackupSaveResponse,
  ScheduleCreateRequest,
  ScheduleEntry,
  ScheduleListResponse,
  ScheduleRunResponse,
  SettingsResponse,
  ClearProfilesResponse,
} from '@ipcheck/contracts'
import { apiRequest } from './client'

/**
 * M5：设置五组、定时任务（Cron）、备份恢复。
 *
 * 全部走真实 `apiRequest`；这里只拼路径、管缓存键与失效关系。
 * 设置是「全量覆盖」写：保存成功后就地用响应刷新，避免界面显示旧值。
 */

export const SETTINGS_KEY = ['m5', 'settings'] as const
export const SCHEDULES_KEY = ['m5', 'schedules'] as const

export function getSettings(signal?: AbortSignal): Promise<SettingsResponse> {
  return apiRequest<SettingsResponse>('/api/v1/settings', { signal })
}

export function useSettings(enabled: boolean) {
  return useQuery({
    queryKey: SETTINGS_KEY,
    queryFn: ({ signal }) => getSettings(signal),
    enabled,
    staleTime: 5_000,
  })
}

export function saveSettings(payload: SettingsResponse['settings']): Promise<SettingsResponse> {
  return apiRequest<SettingsResponse>('/api/v1/settings', {
    method: 'PUT',
    body: JSON.stringify(payload),
  })
}

export function useSaveSettings() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: saveSettings,
    onSuccess: (data) => {
      // 保存后权重可能影响推荐与导出，一并失效，避免各页各说各话。
      queryClient.setQueryData(SETTINGS_KEY, data)
      void queryClient.invalidateQueries({ queryKey: ['m4'] })
      void queryClient.invalidateQueries({ queryKey: ['engine', 'meta'] })
    },
  })
}

export function getSchedules(signal?: AbortSignal): Promise<ScheduleListResponse> {
  return apiRequest<ScheduleListResponse>('/api/v1/schedules', { signal })
}

export function useSchedules(enabled: boolean) {
  return useQuery({
    queryKey: SCHEDULES_KEY,
    queryFn: ({ signal }) => getSchedules(signal),
    enabled,
    // 调度状态会自己往前走，列表别缓存太久。
    staleTime: 5_000,
    refetchInterval: 30_000,
  })
}

export function createSchedule(payload: ScheduleCreateRequest): Promise<ScheduleEntry> {
  return apiRequest<ScheduleEntry>('/api/v1/schedules', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export function updateSchedule(
  id: string,
  payload: Partial<ScheduleCreateRequest>,
): Promise<ScheduleEntry> {
  return apiRequest<ScheduleEntry>(`/api/v1/schedules/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  })
}

export function deleteSchedule(id: string): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(`/api/v1/schedules/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
}

export function runScheduleNow(id: string): Promise<ScheduleRunResponse> {
  return apiRequest<ScheduleRunResponse>(`/api/v1/schedules/${encodeURIComponent(id)}/run`, {
    method: 'POST',
  })
}

export function useCreateSchedule() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: createSchedule,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: SCHEDULES_KEY })
    },
  })
}

export function useUpdateSchedule() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (variables: { id: string; patch: Partial<ScheduleCreateRequest> }) =>
      updateSchedule(variables.id, variables.patch),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: SCHEDULES_KEY })
    },
  })
}

export function useDeleteSchedule() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: deleteSchedule,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: SCHEDULES_KEY })
    },
  })
}

export function useRunScheduleNow() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: runScheduleNow,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: SCHEDULES_KEY })
    },
  })
}

/**
 * 备份是「下载一个 JSON 文件」。
 *
 * 引擎返回的就是备份对象本身；这里再序列化一次只是为了拿到字符串去写文件，
 * 不增删任何字段——下载到的东西必须和接口返回的一模一样。
 */
export function getBackup(signal?: AbortSignal): Promise<unknown> {
  return apiRequest<unknown>('/api/v1/backup', { signal })
}

export function restoreBackup(payload: unknown): Promise<BackupRestoreResponse> {
  return apiRequest<BackupRestoreResponse>('/api/v1/backup/restore', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

/** 让引擎把备份写进数据目录（0600/0700）；渲染层不碰文件系统。 */
export function saveBackup(): Promise<BackupSaveResponse> {
  return apiRequest<BackupSaveResponse>('/api/v1/backup/save', { method: 'POST' })
}

/** 清理 IP 画像缓存（表35 危险操作；界面负责二次确认）。 */
export function clearProfiles(): Promise<ClearProfilesResponse> {
  return apiRequest<ClearProfilesResponse>('/api/v1/settings/cache/clear-profiles', {
    method: 'POST',
  })
}

export function useClearProfiles() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => clearProfiles(),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: SETTINGS_KEY })
      void queryClient.invalidateQueries({ queryKey: ['m4'] })
    },
  })
}

export function useSaveBackup() {
  return useMutation({ mutationFn: saveBackup })
}

export function useRestoreBackup() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: restoreBackup,
    onSuccess: (data) => {
      queryClient.setQueryData(SETTINGS_KEY, data.settings)
      void queryClient.invalidateQueries({ queryKey: SCHEDULES_KEY })
      void queryClient.invalidateQueries({ queryKey: ['m4'] })
      void queryClient.invalidateQueries({ queryKey: ['engine', 'meta'] })
    },
  })
}
