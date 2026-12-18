/**
 * 焦点导航辅助函数
 * 用于在关闭菜单时将焦点移动到 trigger 的前/后一个可聚焦元素
 */

/**
 * 获取页面中所有可聚焦的元素
 * @returns {HTMLElement[]} 可聚焦元素数组
 */
export function getFocusableElements(): HTMLElement[] {
  const selector = [
    'a[href]',
    'button:not([disabled])',
    'textarea:not([disabled])',
    'input:not([disabled])',
    'select:not([disabled])',
    '[tabindex]:not([tabindex="-1"])',
  ].join(',')

  const elements = Array.from(document.querySelectorAll(selector)) as HTMLElement[]
  
  // 过滤掉不可见的元素
  return elements.filter((el) => {
    const style = window.getComputedStyle(el)
    return (
      style.display !== 'none' &&
      style.visibility !== 'hidden' &&
      el.offsetParent !== null
    )
  })
}

/**
 * 移动焦点到相对于给定元素的前/后一个可聚焦元素
 * @param {HTMLElement} fromElement - 起始元素（通常是 trigger）
 * @param {number} direction - 方向：1 表示下一个（Tab），-1 表示上一个（Shift+Tab）
 * @returns {boolean} - true 表示成功移动焦点
 */
export function moveFocusRelative(fromElement: HTMLElement, direction: number): boolean {
  if (!fromElement || !document.body.contains(fromElement)) {
    return false
  }

  const focusableElements = getFocusableElements()
  const currentIndex = focusableElements.indexOf(fromElement)

  if (currentIndex === -1) {
    return false
  }

  // 计算目标索引
  const targetIndex = currentIndex + direction

  // 边界检查
  if (targetIndex < 0 || targetIndex >= focusableElements.length) {
    return false
  }

  // 聚焦目标元素
  const targetElement = focusableElements[targetIndex]
  if (targetElement) {
    targetElement.focus()
    return true
  }

  return false
}
