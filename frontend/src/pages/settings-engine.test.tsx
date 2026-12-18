import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type {
  AppSettings,
  ScheduleEntry,
  SchedulerState,
  SettingsResponse,
  Subscription,
} from '@ipcheck/contracts'
import {
  TEST_SUBSCRIPTION,
  clearGuideState,
  installBridge,
  m5Meta,
  renderRoute,
  resetHarness,
  setGuideState,
} from '../test/harness'
import { SETTINGS_TABS } from '../app/nav'
import { apiError, json, mockApi } from '../test/api-mock'

/**
 * 设置五 Tab 走真实请求链路（只替 `fetch`）。
 *
 * 这里刻意不断言「界面显示了默认值」这类假数据：每条用例都从引擎响应出发，
 * 断言的是**实际发出去的请求体**与**保存后的可见结果**。
 */

const SETTINGS_PATH = '/api/v1/settings'
const SCHEDULES_PATH = '/api/v1/schedules'

function defaultSettings(overrides: Partial<AppSettings> = {}): AppSettings {
  return {
    run: {
      mihomoPath: '/opt/homebrew/bin/mihomo',
      testPort: 17890,
      listenPortStart: 20001,
      nodeConcurrency: 12,
      connectTimeout: 5,
      requestTimeout: 8,
    },
    endpoints: {
      google: 'https://www.gstatic.com/generate_204',
      chatgpt: 'https://chatgpt.com/backend-api/models',
      claude: 'https://api.anthropic.com/v1/messages',
      gemini: 'https://generativelanguage.googleapis.com/v1beta/models',
      speedTest: 'https://speed.cloudflare.com/__down?bytes=10000000',
    },
    scoring: { aiMax: 40, latencyMax: 25, purityMax: 25, speedMax: 10 },
    data: { ipCacheDays: 7, torListHours: 24 },
    security: { lanAccess: false },
    ...overrides,
  }
}

const SCHEDULER: SchedulerState = {
  total: 1,
  enabled: 1,
  queued: 0,
  running: false,
  nextRunAt: '2026-11-06T01:00:00Z',
  timezone: 'Asia/Shanghai',
  misfireGraceSeconds: 3600,
  subscriptionTotal: 2,
  subscriptionEnabled: 1,
  lastResult: 'started 每日体检',
}

function settingsResponse(
  settings: AppSettings,
  extra: Partial<SettingsResponse> = {},
): SettingsResponse {
  return {
    settings,
    defaults: defaultSettings(),
    updatedAt: '2026-11-05T02:00:00Z',
    pendingRestart: [],
    recordedOnly: [],
    scheduler: SCHEDULER,
    security: {
      listenAddr: '127.0.0.1:53127',
      tokenMasked: '••••a1b2',
      lanAccessApplied: false,
      tokenNote:
        '访问令牌由桌面壳启动时生成，经环境变量传给引擎；渲染层只显示末四位，不接触明文，也不落盘。',
    },
    stats: { nodes: 49, subscriptions: 2, runs: 6, schedules: 1, dbBytes: 40960, ipProfiles: 37 },
    ...extra,
  }
}

const SCHEDULE: ScheduleEntry = {
  id: 'sch-1',
  name: '每日体检',
  enabled: true,
  cron: '0 9 * * *',
  checkItems: ['ai', 'purity'],
  scope: 'all',
  nextRunAt: new Date(Date.now() + 3 * 3600_000).toISOString(),
  misfireMerged: 0,
  coverage: 5,
  createdAt: '2026-11-01T00:00:00Z',
  updatedAt: '2026-11-05T00:00:00Z',
}

beforeEach(() => {
  resetHarness()
})

describe('设置接真实引擎', () => {
  it('运行参数 Tab 显示引擎真实值，保存后把整份设置 PUT 回去并标出需要重启的字段', async () => {
    let current = settingsResponse(defaultSettings(), {
      pendingRestart: ['run.nodeConcurrency'],
    })
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () => json(current),
        },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: (request) => {
            const next = request.body as AppSettings
            current = settingsResponse(next, {
              pendingRestart: next.run.nodeConcurrency === 12 ? [] : ['run.nodeConcurrency'],
            })
            return json(current)
          },
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/runtime')

    const concurrency = (await screen.findByLabelText('节点并发')) as HTMLInputElement
    expect(concurrency.value).toBe('12')
    expect(screen.getByText(/需要重启引擎才完全生效：节点并发/)).toBeTruthy()

    // 未改动时保存按钮不可点：避免把一次「没改」写成一次覆盖。
    const saveButton = screen.getByRole('button', { name: '保存' }) as HTMLButtonElement
    expect(saveButton.disabled).toBe(true)

    fireEvent.change(concurrency, { target: { value: '24' } })
    await waitFor(() => expect((screen.getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    expect(await screen.findByText('运行参数已保存')).toBeTruthy()
    const put = handle.calls.find((call) => call.method === 'PUT')
    expect((put?.body as AppSettings).run.nodeConcurrency).toBe(24)
    // 其余字段原样带回去，不做「只发改动项」的合并语义。
    expect((put?.body as AppSettings).run.mihomoPath).toBe('/opt/homebrew/bin/mihomo')
    expect((put?.body as AppSettings).scoring.aiMax).toBe(40)
  })

  it('运行参数：自定义 mihomo 路径存在时点"恢复默认路径"按钮，输入框变为默认值，保存 PUT 带默认路径', async () => {
    // 初始设置包含自定义路径
    const initialSettings = defaultSettings({ run: { ...defaultSettings().run, mihomoPath: '/custom/mihomo' } })
    let current = settingsResponse(initialSettings)
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(current) },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: (request) => {
            current = settingsResponse(request.body as AppSettings)
            return json(current)
          },
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/runtime')

    // 验证输入框显示自定义路径
    const mihomoInput = (await screen.findByLabelText('mihomo 路径')) as HTMLInputElement
    expect(mihomoInput.value).toBe('/custom/mihomo')

    // 验证"恢复默认路径"按钮存在且有正确的 aria-label
    const restoreButton = screen.getByRole('button', { name: '恢复默认 mihomo 路径' })
    expect(restoreButton).toBeTruthy()

    // 验证说明文字存在
    expect(screen.getByText(/路径存在但完整性校验失败会阻止检查/)).toBeTruthy()
    expect(screen.getByText(/使用"恢复默认路径"清除误配/)).toBeTruthy()
    expect(screen.getByText(/不存在的路径会按启动逻辑使用数据目录中的默认内核路径/)).toBeTruthy()

    // 点击"恢复默认路径"按钮
    fireEvent.click(restoreButton)

    // 验证输入框变为默认值
    await waitFor(() => expect(mihomoInput.value).toBe('/opt/homebrew/bin/mihomo'))

    // 验证显示成功消息
    expect(await screen.findByText('已恢复默认路径')).toBeTruthy()

    // 保存设置
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(await screen.findByText('运行参数已保存')).toBeTruthy()

    // 验证 PUT 请求包含默认路径
    const put = handle.calls.find((call) => call.method === 'PUT' && call.url.pathname === SETTINGS_PATH)
    expect(put).toBeTruthy()
    expect((put?.body as AppSettings).run.mihomoPath).toBe('/opt/homebrew/bin/mihomo')
  })

  it('权重合计不为 100 时保存被禁用并提示，改回 100 后门槛与权重各写一次', async () => {
    let current = settingsResponse(defaultSettings())
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(current) },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: (request) => {
            current = settingsResponse(request.body as AppSettings)
            return json(current)
          },
        },
        {
          method: 'PUT',
          path: '/api/v1/settings/thresholds',
          respond: (request) => json(request.body),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/scoring')

    const speedWeight = (await screen.findByLabelText('速度权重')) as HTMLInputElement
    expect(screen.getByText('当前合计：100')).toBeTruthy()

    fireEvent.change(speedWeight, { target: { value: '15' } })
    expect(await screen.findByText(/当前合计：105（需为 100）/)).toBeTruthy()
    const saveButton = screen.getByRole('button', { name: '保存' }) as HTMLButtonElement
    expect(saveButton.disabled).toBe(true)
    expect(screen.getByText('权重合计需为 100')).toBeTruthy()

    fireEvent.change(speedWeight, { target: { value: '10' } })
    const purityThreshold = screen.getByLabelText('纯净分 ≥') as HTMLInputElement
    fireEvent.change(purityThreshold, { target: { value: '80' } })

    await waitFor(() => expect((screen.getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    expect(await screen.findByText('评分配置已保存')).toBeTruthy()
    const thresholdPut = handle.calls.find((call) => call.url.pathname === '/api/v1/settings/thresholds')
    expect((thresholdPut?.body as { minPurity: number }).minPurity).toBe(80)
    const settingsPut = handle.calls.find((call) => call.url.pathname === SETTINGS_PATH && call.method === 'PUT')
    expect((settingsPut?.body as AppSettings).scoring.speedMax).toBe(10)
  })

  it('定时任务 Tab 用真实列表渲染并新建任务', async () => {
    const settings = settingsResponse(defaultSettings())
    let items: ScheduleEntry[] = [SCHEDULE]
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'GET',
          path: SCHEDULES_PATH,
          respond: () =>
            json({
              items,
              total: items.length,
              scheduler: { ...SCHEDULER, total: items.length, enabled: items.length },
            }),
        },
        {
          method: 'POST',
          path: SCHEDULES_PATH,
          respond: (request) => {
            const body = request.body as {
              name: string
              cron: string
              checkItems: ScheduleEntry['checkItems']
              scope: ScheduleEntry['scope']
            }
            const created: ScheduleEntry = {
              ...SCHEDULE,
              id: 'sch-2',
              name: body.name,
              cron: body.cron,
              checkItems: body.checkItems,
              scope: body.scope,
            }
            items = [...items, created]
            return json(created, 201)
          },
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/schedule')

    expect(await screen.findByText(/系统时区 Asia\/Shanghai/)).toBeTruthy()
    expect(screen.getByText('每日体检')).toBeTruthy()
    expect(screen.getByText('#01')).toBeTruthy()
    expect(screen.getByText(/0 9 \* \* \* · 每天 09:00 · 全部节点/)).toBeTruthy()
    expect(screen.getByText(/剩余|即将运行/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '新建定时检查' }))
    const form = await screen.findByRole('form', { name: '新建定时任务' })
    fireEvent.change(within(form).getByLabelText('任务名称'), { target: { value: '夜间巡检' } })
    fireEvent.change(within(form).getByLabelText('执行频率'), { target: { value: '0 10 * * 1' } })
    fireEvent.click(within(form).getByRole('button', { name: '创建' }))

    expect(await screen.findByText('已创建定时任务')).toBeTruthy()
    const post = handle.calls.find((call) => call.method === 'POST' && call.url.pathname === SCHEDULES_PATH)
    expect(post?.body).toMatchObject({
      name: '夜间巡检',
      cron: '0 10 * * 1',
      scope: 'all',
    })
  })

  it('备份数据库走引擎可信落盘并回报文件名', async () => {
    const settings = settingsResponse(defaultSettings())
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'POST',
          path: '/api/v1/backup/save',
          respond: () =>
            json(
              {
                path: '/Users/me/Library/Application Support/IPCheck/data/backups/ipcheck-backup-20261105-101500.json',
                fileName: 'ipcheck-backup-20261105-101500.json',
                dir: '/Users/me/Library/Application Support/IPCheck/data/backups',
                bytes: 4096,
                createdAt: '2026-11-05T02:15:00Z',
              },
              201,
            ),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/cache')

    expect(await screen.findByText('节点数')).toBeTruthy()
    expect(screen.getByText('49')).toBeTruthy()
    expect(screen.getByText('37 条')).toBeTruthy()
    expect(screen.getByText('40.0 KB')).toBeTruthy()
    expect(screen.getByTestId('guide-state')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '备份数据库' }))
    expect(await screen.findByText(/ipcheck-backup-20261105-101500.json/)).toBeTruthy()
    expect(handle.count('/api/v1/backup/save', 'POST')).toBe(1)
  })

  it('局域网开关先二次确认，保存被引擎拒绝时原样显示引擎原因', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: () =>
            apiError(
              400,
              'INVALID_SETTINGS',
              '当前构建只监听 127.0.0.1，局域网访问尚未接入；请保持关闭',
            ),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/security')

    expect(await screen.findByText('127.0.0.1:53127')).toBeTruthy()
    const token = screen.getByLabelText('访问令牌') as HTMLInputElement
    expect(token.value).toBe('••••a1b2')
    // 令牌输入框是密码型且只读：渲染层不提供改写入口。
    expect(token.type).toBe('password')
    expect(token.readOnly).toBe(true)

    fireEvent.click(screen.getByRole('switch', { name: '局域网访问' }))
    const dialog = await screen.findByRole('dialog', { name: '确认开启局域网访问' })
    fireEvent.click(within(dialog).getByRole('button', { name: '确认开启' }))

    await waitFor(() =>
      expect((screen.getByRole('switch', { name: '局域网访问' }) as HTMLElement).getAttribute('aria-checked')).toBe(
        'true',
      ),
    )
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(
      await screen.findByText('当前构建只监听 127.0.0.1，局域网访问尚未接入；请保持关闭'),
    ).toBeTruthy()
  })

  // IPCheck 1215 任务 C 专项回归
  it('INT-05：跨页保存只提交当前组，用服务端基线合入其他组', async () => {
    let current = settingsResponse(defaultSettings())
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(current) },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: (request) => {
            current = settingsResponse(request.body as AppSettings)
            return json(current)
          },
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/runtime')

    const mihomoInput = (await screen.findByLabelText('mihomo 路径')) as HTMLInputElement
    fireEvent.change(mihomoInput, { target: { value: '/custom/mihomo' } })

    // 切到端点页修改
    fireEvent.click(screen.getByText('检查端点'))
    const googleInput = (await screen.findByLabelText('Google 端点')) as HTMLInputElement
    fireEvent.change(googleInput, { target: { value: 'https://example.com/204' } })

    // 切回运行参数保存
    fireEvent.click(screen.getByText('运行参数'))
    await waitFor(() => expect(screen.getByLabelText('mihomo 路径')).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(screen.getByText('运行参数已保存')).toBeTruthy())

    const putCall = handle.calls.find((c) => c.method === 'PUT')
    expect((putCall?.body as AppSettings).run.mihomoPath).toBe('/custom/mihomo')
    // 端点保持服务端基线，未被端点页草稿污染
    expect((putCall?.body as AppSettings).endpoints.google).toBe('https://www.gstatic.com/generate_204')
  })

  it('INT-05：撤销只清空当前 tab 草稿，不影响其他页', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi([{ method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) }], m5Meta())
    installBridge()
    renderRoute('/settings/runtime')

    const mihomoInput = (await screen.findByLabelText('mihomo 路径')) as HTMLInputElement
    fireEvent.change(mihomoInput, { target: { value: '/draft/mihomo' } })

    // 切到数据页修改
    fireEvent.click(screen.getByText('缓存与数据'))
    const cacheInput = (await screen.findByLabelText('IP 画像缓存有效期')) as HTMLInputElement
    fireEvent.change(cacheInput, { target: { value: '30' } })

    // 重置当前页
    fireEvent.click(screen.getByRole('button', { name: '撤销修改' }))
    await waitFor(() => expect((screen.getByLabelText('IP 画像缓存有效期') as HTMLInputElement).value).toBe('7'))

    // 切回运行参数，草稿仍在
    fireEvent.click(screen.getByText('运行参数'))
    await waitFor(() => expect((screen.getByLabelText('mihomo 路径') as HTMLInputElement).value).toBe('/draft/mihomo'))
  })

  it('INT-06：阈值保存成功后 settings 失败，重试不重复写阈值', async () => {
    let current = settingsResponse(defaultSettings())
    let thresholdCallCount = 0
    let settingsCallCount = 0
    mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(current) },
        {
          method: 'PUT',
          path: '/api/v1/settings/thresholds',
          respond: (request) => {
            thresholdCallCount++
            return json(request.body)
          },
        },
        {
          method: 'PUT',
          path: SETTINGS_PATH,
          respond: (request) => {
            settingsCallCount++
            if (settingsCallCount === 1) {
              return apiError(500, 'STORE_ERROR', '数据库写入失败')
            }
            current = settingsResponse(request.body as AppSettings)
            return json(current)
          },
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/scoring')

    // 修改阈值和权重，触发分步保存，权重合计保持 100
    const aiMinInput = (await screen.findByLabelText('AI 可用数 ≥')) as HTMLInputElement
    fireEvent.change(aiMinInput, { target: { value: '3' } })

    // 修改权重：AI 40 (不变)、latency 25 (不变)、purity 20 (减 5)、speed 15 (加 5)，合计 100
    const purityWeightInput = screen.getByLabelText('纯净度权重') as HTMLInputElement
    fireEvent.change(purityWeightInput, { target: { value: '20' } })
    const speedWeightInput = screen.getByLabelText('速度权重') as HTMLInputElement
    fireEvent.change(speedWeightInput, { target: { value: '15' } })

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    // 等待失败消息
    await waitFor(() => {
      return screen.queryByText(/权重保存失败/) !== null || screen.queryByText(/评分门槛已保存/) !== null
    }, { timeout: 2000 })

    expect(thresholdCallCount).toBe(1)
    expect(settingsCallCount).toBe(1)

    // 重试
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(screen.getByText('评分配置已保存')).toBeTruthy())

    // 断言：阈值只写了一次（第一次），重试没有重复写；settings 写了两次
    expect(thresholdCallCount).toBe(1)
    expect(settingsCallCount).toBe(2)
  })

  it('备份恢复：取消不发 POST，确认发一次 POST', async () => {
    const settings = settingsResponse(defaultSettings())
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'POST',
          path: '/api/v1/backup/restore',
          respond: () =>
            json({
              result: { settingsApplied: true, schedulesRestored: 0, schedulesReplaced: 0 },
              settings,
            }),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/cache')

    await screen.findByRole('button', { name: '恢复备份' })

    const backup = { version: 1, settings: defaultSettings(), schedules: [] }
    const file = new File([JSON.stringify(backup)], 'test.json', { type: 'application/json' })

    // 第一次：取消
    const fileInput1 = document.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput1, 'files', { value: [file], configurable: true })
    fireEvent.change(fileInput1)

    await waitFor(() => expect(screen.getByText(/恢复备份/)).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByText(/恢复备份\?/)).toBeFalsy())
    expect(handle.count('/api/v1/backup/restore', 'POST')).toBe(0)

    // 第二次：确认
    const fileInput2 = document.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput2, 'files', { value: [file], configurable: true })
    fireEvent.change(fileInput2)
    await waitFor(() => expect(screen.getByText(/恢复备份/)).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: '恢复' }))

    await waitFor(() => expect(screen.getByText(/已恢复/)).toBeTruthy())
    expect(handle.count('/api/v1/backup/restore', 'POST')).toBe(1)
  })

  it('备份恢复：文件过大前置拒绝', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi([{ method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) }], m5Meta())
    installBridge()
    renderRoute('/settings/cache')

    await screen.findByRole('button', { name: '恢复备份' })
    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement

    const file = new File(['x'], 'large.json', { type: 'application/json' })
    Object.defineProperty(file, 'size', { value: 20 * 1024 * 1024, writable: false })
    Object.defineProperty(fileInput, 'files', { value: [file], writable: false })
    fireEvent.change(fileInput)

    await waitFor(() => expect(screen.getByText(/备份文件过大/)).toBeTruthy())
    expect(screen.queryByText(/恢复备份\?/)).toBeFalsy()
  })

  it('备份恢复：空文件拒绝', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi([{ method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) }], m5Meta())
    installBridge()
    renderRoute('/settings/cache')

    await screen.findByRole('button', { name: '恢复备份' })
    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement

    const file = new File([], 'empty.json', { type: 'application/json' })
    Object.defineProperty(fileInput, 'files', { value: [file], writable: false })
    fireEvent.change(fileInput)

    await waitFor(() => expect(screen.getByText(/备份文件为空/)).toBeTruthy())
  })

  it('备份恢复：无效 JSON 拒绝', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi([{ method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) }], m5Meta())
    installBridge()
    renderRoute('/settings/cache')

    await screen.findByRole('button', { name: '恢复备份' })
    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement

    const file = new File(['not json'], 'bad.json', { type: 'application/json' })
    Object.defineProperty(fileInput, 'files', { value: [file], writable: false })
    fireEvent.change(fileInput)

    await waitFor(() => expect(screen.getByText(/备份文件格式错误/)).toBeTruthy())
  })

  it('引擎未就绪时五个表单 Tab 只读，并给出重连出口', async () => {
    mockApi([], m5Meta())
    installBridge()
    renderRoute('/settings/runtime')

    expect(await screen.findByText('引擎未就绪时表单只读')).toBeTruthy()
    expect(screen.getAllByRole('button', { name: '重新连接' }).length).toBeGreaterThan(0)
    expect(screen.queryByLabelText('节点并发')).toBeNull()
  })
})

describe('设置七页：双队列调度与缓存管理（表30 / 表35）', () => {
  it('检查与订阅两条队列、任务行菜单、同步规则都走真实接口', async () => {
    const settings = settingsResponse(defaultSettings())
    const subscription: Subscription = {
      ...TEST_SUBSCRIPTION,
      updateCron: '0 */6 * * *',
      nextUpdateAt: '2026-11-07T02:00:00Z',
      autoCheck: true,
    }
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'GET',
          path: SCHEDULES_PATH,
          respond: () =>
            json({
              items: [SCHEDULE],
              scheduler: {
                ...SCHEDULER,
                subscriptionTotal: 1,
                subscriptionEnabled: 1,
                subscriptionNextRunAt: '2026-11-07T02:00:00Z',
              },
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [subscription], total: 1 }),
        },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 5, matched: 5 }) },
        {
          method: 'PATCH',
          path: '/api/v1/subscriptions/sub-1',
          respond: () => json({ ...subscription, updateCron: '0 9 * * *', autoCheck: false }),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/schedule')

    // 检查任务行：范围覆盖数与四态注记。
    expect(await screen.findByText(/覆盖 5/)).toBeTruthy()

    // 双队列定位：两段切换各带计数（数据到位后再断言计数）。
    const queues = screen.getByLabelText('调度队列')
    expect(within(queues).getByText(/检查任务调度/).textContent).toContain('1')
    expect(within(queues).getByText(/订阅更新调度/).textContent).toContain('1')
    expect(screen.getByText(/剩余|即将运行|等待首次触发|暂停中/)).toBeTruthy()

    // ⋯ 菜单：立即执行 / 编辑任务 / 删除任务三项（区别表31 的弹窗表单）。
    fireEvent.click(screen.getByLabelText('更多操作 每日体检'))
    const menu = await screen.findByRole('menu')
    expect(within(menu).getByRole('menuitem', { name: '立即执行' })).toBeTruthy()
    expect(within(menu).getByRole('menuitem', { name: '编辑任务' })).toBeTruthy()
    expect(within(menu).getByRole('menuitem', { name: '删除任务' })).toBeTruthy()
    fireEvent.click(within(menu).getByRole('menuitem', { name: '编辑任务' }))
    expect(await screen.findByRole('form', { name: '编辑定时任务' })).toBeTruthy()

    // 订阅更新行：频率 / 下次 / 关联体检 / 节点数 + 手动拉取 + 编辑。
    const subList = await screen.findByLabelText('订阅更新调度列表')
    expect(within(subList).getByText('运行中')).toBeTruthy()
    expect(within(subList).getByText(/关联体检 是 · 2 节点/)).toBeTruthy()
    expect(within(subList).getByText(/每 6 小时/)).toBeTruthy()
    fireEvent.click(within(subList).getByRole('button', { name: '编辑' }))
    const dialog = await screen.findByRole('dialog', { name: '编辑订阅' })
    // 地址以只读脱敏文本展示（替换入口单独提供）
    expect(within(dialog).getByText('https://example.com/***')).toBeTruthy()
    expect(within(dialog).getByLabelText('启用订阅')).toBeTruthy()
    fireEvent.change(within(dialog).getByLabelText('更新频率'), { target: { value: '0 9 * * *' } })
    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))

    await waitFor(() => expect(handle.count('/api/v1/subscriptions/sub-1', 'PATCH')).toBe(1))
    const patch = handle.calls.find((call) => call.method === 'PATCH' && call.url.pathname.endsWith('/sub-1'))
    expect(patch?.body).toEqual({
      name: '示例订阅',
      enabled: true,
      updateCron: '0 9 * * *',
      autoCheck: true,
      // 阶段 A：编辑入口同时保存下载网络模式与请求口径（默认 system + clash）。
      networkMode: 'system',
      requestProfile: 'clash',
    })
  })

  it('手动拉取成功但联动检查未发起时，显示失败原因与下一步，不得显示「已拉取」', async () => {
    const settings = settingsResponse(defaultSettings())
    const subscription: Subscription = {
      ...TEST_SUBSCRIPTION,
      updateCron: '0 */6 * * *',
      nextUpdateAt: '2026-11-07T02:00:00Z',
      autoCheck: true,
    }
    mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        { method: 'GET', path: SCHEDULES_PATH, respond: () => json({ items: [], scheduler: SCHEDULER }) },
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [subscription], total: 1 }),
        },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
        {
          method: 'POST',
          path: '/api/v1/subscriptions/sub-1/refresh',
          // 刷新本身成功（HTTP 200），但结构化的 autoCheck 说「联动检查没起来」。
          respond: () =>
            json({
              subscription,
              imported: 0,
              duplicated: 2,
              issues: [],
              autoCheck: {
                started: false,
                code: 'queue_full',
                message: '检查队列已满（正在跑 1 个 + 排队已达上限），本次联动检查未发起',
                advice: '等当前任务结束后，在「检查任务」页手动发起一次检查',
              },
            }),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/schedule')

    const subList = await screen.findByLabelText('订阅更新调度列表')
    fireEvent.click(within(subList).getByRole('button', { name: '手动拉取' }))

    // 失败要可见：原因 + 下一步动作，绝不能显示「已拉取」成功态。
    const note = await screen.findByTestId('schedule-refresh-note')
    expect(note.textContent).toContain('联动检查未发起')
    expect(note.textContent).toContain('检查队列已满')
    expect(note.textContent).toContain('手动发起一次检查')
    expect(screen.queryByText(/已拉取/)).toBeNull()
  })

  it('缓存页四卡含 IP 画像，清理需二次确认，引导四态可切换', async () => {
    const settings = settingsResponse(defaultSettings())
    const handle = mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        {
          method: 'POST',
          path: '/api/v1/settings/cache/clear-profiles',
          respond: () => json({ deleted: 37 }),
        },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
      ],
      m5Meta(),
    )
    installBridge()
    window.localStorage.setItem('ipcheck.guide.state', 'skipped')
    renderRoute('/settings/cache')

    expect(await screen.findByText('节点数')).toBeTruthy()
    expect(screen.getByText('IP 画像缓存')).toBeTruthy()
    expect(screen.getByText('37 条')).toBeTruthy()
    expect(screen.getByTestId('guide-state').textContent).toContain('已跳过')

    // 清理画像：先确认弹窗文案逐字，再真正发请求。
    fireEvent.click(screen.getByRole('button', { name: '清理 IP 画像' }))
    expect(await screen.findByText('清理 IP 画像缓存？')).toBeTruthy()
    expect(screen.getByText('下次检查会重新请求所有免费接口，可能触发限速。')).toBeTruthy()
    expect(handle.count('/api/v1/settings/cache/clear-profiles', 'POST')).toBe(0)
    fireEvent.click(screen.getByRole('button', { name: '清理' }))
    await waitFor(() => expect(handle.count('/api/v1/settings/cache/clear-profiles', 'POST')).toBe(1))
    expect(await screen.findByText(/已清理 37 条 IP 画像缓存/)).toBeTruthy()

    // 引导四态：不再提示 ↔ 恢复自动提示。
    fireEvent.click(screen.getByRole('button', { name: '不再提示' }))
    expect(screen.getByTestId('guide-state').textContent).toContain('已设为不再提示')
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('dismissed')
    expect(screen.queryByTestId('first-run-guide')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '恢复自动提示' }))
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('unfinished')
    // 恢复自动提示必须真的兑现表35「首次启动会自动弹出」，不是只改状态文字；
    // 全窗引导没有关闭 / 跳过入口，状态保持未完成。
    const guide = await screen.findByTestId('first-run-guide')
    expect(within(guide).queryByRole('button', { name: /关闭首检引导|跳过/ })).toBeNull()
    expect(screen.getByTestId('guide-state').textContent).toContain('未完成')
  })
})

describe('表28–36：七页 URL、默认值、校验与提示逐项证据', () => {
  it('七页 Tab 与 /settings/{tab} 一一对应', () => {
    expect(SETTINGS_TABS.map((tab) => tab.key)).toEqual([
      'subscriptions',
      'schedule',
      'runtime',
      'endpoints',
      'scoring',
      'cache',
      'security',
    ])
    // 路由定义是 /settings/:tab，七页 URL 即 /settings/{key}；默认 Tab 是订阅管理。
    for (const tab of SETTINGS_TABS) {
      expect(`/settings/${tab.key}`).toMatch(/^\/settings\/[a-z]+$/)
    }
  })

  it('运行参数/端点/评分三页的默认值、范围与「需为 100」禁用可核', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi(
      [
        { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
        { method: 'PUT', path: SETTINGS_PATH, respond: () => json(settings) },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/runtime')

    // 表32 六项默认值（含 1–32 范围由输入 min/max 约束）。
    expect((await screen.findByLabelText('mihomo 路径') as HTMLInputElement).value).toBe(
      '/opt/homebrew/bin/mihomo',
    )
    expect((screen.getByLabelText('测试实例端口') as HTMLInputElement).value).toBe('17890')
    expect((screen.getByLabelText('监听端口起始') as HTMLInputElement).value).toBe('20001')
    const concurrency = screen.getByLabelText('节点并发') as HTMLInputElement
    expect(concurrency.value).toBe('12')
    expect(concurrency.min).toBe('1')
    expect(concurrency.max).toBe('32')
    expect((screen.getByLabelText('连接超时') as HTMLInputElement).value).toBe('5')
    expect((screen.getByLabelText('请求超时') as HTMLInputElement).value).toBe('8')
    expect(screen.getAllByText(/下一次任务开始时生效/).length).toBeGreaterThan(0)

    // 表33 五服务 + 判定列 + 恢复默认。
    fireEvent.click(screen.getByText('检查端点'))
    const endpointTable = await screen.findByRole('table', { name: '检查端点' })
    for (const name of ['Google', 'ChatGPT', 'Claude', 'Gemini', '测速']) {
      expect(within(endpointTable).getByText(name)).toBeTruthy()
    }
    expect(within(endpointTable).getByText('判定')).toBeTruthy()
    expect(screen.getByRole('button', { name: '恢复默认' })).toBeTruthy()

    // 表34 门槛与权重默认值；合计≠100 时提示并禁用保存。
    fireEvent.click(screen.getByText('评分与推荐'))
    expect(await screen.findByLabelText('AI 可用数 ≥')).toBeTruthy()
    expect((screen.getByLabelText('延迟 ≤（ms）') as HTMLInputElement).value).toBe('300')
    expect((screen.getByLabelText('纯净分 ≥') as HTMLInputElement).value).toBe('70')
    expect((screen.getByLabelText('速度 ≥（Mbps）') as HTMLInputElement).value).toBe('2')
    expect((screen.getByLabelText('AI 可用性权重') as HTMLInputElement).value).toBe('40')
    expect((screen.getByLabelText('延迟权重') as HTMLInputElement).value).toBe('25')
    expect((screen.getByLabelText('纯净度权重') as HTMLInputElement).value).toBe('25')
    const speedWeight = screen.getByLabelText('速度权重') as HTMLInputElement
    expect(speedWeight.value).toBe('10')
    fireEvent.change(speedWeight, { target: { value: '15' } })
    expect(await screen.findByText(/（需为 100）/)).toBeTruthy()
    expect((screen.getByRole('button', { name: '保存' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('安全页只读监听地址与令牌脱敏可核（表36）', async () => {
    const settings = settingsResponse(defaultSettings())
    mockApi([{ method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) }], m5Meta())
    installBridge()
    renderRoute('/settings/security')

    // 监听地址是只读文本行（不是可编辑输入），旁边带「只读」标记。
    expect(await screen.findByText('127.0.0.1:53127')).toBeTruthy()
    expect(screen.getByText('只读')).toBeTruthy()
    expect((screen.getByLabelText('访问令牌') as HTMLInputElement).value).toBe('••••a1b2')
    expect(screen.getByText(/已关闭（只监听 127.0.0.1）/)).toBeTruthy()
    expect(screen.getByText(/只接受 127.0.0.1/)).toBeTruthy()
  })

  // Task 9 attempt3：LAN 状态必须区分「已保存偏好」与「真实监听」，
  // 切换失败可见——不把「偏好已保存」冒充「引擎已生效」。
  const securityScenario = (
    security: Partial<SettingsResponse['security']>,
  ): SettingsResponse => {
    const base = settingsResponse(defaultSettings())
    return { ...base, security: { ...base.security, ...security } }
  }

  it('LAN 已保存但分发服务未启动：显示「已保存，下次启动生效」', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () =>
            json(securityScenario({ lanAccessSaved: true, distributionRunning: false, lanAccessApplied: false })),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/security')
    expect(await screen.findByText('已保存，下次启动生效')).toBeTruthy()
  })

  it('LAN 已保存、服务运行中但仍仅本机监听：切换未生效可见', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () =>
            json(securityScenario({ lanAccessSaved: true, distributionRunning: true, lanAccessApplied: false })),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/security')
    expect(await screen.findByText(/已保存，但引擎当前仍仅本机监听（切换未生效）/)).toBeTruthy()
  })

  it('LAN 真实生效：显示引擎已生效（局域网监听）', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () =>
            json(securityScenario({ lanAccessSaved: true, distributionRunning: true, lanAccessApplied: true })),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/security')
    expect(await screen.findByText('引擎已生效（局域网监听）')).toBeTruthy()
  })

  it('LAN 切换失败：失败原因必须可见', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () =>
            json(
              securityScenario({
                lanAccessSaved: true,
                distributionRunning: false,
                lanAccessApplied: false,
                lanApplyError: '切换局域网监听失败：端口被占用',
              }),
            ),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/security')
    expect(await screen.findByText(/切换失败：切换局域网监听失败：端口被占用/)).toBeTruthy()
  })
})

describe('事件86：表35 引导四态、自动弹出与设置页重开（端到端）', () => {
  const cacheRoutes = () => {
    const settings = settingsResponse(defaultSettings())
    return [
      { method: 'GET', path: SETTINGS_PATH, respond: () => json(settings) },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: () => json({ items: [], total: 0, matched: 0 }),
      },
    ]
  }

  it('未完成（首次启动会自动弹出）在设置页也自动打开全窗引导：没有关闭入口，状态保持未完成', async () => {
    mockApi(cacheRoutes(), m5Meta())
    installBridge()
    clearGuideState() // 独立存储：模拟首次启动，未设置任何引导偏好
    renderRoute('/settings/cache')

    const guide = await screen.findByTestId('first-run-guide')
    expect((await screen.findByTestId('guide-state')).textContent).toContain(
      '未完成（首次启动会自动弹出）',
    )
    expect(within(guide).queryByRole('button', { name: /关闭首检引导|跳过/ })).toBeNull()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBeNull()
  })

  it('不再提示不自动弹出；设置页「重新打开引导」真实打开且不改写状态', async () => {
    mockApi(cacheRoutes(), m5Meta())
    installBridge()
    setGuideState('dismissed')
    renderRoute('/settings/cache')

    expect((await screen.findByTestId('guide-state')).textContent).toContain('已设为不再提示')
    expect(screen.queryByTestId('first-run-guide')).toBeNull()

    // 手动入口保留：真的打开全窗引导（常驻 GuideHost），且不把 dismissed 改写成别的状态。
    fireEvent.click(screen.getByRole('button', { name: '重新打开引导' }))
    expect(await screen.findByTestId('first-run-guide')).toBeTruthy()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('dismissed')
    expect(screen.getByTestId('guide-state').textContent).toContain('已设为不再提示')
  })

  it('恢复自动提示：状态回到未完成，并立即自动打开引导', async () => {
    mockApi(cacheRoutes(), m5Meta())
    installBridge()
    setGuideState('dismissed')
    renderRoute('/settings/cache')

    expect((await screen.findByTestId('guide-state')).textContent).toContain('已设为不再提示')
    fireEvent.click(screen.getByRole('button', { name: '恢复自动提示' }))
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('unfinished')
    expect(screen.getByTestId('guide-state').textContent).toContain('未完成')
    expect(await screen.findByTestId('first-run-guide')).toBeTruthy()
  })
})

describe('设置页调度徽标语义（final-ui-backdrop-and-scheduler-label ②）', () => {
  /**
   * scheduler.running 的真实语义是「调度守护循环在跑」（循环体活跃），不是
   * 「正在执行节点检查」——检查任务页没有活动任务时，旧文案「正在检查」会
   * 让用户以为有检查在进行。徽标必须与 scheduler state 语义一致：
   * running → 守护循环活跃；enabled>0 未跑 → 待运行；无 enabled → 待命。
   */
  async function renderBadgeWith(scheduler: SchedulerState) {
    mockApi(
      [
        {
          method: 'GET',
          path: SETTINGS_PATH,
          respond: () =>
            json(settingsResponse(defaultSettings(), { scheduler })),
        },
      ],
      m5Meta(),
    )
    installBridge()
    renderRoute('/settings/runtime')
  }

  it('scheduler.running=true 但无运行任务：守护循环语义，不写「正在检查」', async () => {
    await renderBadgeWith({ ...SCHEDULER, running: true })
    // 徽标来自真实 /api/v1/settings 响应的 scheduler 字段。
    expect(await screen.findByText('守护循环活跃')).toBeTruthy()
    expect(screen.queryByText('正在检查')).toBeNull()
  })

  it('running=false 且 enabled>0：待运行（循环已装填但当前不在跑）', async () => {
    await renderBadgeWith({ ...SCHEDULER, running: false, enabled: 1 })
    expect(await screen.findByText('守护循环待运行')).toBeTruthy()
    expect(screen.queryByText('正在检查')).toBeNull()
  })

  it('无 enabled 任务：待命', async () => {
    await renderBadgeWith({ ...SCHEDULER, running: false, enabled: 0 })
    expect(await screen.findByText('守护循环待命')).toBeTruthy()
    expect(screen.queryByText('正在检查')).toBeNull()
  })
})

/**
 * P1：定时任务的「立即执行」也必须遵守同一个 checks 能力边界。
 *
 * checks=false 表示引擎还没有真实检查能力，此时点「立即执行」不能向后端
 * 创建一个注定跑不出真实结论的任务；入口要禁用并说明原因，能力恢复后自动可用。
 */
describe('降级只读态：定时任务「立即执行」遵守 checks 边界（P1 eaaa4588）', () => {
  const degradedMeta = () =>
    m5Meta({ capabilities: { ...m5Meta().capabilities, checks: false } })

  function scheduleRoutes() {
    return [
      { method: 'GET', path: SETTINGS_PATH, respond: () => json(settingsResponse(defaultSettings())) },
      {
        method: 'GET',
        path: SCHEDULES_PATH,
        respond: () => json({ items: [SCHEDULE], scheduler: SCHEDULER }),
      },
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [], total: 0 }),
      },
      { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
      {
        method: 'POST',
        path: '/api/v1/schedules/sch-1/run',
        respond: () => json({ runId: 'run-sch-1', scheduleId: 'sch-1' }),
      },
    ]
  }

  it('checks=false：行内与 ⋯ 菜单「立即执行」都禁用并给出原因，不创建任务', async () => {
    const handle = mockApi(scheduleRoutes(), degradedMeta())
    installBridge()
    renderRoute('/settings/schedule')

    expect(await screen.findByText(/覆盖 5/)).toBeTruthy()

    // 可见原因说明（不只靠 hover title）
    expect(screen.getByTestId('schedule-checks-gate').textContent).toContain('checks=false')

    const inline = screen.getByRole('button', { name: '立即执行' }) as HTMLButtonElement
    expect(inline.disabled).toBe(true)
    expect(inline.title).toContain('checks=false')
    fireEvent.click(inline)
    fireEvent.keyDown(inline, { key: 'Enter' })

    fireEvent.click(screen.getByLabelText('更多操作 每日体检'))
    const menu = await screen.findByRole('menu')
    const menuItem = within(menu).getByRole('menuitem', { name: '立即执行' }) as HTMLButtonElement
    expect(menuItem.disabled).toBe(true)
    expect(menuItem.title).toContain('checks=false')
    fireEvent.click(menuItem)

    expect(handle.count('/api/v1/schedules/sch-1/run', 'POST')).toBe(0)
    // 只读的编辑与删除入口不受 checks 边界影响
    expect(
      (within(menu).getByRole('menuitem', { name: '编辑任务' }) as HTMLButtonElement).disabled,
    ).toBe(false)
  })

  it('checks=true：立即执行可用并真实发起一次检查', async () => {
    const handle = mockApi(scheduleRoutes(), m5Meta({ counts: { subscriptions: 0, nodes: 0, runs: 0 } }))
    installBridge()
    renderRoute('/settings/schedule')

    expect(await screen.findByText(/覆盖 5/)).toBeTruthy()
    expect(screen.queryByTestId('schedule-checks-gate')).toBeNull()

    const inline = screen.getByRole('button', { name: '立即执行' }) as HTMLButtonElement
    expect(inline.disabled).toBe(false)
    fireEvent.click(inline)

    await waitFor(() => expect(handle.count('/api/v1/schedules/sch-1/run', 'POST')).toBe(1))
    expect(await screen.findByText(/已发起检查：run-sch-1/)).toBeTruthy()
  })
})
