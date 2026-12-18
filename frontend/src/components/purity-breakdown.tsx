import type { PurityBreakdownItem, PurityScore } from '@ipcheck/contracts'
import { normalizePurityScore, purityRatingText, purityScoreText } from '../lib/purity'

/**
 * 纯净度评分拆解（Word 表9「节点详情 - 纯净度 Tab」）。
 *
 * 四段结构，字段与表9 逐行对应：
 *  1. 顶部：纯净分（未检测显示「—」）+ 评级 + IP 类型；
 *  2. 中部：六维评分拆解，逐条给出「命中 N 条 → −X」；
 *  3. 扣分说明：没有扣分时显示「暂无扣分项」；
 *  4. 汇总行：最终得分，与顶部纯净分同一个字段（服务端保证恒等）。
 *
 * 两条展示纪律：
 *  - 未测量的维度显示「未测量」：未知既不是「未命中」，也不能拿满分糊过去；
 *  - 还有维度未测量时，分数与评级都是**上限**（显示「≤100」「极净（上限）」），
 *    不能把部分证据写成确定的 100 分 / 极净。
 */

function measurementText(item: PurityBreakdownItem): string {
  if (!item.measured) {
    return item.status === 'stale-hit' || item.status === 'stale-miss' ? '未测量（名单陈旧）' : '未测量'
  }
  if (item.status === 'miss') {
    return '已测量 · 未命中'
  }
  if (item.count > 1) {
    return `已测量 · 命中 ${item.count} 条`
  }
  return '已测量 · 命中'
}

function deductText(item: PurityBreakdownItem): string {
  if (!item.measured) {
    return '—'
  }
  return item.deducted > 0 ? `−${item.deducted}` : '0'
}

export interface PurityBreakdownProps {
  /** 接口返回的原始对象：允许缺字段（旧响应），组件内部归一化。 */
  purity: PurityScore | null | undefined
  /** 屏幕阅读器用的区块名，默认「纯净度评分」。 */
  label?: string
}

export function PurityBreakdown({ purity: raw, label }: PurityBreakdownProps) {
  const purity = normalizePurityScore(raw)
  // 未测量 → 「—」；有限口径 → 「≤N」（未测量维度只可能扣分，所以是上限）。
  const scoreText = purityScoreText(purity)
  const ratingText = purityRatingText(purity)
  return (
    <section className="app-purity" aria-label={label ?? '纯净度评分'}>
      <div className="app-purity__head">
        <span className="app-purity__score" data-testid="purity-score">
          {scoreText}
        </span>
        <span className="app-muted app-purity__unit">/100</span>
        <span className="app-tag" data-testid="purity-rating">
          评级 {ratingText}
        </span>
        <span className="app-tag" data-testid="purity-ip-type">
          IP 类型 {purity.ipTypeLabel}
        </span>
        {purity.measured && purity.limited && (
          <span className="app-tag" data-testid="purity-limited">
            有限口径 · {purity.unmeasured.length} 维未测量
          </span>
        )}
      </div>

      {!purity.measured ? (
        <p className="app-muted">六维数据全部未测量，本次没有确定纯净分（不按满分或 0 分计）。</p>
      ) : (
        purity.limited && (
          <p className="app-muted">
            {`未测量维度只可能扣分、不会加分，因此 ${scoreText} 分与「${ratingText}」均为上限；补测后可能更低。`}
          </p>
        )
      )}

      <ul className="app-purity__list" aria-label="评分拆解">
        {purity.breakdown.map((item) => (
          <li className="app-purity__row" key={item.key}>
            <span className="app-purity__label">{item.label}</span>
            <span className={item.measured ? 'app-purity__state' : 'app-purity__state is-unmeasured'}>
              {measurementText(item)}
            </span>
            <span className="app-purity__deduct mono">{deductText(item)}</span>
          </li>
        ))}
      </ul>

      {purity.deductions.length > 0 ? (
        <ul className="app-purity__reasons" aria-label="扣分说明">
          {purity.deductions.map((deduction) => (
            <li key={deduction}>{deduction}</li>
          ))}
        </ul>
      ) : (
        <p className="app-muted">暂无扣分项</p>
      )}

      {purity.measured && purity.limited && (
        <p className="app-muted">有限口径：{purity.unmeasured.join('、')} 未测量，不计入扣分。</p>
      )}

      <div className="app-purity__total">
        <span>最终得分</span>
        <span className="mono" data-testid="purity-final-score">
          {scoreText}
        </span>
      </div>
    </section>
  )
}
