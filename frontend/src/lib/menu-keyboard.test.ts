/**
 * 菜单键盘导航逻辑测试 (UI-MENU-01 修复验证)
 * 
 * 覆盖：
 * 1. getMenuItems 正确跳过 disabled 和 aria-disabled="true"
 * 2. aria-disabled="false" 不应该被跳过
 */
import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import { getMenuItems } from './menu-keyboard'

describe('getMenuItems', () => {
  let container: HTMLElement

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
  })

  afterEach(() => {
    document.body.removeChild(container)
  })

  it('应该返回所有未禁用的菜单项', () => {
    container.innerHTML = `
      <button role="menuitem">项目1</button>
      <button role="menuitem">项目2</button>
      <button role="menuitem">项目3</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(3)
  })

  it('应该跳过 disabled 属性的项', () => {
    container.innerHTML = `
      <button role="menuitem">项目1</button>
      <button role="menuitem" disabled>项目2</button>
      <button role="menuitem">项目3</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(2)
    expect(items[0]?.textContent).toBe('项目1')
    expect(items[1]?.textContent).toBe('项目3')
  })

  it('应该跳过 aria-disabled="true" 的项', () => {
    container.innerHTML = `
      <button role="menuitem">项目1</button>
      <button role="menuitem" aria-disabled="true">项目2</button>
      <button role="menuitem">项目3</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(2)
    expect(items[0]?.textContent).toBe('项目1')
    expect(items[1]?.textContent).toBe('项目3')
  })

  it('不应该跳过 aria-disabled="false" 的项', () => {
    container.innerHTML = `
      <button role="menuitem">项目1</button>
      <button role="menuitem" aria-disabled="false">项目2</button>
      <button role="menuitem">项目3</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(3)
    expect(items[0]?.textContent).toBe('项目1')
    expect(items[1]?.textContent).toBe('项目2')
    expect(items[2]?.textContent).toBe('项目3')
  })

  it('应该同时跳过 disabled 和 aria-disabled="true" 的项', () => {
    container.innerHTML = `
      <button role="menuitem">项目1</button>
      <button role="menuitem" disabled>项目2</button>
      <button role="menuitem" aria-disabled="true">项目3</button>
      <button role="menuitem" aria-disabled="false">项目4</button>
      <button role="menuitem">项目5</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(3)
    expect(items[0]?.textContent).toBe('项目1')
    expect(items[1]?.textContent).toBe('项目4')
    expect(items[2]?.textContent).toBe('项目5')
  })

  it('应该支持自定义选择器', () => {
    container.innerHTML = `
      <button role="menuitem">菜单项</button>
      <div role="option">选项</div>
    `

    const defaultItems = getMenuItems(container)
    expect(defaultItems).toHaveLength(1)

    const customItems = getMenuItems(container, '[role="option"]')
    expect(customItems).toHaveLength(1)
    expect(customItems[0]?.textContent).toBe('选项')
  })

  it('空容器应该返回空数组', () => {
    container.innerHTML = ''
    const items = getMenuItems(container)
    expect(items).toHaveLength(0)
  })

  it('只有禁用项时应该返回空数组', () => {
    container.innerHTML = `
      <button role="menuitem" disabled>项目1</button>
      <button role="menuitem" aria-disabled="true">项目2</button>
    `

    const items = getMenuItems(container)
    expect(items).toHaveLength(0)
  })
})
