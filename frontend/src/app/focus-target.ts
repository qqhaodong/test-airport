/**
 * 模态层关闭后的回焦口径：首检引导「暂缓」（guide-host）与节点详情抽屉关闭（NodesPage）共用。
 *
 * 只认「现在真能拿到焦点」的元素——还在 DOM 里不等于还能聚焦。一层关闭时，原来的触发器
 * 可能已被移除、禁用、隐藏，或落在仍被隔离的子树里；把焦点送过去只会被浏览器悄悄拒绝，
 * 焦点留在 body。所以每一步都先筛候选、聚焦后核对 activeElement，失败就退到下一个落点。
 *
 * 环境差异如实说明：inert / aria-hidden / hidden / disabled 读的是 DOM 属性，各环境一致；
 * display:none 在 Chromium 走平台的 checkVisibility()，jsdom 没有这个方法，退回逐层读
 * 计算样式。jsdom 也不实现 inert 的聚焦屏蔽，「被隔离的元素聚焦会被拒绝」只在真实
 * Chromium 探针里验证（docs/evidence/f1f2-focus-rework-20261205）。
 */

/**
 * 元素或它的祖先带着 inert、aria-hidden="true" 或 hidden：对键盘与读屏不可达。
 * hidden 按属性算，不看实际渲染——页面样式可能覆盖掉它的 display，但作者声明了隐藏，
 * 焦点就不该落进去。
 */
export function isIsolated(element: Element): boolean {
  return element.closest('[inert], [aria-hidden="true"], [hidden]') !== null
}

/** 元素是否被渲染：自身或任一祖先 display:none 都不算；隐藏元素（visibility:hidden）也不算。 */
function isRendered(element: HTMLElement): boolean {
  if (typeof element.checkVisibility === 'function') {
    return element.checkVisibility({ visibilityProperty: true, contentVisibilityAuto: true })
  }
  for (let node: Element | null = element; node; node = node.parentElement) {
    if (getComputedStyle(node).display === 'none') return false
  }
  return true
}

/**
 * 元素现在能否拿到焦点：仍连接在文档里、未被禁用、被渲染、且不在被隔离的子树里。
 * 这是聚焦前的筛选；是否真的聚焦成功，以 focus() 之后的 activeElement 为准（见 moveFocusTo）。
 */
export function isFocusTarget(element: Element | null): element is HTMLElement {
  if (!(element instanceof HTMLElement) || !element.isConnected) return false
  return !isIsolated(element) && !element.matches(':disabled') && isRendered(element)
}

/** 聚焦并核实结果：浏览器拒绝聚焦（不可见、被隔离、本来就不能聚焦）时返回 false。
 * 可选的 options 传递给 focus() 调用（如 preventScroll: true 避免迟到接力重置视口）。
 */
export function moveFocusTo(target: HTMLElement, options?: FocusOptions): boolean {
  target.focus(options)
  return document.activeElement === target
}

/** 「跳到主要内容」的落点：让它可以被程序聚焦后聚焦。主内容不存在或不可达时返回 false。 */
export function focusMainContent(): boolean {
  const main = document.getElementById('main-content')
  if (!main || !isFocusTarget(main)) return false
  if (main.getAttribute('tabindex') === null) main.setAttribute('tabindex', '-1')
  return moveFocusTo(main)
}

/** 背景是否仍被壳层隔离（上面还有别的模态层开着）。以 DOM 为准。 */
export function isBackgroundIsolated(): boolean {
  const main = document.getElementById('main-content')
  return main !== null && main.closest('[inert], [aria-hidden="true"]') !== null
}

/** 仍在最上层、没有被隔离的对话框；没有就返回 null。被压住的层自身带 inert，会被跳过。 */
function topDialog(): HTMLElement | null {
  const dialogs = document.querySelectorAll<HTMLElement>('[role="dialog"]')
  for (let index = dialogs.length - 1; index >= 0; index -= 1) {
    const dialog = dialogs[index]
    if (dialog && isFocusTarget(dialog)) return dialog
  }
  return null
}

function focusTopDialog(): boolean {
  const dialog = topDialog()
  if (!dialog) return false
  if (!dialog.hasAttribute('tabindex')) dialog.setAttribute('tabindex', '-1')
  return moveFocusTo(dialog)
}

export type FocusRestore =
  /** 焦点已经在一个现在仍可操作的元素上（回到了原触发器、用户已点了别处，或仍在的上层模态里）：没有移动。 */
  | 'kept'
  /** 送到了优先目标。 */
  | 'preferred'
  /** 优先目标不可用，退到了主内容。 */
  | 'main'
  /** 背景仍被隔离：没有送进背景；落空的焦点交给了仍在的最上层对话框。 */
  | 'covered-dialog'
  /** 背景仍被隔离，且没有可聚焦的上层对话框：焦点不动。 */
  | 'covered'
  /** 没有任何安全落点。 */
  | 'nowhere'

/**
 * 一层模态关闭并提交之后的回焦，每一拍以提交后的 DOM 为准：
 *  1. 焦点已经在一个仍可操作的元素上——不抢；
 *  2. 背景仍被隔离（还有别的模态层开着）——不把焦点送进背景；焦点落空时交给仍在的最上层对话框；
 *  3. 优先目标（原触发器、概览入口）现在可操作——送过去并核实；
 *  4. 否则退到主内容（跳转链接的目标），不留在 body。
 * 调用方必须先把关闭同步提交完（flushSync），否则背景还带着 inert，第 3、4 步会被拒绝。
 */
export function restoreFocusAfterClose(preferred: HTMLElement | null): FocusRestore {
  const active = document.activeElement
  if (active instanceof HTMLElement && active !== document.body && isFocusTarget(active)) return 'kept'
  if (isBackgroundIsolated()) return focusTopDialog() ? 'covered-dialog' : 'covered'
  if (preferred && isFocusTarget(preferred) && moveFocusTo(preferred)) return 'preferred'
  return focusMainContent() ? 'main' : 'nowhere'
}
