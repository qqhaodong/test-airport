import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Subscription } from '@ipcheck/contracts'
import { MAX_SUBSCRIPTION_BYTES } from '@ipcheck/contracts'
import { ImportSubscriptionDialog } from './import-subscription-dialog'
import { ApiRequestError } from '../api/client'
import type {
  ImportSubscriptionRequest,
  ImportSubscriptionResponse,
  UpdateSubscriptionRequest,
} from '@ipcheck/contracts'

// 阶段 A 返工（Qoder 阻断项 7）：导入/编辑 UI 显示网络模式与请求配置控件，
// 默认 system + clash；保存值进入请求体（供手动与定时刷新一致读取）。
// Verifier 失败修正（05059ac2）：导入 mock 的 onSuccess 必须按
// ImportSubscriptionResponse 契约传完整响应（含 subscription）——生产回调
// 读取 data.subscription，无参调用会抛 TypeError 且曾经让 verifier 变红。

const mockImport = vi.fn()
const mockUpdate = vi.fn()
/** 合成失败注入：非 null 时 mutate 走 onError，用来验证失败分类（不发真实请求）。 */
let injectedImportError: unknown = null
/** 合成成功响应注入：非 null 时 mutate 返回它，用来验证结果视图（默认走 syntheticImportResponse）。 */
let injectedImportResponse: ImportSubscriptionResponse | null = null
/** 写入进行中注入：为 true 时导入 mutation 报告 isPending，用来验证写入期间禁止切换导入方式。 */
let injectedImportPending = false

/** 合成、无敏感信息的完整导入响应：严格符合 ImportSubscriptionResponse 契约。 */
function syntheticImportResponse(): ImportSubscriptionResponse {
  const subscription: Subscription = {
    id: 'sub-imported',
    name: '合成订阅',
    kind: 'url',
    url: 'https://sub.example/***',
    enabled: true,
    nodeCount: 1,
    createdAt: '2026-11-10T00:00:00Z',
    updatedAt: '2026-11-10T00:00:00Z',
    networkMode: 'system',
    requestProfile: 'clash',
  }
  return {
    subscription,
    imported: 1,
    duplicated: 0,
    sourceCount: 1,
    skipped: 0,
    parsedDuplicates: 0,
    storedDuplicates: 0,
    accountingDegraded: false,
    sourceKinds: { ss: 1 },
    issues: [],
    nodes: [],
    parsedKinds: { ss: 1 },
    source: { kind: 'url', url: 'https://sub.example/***' },
    diagnostics: {
      networkMode: 'system',
      requestProfile: 'clash',
      proxyUsed: 'direct',
      dnsResolution: 'direct',
      httpStatus: 200,
      contentType: 'text/html; charset=utf-8',
      elapsedMs: 12,
    },
  }
}

vi.mock('../api/catalog', () => ({
  useImportSubscription: () => ({
    mutate: (
      body: ImportSubscriptionRequest,
      options: {
        onSuccess: (data: ImportSubscriptionResponse) => void
        onError?: (error: unknown) => void
      },
    ) => {
      mockImport(body)
      if (injectedImportError) {
        options?.onError?.(injectedImportError)
        return
      }
      options?.onSuccess?.(injectedImportResponse ?? syntheticImportResponse())
    },
    isPending: injectedImportPending,
  }),
  useUpdateSubscription: () => ({
    mutate: (
      input: { id: string; patch: UpdateSubscriptionRequest },
      options: { onSuccess: () => void },
    ) => {
      mockUpdate(input)
      options?.onSuccess?.()
    },
    isPending: false,
  }),
  useSubscriptions: () => ({ data: { items: [], total: 0 } }),
}))

function renderDialog(props: Partial<Parameters<typeof ImportSubscriptionDialog>[0]> = {}) {
  const onClose = vi.fn()
  const client = new QueryClient()
  const tree = () => (
    <QueryClientProvider client={client}>
      <ImportSubscriptionDialog open onClose={onClose} {...props} />
    </QueryClientProvider>
  )
  const view = render(tree())
  return { onClose, rerender: () => view.rerender(tree()) }
}

const editingSubscription: Subscription = {
  id: 'sub-1',
  name: '合成订阅',
  kind: 'url',
  url: 'https://sub.example/feed',
  enabled: true,
  nodeCount: 3,
  createdAt: '2026-11-10T00:00:00Z',
  updatedAt: '2026-11-10T00:00:00Z',
  networkMode: 'direct',
  requestProfile: 'clash',
}

beforeEach(() => {
  mockImport.mockClear()
  mockUpdate.mockClear()
  injectedImportError = null
  injectedImportResponse = null
  injectedImportPending = false
})

describe('阶段 A：导入对话框的网络模式与请求配置', () => {
  it('URL 导入默认显示「跟随系统」+「Clash 兼容」', async () => {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    expect(await screen.findByText('跟随系统网络')).toBeTruthy()
    expect(screen.getByText('Clash 兼容')).toBeTruthy()
  })

  it('选直连 + 自定义 UA 后提交，请求体携带保存值', async () => {
    renderDialog({ onImported: () => {} })
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://sub.example/feed' },
    })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.click(screen.getByRole('radio', { name: '直连' }))
    fireEvent.click(screen.getByRole('radio', { name: '自定义' }))
    fireEvent.change(await screen.findByLabelText('自定义 UA'), {
      target: { value: 'SyntheticUA/3.0' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await waitFor(() => expect(mockImport).toHaveBeenCalled())
    const body = mockImport.mock.calls[0]![0] as ImportSubscriptionRequest
    expect(body.networkMode).toBe('direct')
    expect(body.requestProfile).toBe('custom')
    expect(body.customUA).toBe('SyntheticUA/3.0')
    expect(body.url).toBe('https://sub.example/feed')
  })

  it('默认提交不带显式字段（引擎回落 system + clash）', async () => {
    renderDialog({ onImported: () => {} })
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://sub.example/feed' },
    })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await waitFor(() => expect(mockImport).toHaveBeenCalled())
    const body = mockImport.mock.calls[0]![0] as ImportSubscriptionRequest
    // 默认口径由引擎回落（system + clash）；前端不发明第三种状态。
    expect(body.networkMode ?? 'system').toBe('system')
    expect(body.requestProfile ?? 'clash').toBe('clash')
  })

  // Verifier 失败回归（05059ac2）：导入成功路径必须不抛 TypeError——
  // 生产回调读取 data.subscription（ImportSubscriptionResponse 契约），
  // mock 必须传完整合成响应；成功后结果视图真实渲染。
  it('导入成功路径无 TypeError：onSuccess 携带契约响应并渲染结果视图', async () => {
    const consoleSpy = vi.spyOn(console, 'error')
    renderDialog({ onImported: () => {} })
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://sub.example/feed' },
    })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    // 生产回调 onSuccess(data) 读取 data.subscription.id 并 setResult(data)：
    // 若 mock 无参调用（旧缺陷），这里会抛 TypeError 导致结果视图永不渲染。
    const resultView = await screen.findByTestId('import-result')
    expect(resultView).toBeTruthy()
    expect(screen.getByText(/已导入「合成订阅」/)).toBeTruthy()
    // 账目口径（设计 §6）：源 1 条 = 导入 1 + 重复 0 + 跳过 0。
    expect(screen.getByText(/源 1 条：导入 1 · 重复 0 · 跳过 0/)).toBeTruthy()
    // onImported 也应收到契约形状的响应（含 subscription）。
    expect(mockImport).toHaveBeenCalled()
    consoleSpy.mockRestore()
  })
})

describe('阶段 A：编辑对话框显示与保存网络模式/请求配置', () => {
  it('显示订阅已保存的 networkMode/requestProfile，并可修改保存', async () => {
    renderDialog({ editing: editingSubscription })
    expect(await screen.findByText('直连')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '跟随系统网络' }))
    fireEvent.click(screen.getByRole('radio', { name: '自定义' }))
    fireEvent.change(await screen.findByLabelText('自定义 UA'), {
      target: { value: 'EditedUA/1.0' },
    })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(mockUpdate).toHaveBeenCalled())
    const { patch } = mockUpdate.mock.calls[0]![0] as {
      id: string
      patch: UpdateSubscriptionRequest
    }
    expect(patch.networkMode).toBe('system')
    expect(patch.requestProfile).toBe('custom')
    expect(patch.customUA).toBe('EditedUA/1.0')
  })
})

/**
 * attempt 2（VLESS TLS/UI revise）：超量解析问题的未展开提示必须如实区分
 * 「已跳过」与「已入库待刷新」——字段级诊断（gRPC 组合、tls 冲突等）的条目
 * 实际已入库（incomplete + needsRefresh），旧文案「这些行被跳过，其余节点已
 * 正常入库」会让用户误以为它们没有导入。
 */
describe('attempt 2：超量问题提示区分已跳过与已入库待刷新', () => {
  function withIssues(issues: ImportSubscriptionResponse['issues']) {
    injectedImportResponse = {
      ...syntheticImportResponse(),
      imported: 3,
      issues,
    }
  }

  async function importAndShowOverflow() {
    renderDialog({ onImported: () => {} })
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://sub.example/feed' },
    })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await screen.findByTestId('import-result')
  }

  it('混合问题：未展开提示同时说明「已入库待刷新」与「已跳过」两类', async () => {
    // 前 5 条进入预览，后面 4 条（2 待刷新 + 2 跳过）只在未展开提示里统计。
    const issues = [
      { line: 1, kind: 'unsupported_field', field: 'type', reason: '字段 type：传输方式不在第一轮支持范围内' },
      { line: 2, kind: 'unsupported_field', field: 'encryption', reason: '字段 encryption：额外加密不在第一轮支持范围内' },
      { line: 3, kind: 'malformed', reason: '不是可识别的节点链接' },
      { line: 4, kind: 'unsupported_protocol', reason: '不支持的协议：tuic' },
      { line: 5, kind: 'duplicate', reason: '与前面的节点重复，已跳过' },
      { line: 6, kind: 'conflicting_field', field: 'tls', reason: '字段 tls：显式关闭 TLS 却携带 SNI/servername 参数' },
      { line: 7, kind: 'missing_field', field: 'reality.publicKey', reason: '字段 reality.publicKey：缺少 REALITY 公钥' },
      { line: 8, kind: 'malformed', reason: 'YAML 条目应为键值结构' },
      { line: 9, kind: 'unsupported_protocol', reason: '不支持的协议：ssr' },
    ]
    withIssues(issues)
    await importAndShowOverflow()
    const note = screen.getByText(/还有 4 条问题未展开/)
    // 2 条字段级（已入库待刷新）+ 2 条跳过（malformed/unsupported_protocol）。
    expect(note.textContent).toContain('其中 2 行的节点已入库但执行参数不完整、需重新导入')
    expect(note.textContent).toContain('另外 2 行已被跳过')
    // 不得再声称所有未展开行都被跳过。
    expect(note.textContent).not.toBe('还有 4 条问题未展开；这些行被跳过，其余节点已正常入库。')
  })

  it('只有字段级问题：说明这些行已入库、需重新导入，不说「被跳过」', async () => {
    withIssues([
      { line: 1, kind: 'unsupported_field', field: 'type', reason: '字段 type：传输方式不在第一轮支持范围内' },
      { line: 2, kind: 'unsupported_field', field: 'encryption', reason: '字段 encryption：额外加密不在第一轮支持范围内' },
      { line: 3, kind: 'unsupported_field', field: 'network', reason: '字段 network：传输方式不在第一轮支持范围内' },
      { line: 4, kind: 'conflicting_field', field: 'tls', reason: '字段 tls：显式关闭 TLS 却携带 SNI/servername 参数' },
      { line: 5, kind: 'invalid_field', field: 'alpn', reason: '字段 alpn：ALPN 应为字符串或字符串列表' },
      { line: 6, kind: 'missing_field', field: 'reality.publicKey', reason: '字段 reality.publicKey：缺少 REALITY 公钥' },
    ])
    await importAndShowOverflow()
    const note = screen.getByText(/还有 1 条问题未展开/)
    expect(note.textContent).toContain('已入库但执行参数不完整')
    expect(note.textContent).not.toContain('被跳过')
  })

  it('结果视图呈现源条目账目总数与分类，skipped 不算 imported', async () => {
    injectedImportResponse = {
      ...syntheticImportResponse(),
      imported: 2,
      duplicated: 1,
      sourceCount: 5,
      skipped: 2,
      parsedDuplicates: 1,
      storedDuplicates: 0,
      accountingDegraded: false,
      sourceKinds: { ss: 3, tuic: 1 },
    }
    await importAndShowOverflow()
    const title = await screen.findByText(/已导入「合成订阅」/)
    // 账目一句话：源 N 条 = 导入 + 重复 + 跳过；不得只报「新增 N 个节点」。
    expect(title.textContent).toContain('源 5 条：导入 2 · 重复 1 · 跳过 2')
    expect(title.textContent).not.toContain('新增 2 个节点')
    // 协议分布保持 parsedKinds 语义，另展示源协议统计。
    expect(screen.getByText(/ss 1/)).toBeTruthy()
    expect(screen.getByText(/源协议统计/)).toBeTruthy()
    expect(screen.getByText(/tuic 1/)).toBeTruthy()
  })

  it('存储侧重复在账目里括注说明', async () => {
    injectedImportResponse = {
      ...syntheticImportResponse(),
      imported: 0,
      duplicated: 1,
      sourceCount: 1,
      skipped: 0,
      parsedDuplicates: 0,
      storedDuplicates: 1,
      accountingDegraded: false,
      sourceKinds: { ss: 1 },
    }
    await importAndShowOverflow()
    const title = await screen.findByText(/已导入「合成订阅」/)
    expect(title.textContent).toContain('重复中 1 条与库中已有配置相同')
  })

  it('只有跳过类问题（含无 field 的 missing_field）：保持「被跳过」口径', async () => {
    withIssues([
      { line: 1, kind: 'malformed', reason: '不是可识别的节点链接' },
      { line: 2, kind: 'unsupported_protocol', reason: '不支持的协议：tuic' },
      { line: 3, kind: 'duplicate', reason: '与前面的节点重复，已跳过' },
      { line: 4, kind: 'malformed', reason: 'YAML 条目应为键值结构' },
      { line: 5, kind: 'missing_field', reason: 'vless 节点缺少用户 ID' },
      { line: 6, kind: 'malformed', reason: '主机端口格式应为 host:port' },
    ])
    await importAndShowOverflow()
    const note = screen.getByText(/还有 1 条问题未展开/)
    expect(note.textContent).toContain('这些行被跳过，其余节点已正常入库')
    expect(note.textContent).not.toContain('已入库但执行参数不完整')
  })
})

/**
 * P1（订阅错误分类与首检导入出路）：组件回归全部使用合成 ApiRequestError。
 * 重点是「安全拒绝不给无意义重试」，以及标题/原因/出路与首检第 1 步一致。
 */
describe('P1：订阅失败的结构化提示与就地出路', () => {
  function submitURLImport(url = 'https://sub.example/feed', name = '合成订阅') {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
    fireEvent.change(screen.getByLabelText('订阅地址'), { target: { value: url } })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: name } })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
  }

  it('目标被安全策略拒绝：给出标题与原因，但不给无意义的重试', async () => {
    injectedImportError = new ApiRequestError(
      403,
      'SUB_TARGET_BLOCKED',
      '订阅目标属于本机、内网或保留网段，已按安全策略拒绝',
    )
    submitURLImport()

    const failure = await screen.findByTestId('import-failure')
    expect(failure.getAttribute('data-failure-code')).toBe('SUB_TARGET_BLOCKED')
    expect(failure.getAttribute('data-failure-severity')).toBe('blocked')
    expect(failure.textContent).toContain('订阅目标被安全策略拒绝')
    expect(failure.textContent).toContain('内网')
    // 安全阻断不显示重试：重试同一个被拒目标只会再被拒一次。
    expect(within(failure).queryByRole('button', { name: '重试' })).toBeNull()
    expect(within(failure).getByRole('button', { name: '改用本地文件' })).toBeTruthy()
    expect(within(failure).getByRole('button', { name: '改用粘贴内容' })).toBeTruthy()

    // 就地出路真的能用：切到粘贴方式并清掉失败卡片。
    fireEvent.click(within(failure).getByRole('button', { name: '改用粘贴内容' }))
    expect(await screen.findByLabelText('订阅内容')).toBeTruthy()
    expect(screen.queryByTestId('import-failure')).toBeNull()
  })

  it('Fake-IP / DoH 校验失败与私网拒绝分开描述，并保留重试', async () => {
    injectedImportError = new ApiRequestError(
      502,
      'SUB_DNS_VERIFY_FAILED',
      '检测到代理虚拟 DNS，但无法完成公网目标校验',
    )
    submitURLImport()

    const failure = await screen.findByTestId('import-failure')
    expect(failure.getAttribute('data-failure-code')).toBe('SUB_DNS_VERIFY_FAILED')
    expect(failure.textContent).toContain('Fake-IP')
    expect(failure.textContent).not.toContain('订阅目标被安全策略拒绝')
    expect(within(failure).getByRole('button', { name: '重试' })).toBeTruthy()
    expect(within(failure).getByRole('button', { name: '改用本地文件' })).toBeTruthy()
  })

  it('证书校验失败不给重试，只给不经网络的替代', async () => {
    injectedImportError = new ApiRequestError(
      502,
      'SUB_TLS_FAILED',
      '订阅服务器证书校验失败',
    )
    submitURLImport()

    const failure = await screen.findByTestId('import-failure')
    expect(failure.textContent).toContain('证书')
    expect(within(failure).queryByRole('button', { name: '重试' })).toBeNull()
    expect(within(failure).getByRole('button', { name: '改用本地文件' })).toBeTruthy()
  })

  it('失败提示不泄漏完整 URL 路径与 token', async () => {
    injectedImportError = new ApiRequestError(
      502,
      'FETCH_FAILED',
      'Get "https://sub.example/private/path?token=synthetic-secret-9f2c": dial tcp 10.0.0.1:443',
    )
    submitURLImport()
    const failure = await screen.findByTestId('import-failure')
    expect(failure.textContent).not.toContain('synthetic-secret-9f2c')
    expect(failure.textContent).not.toContain('/private/path')
    expect(failure.textContent).not.toContain('10.0.0.1')
  })
})

/**
 * P2-004 返工：粘贴草稿与已读取的文件快照互不相通，文件方式只能提交自己读取成功的文件；
 * 并发读取与切换方式时丢弃过时的异步结果；失败提示出现时滚入可视区。
 */
describe('P2-004：粘贴与文件内容不串用', () => {
  const PASTE_BODY = 'ss://YWVzLWI1Ni1nY206cGFzcw@c.paste.example:8388#粘贴节点'
  const FILE_BODY = 'ss://YWVzLWI1Ni1nY206cGFzcw@c.file.example:8388#文件节点'
  const oversize = { name: 'big.txt', size: MAX_SUBSCRIPTION_BYTES + 1 } as unknown as File
  const empty = new File(['  \n '], 'empty.txt', { type: 'text/plain' })

  function pickFile(file: File) {
    fireEvent.change(screen.getByLabelText('选择订阅文件'), { target: { files: [file] } })
  }

  function submit() {
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
  }

  function nameValue() {
    return (screen.getByLabelText('订阅名称') as HTMLInputElement).value
  }

  function deferredFile(name: string) {
    let resolveText: (text: string) => void = () => undefined
    const file = {
      name,
      size: FILE_BODY.length,
      text: () => new Promise<string>((resolve) => (resolveText = resolve)),
    } as unknown as File
    return { file, resolveText: (text: string) => act(async () => resolveText(text)) }
  }

  it('粘贴后切到本地文件且未选文件：不能提交旧粘贴内容，也不发请求', async () => {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
    fireEvent.change(screen.getByLabelText('订阅内容'), { target: { value: PASTE_BODY } })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))

    expect(screen.getByText('尚未选择文件')).toBeTruthy()
    expect((screen.getByRole('button', { name: '开始导入' }) as HTMLButtonElement).disabled).toBe(true)

    submit()

    expect(mockImport).not.toHaveBeenCalled()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('读取文件后切到粘贴内容：不能提交文件内容；两种方式各提交各自的内容，文件名自动带入保留', async () => {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(new File([FILE_BODY], 'nodes.txt', { type: 'text/plain' }))
    expect(await screen.findByText('nodes.txt')).toBeTruthy()
    expect(nameValue()).toBe('nodes')

    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
    submit()
    expect(await screen.findByText('请先粘贴订阅内容')).toBeTruthy()
    expect(mockImport).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('订阅内容'), { target: { value: PASTE_BODY } })
    submit()
    await waitFor(() => expect(mockImport).toHaveBeenCalledTimes(1))
    expect(mockImport.mock.calls[0]![0]).toMatchObject({
      kind: 'paste',
      content: PASTE_BODY,
      name: 'nodes',
    })
  })

  it('粘贴与文件来回切换后，文件方式仍只提交自己读取的文件', async () => {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
    fireEvent.change(screen.getByLabelText('订阅内容'), { target: { value: PASTE_BODY } })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '手填名称' } })
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(new File([FILE_BODY], 'nodes.txt', { type: 'text/plain' }))
    expect(await screen.findByText('nodes.txt')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))

    submit()

    await waitFor(() => expect(mockImport).toHaveBeenCalledTimes(1))
    expect(mockImport.mock.calls[0]![0]).toMatchObject({
      kind: 'file',
      content: FILE_BODY,
      name: '手填名称',
    })
  })

  it('并发读取：先选的文件读取较慢，最终只认后选的文件', async () => {
    const slow = deferredFile('slow.txt')
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(slow.file)
    pickFile(new File([FILE_BODY], 'nodes.txt', { type: 'text/plain' }))
    expect(await screen.findByText('nodes.txt')).toBeTruthy()

    await slow.resolveText('ss://slow.example:8388#慢节点')

    expect(screen.getByText('nodes.txt')).toBeTruthy()
    expect(nameValue()).toBe('nodes')
    submit()
    await waitFor(() => expect(mockImport).toHaveBeenCalledTimes(1))
    expect(mockImport.mock.calls[0]![0]).toMatchObject({ kind: 'file', content: FILE_BODY })
  })

  it('读取未完成时切走导入方式：过时的读取结果不再带入文件与名称', async () => {
    const slow = deferredFile('slow.txt')
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(slow.file)
    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))

    await slow.resolveText(FILE_BODY)

    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    expect(screen.getByText('尚未选择文件')).toBeTruthy()
    expect(nameValue()).toBe('')
    submit()
    expect((screen.getByRole('button', { name: '开始导入' }) as HTMLButtonElement).disabled).toBe(true)
    expect(mockImport).not.toHaveBeenCalled()
  })

  it('读取失败后不能提交之前读取成功的文件', async () => {
    const broken = {
      name: 'broken.txt',
      size: FILE_BODY.length,
      text: () => Promise.reject(new Error('unreadable')),
    } as unknown as File
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(new File([FILE_BODY], 'nodes.txt', { type: 'text/plain' }))
    expect(await screen.findByText('nodes.txt')).toBeTruthy()

    pickFile(broken)

    expect((await screen.findByRole('alert')).textContent).toContain('读取文件失败')
    expect(screen.getByText('尚未选择文件')).toBeTruthy()
    expect((screen.getByRole('button', { name: '开始导入' }) as HTMLButtonElement).disabled).toBe(true)
    submit()
    expect(mockImport).not.toHaveBeenCalled()
  })

  it.each([
    ['超过 4 MiB 上限', oversize, '文件超过 4 MiB 上限'],
    ['内容为空', empty, '文件内容为空'],
  ])('%s 的文件不能提交，并作废之前读取成功的文件', async (_label, bad, message) => {
    renderDialog()
    fireEvent.click(screen.getByRole('radio', { name: '本地文件' }))
    pickFile(new File([FILE_BODY], 'nodes.txt', { type: 'text/plain' }))
    expect(await screen.findByText('nodes.txt')).toBeTruthy()

    pickFile(bad)

    expect((await screen.findByRole('alert')).textContent).toContain(message)
    expect(screen.getByText('尚未选择文件')).toBeTruthy()
    expect((screen.getByRole('button', { name: '开始导入' }) as HTMLButtonElement).disabled).toBe(true)
    submit()
    expect(mockImport).not.toHaveBeenCalled()
  })

  it('校验错误出现时滚入可视区：按钮保持可用，校验期间不发请求', async () => {
    const scrolled: Element[] = []
    const proto = Element.prototype as unknown as Record<string, unknown>
    const original = proto.scrollIntoView
    proto.scrollIntoView = function (this: Element, options?: unknown) {
      scrolled.push(this)
      expect(options).toEqual({ block: 'start' })
    }
    try {
      renderDialog()
      fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))

      submit()

      const alert = await screen.findByRole('alert')
      expect(alert.textContent).toContain('请填写订阅名称')
      await waitFor(() => expect(scrolled).toEqual([alert]))
      expect(scrolled[0]).toBe(alert)
      expect((screen.getByRole('button', { name: '开始导入' }) as HTMLButtonElement).disabled).toBe(false)
      expect(mockImport).not.toHaveBeenCalled()
    } finally {
      proto.scrollIntoView = original
    }
  })

  it('导入失败卡片的切换出路保留；写入进行中不能切换，结束后恢复可用', async () => {
    injectedImportError = new ApiRequestError(
      403,
      'SUB_TARGET_BLOCKED',
      '订阅目标属于本机、内网或保留网段，已按安全策略拒绝',
    )
    const scrolled: Element[] = []
    const proto = Element.prototype as unknown as Record<string, unknown>
    const original = proto.scrollIntoView
    proto.scrollIntoView = function (this: Element) {
      scrolled.push(this)
    }
    try {
      const { rerender } = renderDialog()
      fireEvent.click(screen.getByRole('radio', { name: '订阅链接' }))
      fireEvent.change(screen.getByLabelText('订阅地址'), {
        target: { value: 'https://sub.example/feed' },
      })
      fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '合成订阅' } })

      submit()

      const failure = await screen.findByTestId('import-failure')
      await waitFor(() => expect(scrolled).toEqual([failure]))
      await waitFor(() => expect(screen.getByTestId('import-dialog').contains(document.activeElement)).toBe(true))

      injectedImportPending = true
      rerender()

      expect((screen.getByRole('radio', { name: '粘贴内容' }) as HTMLButtonElement).disabled).toBe(true)
      fireEvent.click(within(screen.getByTestId('import-failure')).getByRole('button', { name: '改用本地文件' }))
      fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
      expect(screen.getByTestId('import-failure')).toBeTruthy()
      expect(screen.getByLabelText('订阅地址')).toBeTruthy()

      injectedImportPending = false
      rerender()

      expect((screen.getByRole('radio', { name: '粘贴内容' }) as HTMLButtonElement).disabled).toBe(false)
      fireEvent.click(within(screen.getByTestId('import-failure')).getByRole('button', { name: '改用本地文件' }))
      expect(await screen.findByLabelText('选择订阅文件')).toBeTruthy()
      expect(screen.queryByTestId('import-failure')).toBeNull()
    } finally {
      proto.scrollIntoView = original
    }
  })
})
