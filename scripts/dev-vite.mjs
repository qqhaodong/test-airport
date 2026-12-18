import { fileURLToPath } from 'node:url'
import { createServer, mergeConfig } from 'vite'
import baseConfig from '../frontend/vite.config.ts'

const server = await createServer(
  mergeConfig(baseConfig, {
    configFile: false,
    root: fileURLToPath(new URL('../frontend/', import.meta.url)),
    server: {
      host: '127.0.0.1',
      fs: {
        strict: false,
      },
    },
  }),
)

await server.listen()
server.printUrls()
