import { describe, expect, it } from 'vitest'
import type { AutoCheckOutcome, ImportSourceAccounting } from '@ipcheck/contracts'
import { describeAutoCheckFailure, describeSourceAccounting } from './import-accounting'

function accounting(overrides: Partial<ImportSourceAccounting> = {}): ImportSourceAccounting {
  return {
    sourceCount: 5,
    imported: 2,
    duplicated: 1,
    parsedDuplicates: 1,
    storedDuplicates: 0,
    skipped: 2,
    sourceKinds: { ss: 3, tuic: 1 },
    accountingDegraded: false,
    ...overrides,
  }
}

describe('源条目账目文案：total = 导入 + 重复 + 跳过，如实分类', () => {
  it('基础账目一句话呈现总数与三类（解析重复带括注）', () => {
    expect(describeSourceAccounting(accounting()))
      .toBe('源 5 条：导入 2 · 重复 1 · 跳过 2（重复均为本次内容中与前面条目重复）')
  })

  it('存储侧重复单独括注，不与解析重复混淆', () => {
    const text = describeSourceAccounting(accounting({ duplicated: 2, parsedDuplicates: 0, storedDuplicates: 2 }))
    expect(text).toContain('重复 2')
    expect(text).toContain('重复中 2 条与库中已有配置相同')
    expect(text).not.toContain('与本次内容中前面条目重复')
  })

  it('两类重复并存时分别说明', () => {
    const text = describeSourceAccounting(
      accounting({ duplicated: 3, parsedDuplicates: 1, storedDuplicates: 2 }),
    )
    expect(text).toContain('重复中 2 条与库中已有配置相同、1 条与本次内容中前面条目重复')
  })

  it('只有解析重复时括注说明来源', () => {
    const text = describeSourceAccounting(accounting())
    expect(text).toContain('重复均为本次内容中与前面条目重复')
  })

  it('零重复零跳过时不附加括注', () => {
    expect(describeSourceAccounting(accounting({
      sourceCount: 3, imported: 3, duplicated: 0, skipped: 0, parsedDuplicates: 0,
    })))
      .toBe('源 3 条：导入 3 · 重复 0 · 跳过 0')
  })

  it('账目对比降级时显式标注：完整条目按新增计、无法区分存储重复', () => {
    const text = describeSourceAccounting(accounting({
      imported: 3, duplicated: 0, parsedDuplicates: 0, storedDuplicates: 0, accountingDegraded: true,
    }))
    expect(text).toContain('源 5 条：导入 3 · 重复 0 · 跳过 2')
    expect(text).toContain('账目对比降级')
    expect(text).toContain('无法区分存储重复')
    expect(text).not.toContain('库中已有配置相同')
  })

  it('降级标注优先于重复括注：不能同时暗示已做过存储对比', () => {
    const text = describeSourceAccounting(accounting({
      duplicated: 1, parsedDuplicates: 1, storedDuplicates: 0, accountingDegraded: true,
    }))
    expect(text).toContain('账目对比降级')
    expect(text).not.toContain('库中已有配置相同')
  })
})

describe('describeAutoCheckFailure：联动检查失败原因', () => {
  const auto = (overrides: Partial<AutoCheckOutcome> = {}): AutoCheckOutcome => ({
    started: false,
    code: 'store_error',
    message: '读取该订阅的节点失败，本次联动检查未发起',
    advice: '稍后在「检查任务」页手动发起一次检查',
    ...overrides,
  })

  it('无结果、已发起、未开启时不渲染失败文案', () => {
    expect(describeAutoCheckFailure(undefined)).toBeNull()
    expect(describeAutoCheckFailure(auto({ started: true }))).toBeNull()
    expect(describeAutoCheckFailure(auto({ code: 'auto_check_disabled' }))).toBeNull()
  })

  it('store_error 同时包含原因与建议', () => {
    const text = describeAutoCheckFailure(auto())
    expect(text).toContain('读取该订阅的节点失败')
    expect(text).toContain('手动发起一次检查')
    expect(text).toContain('下一步')
  })
})
