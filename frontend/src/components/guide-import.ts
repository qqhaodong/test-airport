import type {
  ImportSubscriptionRequest,
  ImportSubscriptionResponse,
  SubscriptionNetworkMode,
} from '@ipcheck/contracts'
import { MAX_SUBSCRIPTION_BYTES } from '@ipcheck/contracts'
import { describeSubscriptionFailure } from '../api/subscription-errors'
import type { SubscriptionFailure } from '../api/subscription-errors'
import { describeSourceAccounting } from './import-accounting'
import { validateRemoteUrl } from './import-subscription-dialog'

/**
 * 首检导入的批量模型（纯逻辑，不依赖 React）。
 *
 * 口径：
 *  - 一批只提交当前导入方式；每一项各走一次现有单来源接口 POST /api/v1/subscriptions，
 *    逐项记录成败。成功项锁定，之后的「下一步」/重试绝不重复提交。
 *  - 失败原因与汇总只用脱敏来源：订阅链接只保留协议与主机，路径与查询串里的
 *    token 一律不进界面；原因文本沿用导入弹窗同一套分类与脱敏。
 *  - 文件用完整文件名（含扩展名）作订阅名；链接与粘贴不传名称，交给引擎按来源命名。
 */

export type ImportItemStatus = 'idle' | 'pending' | 'success' | 'failed'

/** 成功项的展示摘要：只含引擎返回的订阅名与账目，不含来源地址。 */
export interface ImportOutcome {
  subscriptionName: string
  imported: number
  accounting: string
  /** 系统代理通道不可用，已自动改用直连完成导入。 */
  viaDirect?: boolean
}

interface ImportItemBase {
  id: string
  clientRequestId: string
  status: ImportItemStatus
  failure?: SubscriptionFailure
  outcome?: ImportOutcome
}

export interface UrlImportItem extends ImportItemBase {
  kind: 'url'
  url: string
  /**
   * 网络模式。默认不带（引擎按「系统代理」处理）；只有用户在失败卡片上明确点了
   * 「改用直连重试」才会变成 'direct'。引擎不会自己降级。
   */
  networkMode?: SubscriptionNetworkMode
}

export interface FileImportItem extends ImportItemBase {
  kind: 'file'
  fileName: string
  size: number
  /** 名称 + 大小 + 修改时间：同一个文件被重复选择时去重。 */
  fingerprint: string
  /** 读取中、超限或读取失败时为 null：这类条目不能提交。 */
  content: string | null
  /**
   * 正在异步读取文本（File.text()）。选中即入列表并标记读取中：读取结束前整页
   * 不能继续，避免「下一步」在读完之前用已有节点开跑、把刚选的文件漏掉。
   */
  reading?: boolean
}

export interface PasteImportItem extends ImportItemBase {
  kind: 'paste'
  content: string
}

export type ImportItem = UrlImportItem | FileImportItem | PasteImportItem

export type ImportItemPatch = Partial<Pick<ImportItemBase, 'status' | 'failure' | 'outcome' | 'clientRequestId'>> & {
  networkMode?: SubscriptionNetworkMode
}

/** 4 MiB：与引擎导入路由的内容上限一致（MAX_SUBSCRIPTION_BYTES）。 */
export const SUBSCRIPTION_LIMIT_LABEL = `${MAX_SUBSCRIPTION_BYTES / 1024 / 1024} MiB`

let sequence = 0

export function nextImportItemId(prefix: string): string {
  sequence += 1
  return `${prefix}-${sequence}`
}

export function newUrlItem(url = ''): UrlImportItem {
  return { id: nextImportItemId('url'), clientRequestId: crypto.randomUUID(), kind: 'url', url, status: 'idle' }
}

export function newPasteItem(): PasteImportItem {
  return { id: nextImportItemId('paste'), clientRequestId: crypto.randomUUID(), kind: 'paste', content: '', status: 'idle' }
}

/**
 * 订阅链接的脱敏标签：只保留协议与主机，路径、查询串（token）与片段一律换成 `/***`。
 * 解析不了的输入不回显原文，统一叫「订阅链接」。
 */
export function redactedUrlLabel(raw: string): string {
  try {
    const parsed = new URL(raw.trim())
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return '订阅链接'
    const hasMore = parsed.pathname !== '/' || parsed.search !== '' || parsed.hash !== ''
    return `${parsed.protocol}//${parsed.host}${hasMore ? '/***' : ''}`
  } catch {
    return '订阅链接'
  }
}

/** 失败汇总与读屏里用的来源名：链接脱敏、文件用完整文件名、粘贴不回显内容。 */
export function importSourceLabel(item: ImportItem): string {
  if (item.kind === 'url') return redactedUrlLabel(item.url)
  if (item.kind === 'file') return item.fileName
  return '粘贴内容'
}

/**
 * 逐行校验订阅链接：空行不算错误（提交时忽略），格式不合规与同批重复各自说明。
 * 已导入的行不再校验——它们已经锁定，不会再次提交。
 */
export function urlItemProblem(items: readonly UrlImportItem[], index: number): string | null {
  const item = items[index]
  if (!item || item.status === 'success') return null
  const value = item.url.trim()
  if (!value) return null
  const invalid = validateRemoteUrl(value)
  if (invalid) return invalid
  const duplicate = items.findIndex(
    (other, otherIndex) => otherIndex < index && other.url.trim() === value,
  )
  if (duplicate >= 0) return `与第 ${duplicate + 1} 条链接重复`
  return null
}

/** 系统代理解析通道不可用的两类错误：引导导入会自动改用直连重试一次。 */
const DIRECT_FALLBACK_CODES = new Set(['SUB_NETWORK_CAPABILITY_UNAVAILABLE', 'SUB_PROXY_UNAVAILABLE'])

/**
 * 该失败是否应自动改用直连：只对订阅链接、且还没用过直连的条目生效。
 * 换网络模式必须同时换 clientRequestId——引擎按整个请求体做幂等哈希，
 * 同一编号配不同 networkMode 会得到 409 IMPORT_REQUEST_CONFLICT。
 */
export function directFallbackFor(item: ImportItem, failure: SubscriptionFailure): UrlImportItem | null {
  if (item.kind !== 'url' || item.networkMode === 'direct') return null
  if (!DIRECT_FALLBACK_CODES.has(failure.code)) return null
  return { ...item, networkMode: 'direct', clientRequestId: crypto.randomUUID() }
}

export function utf8Bytes(text: string): number {
  return new TextEncoder().encode(text).length
}

export function formatMiB(bytes: number): string {
  return (bytes / 1024 / 1024).toFixed(1)
}

/** 本地就能判定的失败（超限 / 读不出文本）：不经过网络，也不提供重试。 */
export function localImportFailure(title: string, reason: string): SubscriptionFailure {
  return { code: 'LOCAL_INPUT', title, reason, actions: [], severity: 'input' }
}

/** 是否还能提交：已导入的锁定；文件读取中或读不到内容时不能提交。 */
export function isSubmittable(item: ImportItem): boolean {
  if (item.status === 'success' || item.status === 'pending') return false
  if (item.kind === 'url') return item.url.trim() !== ''
  if (item.kind === 'file') return !item.reading && item.content !== null
  return item.content.trim() !== ''
}

export function importRequestFor(item: ImportItem): ImportSubscriptionRequest {
  switch (item.kind) {
    case 'url':
      return {
        kind: 'url',
        url: item.url.trim(),
        clientRequestId: item.clientRequestId,
        ...(item.networkMode ? { networkMode: item.networkMode } : {}),
      }
    case 'file':
      return { kind: 'file', name: item.fileName, content: item.content ?? '', clientRequestId: item.clientRequestId }
    case 'paste':
      return { kind: 'paste', content: item.content, clientRequestId: item.clientRequestId }
  }
}

export interface ImportBatchResult {
  succeeded: number
  failed: number
}

/**
 * 顺序提交一批条目：每项一次单来源请求，逐项回报 pending → success / failed。
 * 顺序而非并发：本地引擎写同一个 SQLite，并发只会把失败原因搅成竞争错误。
 */
export async function runImportBatch(
  items: readonly ImportItem[],
  submit: (request: ImportSubscriptionRequest) => Promise<ImportSubscriptionResponse>,
  onUpdate: (id: string, patch: ImportItemPatch) => void,
): Promise<ImportBatchResult> {
  let succeeded = 0
  let failed = 0
  for (const item of items) {
    onUpdate(item.id, { status: 'pending', failure: undefined })
    let current: ImportItem = item
    for (;;) {
      try {
        const response = await submit(importRequestFor(current))
        succeeded += 1
        onUpdate(item.id, {
          status: 'success',
          failure: undefined,
          outcome: {
            subscriptionName: response.subscription.name,
            imported: response.imported,
            accounting: describeSourceAccounting(response),
            ...(current.kind === 'url' && current.networkMode === 'direct' && item.kind === 'url' && item.networkMode !== 'direct'
              ? { viaDirect: true }
              : {}),
          },
        })
        break
      } catch (error) {
        const failure = describeSubscriptionFailure(error)
        const fallback = directFallbackFor(current, failure)
        if (fallback) {
          current = fallback
          onUpdate(item.id, {
            status: 'pending',
            failure: undefined,
            networkMode: 'direct',
            clientRequestId: fallback.clientRequestId,
          })
          continue
        }
        failed += 1
        onUpdate(item.id, { status: 'failed', failure })
        break
      }
    }
  }
  return { succeeded, failed }
}

/**
 * 失败汇总：只用脱敏来源 + 分类标题（标题是固定文案，不含地址）。
 * 成功项单独计数，说明它们已保留、不会重复提交。
 */
export function importFailureSummary(items: readonly ImportItem[]): string | null {
  const failed = items.filter((item) => item.status === 'failed')
  if (failed.length === 0) return null
  const succeeded = items.filter((item) => item.status === 'success').length
  const parts = failed.map(
    (item) => `${importSourceLabel(item)}（${item.failure?.title ?? '导入失败'}）`,
  )
  const kept = succeeded > 0 ? `；已导入的 ${succeeded} 项已保留，不会重复提交` : ''
  return `${failed.length} 项导入失败：${parts.join('、')}${kept}。可重试失败项，或删除后继续。`
}
