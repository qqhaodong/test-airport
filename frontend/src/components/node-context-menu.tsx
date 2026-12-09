import { useEffect, useRef } from 'react'
import { cx } from '@ipcheck/ui'
import { CHECKS_UNAVAILABLE_HINT } from './checks-gate'

/**
 * 节点行右键菜单（Word 表10 / 图19）。
 *
 * 五项动作 + 一条分隔线：查看详情、重新检查此节点、（分隔线）、
 * 复制出口 IP、复制节点名、复制订阅地址。点击任一项后菜单关闭并执行；
 * 按 Esc 或点击菜单外任意处关闭。数据不可用时对应项禁用（如还没有出口 IP），
 * 不显示假数据可复制。
 */
export interface NodeContextMenuProps {
  /** 屏幕坐标（右键事件的 clientX/clientY）。 */
  x: number
  y: number
  exitIp: string
  nodeName: string
  subscriptionUrl: string
  /** 引擎 checks 能力：false 时「重新检查此节点」与节点页其它检查入口一致地禁用。 */
  checksReady: boolean
  recheckUnavailable?: string
  onDetail: () => void
  onRecheck: () => void
  /** 复制成功后的提示文案由父级 toast 呈现；复制失败也走这里（带原因）。 */
  onCopied: (message: string) => void
  onClose: () => void
}

interface MenuItem {
  key: string
  label: string
  disabled?: boolean
  disabledTitle?: string
  danger?: boolean
  divider?: false
  run: () => void
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 剪贴板权限被拒时走下面的失败提示，不吞错。
  }
  return false
}

export function NodeContextMenu(props: NodeContextMenuProps) {
  const { x, y, exitIp, nodeName, subscriptionUrl, checksReady, recheckUnavailable, onDetail, onRecheck, onCopied, onClose } =
    props
  const menuRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    // 打开即聚焦菜单容器：Esc 立刻可用，Tab 循环也不落在页面背后。
    menuRef.current?.focus()
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
      }
    }
    const onPointerDown = (event: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(event.target as globalThis.Node)) {
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('mousedown', onPointerDown)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('mousedown', onPointerDown)
    }
  }, [onClose])

  const copy = async (label: string, text: string) => {
    const ok = await copyText(text)
    onCopied(ok ? `已复制${label}` : `复制${label}失败：剪贴板不可用`)
  }

  const items: Array<MenuItem | { key: string; divider: true }> = [
    { key: 'detail', label: '查看详情', run: onDetail },
    {
      key: 'recheck',
      label: '重新检查此节点',
      // 与节点页「检查所选/检查本组」共用同一个 checks 能力边界：
      // 降级只读态不允许从右键菜单绕过按钮直接建任务。
      disabled: !checksReady || Boolean(recheckUnavailable),
      disabledTitle: checksReady ? recheckUnavailable : CHECKS_UNAVAILABLE_HINT,
      run: onRecheck,
    },
    { key: 'divider-1', divider: true },
    {
      key: 'copy-exit',
      label: '复制出口 IP',
      disabled: !exitIp,
      disabledTitle: '还没有检查出口记录',
      run: () => void copy('出口 IP', exitIp),
    },
    {
      key: 'copy-name',
      label: '复制节点名',
      run: () => void copy('节点名', nodeName),
    },
    {
      key: 'copy-sub-url',
      label: '复制订阅地址',
      disabled: !subscriptionUrl,
      disabledTitle: '该订阅来自粘贴或文件，没有地址',
      run: () => void copy('订阅地址', subscriptionUrl),
    },
  ]

  return (
    <div
      ref={menuRef}
      className="app-context-menu"
      role="menu"
      aria-label={`节点 ${nodeName} 操作菜单`}
      tabIndex={-1}
      data-testid="node-context-menu"
      style={{ left: x, top: y }}
    >
      {items.map((item) => {
        if ('divider' in item && item.divider) {
          return <hr key={item.key} className="app-context-menu__divider" role="separator" />
        }
        const entry = item as MenuItem
        return (
          <button
            key={entry.key}
            type="button"
            role="menuitem"
            className={cx('app-context-menu__item')}
            disabled={entry.disabled || undefined}
            // 禁用原因只在真正禁用时挂到 title 上：能力正常时不该还留着
            // 「检查能力未就绪」这类提示，否则菜单会自相矛盾。
            title={entry.disabled ? entry.disabledTitle : undefined}
            onClick={() => {
              if (entry.disabled) return
              entry.run()
              onClose()
            }}
          >
            {entry.label}
          </button>
        )
      })}
    </div>
  )
}
