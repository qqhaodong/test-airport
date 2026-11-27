import { vi } from 'vitest'
import type { EngineMeta } from '@ipcheck/contracts'

/**
 * 测试用 HTTP 路由桩：只替换 `fetch`，其余（超时、取消、Bearer、错误解析）
 * 都走产品自己的 `apiRequest`，因此测的是真实请求链路，而不是被 mock 掉的分支。
 */

export interface MockRequest {
  method: string
  url: URL
  /** JSON 请求体；非 JSON 或没有 body 时为 undefined */
  body: unknown
}

export interface MockRoute {
  method?: string
  path: string | RegExp
  respond: (request: MockRequest) => Response | Promise<Response>
}

export interface MockApiHandle {
  calls: MockRequest[]
  /** 某条路径被调用的次数 */
  count: (path: string | RegExp, method?: string) => number
}

export function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

export function apiError(status: number, code: string, message: string): Response {
  return json({ error: { code, message } }, status)
}

function matches(route: MockRoute, request: MockRequest): boolean {
  if (route.method && route.method !== request.method) return false
  if (typeof route.path === 'string') return request.url.pathname === route.path
  return route.path.test(request.url.pathname)
}

function readBody(init: RequestInit | undefined): unknown {
  const raw = init?.body
  if (typeof raw !== 'string' || raw === '') return undefined
  try {
    return JSON.parse(raw) as unknown
  } catch {
    return raw
  }
}

/**
 * meta 支持传函数（返回 Response 或 Promise<Response>），用于模拟「首发失败、
 * 重试成功」这类顺序场景（Task 7 attempt 3），以及「meta 一直挂起/失败」的
 * 真实冷启动窗口（Task 8 attempt 2）；传对象时行为与原来一致。
 */
export function mockApi(
  routes: MockRoute[],
  meta: EngineMeta | (() => Response | Promise<Response>),
): MockApiHandle {
  const calls: MockRequest[] = []
  const allRoutes: MockRoute[] = [
    {
      method: 'GET',
      path: '/api/v1/meta',
      respond: () => (typeof meta === 'function' ? meta() : json(meta)),
    },
    ...routes,
  ]

  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      const request: MockRequest = {
        method: (init?.method ?? 'GET').toUpperCase(),
        url: new URL(raw),
        body: readBody(init),
      }
      calls.push(request)
      const route = allRoutes.find((candidate) => matches(candidate, request))
      if (!route) {
        return apiError(404, 'NOT_FOUND', `测试未声明该路由：${request.method} ${request.url.pathname}`)
      }
      return route.respond(request)
    }),
  )

  return {
    calls,
    count: (path, method) =>
      calls.filter(
        (call) =>
          (typeof path === 'string' ? call.url.pathname === path : path.test(call.url.pathname)) &&
          (!method || call.method === method),
      ).length,
  }
}
