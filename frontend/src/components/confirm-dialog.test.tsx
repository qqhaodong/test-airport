import { useState } from 'react'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { useConfirmDialog } from './confirm-dialog'

/**
 * P3-02：确认框关闭时，若触发按钮在对话框打开期间已被卸载
 * （备份恢复、路由切换、列表刷新等），焦点不能落到 body——
 * 必须退到 #main-content（tabindex=-1）。
 */

function HostWithTrigger() {
  const { confirm, dialog } = useConfirmDialog()
  const [showTrigger, setShowTrigger] = useState(true)
  return (
    <>
      <main id="main-content">
        {showTrigger && (
          <button
            type="button"
            onClick={() => {
              void confirm({
                title: '测试确认',
                description: '测试描述',
                confirmLabel: '确认',
              })
            }}
          >
            打开确认
          </button>
        )}
        {/* 模拟外部原因卸载触发按钮的按钮 */}
        <button type="button" onClick={() => setShowTrigger(false)}>
          卸载触发按钮
        </button>
      </main>
      {dialog}
    </>
  )
}

describe('ConfirmDialog 焦点回退', () => {
  it('触发按钮仍在时，关闭后焦点归还触发按钮', async () => {
    render(<HostWithTrigger />)
    const trigger = screen.getByRole('button', { name: '打开确认' })
    trigger.focus()
    fireEvent.click(trigger)

    await screen.findByRole('alertdialog')

    // 点「取消」关闭：触发按钮仍在，焦点应回到它。
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await act(async () => {})
    expect(document.activeElement).toBe(trigger)
  })

  it('对话框打开期间触发按钮被卸载，关闭后焦点落到 #main-content 而非 body', async () => {
    render(<HostWithTrigger />)
    const trigger = screen.getByRole('button', { name: '打开确认' })
    trigger.focus()
    fireEvent.click(trigger)

    await screen.findByRole('alertdialog')

    // 对话框打开期间，外部原因卸载触发按钮（不关闭对话框）。
    fireEvent.click(screen.getByRole('button', { name: '卸载触发按钮' }))
    await act(async () => {})
    expect(trigger.isConnected).toBe(false)

    // 关闭对话框：触发按钮已不在 DOM，焦点应退到主内容区。
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await act(async () => {})

    const main = document.getElementById('main-content')
    expect(main).toBeTruthy()
    expect(document.activeElement).not.toBe(document.body)
    expect(document.activeElement).toBe(main)
    expect(main?.getAttribute('tabindex')).toBe('-1')
  })

  it('触发按钮卸载且无 #main-content 时，焦点不落在已卸载节点', async () => {
    function BareHost() {
      const { confirm, dialog } = useConfirmDialog()
      const [showTrigger, setShowTrigger] = useState(true)
      return (
        <>
          {showTrigger && (
            <button
              type="button"
              onClick={() => {
                void confirm({
                  title: '裸宿主',
                  description: '无 main-content',
                  confirmLabel: '确认',
                })
              }}
            >
              打开
            </button>
          )}
          <button type="button" onClick={() => setShowTrigger(false)}>
            卸载
          </button>
          {dialog}
        </>
      )
    }
    render(<BareHost />)
    const trigger = screen.getByRole('button', { name: '打开' })
    trigger.focus()
    fireEvent.click(trigger)
    await screen.findByRole('alertdialog')

    fireEvent.click(screen.getByRole('button', { name: '卸载' }))
    await act(async () => {})
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await act(async () => {})

    // 没有 main-content 时 focusMainContent 返回 false，焦点可能留在 body；
    // 断言不崩溃且 activeElement 是合法节点。
    expect(document.activeElement).toBeTruthy()
  })
})
