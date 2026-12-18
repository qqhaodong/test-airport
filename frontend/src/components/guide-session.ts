import type { SubscriptionKind } from '@ipcheck/contracts'
import type { FileImportItem, PasteImportItem, UrlImportItem } from './guide-import'

/**
 * 首检引导的会话内存：只存在于本 renderer 的这一份模块实例里。
 *
 * 「暂缓」不写任何持久状态（表35 四态原样保留），所以需要在这里记住两件事：
 *  - deferred：未完成态在本会话里暂缓过。普通导航、重渲染与状态通知不再自动重开；
 *    只有显式的手动入口（概览「开始首检」、设置「重新打开引导」）和设置「恢复自动提示」
 *    才打开。
 *  - draft：暂缓时还没提交完的导入草稿（导入方式、链接行、粘贴内容、文件条目）。引导
 *    关闭即卸载，草稿只能留在这里；重新打开时原样恢复，已导入的条目不会重复提交。
 *
 * 这里只有内存：renderer reload、窗口重建与完整退出都会清空它，之后未完成态照常自动
 * 打开、草稿从空开始——完整重启不承诺恢复未提交的草稿。
 *
 * 订阅链接、token、节点凭据、粘贴内容与文件内容绝不写入 localStorage、sessionStorage、
 * IndexedDB、日志或任何文件。
 */
export interface GuideDraft {
  kind: SubscriptionKind
  urlItems: UrlImportItem[]
  pasteItem: PasteImportItem
  fileItems: FileImportItem[]
}

interface GuideSession {
  deferred: boolean
  draft: GuideDraft | null
}

let session: GuideSession = { deferred: false, draft: null }

/** 本会话是否暂缓过未完成的首检。 */
export function isGuideDeferred(): boolean {
  return session.deferred
}

export function markGuideDeferred(): void {
  session.deferred = true
}

/** 显式手动打开引导：结束本会话的暂缓抑制。 */
export function clearGuideDeferred(): void {
  session.deferred = false
}

export function readGuideDraft(): GuideDraft | null {
  return session.draft
}

export function saveGuideDraft(draft: GuideDraft): void {
  session.draft = draft
}

export function clearGuideDraft(): void {
  session.draft = null
}

/**
 * 让会话内存回到新 renderer 的初始状态。测试用它分别验证「同一 renderer 内重挂载」与
 * 「内存被清空后的新实例」；它只说明内存丢失后的行为，不代表验证过真实进程重启。
 */
export function resetGuideSession(): void {
  session = { deferred: false, draft: null }
}
