import { describe, expect, it } from 'vitest'
import {
  assertNoticeText,
  machoArchMatches,
  parseArchArgs,
} from './qa_package_lib.mjs'

/**
 * Task 10 attempt2（Qoder revise P2/P3）：qa_package 的参数解析与 fail-closed
 * 校验必须是可测试的纯函数——此前 --arch 空格形式被静默当作 both、缓存架构
 * 不匹配会静默产出错架构 bundle、amd64 限制检查硬编码 true 自证。
 */

describe('parseArchArgs：--arch 空格与等号双形式，未知值拒绝', () => {
  it('等号形式解析单架构', () => {
    expect(parseArchArgs(['--arch=arm64'])).toBe('arm64')
    expect(parseArchArgs(['--arch=amd64'])).toBe('amd64')
    expect(parseArchArgs(['--arch=both'])).toBe('both')
  })

  it('空格形式解析单架构（此前被静默忽略）', () => {
    expect(parseArchArgs(['--arch', 'arm64'])).toBe('arm64')
    expect(parseArchArgs(['--arch', 'amd64'])).toBe('amd64')
  })

  it('无 --arch 时默认 both', () => {
    expect(parseArchArgs([])).toBe('both')
    expect(parseArchArgs(['--skip-smoke'])).toBe('both')
  })

  it('未知架构值必须报错，不能静默当 both', () => {
    expect(() => parseArchArgs(['--arch=x64'])).toThrow(/未知.*x64|arm64\|amd64\|both/)
    expect(() => parseArchArgs(['--arch', 'x86_64'])).toThrow()
  })

  it('--arch 后缺参数必须报错，不能静默当 both', () => {
    expect(() => parseArchArgs(['--arch'])).toThrow()
  })
})

describe('machoArchMatches：file(1) 输出与目标 Go 架构的 fail-closed 判定', () => {
  it('arm64 二进制匹配 darwin/arm64，不匹配 amd64', () => {
    expect(machoArchMatches('Mach-O 64-bit executable arm64', 'arm64')).toBe(true)
    expect(machoArchMatches('Mach-O 64-bit executable arm64', 'amd64')).toBe(false)
  })

  it('x86_64 二进制匹配 amd64，不匹配 arm64', () => {
    expect(machoArchMatches('Mach-O 64-bit executable x86_64', 'amd64')).toBe(true)
    expect(machoArchMatches('Mach-O 64-bit executable x86_64', 'arm64')).toBe(false)
  })

  it('无法判定（空输出/universal 之外的非预期文本）一律 false（fail-closed）', () => {
    expect(machoArchMatches('', 'arm64')).toBe(false)
    expect(machoArchMatches('data', 'amd64')).toBe(false)
  })
})

describe('assertNoticeText：amd64 限制检查必须读 RUNTIME-NOTICE 真实文本', () => {
  it('含 x64 运行时回退与未签名限制的 NOTICE 通过', () => {
    const text = [
      'x64 QA bundle 运行时限制',
      '把 darwin-x64 Electron 45.2.2 放到 Contents/Frameworks/Electron.app，',
      '或设置 IPCHECK_QA_ELECTRON 指向其可执行文件。',
      '本 bundle 未签名、未公证：Gatekeeper 可能拦截首次启动；不用于分发，仅用于本机 QA。',
    ].join('\n')
    expect(() => assertNoticeText(text)).not.toThrow()
    // 「仅用于本机 QA」的等价表述同样通过（与真实 RUNTIME-NOTICE 文本一致）。
    expect(() =>
      assertNoticeText(
        text.replace('不用于分发，仅用于本机 QA', '仅用于本机 QA'),
      ),
    ).not.toThrow()
  })

  it('缺回退说明或未签名声明的 NOTICE 必须报错（不再硬编码通过）', () => {
    expect(() => assertNoticeText('空空如也')).toThrow()
    expect(() => assertNoticeText('只有回退 IPCHECK_QA_ELECTRON 没有签名声明')).toThrow()
    expect(() => assertNoticeText('只有未签名声明，没有 IPCHECK_QA_ELECTRON 回退')).toThrow()
  })
})
