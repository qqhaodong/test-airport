import type { CheckEvidence, PurityScore, RunNodeResult } from '@ipcheck/contracts'

/**
 * 节点最新检查结果的展示口径（Word 表7 / 表8）。
 *
 * 全部规则只做「如实转译」：引擎给什么证据就说什么话，
 * 没有证据（undefined / 空任务历史）一律「未检查」或「—」，不猜不补。
 */

/** 表7 状态列：三态映射（正常=可用，跳过=已跳过，其余异常=超时）+ 未检测。 */
export type OverallState = '可用' | '已跳过' | '超时' | '未检测'

export function nodeOverallState(result: RunNodeResult | undefined): {
  label: OverallState
  /** ok=绿、跳过=灰、异常=橙（与设计 token 的 tone 对应）。 */
  tone: 'ok' | 'muted' | 'warn'
  /** 鼠标悬停 / 读屏的完整原因（真实状态 + 节点级失败原因）。 */
  title: string
} {
  if (!result) {
    // Word 表7 三态映射只作用于「有检查结果」的节点；从没检查过的节点
    // 如实显示「未检测」，不得把「没测」算成「超时」。
    return { label: '未检测', tone: 'muted', title: '还没有检查记录' }
  }
  if (result.error) {
    return { label: '已跳过', tone: 'muted', title: `节点未参与检查：${result.error}` }
  }
  if (result.status === 'ok') {
    return { label: '可用', tone: 'ok', title: '本次检查结论：可用' }
  }
  return {
    label: '超时',
    tone: 'warn',
    title: `本次检查结论异常（${result.status}），按三态口径显示为超时`,
  }
}

/** 表8 AI 八态口径的展示态。 */
export type ServiceState =
  | '可用'
  | '区域受限'
  | '风控'
  | '超时'
  | 'TLS 失败'
  | 'DNS 失败'
  | '已跳过'
  | '本次未检查'

/**
 * 单个服务的判定 → 八态。
 *
 * 引擎侧证据：status(ok/restricted/blocked/unknown) + detail（transportDetail
 * 的中文串，如「网络超时」「TLS 校验失败」）。unknown 时按 detail 关键字细分，
 * 关键字都不命中就归「超时」（三态口径里其余异常的兜底）。
 */
export function serviceState(evidence: CheckEvidence | undefined, skipped: boolean): ServiceState {
  if (skipped && !evidence) return '已跳过'
  if (!evidence) return '本次未检查'
  switch (evidence.status) {
    case 'ok':
      return '可用'
    case 'restricted':
      return '区域受限'
    case 'blocked':
      return '风控'
  }
  const detail = evidence.detail ?? ''
  if (/TLS|tls|certificate/.test(detail)) return 'TLS 失败'
  if (/DNS|dns|解析|no such host|lookup/.test(detail)) return 'DNS 失败'
  return '超时'
}

/** 表7 AI 徽标的点亮规则：可用=亮、区域受限=警示、其余=灰。 */
export function badgeTone(state: ServiceState): 'ok' | 'warn' | 'muted' {
  if (state === '可用') return 'ok'
  if (state === '区域受限' || state === '风控') return 'warn'
  return 'muted'
}

/** 表7「Google」列：延迟毫秒（未知显示 —）。 */
export function latencyText(evidence: CheckEvidence | undefined): string {
  if (!evidence || evidence.status !== 'ok' || !Number.isFinite(evidence.latencyMs)) return '—'
  return `${evidence.latencyMs} ms`
}

/** 表7「速度」列：Mbps（未测速显示 —）。 */
export function speedText(evidence: CheckEvidence | undefined): string {
  if (!evidence || !Number.isFinite(evidence.mbps ?? NaN)) return '—'
  const mbps = evidence.mbps as number
  return `${mbps >= 100 ? Math.round(mbps) : mbps.toFixed(1)} Mbps`
}

/** 表7「出口」列：最近一次检查的出口 IP（无记录显示 —）。 */
export function exitIpText(result: RunNodeResult | undefined): string {
  return result?.exitIp?.ip || '—'
}

/** 表7「漂移」标记：本次出口与上次不同才亮，没得比就不显示（不编造「一致」）。 */
export function driftChanged(result: RunNodeResult | undefined): boolean {
  return result?.drift?.changed === true
}

/** 表7「纯净分」列：推荐报告里的纯净分（未检测显示 —，有限口径带上限）。 */
export function purityCellText(purity: PurityScore | undefined): string {
  if (!purity || !purity.measured) return '—'
  return purity.limited ? `≤${purity.score}` : `${purity.score}`
}

/** 表7「纯净分」列悬停评级文案（与表9 评级同口径）。 */
export function purityRatingHint(purity: PurityScore | undefined): string {
  if (!purity || !purity.measured) return '未检测纯净度'
  const base = purity.limited ? `评级上限 ${purity.rating}（还有维度未测量）` : `评级 ${purity.rating}`
  return base
}

/** 表7 AI 筛选的命中规则（表6 AI 状态筛选）。 */
export function matchesAiFilter(
  filter: string,
  result: RunNodeResult | undefined,
): boolean {
  if (filter === '' || filter === '全部 AI 状态') return true
  const chatgpt = serviceState(result?.ai?.chatgpt, false)
  const claude = serviceState(result?.ai?.claude, false)
  const gemini = serviceState(result?.ai?.gemini, false)
  const allOk = chatgpt === '可用' && claude === '可用' && gemini === '可用'
  switch (filter) {
    case 'AI 全可用':
      return allOk
    case 'ChatGPT 可用':
      return chatgpt === '可用'
    case 'Claude 可用':
      return claude === '可用'
    case 'Gemini 可用':
      return gemini === '可用'
    case '含区域受限':
      return [chatgpt, claude, gemini].some((state) => state === '区域受限' || state === '风控')
  }
  return true
}

/** 表8 流媒体（地区级）判定文案：Netflix 三态，Disney+/YouTube 二态。 */
export function streamingText(
  service: 'netflix' | 'disney' | 'youtube',
  evidence: CheckEvidence | undefined,
): string {
  if (!evidence) return '本次未检查'
  switch (evidence.status) {
    case 'ok':
      return service === 'netflix' ? '地区级全开放' : '支持'
    case 'restricted':
      return service === 'netflix' ? '仅自制内容' : '不支持'
    case 'blocked':
      return service === 'netflix' ? '不支持' : '不支持'
  }
  return service === 'netflix' ? '不支持（未测出结论）' : '不支持（未测出结论）'
}

/** 表17 节点列：按地区代码推导旗帜（无效代码如实返回空串）。 */
export function regionFlag(region: string | undefined): string {
  if (!region || !/^[A-Z]{2}$/.test(region)) return ''
  return String.fromCodePoint(
    ...region.split('').map((char) => 0x1f1e6 + (char.charCodeAt(0) - 65)),
  )
}

/** 表11 更新频率五选项（cron 与引擎五段式校验一致；空串=手动更新）。 */
export const SUBSCRIPTION_CRON_OPTIONS = [
  { label: '手动更新', cron: '' },
  { label: '每 6 小时', cron: '0 */6 * * *' },
  { label: '每 12 小时', cron: '0 */12 * * *' },
  { label: '每天 02:00', cron: '0 2 * * *' },
  { label: '每周一 03:00', cron: '0 3 * * 1' },
] as const
