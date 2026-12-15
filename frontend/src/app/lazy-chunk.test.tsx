import { Component, StrictMode } from 'react'
import type { ComponentType, ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { ChunkView, lazyChunk } from './lazy-chunk'
import type { LazyChunk } from './lazy-chunk'

interface Probe {
  label: string
}

function Loaded({ label }: Probe) {
  return <p data-testid="loaded">{label}</p>
}

/** 一次可控的 import()：测试自己决定它何时取到、何时失败。 */
function controlledImporter() {
  const attempts: Array<{ resolve: () => void; reject: (error: Error) => void }> = []
  const importer = vi.fn(
    () =>
      new Promise<ComponentType<Probe>>((resolve, reject) => {
        attempts.push({ resolve: () => resolve(Loaded), reject })
      }),
  )
  return { importer, attempts }
}

function View({ chunk }: { chunk: LazyChunk<Probe> }) {
  return (
    <ChunkView
      chunk={chunk}
      props={{ label: '真实组件' }}
      pending={<p data-testid="pending">等待中</p>}
      failed={(retry, error) => (
        <div data-testid="failed">
          <span>{error instanceof Error ? error.message : String(error)}</span>
          <button type="button" onClick={retry}>
            重试
          </button>
        </div>
      )}
    />
  )
}

async function settle(run: () => void) {
  await act(async () => {
    run()
  })
}

describe('lazyChunk / ChunkView', () => {
  it('第一次挂载同步给出等待态，取到后立即换成真实组件；之后再挂载直接同步渲染，不再 import', async () => {
    const { importer, attempts } = controlledImporter()
    const chunk = lazyChunk(importer)

    const first = render(<View chunk={chunk} />)
    expect(screen.getByTestId('pending')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(1)

    await settle(() => attempts[0]!.resolve())
    expect(screen.getByTestId('loaded').textContent).toBe('真实组件')
    expect(screen.queryByTestId('pending')).toBeNull()

    first.unmount()
    render(<View chunk={chunk} />)
    // 同步：挂载这一次提交里就是真实组件，没有一帧等待态
    expect(screen.getByTestId('loaded')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(1)
  })

  it('同一块只发一次 import：StrictMode 的重复 effect 与重复 load 都复用同一次加载', async () => {
    const { importer, attempts } = controlledImporter()
    const chunk = lazyChunk(importer)

    render(
      <StrictMode>
        <View chunk={chunk} />
      </StrictMode>,
    )
    void chunk.load()
    expect(importer).toHaveBeenCalledTimes(1)

    await settle(() => attempts[0]!.resolve())
    expect(screen.getByTestId('loaded')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(1)
  })

  it('取不到时停在失败态并带原因；重试重新 import，取到后显示真实组件', async () => {
    const { importer, attempts } = controlledImporter()
    const chunk = lazyChunk(importer)
    render(<View chunk={chunk} />)

    await settle(() => attempts[0]!.reject(new Error('读取失败')))
    expect(screen.getByTestId('failed').textContent).toContain('读取失败')

    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    expect(screen.getByTestId('pending')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(2)

    await settle(() => attempts[1]!.resolve())
    expect(screen.getByTestId('loaded')).toBeTruthy()
  })

  it('失败页卸载后再进来：先是等待态并重新 import，不先闪一下失败提示', async () => {
    const { importer, attempts } = controlledImporter()
    const chunk = lazyChunk(importer)
    const first = render(<View chunk={chunk} />)
    await settle(() => attempts[0]!.reject(new Error('读取失败')))
    expect(screen.getByTestId('failed')).toBeTruthy()

    first.unmount()
    expect(chunk.getState().status).toBe('idle')
    render(<View chunk={chunk} />)
    expect(screen.queryByTestId('failed')).toBeNull()
    expect(screen.getByTestId('pending')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(2)

    await settle(() => attempts[1]!.resolve())
    expect(screen.getByTestId('loaded')).toBeTruthy()
  })

  it('加载途中就离开、随后才失败：不留失败态，下次挂载直接重新加载', async () => {
    const { importer, attempts } = controlledImporter()
    const chunk = lazyChunk(importer)
    const first = render(<View chunk={chunk} />)
    first.unmount()

    await settle(() => attempts[0]!.reject(new Error('读取失败')))
    expect(chunk.getState().status).toBe('idle')

    render(<View chunk={chunk} />)
    expect(screen.getByTestId('pending')).toBeTruthy()
    expect(importer).toHaveBeenCalledTimes(2)
  })

  it('块里的组件渲染出错照旧往上抛，不被说成加载失败', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    function Broken(): ReactNode {
      throw new Error('渲染出错')
    }
    const chunk = lazyChunk<Probe>(async () => Broken)
    const caught: unknown[] = []
    class Outer extends Component<{ children: ReactNode }, { error: unknown }> {
      override state = { error: null as unknown }
      static getDerivedStateFromError(error: unknown) {
        return { error }
      }
      override componentDidCatch(error: unknown) {
        caught.push(error)
      }
      override render() {
        return this.state.error ? <p data-testid="outer-caught" /> : this.props.children
      }
    }

    render(
      <Outer>
        <View chunk={chunk} />
      </Outer>,
    )
    await settle(() => undefined)

    expect(screen.getByTestId('outer-caught')).toBeTruthy()
    expect(screen.queryByTestId('failed')).toBeNull()
    expect((caught[0] as Error).message).toBe('渲染出错')
    expect(chunk.getState().status).toBe('loaded')
  })
})
