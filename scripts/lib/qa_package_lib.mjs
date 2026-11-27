/**
 * Task 10 attempt2（Qoder revise P2/P3）：qa_package 的可测纯逻辑。
 * 从 scripts/qa_package.mjs 抽出，便于 vitest 覆盖（脚本本体有副作用，
 * 不适合被测试 import）。
 */

/** 合法的 --arch 取值。 */
export const ARCH_CHOICES = ['arm64', 'amd64', 'both']

/**
 * 解析 --arch 参数：等号与空格两种形式都显式支持；未知值或缺参数直接抛错，
 * 不再静默当作 both（此前 `--arch arm64` 会被忽略成 both，单架构打包意图落空）。
 */
export function parseArchArgs(argv) {
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i]
    if (arg === '--arch') {
      const value = argv[i + 1]
      if (value === undefined || value.startsWith('--')) {
        throw new Error('--arch 缺少参数：用法 --arch arm64|amd64|both')
      }
      if (!ARCH_CHOICES.includes(value)) {
        throw new Error(`未知的 --arch 值「${value}」：只支持 arm64|amd64|both`)
      }
      return value
    }
    if (arg.startsWith('--arch=')) {
      const value = arg.slice('--arch='.length)
      if (!ARCH_CHOICES.includes(value)) {
        throw new Error(`未知的 --arch 值「${value}」：只支持 arm64|amd64|both`)
      }
      return value
    }
  }
  return 'both'
}

/**
 * file(1) 输出与目标 Go 架构的 fail-closed 判定：
 * arm64 ↔ 输出含 "arm64"；amd64 ↔ 输出含 "x86_64"。
 * 无法判定（空输出/非 Mach-O 文本）一律 false——宁可停止打包，
 * 也不静默产出错架构 bundle。
 */
export function machoArchMatches(fileOutput, goArch) {
  if (typeof fileOutput !== 'string' || fileOutput === '') return false
  if (!fileOutput.includes('Mach-O')) return false
  if (goArch === 'arm64') return fileOutput.includes('arm64')
  if (goArch === 'amd64') return fileOutput.includes('x86_64')
  return false
}

/**
 * 校验 RUNTIME-NOTICE.txt 的真实文本：必须同时写明
 * ①x64 运行时回退方式（IPCHECK_QA_ELECTRON）；②未签名/不用于分发的限制。
 * 此前 amd64 限制检查硬编码 true 自证，现在必须读文件断言。
 */
export function assertNoticeText(notice) {
  if (typeof notice !== 'string' || !notice.includes('IPCHECK_QA_ELECTRON')) {
    throw new Error('RUNTIME-NOTICE.txt 缺少 x64 运行时回退说明（IPCHECK_QA_ELECTRON）')
  }
  if (!notice.includes('未签名')) {
    throw new Error('RUNTIME-NOTICE.txt 缺少未签名限制声明')
  }
  if (!/不用于分发|不可公开分发|仅用于本机 QA/.test(notice)) {
    throw new Error('RUNTIME-NOTICE.txt 缺少「不用于分发 / 仅用于本机 QA」声明')
  }
}
