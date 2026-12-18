import type { Socket } from 'node:net'
import { createInterface } from 'node:readline'

/**
 * 阶段 A：系统代理解析能力通道——Electron 侧服务（设计 §5.2）。
 *
 * Electron 用专用内存 Session 只读解析系统代理（resolveProxy），不修改任何
 * 系统网络设置、不写渲染层 Session。通道帧为 newline-delimited JSON，与 Go 侧
 * subscription.ProxyBridgeVersion 协议一致：请求 {v,id,url,deadline}，
 * 响应 {v,id,candidates|error}。通道只传输代理解析请求/结果，不提供任意命令
 * 或通用网络转发；日志不打印帧、URL 或 PAC 认证信息。
 */

export const PROXY_BRIDGE_VERSION = 1
/** 单帧上限 32 KiB（与 Go 侧一致）。 */
export const PROXY_BRIDGE_MAX_FRAME = 32 * 1024

export type ProxyKind = 'DIRECT' | 'HTTP' | 'HTTPS' | 'SOCKS5' | 'SOCKS4'

export interface ProxyCandidate {
  kind: ProxyKind
  host?: string
  port?: number
  requiresAuth?: boolean
}

export interface ProxyResolveRequest {
  v: number
  id: string
  url: string
  deadline?: string
}

export interface ProxyResolveResponse {
  v: number
  id: string
  candidates?: ProxyCandidate[]
  error?: string
}

/** 最小 Session 形状（生产传 Electron session，测试注入 stub）。 */
export interface ProxyResolvingSession {
  resolveProxy(url: string): Promise<string>
}

/**
 * parseProxyPAC 把 session.resolveProxy 返回的 PAC 字符串解析成候选列表。
 * Chromium 输出形如 "PROXY host:port; SOCKS5 host:port; DIRECT"，顺序即 PAC
 * 候选顺序。SOCKS / SOCKS4 → SOCKS4（Go 侧明确不支持并报错，不误作 SOCKS5）。
 * PAC 不携带认证信息：requiresAuth 恒 false，认证失败由连接层如实暴露。
 */
export function parseProxyPAC(pacString: string): ProxyCandidate[] {
  const candidates: ProxyCandidate[] = []
  for (const rawPart of pacString.split(';')) {
    const part = rawPart.trim()
    if (part === '') continue
    const spaceIndex = part.indexOf(' ')
    const keyword = (spaceIndex >= 0 ? part.slice(0, spaceIndex) : part).toUpperCase()
    const endpoint = spaceIndex >= 0 ? part.slice(spaceIndex + 1).trim() : ''
    if (keyword === 'DIRECT') {
      candidates.push({ kind: 'DIRECT' })
      continue
    }
    const [host, portText] = endpoint.split(':')
    const port = Number.parseInt(portText ?? '', 10)
    if (!host || !Number.isInteger(port) || port <= 0 || port > 65535) {
      // 端点无效的候选直接丢弃：交给剩余候选，而不是让坏帧毒化整个列表。
      continue
    }
    switch (keyword) {
      case 'PROXY':
        candidates.push({ kind: 'HTTP', host, port })
        break
      case 'HTTPS':
        candidates.push({ kind: 'HTTPS', host, port })
        break
      case 'SOCKS5':
        candidates.push({ kind: 'SOCKS5', host, port })
        break
      case 'SOCKS':
      case 'SOCKS4':
        // 明确标记为 SOCKS4：Go 侧返回 SUB_PROXY_UNSUPPORTED，不静默当 SOCKS5。
        candidates.push({ kind: 'SOCKS4', host, port })
        break
      default:
        // 未知关键字丢弃（Chromium 未来可能新增），不毒化其他候选。
        break
    }
  }
  return candidates
}

/**
 * serveProxyResolver 从请求流读帧、经内存 Session 解析、把响应写入输出流。
 * 单帧超限直接丢弃；解析失败返回结构化 error（不含 URL 原文——只写固定短语）。
 */
export function serveProxyResolver(
  session: ProxyResolvingSession,
  request: NodeJS.ReadableStream,
  respond: (frame: string) => void,
): void {
  const lines = createInterface({ input: request, crlfDelay: Infinity })
  lines.on('line', (line) => {
    if (line.length > PROXY_BRIDGE_MAX_FRAME) {
      return // 超限帧丢弃
    }
    let parsed: ProxyResolveRequest
    try {
      parsed = JSON.parse(line) as ProxyResolveRequest
    } catch {
      return
    }
    if (!parsed || parsed.v !== PROXY_BRIDGE_VERSION || typeof parsed.id !== 'string' || parsed.id === '') {
      return
    }
    const respondFrame = (response: ProxyResolveResponse) => {
      const encoded = JSON.stringify(response)
      if (encoded.length <= PROXY_BRIDGE_MAX_FRAME) {
        respond(encoded)
      }
    }
    if (typeof parsed.url !== 'string' || parsed.url === '') {
      respondFrame({ v: PROXY_BRIDGE_VERSION, id: parsed.id, error: '代理解析请求缺少目标地址' })
      return
    }
    // 预算不由 Electron 侧执行：单次 2 秒截止在 Go 侧（proxybridge 的
    // ProxyResolveBudget）到点即放弃等待，迟到响应按 id 丢弃、不再交付。
    // resolveProxy 本身没有取消能力，这里提前返回也停不掉底层 Chromium 调用，
    // 因此只负责把结果回帧；请求帧的 deadline 由 Go 侧填写，仅用于帧自描述与
    // 排障，本侧不据此放弃（真正生效的是 Go 侧计时器）。
    void session
      .resolveProxy(parsed.url)
      .then((pacString) => {
        respondFrame({
          v: PROXY_BRIDGE_VERSION,
          id: parsed.id,
          candidates: parseProxyPAC(pacString ?? ''),
        })
      })
      .catch(() => {
        respondFrame({ v: PROXY_BRIDGE_VERSION, id: parsed.id, error: '系统代理解析失败' })
      })
  })
}

/** 把响应帧写到 socket（newline-delimited；socket 由调用方管理生命周期）。 */
export function writeProxyFrame(socket: Socket, response: ProxyResolveResponse): void {
  socket.write(JSON.stringify(response) + '\n')
}
