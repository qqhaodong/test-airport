import { useEffect, useRef } from 'react'
import { cx } from '@ipcheck/ui'
import { CHECKS_UNAVAILABLE_HINT } from './checks-gate'
import { getSubscriptionSourceUrl } from '../api/catalog'
import { clampMenuPosition, getMenuItems, handleMenuKeyboard } from '../lib/menu-keyboard'
import { moveFocusRelative } from '../lib/focus-navigation'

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
  /** 订阅 id：复制订阅地址时按需取回库里的原始地址，避免复制脱敏展示值。 */
  subscriptionId?: string
  subscriptionUrl: string
  /** 引擎 checks 能力：false 时「重新检查此节点」与节点页其它检查入口一致地禁用。 */
  checksReady: boolean
  recheckUnavailable?: string
  /** 触发元素（用于关闭后恢复焦点） */
  triggerElement?: HTMLElement | null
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
  const { x, y, exitIp, nodeName, subscriptionId, subscriptionUrl, checksReady, recheckUnavailable, triggerElement, onDetail, onRecheck, onCopied, onClose } =
    props
  const menuRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const menu = menuRef.current
    if (!menu) return

    // 追踪是否应该恢复焦点到触发器（只有 Escape 时为 true）
    let shouldRestoreFocus = false

    // 测量菜单尺寸并夹取位置到视口内
    const rect = menu.getBoundingClientRect()
    const clamped = clampMenuPosition(x, y, rect.width, rect.height)

    // 如果位置需要调整，重新应用
    if (clamped.x !== x || clamped.y !== y) {
      menu.style.left = `${clamped.x}px`
      menu.style.top = `${clamped.y}px`
    }

    // 聚焦第一个可用菜单项
    const items = getMenuItems(menu)
    const firstItem = items[0]
    if (firstItem) {
      firstItem.focus()
    } else {
      menu.focus()
    }

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
      event.stopPropagation()
      event.preventDefault()
      shouldRestoreFocus = true
      onClose()
      return
    }
    // Tab/Shift+Tab: 阻止默认行为，关闭菜单并移动焦点到 trigger 的前/后相邻元素
    // 修复：菜单卸载时焦点元素消失，浏览器从错误位置计算焦点顺序
    if (event.key === 'Tab') {
      event.preventDefault()
      event.stopPropagation()
      
      // 确定方向：Tab = 1（下一个），Shift+Tab = -1（上一个）
      const direction = event.shiftKey ? -1 : 1
      
      // 关闭菜单
      onClose()
      
      // 在下一个 tick 移动焦点（等待菜单卸载）
      setTimeout(() => {
        if (triggerElement && document.body.contains(triggerElement)) {
          // 尝试移动到相邻元素，如果失败则回到 trigger
          if (!moveFocusRelative(triggerElement, direction)) {
            triggerElement.focus()
          }
        }
      }, 0)
      
      return
    }
    // 方向键、Home/End 导航
    if (handleMenuKeyboard(event, menu)) {
      event.preventDefault()
      event.stopPropagation()
    }
  }

    const onPointerDown = (event: MouseEvent) => {
      if (menu && !menu.contains(event.target as globalThis.Node)) {
        // 点击菜单外，不恢复焦点（尊重点击目标）
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('mousedown', onPointerDown)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('mousedown', onPointerDown)
      // 只在 Escape 关闭时恢复焦点到触发元素
      if (shouldRestoreFocus && triggerElement && document.body.contains(triggerElement)) {
        triggerElement.focus()
      }
    }
  }, [x, y, onClose, triggerElement])

  const copy = async (label: string, text: string) => {
    const ok = await copyText(text)
    onCopied(ok ? `已复制${label}` : `复制${label}失败：剪贴板不可用`)
  }

  const copySubscriptionUrl = async () => {
    if (!subscriptionId) {
      onCopied('该订阅来自粘贴或文件，没有地址')
      return
    }
    try {
      const { url } = await getSubscriptionSourceUrl(subscriptionId)
      if (!url) {
        onCopied('该订阅没有可复制的地址')
        return
      }
      const ok = await copyText(url)
      onCopied(ok ? '已复制订阅地址' : '复制订阅地址失败：剪贴板不可用')
    } catch {
      onCopied('订阅地址读取失败，请稍后重试')
    }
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
      run: () => void copySubscriptionUrl(),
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
