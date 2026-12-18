import type { ConfigStale, ProxyNode } from '@ipcheck/contracts'

/**
 * 配置修订失效（configStale）与节点参数不完整（needsRefresh）的展示口径。
 *
 * 两条诚实话（与后端契约注释同源）：
 *  - configStale 说的是「这条检查结果/推荐跑在旧参数上」——历史快照不可改写，
 *    也不把过期状态映射成节点故障或系统故障；出路是重新体检。
 *  - needsRefresh 说的是「节点自身还没有完整执行参数」——出路是重新拉取订阅
 *    或重新导入，而不是重新体检（体检也测不出缺参数）。
 * 后端字段缺省（历史数据/旧快照）一律按「没有该状态」处理，不编造提示。
 */

/** ConfigStale.message 的兜底文案（后端缺省 message 时也不得空着不提示）。 */
export const CONFIG_STALE_FALLBACK_MESSAGE = '节点参数已更新，需重新体检'

/** 判断一个节点是否有配置修订失效的检查结果；缺省/空串修订记录不算。 */
export function staleFor(
  staleById: Record<string, ConfigStale> | undefined,
  nodeId: string,
): ConfigStale | undefined {
  return staleById?.[nodeId]
}

/** 取一条失效记录的提示文案；没有记录返回 null（不显示）。 */
export function staleMessage(stale: ConfigStale | undefined): string | null {
  if (!stale) return null
  return stale.message || CONFIG_STALE_FALLBACK_MESSAGE
}

/** 失效节点总数（空对象/缺省一律 0，不给 undefined 溜进界面）。 */
export function staleCount(staleById: Record<string, ConfigStale> | undefined): number {
  return Object.keys(staleById ?? {}).length
}

/**
 * 节点参数不完整的提示：needsRefresh=true 才提示，文案优先用后端
 * refreshReason（只说缺什么、该做什么）；缺省给固定兜底，不编造细节。
 */
export function needsRefreshHint(node: Pick<ProxyNode, 'needsRefresh' | 'refreshReason'>): string | null {
  if (!node.needsRefresh) return null
  return node.refreshReason || '该节点还没有完整执行参数，需重新拉取订阅获取。'
}
