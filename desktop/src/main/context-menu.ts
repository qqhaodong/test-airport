import type { MenuItemConstructorOptions } from 'electron'

export interface ContextMenuParams {
  isEditable: boolean
  selectionText: string
  editFlags: {
    canUndo: boolean
    canRedo: boolean
    canCut: boolean
    canCopy: boolean
    canPaste: boolean
    canSelectAll: boolean
  }
}

export function buildContextMenuTemplate(params: ContextMenuParams): MenuItemConstructorOptions[] {
  const { editFlags } = params
  if (params.isEditable) {
    return [
      { role: 'undo', label: '撤销', enabled: editFlags.canUndo },
      { role: 'redo', label: '重做', enabled: editFlags.canRedo },
      { type: 'separator' },
      { role: 'cut', label: '剪切', enabled: editFlags.canCut },
      { role: 'copy', label: '复制', enabled: editFlags.canCopy },
      { role: 'paste', label: '粘贴', enabled: editFlags.canPaste },
      { type: 'separator' },
      { role: 'selectAll', label: '全选', enabled: editFlags.canSelectAll },
    ]
  }
  if (params.selectionText.trim() !== '') {
    return [
      { role: 'copy', label: '复制', enabled: editFlags.canCopy },
      { role: 'selectAll', label: '全选', enabled: editFlags.canSelectAll },
    ]
  }
  return []
}
