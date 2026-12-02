import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Subscription } from '@ipcheck/contracts'
import { ImportSubscriptionDialog } from './import-subscription-dialog'

// Mock the catalog API hooks
const mockMutate = vi.fn()
vi.mock('../api/catalog', () => ({
  useUpdateSubscription: () => ({
    mutate: mockMutate,
    isPending: false,
  }),
}))

/**
 * 问题 01：ImportSubscriptionDialog 编辑模式集成测试
 * 验证导入弹窗编辑模式的脱敏地址处理、payload 断言、掩码拒绝
 */

const mockSubscription: Subscription = {
  id: 'test-sub-2',
  name: 'Import Test Subscription',
  kind: 'url',
  url: 'http://example.com/import?token=import-secret-token',
  enabled: true,
  updateCron: '0 2 * * *',
  autoCheck: false,
  networkMode: 'system',
  requestProfile: 'clash',
  customUA: '',
  nodeCount: 3,
  createdAt: '2026-11-10T00:00:00Z',
  updatedAt: '2026-11-10T00:00:00Z',
}

const mockSanitizedSubscription: Subscription = {
  ...mockSubscription,
  url: 'http://example.com/import?token=***',
}

describe('问题 01：ImportSubscriptionDialog 编辑模式集成', () => {
  let queryClient: QueryClient
  let onClose: ReturnType<typeof vi.fn>

  beforeEach(() => {
    queryClient = new QueryClient()
    onClose = vi.fn()
    mockMutate.mockClear()
  })

  it('should display current URL as read-only in edit mode', () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    // 现有地址应该只读显示
    const urlText = screen.getByText(/import-secret-token/)
    expect(urlText).toBeTruthy()

    // 应该有"替换为新地址"复选框
    const replaceCheckbox = screen.getByLabelText(/替换为新地址/) as HTMLInputElement
    expect(replaceCheckbox.checked).toBe(false)
  })

  it('should not show new URL input in edit mode when replace not checked', () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const newUrlInput = screen.queryByPlaceholderText(/输入完整的新订阅地址/)
    expect(newUrlInput).toBeNull()
  })

  it('should not submit URL field when replace not checked', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    // 修改名称
    const nameInput = screen.getByDisplayValue('Import Test Subscription') as HTMLInputElement
    fireEvent.change(nameInput, { target: { value: 'Updated Import Name' } })

    // 不勾选替换，直接保存
    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      // 验证 mutate 被调用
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
        <ImportSubscriptionDialog
          open={true}
          editing={mockSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    const newUrl = 'http://example.com/import?token=new-secret-token-123'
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

  it('should show new URL input when replace checkbox checked in edit mode', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      expect(newUrlInput).toBeTruthy()
    })
  })

  it('should reject sanitized URL with *** mask and not call mutate', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSanitizedSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      fireEvent.change(newUrlInput, {
        target: { value: 'http://example.com/import?token=***' },
      })
    })

    const submitButton = screen.getByRole('button', { name: /保存/ })
    fireEvent.click(submitButton)

    await waitFor(() => {
      expect(screen.getByText(/脱敏占位符/)).toBeTruthy()
      expect(mockMutate).not.toHaveBeenCalled()
    })
  })

  it('should reject URL with %2a%2A%2a mask (mixed case URL encoded) and not call mutate', async () => {
    render(
      <QueryClientProvider client={queryClient}>
        <ImportSubscriptionDialog
          open={true}
          editing={mockSanitizedSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    await waitFor(() => {
      const newUrlInput = screen.getByPlaceholderText(/输入完整的新订阅地址/)
      fireEvent.change(newUrlInput, {
        target: { value: 'http://example.com/import?token=%2a%2A%2a' },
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
        <ImportSubscriptionDialog
          open={true}
          editing={mockSanitizedSubscription}
          onClose={onClose}
        />
      </QueryClientProvider>,
    )

    const replaceCheckbox = screen.getByLabelText(/替换为新地址/)
    fireEvent.click(replaceCheckbox)

    const validUrl = 'http://example.com/import?token=Kioq123abc456'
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
})
