import { describe, expect, it } from 'vitest'
import { CONTENT_SECURITY_POLICY } from './security'

/**
 * 生产 CSP 断言：文档承诺「默认全拒绝、按指令放行」，这里把承诺钉成测试，
 * 避免文档再次与实现脱节。
 */
function directives(): Map<string, string[]> {
  const map = new Map<string, string[]>()
  for (const chunk of CONTENT_SECURITY_POLICY.split(';')) {
    const parts = chunk.trim().split(/\s+/).filter(Boolean)
    if (parts.length === 0) continue
    map.set(parts[0] as string, parts.slice(1))
  }
  return map
}

describe('生产 CSP', () => {
  it('默认全部拒绝，只按显式指令放行', () => {
    expect(directives().get('default-src')).toEqual(["'none'"])
  })

  it('禁止对象、表单、框架嵌入与 base 重写', () => {
    expect(directives().get('object-src')).toEqual(["'none'"])
    expect(directives().get('base-uri')).toEqual(["'none'"])
    expect(directives().get('frame-ancestors')).toEqual(["'none'"])
    expect(directives().get('form-action')).toEqual(["'none'"])
  })

  it('脚本只允许同源文件，不允许 eval 与内联脚本', () => {
    expect(directives().get('script-src')).toEqual(["'self'"])
    expect(CONTENT_SECURITY_POLICY).not.toContain('unsafe-eval')
    expect(CONTENT_SECURITY_POLICY).not.toMatch(/script-src[^;]*unsafe-inline/)
  })

  it('网络访问只放行回环 API', () => {
    expect(directives().get('connect-src')).toEqual(['http://127.0.0.1:*'])
  })

  it('样式允许内联（Vite 注入），图片允许 data:', () => {
    expect(directives().get('style-src')).toEqual(["'self'", "'unsafe-inline'"])
    expect(directives().get('img-src')).toEqual(["'self'", 'data:'])
  })
})
