/**
 * 菜单键盘导航共享逻辑：方向键、Home/End、Tab退出、跳过禁用项。
 */

export interface MenuKeyboardOptions {
  /** 菜单项选择器，默认 'button[role="menuitem"], [role="menuitem"]' */
  itemSelector?: string
  /** Tab 键是否退出菜单（默认 true） */
  trapTab?: boolean
  /** 当前焦点项索引（-1 表示无焦点） */
  currentIndex?: number
}

/**
 * 获取菜单内所有可聚焦的项（跳过真正禁用的项）。
 * 
 * 跳过条件：
 * - disabled 属性存在
 * - aria-disabled="true"（注意：aria-disabled="false" 不应跳过）
 */
export function getMenuItems(
  container: HTMLElement,
  selector = 'button[role="menuitem"], [role="menuitem"]',
): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(selector)).filter(
    (item) => {
      // 跳过 disabled 属性的元素
      if (item.hasAttribute('disabled')) return false
      // 只跳过 aria-disabled="true"，不跳过 aria-disabled="false"
      const ariaDisabled = item.getAttribute('aria-disabled')
      if (ariaDisabled === 'true') return false
      return true
    },
  )
}

/**
 * 聚焦菜单项并滚动到可见区域。
 */
export function focusMenuItem(item: HTMLElement): void {
  item.focus()
  item.scrollIntoView({ block: 'nearest' })
}

/**
 * 处理菜单键盘事件：方向键、Home/End、Tab。
 * 返回 true 表示事件已处理，调用方应 preventDefault()。
 */
export function handleMenuKeyboard(
  event: KeyboardEvent,
  container: HTMLElement,
  options: MenuKeyboardOptions = {},
): boolean {
  const { itemSelector, trapTab = true } = options
  const items = getMenuItems(container, itemSelector)
  if (items.length === 0) return false

  const currentIndex = items.findIndex((item) => item === document.activeElement)

  switch (event.key) {
    case 'ArrowDown': {
      const nextIndex = currentIndex < items.length - 1 ? currentIndex + 1 : 0
      const nextItem = items[nextIndex]
      if (nextItem) focusMenuItem(nextItem)
      return true
    }
    case 'ArrowUp': {
      const prevIndex = currentIndex > 0 ? currentIndex - 1 : items.length - 1
      const prevItem = items[prevIndex]
      if (prevItem) focusMenuItem(prevItem)
      return true
    }
    case 'Home': {
      const firstItem = items[0]
      if (firstItem) focusMenuItem(firstItem)
      return true
    }
    case 'End': {
      const lastItem = items[items.length - 1]
      if (lastItem) focusMenuItem(lastItem)
      return true
    }
    case 'Tab': {
      // Tab 应退出菜单，不在内部循环
      return !trapTab
    }
    default:
      return false
  }
}

/**
 * 夹取位置以确保菜单完全在视口内。
 */
export interface ClampPosition {
  x: number
  y: number
}

export function clampMenuPosition(
  x: number,
  y: number,
  menuWidth: number,
  menuHeight: number,
): ClampPosition {
  const viewportWidth = window.innerWidth
  const viewportHeight = window.innerHeight
  // 右边界：如果菜单超出右侧，向左移动
  let clampedX = x
  if (x + menuWidth > viewportWidth) {
    clampedX = viewportWidth - menuWidth - 8 // 8px padding
  }
  // 左边界：确保不超出左侧
  if (clampedX < 8) {
    clampedX = 8
  }

  // 下边界：如果菜单超出底部，向上移动
  let clampedY = y
  if (y + menuHeight > viewportHeight) {
    clampedY = viewportHeight - menuHeight - 8
  }
  // 上边界：确保不超出顶部
  if (clampedY < 8) {
    clampedY = 8
  }

  return { x: clampedX, y: clampedY }
}
