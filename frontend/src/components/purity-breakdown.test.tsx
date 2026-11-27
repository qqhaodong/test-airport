import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import type { PurityScore } from '@ipcheck/contracts'
import { PurityBreakdown } from './purity-breakdown'

/**
 * 纯净度拆解（Word 表9）：纯净分 / 评级 / IP 类型 / 评分拆解 / 最终得分。
 *
 * 四条渲染纪律：
 *  1. 顶部纯净分与底部「最终得分」必须是同一个数（服务端保证 score==finalScore）；
 *  2. 未测量的维度显示「未测量」，不得显示成「未命中」；
 *  3. 还有维度未测量时，分数与评级都是上限（≤N、评级（上限）），
 *     不能把部分证据写成确定的 100 分 / 极净；
 *  4. 旧响应缺 breakdown/measured 时按「未测量」渲染六行，不崩、不猜满分。
 */

function item(overrides: Partial<PurityScore['breakdown'][number]> = {}) {
  return {
    key: 'dnsbl',
    label: 'DNSBL 命中（−8/条）',
    status: 'hit',
    measured: true,
    count: 3,
    unitDeduct: 8,
    deducted: 24,
    detail: '命中 3 条名单',
    ...overrides,
  }
}

function purity(overrides: Partial<PurityScore> = {}): PurityScore {
  return {
    score: 76,
    finalScore: 76,
    measured: true,
    available: true,
    limited: false,
    rating: '干净',
    ratingKey: 'clean',
    ipType: 'datacenter',
    ipTypeLabel: '机房 IP',
    basis: [],
    deductions: ['机房 ASN（−25）：AS15169'],
    unmeasured: [],
    breakdown: [
      item({ key: 'datacenter-asn', label: '机房 ASN（−25）', status: 'hit', count: 1, unitDeduct: 25, deducted: 25 }),
      item(),
      item({ key: 'tor-exit', label: 'Tor 出口记录（−20）', status: 'miss', count: 1, unitDeduct: 20, deducted: 0 }),
    ],
    ...overrides,
  }
}

describe('PurityBreakdown', () => {
  it('六维全部实测时给出确定分数、评级与逐条拆解', () => {
    render(<PurityBreakdown purity={purity()} />)

    expect(screen.getByTestId('purity-score').textContent).toBe('76')
    expect(screen.getByTestId('purity-rating').textContent).toContain('干净')
    expect(screen.getByTestId('purity-ip-type').textContent).toContain('机房 IP')
    expect(screen.queryByTestId('purity-limited')).toBeNull()
    expect(screen.getByText('−25')).toBeTruthy()
    expect(screen.getByText('−24')).toBeTruthy()
    expect(screen.getByText('已测量 · 命中 3 条')).toBeTruthy()
  })

  it('最终得分与顶部纯净分一致', () => {
    render(<PurityBreakdown purity={purity()} />)

    expect(screen.getByTestId('purity-final-score').textContent).toBe(
      screen.getByTestId('purity-score').textContent,
    )
    expect(screen.getAllByText('76')).toHaveLength(2)
  })

  it('未测量维度标成「未测量」，不冒充未命中', () => {
    render(
      <PurityBreakdown
        purity={purity({
          limited: true,
          unmeasured: ['Tor 出口记录（−20）'],
          breakdown: [item({ key: 'tor-exit', label: 'Tor 出口记录（−20）', status: 'unknown', measured: false, count: 0, unitDeduct: 20, deducted: 0 })],
        })}
      />,
    )

    // 未测量的维度（含被补齐的其余维度）都标成「未测量」
    expect(screen.getAllByText('未测量').length).toBeGreaterThan(0)
    expect(screen.queryByText('已测量 · 未命中')).toBeNull()
    // 未测量维度不产生扣分，显示占位符而不是 0 分结论
    expect(screen.getAllByText('—').length).toBeGreaterThan(0)
  })

  // UI-02：只有基础纯度实测、另外五维未测量时，不能写成「100 · 极净」。
  it('部分证据只给上限：≤100 与「极净（上限）」', () => {
    render(
      <PurityBreakdown
        purity={purity({
          score: 100,
          finalScore: 100,
          limited: true,
          rating: '极净',
          ratingKey: 'extreme-clean',
          deductions: [],
          unmeasured: ['机房 ASN（−25）', 'DNSBL 命中（−8/条）', 'Tor 出口记录（−20）', '滥用投诉（−15/条）', '注册国与出口一致性（−10）'],
        })}
      />,
    )

    expect(screen.getByTestId('purity-score').textContent).toBe('≤100')
    expect(screen.getByTestId('purity-final-score').textContent).toBe('≤100')
    expect(screen.getByTestId('purity-rating').textContent).toContain('极净（上限）')
    expect(screen.getByTestId('purity-limited').textContent).toContain('5 维未测量')
    expect(screen.getByText(/均为上限/)).toBeTruthy()
    // 不得出现没有限定词的「100」结论
    expect(screen.queryByText('100')).toBeNull()
  })

  it('六维全部未测量时显示「—」，不给确定分数', () => {
    render(
      <PurityBreakdown
        purity={purity({
          score: 0,
          finalScore: 0,
          measured: false,
          available: false,
          limited: false,
          rating: '—',
          ratingKey: 'unknown',
          ipType: 'unknown',
          ipTypeLabel: '未知（未测量）',
          deductions: [],
          unmeasured: ['机房 ASN（−25）', 'DNSBL 命中（−8/条）'],
          breakdown: [item({ status: 'unknown', measured: false, count: 0, deducted: 0 })],
        })}
      />,
    )

    expect(screen.getByTestId('purity-score').textContent).toBe('—')
    expect(screen.getByTestId('purity-final-score').textContent).toBe('—')
    expect(screen.getByTestId('purity-rating').textContent).toContain('—')
    expect(screen.getByText(/六维数据全部未测量/)).toBeTruthy()
    expect(screen.queryByText('0')).toBeNull()
  })

  // UI-01：旧响应只有 {score, available, limited, basis, deductions, unmeasured}。
  it('旧响应缺 breakdown/measured 不崩，按六行未测量渲染', () => {
    const legacy = {
      score: 100,
      available: true,
      limited: true,
      basis: ['两个独立接口出口一致'],
      deductions: [],
      unmeasured: ['机房 ASN（−25）'],
    } as unknown as PurityScore

    render(<PurityBreakdown purity={legacy} />)

    // 六行固定拆解都在
    for (const label of ['机房 ASN（−25）', 'DNSBL 命中（−8/条）', 'Tor 出口记录（−20）', '滥用投诉（−15/条）', '注册国与出口一致性（−10）']) {
      expect(screen.getByText(label)).toBeTruthy()
    }
    // 缺六维证据 → 没有确定分数（不把旧响应的 100 当成干净）
    expect(screen.getByTestId('purity-score').textContent).toBe('—')
    expect(screen.getByText(/六维数据全部未测量/)).toBeTruthy()
  })

  it('旧响应完全缺字段时也不崩', () => {
    render(<PurityBreakdown purity={undefined} />)

    expect(screen.getByTestId('purity-score').textContent).toBe('—')
    expect(screen.getByText('IP 类型 未知（未测量）')).toBeTruthy()
  })

  it('无扣分项时给出明确文案而不是空白', () => {
    render(<PurityBreakdown purity={purity({ deductions: [] })} />)

    expect(screen.getByText('暂无扣分项')).toBeTruthy()
  })
})
