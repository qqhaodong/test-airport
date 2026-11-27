/**
 * 由 scripts/gen_contracts.mjs 从 packages/contracts/openapi.yaml 生成。
 * 不要手改；改契约后运行 `pnpm gen:contracts`。
 */
export const API_ROUTES = [
  { method: 'GET', path: '/healthz', operationId: 'getHealthz', auth: false },
  { method: 'GET', path: '/api/v1/meta', operationId: 'getMeta', auth: true },
  { method: 'POST', path: '/internal/shutdown', operationId: 'postShutdown', auth: true },
] as const

export type ApiRoute = (typeof API_ROUTES)[number]
