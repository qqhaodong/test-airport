import { describe, expect, it } from 'vitest'
import { buildContextMenuTemplate } from './context-menu'
import type { ContextMenuParams } from './context-menu'

const allowed = {
  canUndo: true,
  canRedo: false,
  canCut: true,
  canCopy: true,
  canPaste: true,
  canSelectAll: true,
}

function params(overrides: Partial<ContextMenuParams>): ContextMenuParams {
  return { isEditable: false, selectionText: '', editFlags: allowed, ...overrides }
}

describe('右键菜单', () => {
  it('输入框里提供撤销、重做、剪切、复制、粘贴、全选，并按可用状态启用', () => {
    const template = buildContextMenuTemplate(params({ isEditable: true }))
    const items = template.filter((item) => item.type !== 'separator')
    expect(items.map((item) => item.role)).toEqual(['undo', 'redo', 'cut', 'copy', 'paste', 'selectAll'])
    expect(items.find((item) => item.role === 'redo')?.enabled).toBe(false)
    expect(items.find((item) => item.role === 'paste')?.enabled).toBe(true)
  })

  it('选中普通文字时提供复制与全选', () => {
    const template = buildContextMenuTemplate(params({ selectionText: '节点名称' }))
    expect(template.map((item) => item.role)).toEqual(['copy', 'selectAll'])
  })

  it('没有输入框也没有选中文字时不弹菜单', () => {
    expect(buildContextMenuTemplate(params({}))).toEqual([])
    expect(buildContextMenuTemplate(params({ selectionText: '   ' }))).toEqual([])
  })
})
