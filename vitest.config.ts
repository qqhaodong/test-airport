import { fileURLToPath, URL } from 'node:url'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      '@ipcheck/ui': fileURLToPath(new URL('./packages/ui/src/index.ts', import.meta.url)),
      '@ipcheck/contracts': fileURLToPath(
        new URL('./packages/contracts/src/index.ts', import.meta.url),
      ),
    },
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./tests/setup.ts'],
    // 每个测试文件都要新建一次 jsdom（约 7s）。默认按文件数起满 worker 时，
    // 在高负载机器上会出现「Timeout waiting for worker to respond」——
    // 那是 worker 起不来，不是用例失败。这里限制并发，让 `pnpm test` 本身可靠。
    pool: 'forks',
    maxWorkers: 4,
    minWorkers: 1,
    hookTimeout: 60_000,
    testTimeout: 20_000,
    include: [
      'frontend/src/**/*.test.{ts,tsx}',
      'packages/**/*.test.{ts,tsx}',
      'desktop/src/**/*.test.ts',
      'scripts/**/*.test.mjs',
    ],
    css: false,
    restoreMocks: true,
    clearMocks: true,
  },
})
