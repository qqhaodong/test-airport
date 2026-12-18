import type { AutoCheckOutcome, ImportSourceAccounting } from '@ipcheck/contracts'

export function describeAutoCheckFailure(auto?: AutoCheckOutcome): string | null {
  if (!auto || auto.started || auto.code === 'auto_check_disabled') return null
  return `联动检查未发起：${auto.message ?? '原因未说明'}` + (auto.advice ? `（下一步：${auto.advice}）` : '')
}

/**
 * 导入/刷新结果的源条目账目一句话描述（设计 §6）。
 *
 * 必须如实呈现 total = 导入 + 重复 + 跳过：skipped（畸形/不支持/字段级问题）
 * 不算 imported；重复区分解析重复与存储侧重复（后者括注）。
 * accountingDegraded 为 true 时说明「库中已有配置」对比失败：完整条目
 * 全部按新增计、无法区分新增与存储重复——这必须显式可见，不能静默。
 */
export function describeSourceAccounting(accounting: ImportSourceAccounting): string {
  const base =
    `源 ${accounting.sourceCount} 条：导入 ${accounting.imported}` +
    ` · 重复 ${accounting.duplicated}` +
    ` · 跳过 ${accounting.skipped}`
  if (accounting.accountingDegraded) {
    return `${base}（账目对比降级：未能读取库中已有节点，完整条目均按新增计，无法区分存储重复）`
  }
  if (accounting.storedDuplicates > 0) {
    const parsedPart = accounting.duplicated - accounting.storedDuplicates
    return `${base}（重复中 ${accounting.storedDuplicates} 条与库中已有配置相同` +
      `${parsedPart > 0 ? `、${parsedPart} 条与本次内容中前面条目重复` : ''}）`
  }
  if (accounting.parsedDuplicates > 0) {
    return `${base}（重复均为本次内容中与前面条目重复）`
  }
  return base
}
