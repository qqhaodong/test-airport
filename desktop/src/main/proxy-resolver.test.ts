import { PassThrough } from 'node:stream'
import { afterEach, describe, expect, it } from 'vitest'
import {
  PROXY_BRIDGE_MAX_FRAME,
  PROXY_BRIDGE_VERSION,
  parseProxyPAC,
  serveProxyResolver,
  type ProxyResolveResponse,
} from './proxy-resolver'

// 阶段 A 合成回归（Electron 侧）：PAC 解析、帧协议、超限丢弃。
// 全部用注入的假 session 与内存流，不触碰真实系统网络设置。

class FakeRequestStream extends PassThrough {
  feed(line: string): void {
    this.write(line + '\n')
  }
}

function collectResponses(
  fakeSession: { resolveProxy: (url: string) => Promise<string> },
  request: PassThrough,
): { responses: ProxyResolveResponse[] } {
  const responses: ProxyResolveResponse[] = []
  serveProxyResolver(fakeSession, request, (frame) => {
    responses.push(JSON.parse(frame) as ProxyResolveResponse)
  })
  return { responses }
}

const pacCases: Array<{ name: string; pac: string; want: ReturnType<typeof parseProxyPAC> }> = [
  { name: '仅直连', pac: 'DIRECT', want: [{ kind: 'DIRECT' }] },
  {
    name: 'HTTP 代理 + DIRECT',
    pac: 'PROXY 192.168.1.10:7890; DIRECT',
    want: [
      { kind: 'HTTP', host: '192.168.1.10', port: 7890 },
      { kind: 'DIRECT' },
    ],
  },
  {
    name: 'SOCKS5',
    pac: 'SOCKS5 127.0.0.1:1080',
    want: [{ kind: 'SOCKS5', host: '127.0.0.1', port: 1080 }],
  },
  {
    name: 'SOCKS（视为 SOCKS4，由 Go 侧明确拒绝）',
    pac: 'SOCKS 10.0.0.2:1080; DIRECT',
    want: [
      { kind: 'SOCKS4', host: '10.0.0.2', port: 1080 },
      { kind: 'DIRECT' },
    ],
  },
  {
    name: '坏端点候选被丢弃，不影响其余候选',
    pac: 'PROXY no-port; PROXY 192.168.1.10:7890; DIRECT',
    want: [
      { kind: 'HTTP', host: '192.168.1.10', port: 7890 },
      { kind: 'DIRECT' },
    ],
  },
  { name: '未知关键字丢弃', pac: 'QUIC host:1234; DIRECT', want: [{ kind: 'DIRECT' }] },
  { name: '空 PAC', pac: '', want: [] },
]

describe('阶段 A：PAC 解析', () => {
  it.each(pacCases)('$name', ({ pac, want }) => {
    expect(parseProxyPAC(pac)).toEqual(want)
  })

  it('PAC 不携带认证信息：requiresAuth 恒缺省（认证失败由连接层暴露）', () => {
    const candidates = parseProxyPAC('PROXY 192.168.1.10:8080; SOCKS5 127.0.0.1:1080')
    expect(candidates).toHaveLength(2)
    for (const candidate of candidates) {
      expect(candidate.requiresAuth).toBeUndefined()
    }
  })
})

describe('阶段 A：能力通道帧协议', () => {
  const originalSetTimeout = globalThis.setTimeout
  afterEach(() => {
    globalThis.setTimeout = originalSetTimeout
  })

  it('合法请求得到候选列表响应（协议版本与 id 回填）', async () => {
    const fakeSession = {
      resolveProxy: async () => 'PROXY 192.168.1.10:7890; DIRECT',
    }
    const request = new FakeRequestStream()
    const { responses } = collectResponses(fakeSession, request)
    request.feed(JSON.stringify({ v: PROXY_BRIDGE_VERSION, id: 'r1', url: 'https://sub.example/feed' }))
    await new Promise((resolve) => originalSetTimeout(resolve, 10))
    expect(responses).toHaveLength(1)
    expect(responses[0]!.v).toBe(PROXY_BRIDGE_VERSION)
    expect(responses[0]!.id).toBe('r1')
    expect(responses[0]!.candidates).toEqual(parseProxyPAC('PROXY 192.168.1.10:7890; DIRECT'))
  })

  it('协议版本不匹配的帧被忽略', async () => {
    const fakeSession = { resolveProxy: async () => 'DIRECT' }
    const request = new FakeRequestStream()
    const { responses } = collectResponses(fakeSession, request)
    request.feed(JSON.stringify({ v: PROXY_BRIDGE_VERSION + 1, id: 'r2', url: 'https://sub.example' }))
    await new Promise((resolve) => originalSetTimeout(resolve, 10))
    expect(responses).toHaveLength(0)
  })

  it('非法 JSON 帧被忽略，不中断通道', async () => {
    const fakeSession = { resolveProxy: async () => 'DIRECT' }
    const request = new FakeRequestStream()
    const { responses } = collectResponses(fakeSession, request)
    request.feed('not-json')
    request.feed(JSON.stringify({ v: PROXY_BRIDGE_VERSION, id: 'r3', url: 'https://sub.example' }))
    await new Promise((resolve) => originalSetTimeout(resolve, 10))
    expect(responses).toHaveLength(1)
    expect(responses[0]!.id).toBe('r3')
  })

  it('超限帧直接丢弃（32 KiB 上限）', async () => {
    const fakeSession = { resolveProxy: async () => 'DIRECT' }
    const request = new FakeRequestStream()
    const { responses } = collectResponses(fakeSession, request)
    const oversized = JSON.stringify({
      v: PROXY_BRIDGE_VERSION,
      id: 'big',
      url: 'https://sub.example/' + 'x'.repeat(PROXY_BRIDGE_MAX_FRAME),
    })
    expect(oversized.length).toBeGreaterThan(PROXY_BRIDGE_MAX_FRAME)
    request.feed(oversized)
    await new Promise((resolve) => originalSetTimeout(resolve, 10))
    expect(responses).toHaveLength(0)
  })

  it('session.resolveProxy 拒绝时返回结构化错误（不含 URL 原文）', async () => {
    const fakeSession = {
      resolveProxy: async () => {
        throw new Error('synthetic resolve failure with https://secret.example inside')
      },
    }
    const request = new FakeRequestStream()
    const { responses } = collectResponses(fakeSession, request)
    request.feed(JSON.stringify({ v: PROXY_BRIDGE_VERSION, id: 'r4', url: 'https://secret.example/feed' }))
    await new Promise((resolve) => originalSetTimeout(resolve, 10))
    expect(responses).toHaveLength(1)
    expect(responses[0]!.error).toBeTruthy()
    expect(responses[0]!.error).not.toContain('secret.example')
  })
})
