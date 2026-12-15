import { createElement } from 'react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  CATALOG_NODES_ALL_KEY,
  CATALOG_NODES_KEY,
  listAllNodes,
  useAllNodes,
  useImportSubscription,
  useNodes,
} from './catalog'
import { installBridge, m2Meta, makeNode, resetHarness, TEST_SUBSCRIPTION } from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

/**
 * catalog 缓存失效的 hook 级回归（first-run-import-query-refresh）：
 * 节点目录变更（导入/刷新/删除）后的统一失效必须同时覆盖两套查询键——
 *   - useNodes 分页查询：['catalog', 'nodes', query]
 *   - useAllNodes 全量分页取回：['catalog', 'nodes-all', query]
 * 修复前 useInvalidateCatalog 只失效 ['catalog','nodes']，全量查询键不在
 * 该前缀下，首检向导等已挂载的 useAllNodes 消费者会一直读到旧的空列表。
 * 只用合成节点与本地 HTTP 桩，不读真实订阅、不访问真实节点。
 */

const IMPORTED_NODES = [
  makeNode({ id: 'cat-1', name: '香港-01', protocol: 'ss', host: 'hk1.example.com', port: 8388 }),
  makeNode({ id: 'cat-2', name: '日本-02', protocol: 'vmess', host: 'jp1.example.com', port: 443 }),
  makeNode({ id: 'cat-3', name: '新加坡-03', protocol: 'ss', host: 'sg1.example.com', port: 8388 }),
  makeNode({ id: 'cat-4', name: '美国-04', protocol: 'trojan', host: 'us1.example.com', port: 443 }),
  makeNode({ id: 'cat-5', name: '德国-05', protocol: 'ss', host: 'de1.example.com', port: 8389 }),
]

beforeEach(() => {
  resetHarness()
  installBridge()
})

function newClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: 0, refetchOnWindowFocus: false } },
  })
}

describe('catalog 节点缓存失效', () => {
  it('查询键前缀就位：nodes-all 是独立键族，不与 nodes 共享', () => {
    // 语义锚点：两者都以 'catalog' 开头，但第二段不同——任何只失效
    // ['catalog','nodes'] 的实现都不可能覆盖 nodes-all。
    expect(CATALOG_NODES_ALL_KEY[0]).toBe('catalog')
    expect(CATALOG_NODES_ALL_KEY[1]).toBe('nodes-all')
    expect(CATALOG_NODES_KEY[1]).toBe('nodes')
  })

  it('导入成功后 useAllNodes 与 useNodes 的已挂载空缓存都被失效并重新拉取', async () => {
    let imported = false
    const nodesPayload = () =>
      imported
        ? json({
            items: IMPORTED_NODES,
            total: IMPORTED_NODES.length,
            matched: IMPORTED_NODES.length,
          })
        : json({ items: [], total: 0, matched: 0 })
    const routes: MockRoute[] = [
      { method: 'GET', path: '/api/v1/nodes', respond: () => nodesPayload() },
      {
        method: 'POST',
        path: '/api/v1/subscriptions',
        respond: () => {
          imported = true
          return json({
            subscription: TEST_SUBSCRIPTION,
            imported: IMPORTED_NODES.length,
            duplicated: 0,
            issues: [],
            nodes: IMPORTED_NODES,
            parsedKinds: { ss: 3, vmess: 1, trojan: 1 },
            source: { kind: 'url', url: 'https://example.com/sub' },
          })
        },
      },
    ]
    mockApi(routes, m2Meta())

    const client = newClient()
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client }, children)

    // 两个消费者同时挂载（对应概览/首检向导共存的真实页面结构），
    // 都先拿到引擎无节点时的空列表。
    const allNodes = renderHook(() => useAllNodes({}, true), { wrapper })
    const pagedNodes = renderHook(() => useNodes({}, true), { wrapper })
    await waitFor(() => expect(allNodes.result.current.data?.items).toEqual([]))
    await waitFor(() => expect(pagedNodes.result.current.data?.items).toEqual([]))

    // 导入成功触发 useInvalidateCatalog。
    const importMutation = renderHook(() => useImportSubscription(), { wrapper })
    importMutation.result.current.mutate({ kind: 'url', url: 'https://example.com/sub' })

    // 修复前红：useAllNodes 的空缓存不被失效，停留 []。
    await waitFor(() => {
      expect(allNodes.result.current.data?.items?.length).toBe(IMPORTED_NODES.length)
    })
    // useNodes 的既有语义不受影响：同样失效并重新拉取。
    await waitFor(() => {
      expect(pagedNodes.result.current.data?.items?.length).toBe(IMPORTED_NODES.length)
    })
    // 全量口径仍与引擎一致（total=5，不是只拿到一页）。
    expect(allNodes.result.current.data?.total).toBe(IMPORTED_NODES.length)
  })
})

describe('listAllNodes 分页取全', () => {
  it('新引擎 snapshot:true 返回同一次事务的全部匹配节点时只请求一次', async () => {
    const items = Array.from({ length: 500 }, (_, i) =>
      makeNode({ id: `snap-${i}`, name: `快照-${i}` }),
    )
    const urls: string[] = []
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: (request) => {
            urls.push(request.url.href)
            return json({ items, total: 9999, matched: 500, snapshot: true })
          },
        },
      ],
      m2Meta(),
    )
    const result = await listAllNodes({ query: 'proxy', protocol: 'ss' })
    expect(result.items).toHaveLength(500)
    expect(result.items[0]?.id).toBe('snap-0')
    expect(result.total).toBe(9999)
    expect(urls).toHaveLength(1)
    expect(urls[0]).toContain('snapshot=1')
    expect(urls[0]).toContain('query=proxy')
    expect(urls[0]).toContain('protocol=ss')
  })

  it('超过 10000 节点也能全部取回：500/页直到短页，不设页数上限', async () => {
    const TOTAL = 10001
    const all = Array.from({ length: TOTAL }, (_, i) =>
      makeNode({ id: `bulk-${i}`, name: `节点-${i}` }),
    )
    let call = 0
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () => {
            const items = all.slice(call * 500, call * 500 + 500)
            call += 1
            // total 是全库计数，matched 只是当前页计数。
            return json({ items, total: TOTAL, matched: items.length })
          },
        },
      ],
      m2Meta(),
    )
    const result = await listAllNodes({})
    expect(result.items).toHaveLength(TOTAL)
    expect(result.items[0]?.id).toBe('bulk-0')
    expect(result.items[TOTAL - 1]?.id).toBe(`bulk-${TOTAL - 1}`)
    expect(result.total).toBe(TOTAL)
    expect(call).toBe(21)
  })

  it('服务端重复返回同一批节点时抛出可重试异常，而不是死循环', async () => {
    const pageItems = Array.from({ length: 500 }, (_, i) =>
      makeNode({ id: `dup-${i}`, name: `重复-${i}` }),
    )
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () => json({ items: pageItems, total: 9999, matched: 500 }),
        },
      ],
      m2Meta(),
    )
    await expect(listAllNodes({})).rejects.toThrow('节点列表返回了重复数据，请重试')
  })
})
