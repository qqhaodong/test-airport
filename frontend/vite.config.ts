import { fileURLToPath, URL } from 'node:url'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'

const antdFormContextPlugin = (): Plugin => ({
  name: 'antd-form-context-subpath',
  enforce: 'pre',
  apply: 'build',
  transform(code, id) {
    if (!id.endsWith('/antd/es/form/context.js')) return null
    const target = "import { FormProvider as RcFormProvider } from '@rc-component/form';"
    if (!code.includes(target)) return null
    return code.replace(target, "import { FormProvider as RcFormProvider } from '@rc-component/form/es/FormContext';")
  },
})

export default defineConfig({
  plugins: [react(), antdFormContextPlugin()],
  base: '/',
  resolve: {
    alias: {
      '@ipcheck/ui': fileURLToPath(new URL('../packages/ui/src/index.ts', import.meta.url)),
      '@ipcheck/contracts': fileURLToPath(
        new URL('../packages/contracts/src/index.ts', import.meta.url),
      ),
    },
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    target: 'chrome120',
    // 首屏预算（scripts/frontend_budget.mjs）沿 manifest 的静态 imports 计算启动闭包。
    manifest: true,
  },
})
