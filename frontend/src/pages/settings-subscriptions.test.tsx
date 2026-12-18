import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { Subscription } from '@ipcheck/contracts'
import { TEST_SUBSCRIPTION, installBridge, m1Meta, renderRoute, resetHarness } from '../test/harness'
import { apiError, json, mockApi } from '../test/api-mock'

const PASTE_BODY = 'ss://YWVzLTI1Ni1nY206cGFzcw@hk.example.com:8388#香港-01\nvmess://eyJ2IjoiMiJ9'

beforeEach(() => {
  resetHarness()
})

describe('订阅管理接真实引擎', () => {
  it('空态可打开导入对话框，三种导入方式都在', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
      ],
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    expect(await screen.findByText('还没有订阅')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '导入第一个订阅' }))

    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    expect(within(dialog).getByRole('radio', { name: '订阅链接' })).toBeTruthy()
    expect(within(dialog).getByRole('radio', { name: '粘贴内容' })).toBeTruthy()
    expect(within(dialog).getByRole('radio', { name: '本地文件' })).toBeTruthy()
  })

  it('粘贴导入成功后展示真实计数、问题行号，并刷新列表', async () => {
    let subs: Subscription[] = []
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: subs, total: subs.length }),
        },
        {
          method: 'POST',
          path: '/api/v1/subscriptions',
          respond: () => {
            const created: Subscription = {
              ...TEST_SUBSCRIPTION,
              id: 'sub-paste',
              name: '我的粘贴订阅',
              kind: 'paste',
              url: undefined,
              nodeCount: 2,
            }
            subs = [created]
            return json(
              {
                subscription: created,
                imported: 2,
                duplicated: 1,
                sourceCount: 4,
                skipped: 1,
                parsedDuplicates: 1,
                storedDuplicates: 0,
                accountingDegraded: false,
                sourceKinds: { ss: 3 },
                issues: [{ line: 3, reason: '缺少主机', kind: 'missing-host' }],
                nodes: [],
                parsedKinds: { ss: 1, vmess: 1 },
                source: { kind: 'paste' },
              },
              201,
            )
          },
        },
      ],
      m1Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    fireEvent.click(await screen.findByRole('button', { name: '导入第一个订阅' }))
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.click(within(dialog).getByRole('radio', { name: '粘贴内容' }))
    // 表11：订阅名称必填，导入成功后按填写值创建
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), { target: { value: '我的粘贴订阅' } })
    fireEvent.change(within(dialog).getByLabelText('订阅内容'), { target: { value: PASTE_BODY } })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))

    expect(await within(dialog).findByText(/已导入「我的粘贴订阅」/)).toBeTruthy()
    expect(within(dialog).getByText('第 3 行 · missing-host · 缺少主机')).toBeTruthy()
    expect(within(dialog).getByText('ss 1 · vmess 1')).toBeTruthy()

    const post = handle.calls.find((call) => call.method === 'POST')
    expect(post?.body).toEqual({ kind: 'paste', content: PASTE_BODY, name: '我的粘贴订阅' })

    fireEvent.click(within(dialog).getByRole('button', { name: '完成' }))
    expect(await screen.findByText('我的粘贴订阅')).toBeTruthy()
    expect(handle.count('/api/v1/subscriptions', 'GET')).toBeGreaterThanOrEqual(2)
  })

  it('本地文件导入把文件内容按 file 类型提交', async () => {
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
        {
          method: 'POST',
          path: '/api/v1/subscriptions',
          respond: () =>
            json(
              {
                subscription: { ...TEST_SUBSCRIPTION, id: 'sub-file', name: '文件导入', kind: 'file' },
                imported: 1,
                duplicated: 0,
                issues: [],
                nodes: [],
                parsedKinds: { ss: 1 },
                source: { kind: 'file' },
              },
              201,
            ),
        },
      ],
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    fireEvent.click(await screen.findByRole('button', { name: '导入第一个订阅' }))
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.click(within(dialog).getByRole('radio', { name: '本地文件' }))

    const file = new File(['ss://YWVzLTI1Ni1nY206cGFzcw@file.example.com:8388#文件节点'], 'nodes.txt', {
      type: 'text/plain',
    })
    fireEvent.change(within(dialog).getByLabelText('选择订阅文件'), { target: { files: [file] } })

    expect(await within(dialog).findByText('nodes.txt')).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))

    await waitFor(() => {
      const post = handle.calls.find((call) => call.method === 'POST')
      expect((post?.body as { kind?: string } | undefined)?.kind).toBe('file')
    })
    const post = handle.calls.find((call) => call.method === 'POST')
    expect((post?.body as { content?: string } | undefined)?.content).toContain('file.example.com:8388')
  })

  it('粘贴 Clash YAML 时按引擎结果列出逐条问题（含行号）', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
        {
          method: 'POST',
          path: '/api/v1/subscriptions',
          respond: () =>
            json(
              {
                subscription: {
                  ...TEST_SUBSCRIPTION,
                  id: 'sub-yaml',
                  name: '本地 YAML',
                  kind: 'paste',
                },
                imported: 1,
                duplicated: 0,
                // 引擎对 YAML 里不支持的协议逐条报问题，界面原样展示行号与原因。
                issues: [{ line: 6, reason: '不支持的协议：vless', kind: 'unsupported_protocol' }],
                nodes: [],
                parsedKinds: { ss: 1 },
                source: { kind: 'paste' },
              },
              201,
            ),
        },
      ],
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    fireEvent.click(await screen.findByRole('button', { name: '导入第一个订阅' }))
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.click(within(dialog).getByRole('radio', { name: '粘贴内容' }))
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), { target: { value: '本地 YAML' } })
    fireEvent.change(within(dialog).getByLabelText('订阅内容'), {
      target: {
        value:
          'proxies:\n  - name: "香港-01"\n    type: ss\n    server: hk.example.com\n    port: 8388\n  - name: "美西-02"\n    type: vless\n',
      },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))

    expect(await within(dialog).findByText(/已导入「本地 YAML」/)).toBeTruthy()
    expect(
      within(dialog).getByText('第 6 行 · unsupported_protocol · 不支持的协议：vless'),
    ).toBeTruthy()
  })

  it('导入失败时原样展示引擎原因且不关闭对话框', async () => {
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
        {
          method: 'POST',
          path: '/api/v1/subscriptions',
          respond: () => apiError(422, 'PARSE_FAILED', 'YAML 第 3 行语法有误，无法解析'),
        },
      ],
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    fireEvent.click(await screen.findByRole('button', { name: '导入第一个订阅' }))
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.click(within(dialog).getByRole('radio', { name: '粘贴内容' }))
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), {
      target: { value: '我的粘贴订阅' },
    })
    fireEvent.change(within(dialog).getByLabelText('订阅内容'), {
      target: { value: 'proxies:\n  - name: hk' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))

    expect(await within(dialog).findByText('YAML 第 3 行语法有误，无法解析')).toBeTruthy()
    expect(screen.getByTestId('import-dialog')).toBeTruthy()
    expect(handle.count('/api/v1/subscriptions', 'POST')).toBe(1)
  })

  it('非法订阅地址在前端就被挡住，不会发出请求', async () => {
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
      ],
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    fireEvent.click(await screen.findByRole('button', { name: '导入第一个订阅' }))
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    // 名称必填先满足，才能测到地址校验这条防线
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), { target: { value: '地址非法订阅' } })
    fireEvent.change(within(dialog).getByLabelText('订阅地址'), {
      target: { value: 'ftp://example.com/sub' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))

    expect(await within(dialog).findByText('订阅地址只支持 http/https')).toBeTruthy()
    expect(handle.count('/api/v1/subscriptions', 'POST')).toBe(0)
  })

  it('停用与删除都回写引擎，删除后回到真实空态', async () => {
    let subs: Subscription[] = [{ ...TEST_SUBSCRIPTION }]
    const handle = mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: subs, total: subs.length }),
        },
        {
          method: 'PATCH',
          path: '/api/v1/subscriptions/sub-1',
          respond: (request) => {
            const patch = (request.body ?? {}) as { enabled?: boolean; name?: string }
            subs = subs.map((item) => ({ ...item, ...patch }))
            return json(subs[0])
          },
        },
        {
          method: 'DELETE',
          path: '/api/v1/subscriptions/sub-1',
          respond: () => {
            subs = []
            return new Response(null, { status: 204 })
          },
        },
      ],
      m1Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    expect(await screen.findByText('示例订阅')).toBeTruthy()

    // 启用状态时不应显示停用提示
    expect(screen.queryByText('停用后节点仍保留，仅停止自动更新')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '停用' }))

    await waitFor(() => {
      expect(screen.getByText('已停用')).toBeTruthy()
    })
    expect(handle.count('/api/v1/subscriptions/sub-1', 'PATCH')).toBe(1)

    // 停用后且有节点时应显示提示（TEST_SUBSCRIPTION nodeCount: 2）
    expect(screen.getByText('停用后节点仍保留，仅停止自动更新')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '删除' }))
    fireEvent.click(await screen.findByRole('button', { name: '确认删除' }))

    expect(await screen.findByText('还没有订阅')).toBeTruthy()
    expect(handle.count('/api/v1/subscriptions/sub-1', 'DELETE')).toBe(1)
  })
})

describe('订阅管理：统计卡与更新频率（表29）', () => {
  it('四卡统计与频率/下次更新列来自订阅真实数据', async () => {
    const items: Subscription[] = [
      {
        ...TEST_SUBSCRIPTION,
        id: 'sub-a',
        name: '甲订阅',
        nodeCount: 10,
        updateCron: '0 */6 * * *',
        nextUpdateAt: '2026-11-07T08:00:00+08:00',
        autoCheck: true,
      },
      {
        ...TEST_SUBSCRIPTION,
        id: 'sub-b',
        name: '乙订阅',
        nodeCount: 5,
        enabled: false,
        updateCron: '0 9 * * *',
        nextUpdateAt: '2026-11-07T09:00:00+08:00',
      },
      { ...TEST_SUBSCRIPTION, id: 'sub-c', name: '丙订阅', nodeCount: 0, enabled: false },
    ]
    mockApi(
      [{ method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items, total: items.length }) }],
      m1Meta({ counts: { subscriptions: 2, nodes: 15, runs: 0 } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    const stats = await screen.findByLabelText('订阅统计')
    expect(within(stats).getByText('订阅总数')).toBeTruthy()
    expect(within(stats).getByText('覆盖节点')).toBeTruthy()
    await waitFor(() => expect(within(stats).getByText('15')).toBeTruthy())
    expect(within(stats).getByText('自动更新')).toBeTruthy()
    // 表29：自动更新按「频率非手动」计数，停用但配置了频率也要算进去。
    const autoCard = within(stats).getByText('自动更新').closest('.app-stat-card') as HTMLElement
    expect(within(autoCard).getByText('2')).toBeTruthy()

    const table = await screen.findByRole('table', { name: '订阅列表' })
    expect(within(table).getByText(/每 6 小时/)).toBeTruthy()
    expect(within(table).getByText('0 */6 * * *')).toBeTruthy()
    expect(within(table).getByText('仅手动')).toBeTruthy()

    // 验证停用提示：sub-b (enabled=false, nodeCount=5) 应显示，sub-c (enabled=false, nodeCount=0) 不显示
    const disabledHints = screen.getAllByText('停用后节点仍保留，仅停止自动更新')
    expect(disabledHints.length).toBe(1) // 只有 sub-b 显示提示

    fireEvent.click(screen.getByRole('button', { name: '更新任务' }))
  })
})

describe('事件86：订阅编辑频率预设下拉与保存同步提示（表29 / 表30 / 表31）', () => {
  const editRoutes = (item: Subscription) => [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [item], total: 1 }),
    },
    {
      method: 'PATCH',
      path: '/api/v1/subscriptions/sub-1',
      respond: () => json({ ...item, updateCron: '0 10 * * 1' }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => json({ items: [], total: 0, matched: 0 }),
    },
  ]

  it('更新频率是 Word 预设下拉，可选自定义，保存后立即同步到订阅更新调度', async () => {
    const item: Subscription = {
      ...TEST_SUBSCRIPTION,
      updateCron: '0 9 * * *',
      autoCheck: true,
    }
    const handle = mockApi(editRoutes(item), m1Meta())
    installBridge()
    renderRoute('/settings/subscriptions')

    const table = await screen.findByRole('table', { name: '订阅列表' })
    fireEvent.click(within(table).getByRole('button', { name: '编辑' }))
    const dialog = await screen.findByRole('dialog', { name: '编辑订阅' })

    const frequency = within(dialog).getByLabelText('更新频率') as HTMLSelectElement
    expect(frequency.tagName).toBe('SELECT')
    expect(frequency.value).toBe('0 9 * * *')
    expect(Array.from(frequency.options).map((option) => option.value)).toEqual(
      expect.arrayContaining(['', '0 9 * * *', '0 */6 * * *', '0 10 * * 1', '__custom__']),
    )
    // 仍是统一编辑弹窗：地址（只读脱敏展示）、频率、启停、自动检查都在一处。
    expect(within(dialog).getByText('https://example.com/***')).toBeTruthy()
    expect(within(dialog).getByLabelText('启用订阅')).toBeTruthy()
    expect(within(dialog).getByLabelText('更新后自动检查')).toBeTruthy()

    fireEvent.change(frequency, { target: { value: '0 10 * * 1' } })
    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))
    await waitFor(() => expect(handle.count('/api/v1/subscriptions/sub-1', 'PATCH')).toBe(1))
    const patch = handle.calls.find(
      (call) => call.method === 'PATCH' && call.url.pathname.endsWith('/sub-1'),
    )
    expect(patch?.body).toMatchObject({ updateCron: '0 10 * * 1' })
    // 保存反馈也必须给出「立即同步到订阅更新调度」的提示。
    await waitFor(() =>
      expect(screen.getAllByText(/保存后立即同步到订阅更新调度/).length).toBeGreaterThan(0),
    )
  })

  // 阶段 A 验收：生产编辑入口（订阅管理/更新任务共用的 SubscriptionEditDialog）
  // 必须显示 system/direct 与 clash/generic/custom，默认 system + clash，
  // 并把选择随 PATCH 保存——否则「编辑过的订阅」只能靠导入时的值，刷新口径不一致。
  it('编辑弹窗显示并保存网络模式与请求配置（默认 system + clash）', async () => {
    const item: Subscription = { ...TEST_SUBSCRIPTION, updateCron: '0 9 * * *' }
    const handle = mockApi(editRoutes(item), m1Meta())
    installBridge()
    renderRoute('/settings/subscriptions')

    const table = await screen.findByRole('table', { name: '订阅列表' })
    fireEvent.click(within(table).getByRole('button', { name: '编辑' }))
    const dialog = await screen.findByRole('dialog', { name: '编辑订阅' })

    const network = within(dialog).getByRole('radiogroup', { name: '网络模式' })
    expect(within(network).getByRole('radio', { name: '跟随系统网络' }).getAttribute('aria-checked')).toBe('true')
    expect(within(network).getByRole('radio', { name: '直连' }).getAttribute('aria-checked')).toBe('false')

    const profile = within(dialog).getByRole('radiogroup', { name: '请求配置' })
    expect(within(profile).getByRole('radio', { name: 'Clash 兼容' }).getAttribute('aria-checked')).toBe('true')
    expect(within(profile).getByRole('radio', { name: '通用' }).getAttribute('aria-checked')).toBe('false')
    expect(within(profile).getByRole('radio', { name: '自定义' }).getAttribute('aria-checked')).toBe('false')

    fireEvent.click(within(network).getByRole('radio', { name: '直连' }))
    fireEvent.click(within(profile).getByRole('radio', { name: '通用' }))
    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))

    await waitFor(() => expect(handle.count('/api/v1/subscriptions/sub-1', 'PATCH')).toBe(1))
    const patch = handle.calls.find(
      (call) => call.method === 'PATCH' && call.url.pathname.endsWith('/sub-1'),
    )
    expect(patch?.body).toMatchObject({ networkMode: 'direct', requestProfile: 'generic' })
  })

  it('自定义 Cron 非五段式时逐字提示且不发写请求', async () => {
    const item: Subscription = { ...TEST_SUBSCRIPTION, updateCron: '0 9 * * *' }
    const handle = mockApi(editRoutes(item), m1Meta())
    installBridge()
    renderRoute('/settings/subscriptions')

    const table = await screen.findByRole('table', { name: '订阅列表' })
    fireEvent.click(within(table).getByRole('button', { name: '编辑' }))
    const dialog = await screen.findByRole('dialog', { name: '编辑订阅' })
    fireEvent.change(within(dialog).getByLabelText('更新频率'), {
      target: { value: '__custom__' },
    })
    fireEvent.change(within(dialog).getByLabelText('自定义 Cron'), {
      target: { value: '0 9 * *' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))
    expect(
      await screen.findByText('Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *'),
    ).toBeTruthy()
    expect(handle.count('/api/v1/subscriptions/sub-1', 'PATCH')).toBe(0)
  })
})

// ── 订阅导入 CTA 层级收敛（Gemini 正式 UI/UX 审查）──
//
// 与节点管理页的重复强调同源：卡片页头曾把「导入订阅」标成 primary，和空态的
// 导入动作抢同一个重心。这里锁住：页头导入降为 ghost 但保持可用、空态只剩唯一
// primary 导入动作，两者打开的是同一个既有对话框。
describe('订阅导入 CTA 层级（Gemini UI/UX 审查）', () => {
  /** 层级只用设计系统给出的 variant 类名表达，不新增自定义样式。 */
  const classesOf = (element: HTMLElement) => element.className.split(/\s+/)

  it('有订阅时页头「导入订阅」仍可用但降为 ghost，其它页头动作不变', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
        },
      ],
      m1Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    expect(await screen.findByRole('table', { name: '订阅列表' })).toBeTruthy()

    const headerImport = screen.getByRole('button', { name: '导入订阅' }) as HTMLButtonElement
    expect(headerImport.disabled).toBe(false)
    expect(headerImport.title).toBe('导入订阅')
    expect(classesOf(headerImport)).toContain('ui-button--ghost')
    expect(classesOf(headerImport)).not.toContain('ui-button--primary')
    // 有订阅时没有空态 CTA，页头导入是唯一入口，且不开第二个弹窗
    expect(screen.queryByRole('button', { name: '导入第一个订阅' })).toBeNull()

    // 页头其它动作没被顺手改动
    expect(classesOf(screen.getByRole('button', { name: '刷新列表' }) as HTMLElement)).toContain(
      'ui-button--secondary',
    )
    expect(classesOf(screen.getByRole('button', { name: '更新任务' }) as HTMLElement)).toContain(
      'ui-button--ghost',
    )

    fireEvent.click(headerImport)
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    expect(within(dialog).getByRole('radio', { name: '订阅链接' })).toBeTruthy()
  })

  it('无订阅空态「导入第一个订阅」是唯一 primary 导入动作，页头导入只作次级且指向同一对话框', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [], total: 0 }),
        },
      ],
      m1Meta({ counts: { subscriptions: 0, nodes: 0, runs: 0 } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    expect(await screen.findByText('还没有订阅')).toBeTruthy()

    const emptyCta = screen.getByRole('button', { name: '导入第一个订阅' }) as HTMLButtonElement
    expect(emptyCta.disabled).toBe(false)
    expect(classesOf(emptyCta)).toContain('ui-button--primary')

    const headerImport = screen.getByRole('button', { name: '导入订阅' }) as HTMLButtonElement
    expect(headerImport.disabled).toBe(false)
    expect(classesOf(headerImport)).toContain('ui-button--ghost')
    expect(classesOf(headerImport)).not.toContain('ui-button--primary')

    // 全页只有一个 primary 导入动作：「导入第一个订阅」
    const importButtons = screen
      .getAllByRole('button')
      .filter((button) => /导入/.test(button.textContent ?? ''))
    expect(importButtons.map((button) => button.className.includes('ui-button--primary'))).toEqual([
      false,
      true,
    ])

    // 两个入口走同一个既有对话框，不是一个新造的空态专用弹窗
    fireEvent.click(headerImport)
    expect(await screen.findByTestId('import-dialog')).toBeTruthy()
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('import-dialog')).toBeNull())

    fireEvent.click(emptyCta)
    expect(await screen.findByTestId('import-dialog')).toBeTruthy()
    expect(
      within(screen.getByTestId('import-dialog')).getByRole('radio', { name: '粘贴内容' }),
    ).toBeTruthy()
  })

  it('subscriptions 能力不可用时页头导入继续禁用，真实说明与「订阅库未连接」空态保持原样', async () => {
    mockApi(
      [],
      m1Meta({ capabilities: { ...m1Meta().capabilities, subscriptions: false } }),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    expect(await screen.findByText('订阅能力当前不可用')).toBeTruthy()
    // meta 未返回时能力也一律按不可用处理：先等「引擎已就绪」证明 meta 已真实到位，
    // 这样断言的是 subscriptions=false 这个能力态，而不是冷启动窗口。
    await waitFor(
      () =>
        expect(
          (document.querySelector('.app-engine-card__label')?.textContent ?? '').trim(),
        ).toBe('引擎已就绪'),
      { timeout: 3000 },
    )
    const headerImport = screen.getByRole('button', { name: '导入订阅' }) as HTMLButtonElement
    expect(headerImport.disabled).toBe(true)
    // 禁用原因仍是真实说明，没有被层级调整顺手改写
    expect(headerImport.title).toBe('本地引擎未就绪，订阅能力暂不可用')
    expect(classesOf(headerImport)).toContain('ui-button--ghost')
    expect(classesOf(headerImport)).not.toContain('ui-button--primary')
    expect(screen.getByText('订阅库未连接')).toBeTruthy()
    expect(screen.queryByRole('button', { name: '导入第一个订阅' })).toBeNull()
  })
})
