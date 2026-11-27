import type { PurityBreakdownItem, PurityScore } from '@ipcheck/contracts'

/**
 * 纯净度评分的运行时归一化（防御旧响应 / 缺字段）。
 *
 * 为什么需要它：TS 类型只在编译期生效，接口返回的是运行期 JSON。
 * 上一版推荐响应里的 purity 只有 {score, available, limited, basis, deductions,
 * unmeasured}，没有 breakdown/measured/rating/ipType——直接 `.map` 会抛
 * 「Cannot read properties of undefined」，整张候选卡片连同页面一起白屏。
 *
 * 归一化纪律：
 *  1. 六维永远输出固定六行（缺失的维度按「未测量」补齐），顺序与 Word 表9 一致；
 *  2. 缺 `measured` 时不推断「干净」：没有六维证据就是没有确定分数（显示「—」）；
 *  3. 分数夹在 [0,100]（服务端已饱和，这里再兜一次，防止旧数据带出 108 分）；
 *  4. 缺 `limited` 时按「有未测量维度」推导——上限语义宁可保守。
 */

interface DimensionSpec {
  key: string
  label: string
  unitDeduct: number
}

/** 六维固定清单（Word 表9 扣分口径）。 */
const DIMENSIONS: readonly DimensionSpec[] = [
  { key: 'datacenter-asn', label: '机房 ASN（−25）', unitDeduct: 25 },
  { key: 'proxy-vpn', label: '代理 / VPN 特征（−30）', unitDeduct: 30 },
  { key: 'dnsbl', label: 'DNSBL 命中（−8/条）', unitDeduct: 8 },
  { key: 'tor-exit', label: 'Tor 出口记录（−20）', unitDeduct: 20 },
  { key: 'abuse', label: '滥用投诉（−15/条）', unitDeduct: 15 },
  { key: 'reg-country', label: '注册国与出口一致性（−10）', unitDeduct: 10 },
] as const

export const PURITY_UNKNOWN_LABEL = '未知（未测量）'

function asRecord(value: unknown): Record<string, unknown> {
  return typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {}
}

function asStringArray(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value.filter((item): item is string => typeof item === 'string' && item.length > 0)
}

function asBoolean(value: unknown): boolean | undefined {
  return typeof value === 'boolean' ? value : undefined
}

function asText(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function clampScore(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) return 0
  const rounded = Math.round(value)
  if (rounded < 0) return 0
  if (rounded > 100) return 100
  return rounded
}

function normalizeRow(raw: unknown, spec: DimensionSpec): PurityBreakdownItem {
  const row = asRecord(raw)
  const status = asText(row.status) || 'unknown'
  const measured = asBoolean(row.measured) ?? false
  const count = typeof row.count === 'number' && Number.isFinite(row.count) ? Math.max(0, row.count) : 0
  const unitDeduct =
    typeof row.unitDeduct === 'number' && Number.isFinite(row.unitDeduct) && row.unitDeduct >= 0
      ? row.unitDeduct
      : spec.unitDeduct
  const deductedRaw =
    typeof row.deducted === 'number' && Number.isFinite(row.deducted) ? Math.round(row.deducted) : 0
  const deducted = measured ? Math.min(Math.max(deductedRaw, 0), 100) : 0
  return {
    key: spec.key,
    label: asText(row.label) || spec.label,
    status,
    measured,
    count: measured ? count : 0,
    unitDeduct,
    deducted,
    detail: asText(row.detail),
  }
}

/**
 * 把任意形态的 purity 归一成完整的 PurityScore。
 *
 * 旧响应（缺 breakdown/measured/rating/ipType）会得到「六行未测量 + 分数 —」，
 * 也就是「没有证据」，而不是把它当成 100 分 / 极净。
 */
export function normalizePurityScore(input: unknown): PurityScore {
  const raw = asRecord(input)
  const rawRows = Array.isArray(raw.breakdown) ? raw.breakdown : []
  const byKey = new Map<string, unknown>()
  for (const row of rawRows) {
    const key = asText(asRecord(row).key)
    if (key) byKey.set(key, row)
  }
  // 固定六行：后端少的维度按未测量补齐，后端多的未知维度忽略（不是六维口径）。
  const breakdown = DIMENSIONS.map((spec) => normalizeRow(byKey.get(spec.key), spec))

  const measuredFromRows = breakdown.some((row) => row.measured)
  const measured = asBoolean(raw.measured) ?? measuredFromRows
  const unmeasured = asStringArray(raw.unmeasured)
  const unmeasuredLabels =
    unmeasured.length > 0
      ? unmeasured
      : breakdown.filter((row) => !row.measured).map((row) => row.label)
  // 有未测量维度 → 分数/评级只是上限；全未测量 → 没有分数。
  const limited = measured ? (asBoolean(raw.limited) ?? unmeasuredLabels.length > 0) : false

  const score = measured ? clampScore(raw.score) : 0
  const rating = measured ? asText(raw.rating) || '—' : '—'
  const ratingKey = measured ? asText(raw.ratingKey) || 'unknown' : 'unknown'

  return {
    score,
    // 表9「最终得分」与顶部纯净分一致：直接复用同一个数，不另算一套。
    finalScore: score,
    measured,
    available: asBoolean(raw.available) ?? false,
    limited,
    rating,
    ratingKey,
    ipType: asText(raw.ipType) || 'unknown',
    ipTypeLabel: asText(raw.ipTypeLabel) || PURITY_UNKNOWN_LABEL,
    basis: asStringArray(raw.basis),
    deductions: asStringArray(raw.deductions),
    unmeasured: unmeasuredLabels,
    breakdown,
  }
}

/** 顶部纯净分 / 汇总行共用的文本：未测量「—」，有限口径「≤N」。 */
export function purityScoreText(purity: PurityScore): string {
  if (!purity.measured) return '—'
  return purity.limited ? `≤${purity.score}` : String(purity.score)
}

/** 评级文本：有限口径时明确标成上限，避免「100 · 极净」这种确定语气。 */
export function purityRatingText(purity: PurityScore): string {
  if (!purity.measured) return '—'
  if (!purity.rating || purity.rating === '—') return '—'
  return purity.limited ? `${purity.rating}（上限）` : purity.rating
}
