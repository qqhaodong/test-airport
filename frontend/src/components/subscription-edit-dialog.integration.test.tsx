import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Subscription } from '@ipcheck/contracts'
import { SubscriptionEditDialog } from './subscription-edit-dialog'

// Mock the catalog API hooks
const mockMutate = vi.fn()
vi.mock('../api/catalog', () => ({
  useUpdateSubscription: () => ({
    mutate: mockMutate,
    isPending: false,
  }),
}))

/**
 * 问题 01：SubscriptionEditDialog 编辑对话框集成测试
 * 验证 UI 交互：只读现值、替换选项、掩码拒绝、payload 断言
 */

const mockSubscription: Subscription = {
  id: 'test-sub-1',
  name: 'Test Subscription',
  kind: 'url',
  url: 'http://example.com/sub?token=real-secret-token',
  enabled: true,
  updateCron: '0 2 * * *',
  autoCheck: false,
  networkMode: 'system',
  requestProfile: 'clash',
  customUA: '',
  nodeCount: 5,
  createdAt: '2026-11-10T00:00:00Z',
  updatedAt: '2026-11-10T00:00:00Z',
}

const mockSanitizedSubscription: Subscription = {
  ...mockSubscription,
  url: 'http://example.com/sub?token=***',
}

describe('问题 01：SubscriptionEditDialog 编辑对话框集成', () => {
  let queryClient: QueryClient
  let onClose: () => void
  let onSaved: ((message: string) => void) | undefined

  beforeEach(() => {
    queryClient = new QueryClient()
    onClose = vi.fn()
    onSaved = vi.fn()
    mockMutate.mockClear()
  })

  it('should display current URL as read-only text, not editable input', () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    // 现有地址应该显示为只读文本
    const urlText = screen.getByText(/real-secret-token/)
    expect(urlText).toBeTruthy()

    // 不应该有可编辑的地址输入框（除非选择替换）
    const editableUrlInputs = screen.queryAllByDisplayValue('http://example.com/sub?token=real-secret-token')
    expect(editableUrlInputs.length).toBe(0)

    // 应该有"替换为新地址"复选框
    const replaceCheckbox = screen.getByLabelText(/替换为新地址/) as HTMLInputElement
    expect(replaceCheckbox.checked).toBe(false)
  })

  it('should not show new URL input when replace not selected', () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    // 未勾选替换时，新地址输入框不应显示
    const newUrlInput = screen.queryByPlaceholderText(/输入完整的新订阅地址/)
    expect(newUrlInput).toBeNull()
  })

  it('should not submit URL field when replace not checked', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    // 修改名称
    const nameInput = screen.getByDisplayValue('Test Subscription') as HTMLInputElement
    fireEvent.change(nameInput, { target: { value: 'Updated Name' } })

    // 验证替换未勾选
    const replaceCheckbox = screen.getByLabelText(/替换为新地址/) as HTMLInputElement
    expect(replaceCheckbox.checked).toBe(false)

    // 保存
    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      expect(mockMutate).toHaveBeenCalled()

      // 验证 patch 不包含 url 字段
      const callArgs = mockMutate.mock.calls[0]?.[0]
      expect(callArgs).toBeDefined()
      if (callArgs && typeof callArgs === 'object' && 'patch' in callArgs) {
        expect((callArgs.patch as Record<string, unknown>).url).toBeUndefined()
      }
    })
  })

  it('should submit exact URL when replace is checked', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    const newUrl = 'http://example.com/sub?token=new-secret-token-xyz'
    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      fireEvent.change(newUrlInput, { target: { value: newUrl } })
    })

    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      expect(mockMutate).toHaveBeenCalled()
      const callArgs = mockMutate.mock.calls[0]?.[0]
      if (callArgs && typeof callArgs === 'object' && 'patch' in callArgs) {
        expect((callArgs.patch as Record<string, unknown>).url).toBe(newUrl)
      }
    })
  })

  it('should show new URL input when replace checkbox is checked', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    // 勾选后，新地址输入框应该显示
    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      expect(newUrlInput).toBeTruthy()
      expect((newUrlInput as HTMLInputElement).value).toBe('')
    })
  })

  it('should reject URL with *** mask and not call mutate', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSanitizedSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    // 勾选替换
    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    // 输入带掩码的地址
    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      expect(newUrlInput).toBeTruthy()
      fireEvent.change(newUrlInput, {
        target: { value: 'http://example.com/sub?token=***' },
      })
    })

    // 点击保存
    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    // 应该显示错误提示且不调用 mutate
    await waitFor(() => {
      expect(screen.getByText(/脱敏占位符/)).toBeTruthy()
      expect(mockMutate).not.toHaveBeenCalled()
    })
  })

  it('should reject URL with %2a%2A%2a mask (mixed case URL encoded) and not call mutate', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSanitizedSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      fireEvent.change(newUrlInput, {
        target: { value: 'http://example.com/sub?token=%2a%2A%2a' },
      })
    })

    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      expect(screen.getByText(/脱敏占位符/)).toBeTruthy()
      expect(mockMutate).not.toHaveBeenCalled()
    })
  })

  it('should accept valid URL with legitimate Kioq substring and call mutate', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSanitizedSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    const validUrl = 'http://example.com/sub?token=Kioq123abc456'
    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      fireEvent.change(newUrlInput, {
        target: { value: validUrl },
      })
    })

    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      // 不应该有脱敏占位符错误
      const maskError = screen.queryByText(/脱敏占位符/)
      expect(maskError).toBeNull()

      // 应该调用 mutate 且 URL 精确
      expect(mockMutate).toHaveBeenCalled()
      const callArgs = mockMutate.mock.calls[0]?.[0]
      if (callArgs && typeof callArgs === 'object' && 'patch' in callArgs) {
        expect((callArgs.patch as Record<string, unknown>).url).toBe(validUrl)
      }
    })
  })

  it('should require non-empty replacement URL', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <SubscriptionEditDialog
          open={true}
          item={mockSanitizedSubscription}
          onClose={onClose}
          onSaved={onSaved}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    // 不输入任何内容，直接保存
    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      expect(screen.getByText(/请输入新的订阅地址/)).toBeTruthy()
      expect(mockMutate).not.toHaveBeenCalled()
    })
  })
})
