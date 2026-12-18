import { StrictMode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { ModalLayersProvider, useModalLayer, useOpenModalCount } from './modal-layers'

/**
 * 模态层登记表：壳层是背景隔离的唯一属主，层与层之间只有栈顶响应 Esc、被压住的层
 * 自身 inert。这里用两个按名字开关的占位层验证登记/注销与位置计算。
 */

function Layer({ name, onEscape }: { name: string; onEscape: (name: string) => void }) {
  const layer = useModalLayer(true)
  return (
    <div
      data-testid={`layer-${name}`}
      data-top={layer.isTop ? 'true' : 'false'}
      data-covered={layer.covered ? 'true' : 'false'}
      onKeyDown={(event) => {
        // 与真实模态相同的约定：只有栈顶处理 Esc
        if (event.key === 'Escape' && layer.isTop) onEscape(name)
      }}
    >
      <button type="button">{name}</button>
    </div>
  )
}

function Shell({ order, onEscape }: { order: string[]; onEscape: (name: string) => void }) {
  const open = useOpenModalCount()
  const background = open > 0 ? { inert: true, 'aria-hidden': true } : {}
  return (
    <>
      <div data-testid="background" {...background} />
      {order.map((name) => (
        <Layer key={name} name={name} onEscape={onEscape} />
      ))}
    </>
  )
}

const topOf = (name: string) => screen.getByTestId(`layer-${name}`).getAttribute('data-top')
const coveredOf = (name: string) => screen.getByTestId(`layer-${name}`).getAttribute('data-covered')

describe('模态层登记表', () => {
  it('栈底 → 栈顶：只有顶层 isTop，其余 covered；背景隔离随「是否还有层打开」派生', () => {
    const { rerender } = render(
      <ModalLayersProvider>
        <Shell order={['guide', 'drawer']} onEscape={vi.fn()} />
      </ModalLayersProvider>,
    )
    expect(topOf('guide')).toBe('false')
    expect(coveredOf('guide')).toBe('true')
    expect(topOf('drawer')).toBe('true')
    expect(coveredOf('drawer')).toBe('false')
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(true)

    // 关闭栈顶：栈底回到栈顶，背景仍隔离
    rerender(
      <ModalLayersProvider>
        <Shell order={['guide']} onEscape={vi.fn()} />
      </ModalLayersProvider>,
    )
    expect(topOf('guide')).toBe('true')
    expect(coveredOf('guide')).toBe('false')
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(true)

    // 最后一层关闭：背景恢复
    rerender(
      <ModalLayersProvider>
        <Shell order={[]} onEscape={vi.fn()} />
      </ModalLayersProvider>,
    )
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(false)
    expect(screen.getByTestId('background').getAttribute('aria-hidden')).not.toBe('true')
  })

  it('关闭栈底不改变栈顶地位，也不撤掉栈顶仍需要的背景隔离', () => {
    const { rerender } = render(
      <ModalLayersProvider>
        <Shell order={['guide', 'drawer', 'confirm']} onEscape={vi.fn()} />
      </ModalLayersProvider>,
    )
    rerender(
      <ModalLayersProvider>
        <Shell order={['drawer', 'confirm']} onEscape={vi.fn()} />
      </ModalLayersProvider>,
    )
    expect(topOf('drawer')).toBe('false')
    expect(coveredOf('drawer')).toBe('true')
    expect(topOf('confirm')).toBe('true')
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(true)
  })

  it('只有栈顶收到 Esc：栈底的按键处理不触发', () => {
    const onEscape = vi.fn()
    render(
      <ModalLayersProvider>
        <Shell order={['guide', 'drawer']} onEscape={onEscape} />
      </ModalLayersProvider>,
    )
    screen.getByTestId('layer-guide').dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
    )
    expect(onEscape).not.toHaveBeenCalled()
    screen.getByTestId('layer-drawer').dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
    )
    expect(onEscape).toHaveBeenCalledExactlyOnceWith('drawer')
  })

  it('严格模式（挂载后模拟一次卸载再重挂）不重复登记、不残留', () => {
    const { rerender } = render(
      <StrictMode>
        <ModalLayersProvider>
          <Shell order={['guide']} onEscape={vi.fn()} />
        </ModalLayersProvider>
      </StrictMode>,
    )
    expect(topOf('guide')).toBe('true')
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(true)
    rerender(
      <StrictMode>
        <ModalLayersProvider>
          <Shell order={[]} onEscape={vi.fn()} />
        </ModalLayersProvider>
      </StrictMode>,
    )
    expect(screen.getByTestId('background').hasAttribute('inert')).toBe(false)
  })

  it('没有登记表（单独渲染）时按唯一一层处理', () => {
    render(<Layer name="solo" onEscape={vi.fn()} />)
    expect(topOf('solo')).toBe('true')
    expect(coveredOf('solo')).toBe('false')
  })
})
