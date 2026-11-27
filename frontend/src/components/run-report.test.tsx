import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import type { PurityScore, RunJob } from '@ipcheck/contracts'
import { RunReport } from './run-report'

/**
 * 单次检查报告测试（Word 表15-17 / 屏 24/25）：
 * - 表15 六项 KPI 由真实结果计算，分母按「已跳过不计」；
 * - 表17 明细筛选/搜索/分页可用；未知值显示「本次未检查」或「—」；
 * - 节点明细四分区可复核，报告永不展示真实凭据。
 */

function makeJob(overrides: Partial<RunJob> = {}): RunJob {
  return {
    id: 'run_r1',
    status: 'done',
    createdAt: '2026-11-05T07:00:00+08:00',
    startedAt: '2026-11-05T07:00:00+08:00',
    finishedAt: '2026-11-05T07:00:04+08:00',
    total: 3,
    completed: 3,
    speedTest: true,
    checkItems: ['ai', 'streaming', 'purity', 'speed'],
    results: [
      {
        nodeId: 'node-hk',
        nodeName: '香港-01',
        protocol: 'ss',
        status: 'ok',
        exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.7', httpStatus: 200 },
        google: { status: 'ok', latencyMs: 120, httpStatus: 204 },
        purity: { status: 'ok', latencyMs: 210, httpStatus: 200, detail: '双接口一致' },
        ai: {
          chatgpt: { status: 'ok', latencyMs: 300, httpStatus: 200 },
          claude: { status: 'ok', latencyMs: 280, httpStatus: 200 },
          gemini: { status: 'ok', latencyMs: 260, httpStatus: 200 },
        },
        streaming: { netflix: { status: 'restricted', latencyMs: 400, httpStatus: 404 } },
        speed: { status: 'ok', latencyMs: 900, mbps: 42.5, httpStatus: 200 },
        durationMs: 1500,
      },
      {
        nodeId: 'node-jp',
        nodeName: '日本-02',
        protocol: 'vmess',
        status: 'unknown',
        durationMs: 12,
        error: '内核未安装：版本锁缺少官方 sha256，未下载',
      },
      {
        nodeId: 'node-us',
        nodeName: '美国-03',
        protocol: 'trojan',
        status: 'blocked',
        google: { status: 'blocked', latencyMs: 80, httpStatus: 403 },
        exitIp: { status: 'blocked', latencyMs: 80, httpStatus: 403 },
        durationMs: 300,
      },
    ],
    ...overrides,
  }
}

const PURITY: Record<string, PurityScore> = {
  'node-hk': {
    score: 86,
    finalScore: 86,
    measured: true,
    available: true,
    limited: false,
    rating: '干净',
    ratingKey: 'clean',
    ipType: 'datacenter',
    ipTypeLabel: '机房 IP',
    basis: [],
    deductions: [],
    unmeasured: [],
    breakdown: [],
  },
}

describe('RunReport', () => {
  it('表15 六项 KPI 按真实结果计算，已跳过不计分母', () => {
    render(<RunReport job={makeJob()} purityByNode={PURITY} />)

    // 可达率：通过 1 ÷ 可检查 2（日本-02 已跳过不计）→ 50%
    expect(screen.getByTestId('kpi-reach').textContent).toContain('50%')
    expect(screen.getByTestId('kpi-reach').textContent).toContain('分母 2 个可检查节点')
    // 未通过 1，另有 1 个已跳过
    expect(screen.getByTestId('kpi-failed').textContent).toContain('1')
    expect(screen.getByTestId('kpi-failed').textContent).toContain('另有 1 个已跳过')
    // AI 三项全可用：仅香港-01
    expect(screen.getByTestId('kpi-ai-all').textContent).toContain('1')
    // 平均 Google 延迟只算通过节点里 google ok 的（us blocked 不计）→ 120 ms，P95 120 ms
    expect(screen.getByTestId('kpi-latency').textContent).toContain('120 ms')
    expect(screen.getByTestId('kpi-latency').textContent).toContain('P95 120 ms')
    // 平均纯净分 86（仅 1 个采到），干净率 100%
    expect(screen.getByTestId('kpi-purity').textContent).toContain('86')
    expect(screen.getByTestId('kpi-purity').textContent).toContain('干净率 100%')
    // 平均下行 42.5 Mbps，达标率 100%
    expect(screen.getByTestId('kpi-speed').textContent).toContain('42.5 Mbps')
  })

  it('中止任务的可达率分母按实际完成数并注明', () => {
    render(<RunReport job={makeJob({ status: 'canceled', total: 10 })} />)
    expect(screen.getByTestId('kpi-reach').textContent).toContain('计划 10 · 实际完成 2（已中止）')
  })

  it('表17 明细筛选计数正确，未检查项不冒充「不通」', () => {
    render(<RunReport job={makeJob()} purityByNode={PURITY} />)

    expect(screen.getByTestId('detail-filter-全部').textContent).toContain('3')
    expect(screen.getByTestId('detail-filter-通过').textContent).toContain('1')
    expect(screen.getByTestId('detail-filter-未通过').textContent).toContain('1')
    expect(screen.getByTestId('detail-filter-已跳过').textContent).toContain('1')

    // 美国-03 没测 AI：显示「本次未检查」，不得把「没测」显示成「不通」
    // 明细行在未通过明细标签之后也会出现：取位于行按钮里的那一处
    const rowOf = (name: string) =>
      screen.getAllByText(name).map((el) => el.closest('button')).find(Boolean)
    const usRow = rowOf('美国-03')
    expect(usRow?.textContent).toContain('本次未检查')
    // 结论列：跳过原因逐条给出
    expect(rowOf('日本-02')?.textContent).toContain('已跳过')
    expect(rowOf('日本-02')?.textContent).toContain('内核未安装')
  })

  it('筛选与搜索联动分页（每页 10 条，共 N 条）', () => {
    const job = makeJob()
    const bulk = Array.from({ length: 12 }, (_, index) => ({
      nodeId: `node-bulk-${index}`,
      nodeName: `批量-${index}`,
      protocol: 'ss',
      status: 'ok' as const,
      durationMs: 100,
    }))
    render(<RunReport job={{ ...job, results: [...(job.results ?? []), ...bulk] }} purityByNode={PURITY} />)

    expect(screen.getByTestId('detail-pagination').textContent).toContain('共 15 条')
    expect(screen.getByTestId('detail-pagination').textContent).toContain('第 1 / 2 页')
    fireEvent.click(screen.getByLabelText('下一页'))
    expect(screen.getByTestId('detail-pagination').textContent).toContain('第 2 / 2 页')
    // 第 2 页是第 11–15 条（批量-7 到 批量-11），首条不在
    expect(screen.getByText('批量-11')).toBeTruthy()
    expect(screen.queryByText('批量-0')).toBeNull()

    // 结论筛选回第 1 页并过滤
    fireEvent.click(screen.getByTestId('detail-filter-已跳过'))
    expect(screen.getByTestId('detail-pagination').textContent).toContain('共 1 条')
    // 行按钮里的 日本-02（未通过明细标签里也有一份）
    expect(
      screen.getAllByText('日本-02').some((el) => el.closest('button')),
    ).toBe(true)

    // 搜索出口 IP
    fireEvent.click(screen.getByTestId('detail-filter-全部'))
    fireEvent.change(screen.getByLabelText('搜索名称 / 出口 IP / 地区'), { target: { value: '203.0.113.7' } })
    expect(screen.getByTestId('detail-pagination').textContent).toContain('共 1 条')
  })

  it('表16 内容块：服务可用性/流媒体/分布/地区/未通过明细', () => {
    render(<RunReport job={makeJob()} purityByNode={PURITY} nodeRegions={{ 'node-hk': 'HK', 'node-us': 'US' }} />)

    // 服务可用性：Google 1 可用 · 0 受限 · 1 超时（分母=可检查 2）
    expect(screen.getByTestId('avail-google').textContent).toContain('1 可用 · 0 受限 · 1 超时')
    // 流媒体：Netflix restricted → 仅自制
    expect(screen.getByTestId('stream-netflix').textContent).toContain('仅自制')
    // 延迟分布图头：可达 1 · 超时 1
    expect(screen.getByText(/可达 1 · 超时 1/)).toBeTruthy()
    // 纯净度分布平均分 86
    expect(screen.getByText(/平均分 86/)).toBeTruthy()
    // 地区可用率 HK 1/1
    expect(screen.getByTestId('region-HK').textContent).toContain('1/1')
    // 未通过明细含跳过原因（同一原因也会出现在行内，取多处匹配）
    expect(screen.getAllByText(/内核未安装/).length).toBeGreaterThan(0)
  })

  it('表16：当前有纯净分但前次缺失时，差值位明确「未检查，无法对比」', () => {
    const previous: RunJob = {
      ...makeJob(),
      id: 'run-prev',
      results: (makeJob().results ?? []).map((result) => ({ ...result, purity: undefined })),
    }
    render(
      <RunReport job={makeJob()} purityByNode={PURITY} previousRun={previous} previousPurityByNode={{}} />,
    )
    const section = screen.getByText('对比上次（run-prev）').closest('section')
    expect(section?.textContent).toContain('未检查，无法对比')
    // 必须是**差值位**明确写出来，而不是只在别处出现：本次有值、前次缺失
    // 若显示「—」会被读成「没有变化」。
    const purityCell = [...(section?.querySelectorAll('.app-compare__cell') ?? [])].find((cell) =>
      cell.textContent?.includes('平均纯净分'),
    )
    expect(purityCell?.querySelector('.app-compare__delta')?.textContent).toBe('未检查，无法对比')
  })

  it('未勾选流媒体时如实说明，无历史时显示无可对比', () => {
    const job = makeJob({ checkItems: ['ai', 'purity'] })
    render(<RunReport job={job} />)
    expect(screen.getByText(/本次检查未勾选流媒体/)).toBeTruthy()
    expect(screen.getByText('没有可对比的历史记录。')).toBeTruthy()
  })

  it('展开节点明细有四个可复核分区，凭据显示已脱敏', () => {
    render(<RunReport job={makeJob()} purityByNode={PURITY} />)

    const row = screen.getByText('香港-01').closest('button') as HTMLElement
    fireEvent.click(row)

    expect(screen.getByText('AI 服务')).toBeTruthy()
    expect(screen.getByText('流媒体')).toBeTruthy()
    expect(screen.getByText('纯净度')).toBeTruthy()
    expect(screen.getByText('延迟')).toBeTruthy()
    expect(screen.getByText('原始节点')).toBeTruthy()
    expect(screen.getByText(/凭据：已脱敏/)).toBeTruthy()
    // 真实凭据绝不进报告
    expect(document.body.textContent).not.toMatch(/password|passwd|secret|token=/i)
    expect(screen.getByText(/双接口一致/)).toBeTruthy()
    expect(screen.getAllByText(/42.5 Mbps/).length).toBeGreaterThan(0)
  })

  it('没有结果时 KPI 如实显示「—」并且明细为空态', () => {
    render(<RunReport job={makeJob({ results: [], completed: 0, total: 2 })} />)
    expect(screen.getByTestId('kpi-reach').textContent).toContain('—')
    expect(screen.getByText('当前筛选条件下没有节点。')).toBeTruthy()
  })

  /**
   * Task 6：强退（SIGKILL / 掉电）后启动对账会把非终态运行改成 interrupted。
   * 报告必须说清「不能续跑、已完成部分保留、要结论请重新发起」，
   * 不能看起来像一次正常结束（也不能像「已取消」，那是用户主动中止）。
   */
  it('中断的运行在报告里说明不可续跑，并保留已完成部分', () => {
    const job = makeJob({
      status: 'interrupted',
      finishedAt: undefined,
      total: 3,
      completed: 1,
      results: makeJob().results.slice(0, 1),
    })
    render(<RunReport job={job} />)

    const notice = screen.getByTestId('report-interrupted')
    expect(notice.textContent).toContain('不能续跑')
    expect(notice.textContent).toContain('已完成')
    expect(notice.textContent).toContain('重新发起')
    // 已完成节点的结果仍在明细里（分母按实际可检查节点计算）
    expect(screen.getByTestId('kpi-reach').textContent).toContain('100%')
    expect(screen.getByTestId('kpi-reach').textContent).toContain('计划 3')
    expect(screen.getByTestId('kpi-reach').textContent).toContain('实际完成 1')
  })
})
