import type { NetworkStatusResponse } from '@ipcheck/contracts'
import { apiRequest } from './client'

/**
 * 本机联网状态（PRD 5.1.1（1）②）。
 *
 * 引擎侧只枚举本机网络接口：不改系统代理 / DNS / 路由，也不向公网发任何请求。
 * 因此这里拿到的是「本机有没有可用的网络连接」，不是「节点通不通」。
 * 请求失败按 unknown 处理——「问不到」不等于「离线」，不能凭空弹确认。
 */
export const NETWORK_STATUS_KEY = ['network', 'status'] as const

export function getNetworkStatus(signal?: AbortSignal): Promise<NetworkStatusResponse> {
  return apiRequest<NetworkStatusResponse>('/api/v1/network/status', { signal })
}
