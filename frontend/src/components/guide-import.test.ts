import { describe, expect, it } from 'vitest'
import type {
  ImportSubscriptionRequest,
  ImportSubscriptionResponse,
} from '@ipcheck/contracts'
import { ApiRequestError } from '../api/client'
import {
  importFailureSummary,
  importRequestFor,
  importSourceLabel,
  isSubmittable,
  newPasteItem,
  newUrlItem,
  directFallbackFor,
  redactedUrlLabel,
  runImportBatch,
  urlItemProblem,
} from './guide-import'
import type { FileImportItem, ImportItem, ImportItemPatch, UrlImportItem } from './guide-import'

/**
 * 首检批量导入的纯逻辑：脱敏、逐行校验、单来源请求体与逐项成败。
 * 全部是 example.com 合成地址与占位 token，不对应任何真实订阅。
 */

const TOKEN = 'synthetic-token-7f3a'

function fileItem(overrides: Partial<FileImportItem> = {}): FileImportItem {
  return {
    id: 'file-1',
    clientRequestId: 'e33c3626-c969-4707-9079-19a020370c62',
    kind: 'file',
    fileName: 'clash.yaml',
    size: 64,
    fingerprint: 'clash.yaml:64:1',
    content: 'proxies: []',
    status: 'idle',
    ...overrides,
  }
}

function response(name: string, imported = 2): ImportSubscriptionResponse {
  return {
    subscription: {
      id: `sub-${name}`,
      name,
      kind: 'url',
      enabled: true,
      nodeCount: imported,
      createdAt: '2026-11-30T00:00:00Z',
      updatedAt: '2026-11-30T00:00:00Z',
    },
    imported,
    duplicated: 0,
    sourceCount: imported,
    skipped: 0,
    parsedDuplicates: 0,
    storedDuplicates: 0,
    accountingDegraded: false,
    sourceKinds: { ss: imported },
    issues: [],
    nodes: [],
    parsedKinds: { ss: imported },
    source: { kind: 'url' },
  }
}

describe('脱敏来源', () => {
  it('链接只保留协议与主机，路径与 token 不出现', () => {
    const label = redactedUrlLabel(`https://sub.example.com/api/v1/client/subscribe?token=${TOKEN}`)
    expect(label).toBe('https://sub.example.com/***')
    expect(label).not.toContain(TOKEN)
    expect(redactedUrlLabel(`https://sub.example.com:8443/${TOKEN}`)).toBe(
      'https://sub.example.com:8443/***',
    )
    expect(redactedUrlLabel('https://sub.example.com')).toBe('https://sub.example.com')
  })

  it('内嵌凭据与无法解析的输入都不回显原文', () => {
    const withCredentials = redactedUrlLabel(`https://user:${TOKEN}@sub.example.com/x`)
    expect(withCredentials).toBe('https://sub.example.com/***')
    expect(redactedUrlLabel(`not a url ${TOKEN}`)).toBe('订阅链接')
    expect(redactedUrlLabel(`ftp://sub.example.com/${TOKEN}`)).toBe('订阅链接')
  })

  it('文件用完整文件名、粘贴不回显内容', () => {
    expect(importSourceLabel(fileItem({ fileName: 'nodes.backup.yml' }))).toBe('nodes.backup.yml')
    expect(importSourceLabel({ ...newPasteItem(), content: `ss://${TOKEN}` })).toBe('粘贴内容')
  })
})

describe('逐行校验', () => {
  it('空行忽略、格式不合规与同批重复各自说明', () => {
    const rows = [
      newUrlItem('https://a.example.com/sub'),
      newUrlItem(''),
      newUrlItem('ftp://b.example.com'),
      newUrlItem(' https://a.example.com/sub '),
      newUrlItem('https://user:pw@c.example.com/'),
    ]
    expect(urlItemProblem(rows, 0)).toBeNull()
    expect(urlItemProblem(rows, 1)).toBeNull()
    expect(urlItemProblem(rows, 2)).toBe('订阅地址只支持 http/https')
    expect(urlItemProblem(rows, 3)).toBe('与第 1 条链接重复')
    expect(urlItemProblem(rows, 4)).toBe('订阅地址不能包含内嵌凭据')
  })

  it('已导入的行锁定，不再参与校验或提交', () => {
    const done = { ...newUrlItem('https://a.example.com/sub'), status: 'success' as const }
    const rows = [done, newUrlItem('https://a.example.com/sub')]
    expect(urlItemProblem(rows, 0)).toBeNull()
    expect(isSubmittable(done)).toBe(false)
    expect(isSubmittable(rows[1] as ImportItem)).toBe(true)
  })
})

describe('单来源请求体', () => {
  it('系统代理不可用时自动换直连并换新编号；其他错误与已直连的条目不触发', () => {
    const item = newUrlItem('https://a.example.com/sub')
    const proxyDown = { code: 'SUB_NETWORK_CAPABILITY_UNAVAILABLE', title: 't', reason: 'r', actions: [], severity: 'recoverable' as const }
    const next = directFallbackFor(item, proxyDown)
    expect(next?.networkMode).toBe('direct')
    expect(next?.clientRequestId).not.toBe(item.clientRequestId)
    expect(directFallbackFor(item, { ...proxyDown, code: 'FETCH_FAILED' })).toBeNull()
    expect(directFallbackFor(next as UrlImportItem, proxyDown)).toBeNull()
    expect(directFallbackFor({ ...newPasteItem(), content: 'x' }, proxyDown)).toBeNull()
    expect(importRequestFor(next as UrlImportItem)).toEqual({
      kind: 'url',
      url: 'https://a.example.com/sub',
      clientRequestId: next?.clientRequestId,
      networkMode: 'direct',
    })
  })

  it('链接去首尾空白且不带名称；文件用完整文件名；粘贴不带名称', () => {
    expect(importRequestFor(newUrlItem(' https://a.example.com/sub '))).toEqual({
      kind: 'url',
      url: 'https://a.example.com/sub',
      clientRequestId: expect.any(String),
    })
    expect(importRequestFor(fileItem({ fileName: 'my-sub.yaml', content: 'proxies: []' }))).toEqual({
      kind: 'file',
      name: 'my-sub.yaml',
      content: 'proxies: []',
      clientRequestId: 'e33c3626-c969-4707-9079-19a020370c62',
    })
    expect(importRequestFor({ ...newPasteItem(), content: 'ss://x' })).toEqual({
      kind: 'paste',
      content: 'ss://x',
      clientRequestId: expect.any(String),
    })
  })

  it('读不到内容的文件不可提交（只能移除）', () => {
    expect(isSubmittable(fileItem({ content: null, status: 'failed' }))).toBe(false)
    expect(isSubmittable({ ...newPasteItem(), content: '   ' })).toBe(false)
  })
})

describe('逐项提交与失败汇总', () => {
  it('顺序提交、逐项回报，失败项保留脱敏原因，成功项记账', async () => {
    const items: ImportItem[] = [
      newUrlItem('https://a.example.com/sub?token=aaa'),
      newUrlItem(`https://b.example.com/sub?token=${TOKEN}`),
      fileItem({ id: 'file-ok', fileName: 'backup.yaml' }),
    ]
    const requests: ImportSubscriptionRequest[] = []
    const patches: Array<[string, ImportItemPatch]> = []
    const result = await runImportBatch(
      items,
      async (request) => {
        requests.push(request)
        if (request.url?.includes('b.example.com')) {
          throw new ApiRequestError(
            502,
            'SUB_FETCH_STATUS',
            `订阅服务器返回 HTTP 403：https://b.example.com/sub?token=${TOKEN}`,
          )
        }
        return response(request.kind === 'file' ? (request.name ?? '') : 'a.example.com')
      },
      (id, patch) => patches.push([id, patch]),
    )

    expect(result).toEqual({ succeeded: 2, failed: 1 })
    // 顺序提交：与条目顺序一致，一项一次请求
    expect(requests.map((request) => request.kind)).toEqual(['url', 'url', 'file'])
    expect(requests[2]).toMatchObject({ kind: 'file', name: 'backup.yaml' })

    const statuses = patches.map(([id, patch]) => `${id}:${patch.status}`)
    expect(statuses).toEqual([
      `${items[0]?.id}:pending`,
      `${items[0]?.id}:success`,
      `${items[1]?.id}:pending`,
      `${items[1]?.id}:failed`,
      'file-ok:pending',
      'file-ok:success',
    ])
    const failure = patches.find(([, patch]) => patch.status === 'failed')?.[1].failure
    expect(failure?.title).toBe('订阅源返回异常')
    expect(JSON.stringify(failure)).not.toContain(TOKEN)
  })

  it('汇总只含脱敏来源与分类标题，并说明成功项已保留', () => {
    const items: ImportItem[] = [
      { ...newUrlItem('https://a.example.com/sub?token=aaa'), status: 'success' },
      {
        ...newUrlItem(`https://b.example.com/sub?token=${TOKEN}`),
        status: 'failed',
        failure: {
          code: 'SUB_FETCH_STATUS',
          title: '订阅源返回异常',
          reason: 'x',
          actions: [],
          severity: 'recoverable',
        },
      },
    ]
    const summary = importFailureSummary(items) ?? ''
    expect(summary).toContain('1 项导入失败')
    expect(summary).toContain('https://b.example.com/***（订阅源返回异常）')
    expect(summary).toContain('已导入的 1 项已保留，不会重复提交')
    expect(summary).not.toContain(TOKEN)
    expect(summary).not.toContain('token=')
    expect(importFailureSummary([items[0] as ImportItem])).toBeNull()
  })
})
