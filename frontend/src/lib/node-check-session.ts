import type { RunStatus } from '@ipcheck/contracts'

type NodeIdentity = { id: string; subscriptionId?: string }
export type NodeCheckScope = { kind: 'nodes'; nodes: readonly NodeIdentity[] } | { kind: 'subscription'; subscriptionId: string }
type ScopeIndex =
  | { kind: 'nodes'; ids: Set<string>; subscriptions: Set<string>; hasUnassignedNodes: boolean }
  | { kind: 'subscription'; subscriptionId: string }
type CheckState = 'pending' | 'unknown'
type Reservation = { status: CheckState } | { status: 'reserved'; finish: (confirmed: boolean) => void }

const RUN_STATUSES: ReadonlySet<RunStatus> = new Set(['queued', 'running', 'done', 'canceled', 'failed', 'interrupted'])

export function isAcceptedNodeCheck(result: unknown): boolean {
  return typeof result === 'object' && result !== null && !Array.isArray(result) &&
    'id' in result && typeof result.id === 'string' && result.id.trim() !== '' &&
    'status' in result && typeof result.status === 'string' && RUN_STATUSES.has(result.status as RunStatus)
}

function indexScope(scope: NodeCheckScope): ScopeIndex {
  if (scope.kind === 'subscription') return { ...scope }
  const ids = new Set<string>()
  const subscriptions = new Set<string>()
  let hasUnassignedNodes = false
  for (const node of scope.nodes) {
    ids.add(node.id)
    if (node.subscriptionId) subscriptions.add(node.subscriptionId)
    else hasUnassignedNodes = true
  }
  return { kind: 'nodes', ids, subscriptions, hasUnassignedNodes }
}

function overlaps(left: ScopeIndex, right: ScopeIndex): boolean {
  if (left.kind === 'subscription') {
    return right.kind === 'subscription'
      ? left.subscriptionId === right.subscriptionId
      : right.hasUnassignedNodes || right.subscriptions.has(left.subscriptionId)
  }
  if (right.kind === 'subscription') return overlaps(right, left)
  const [smaller, larger] = left.ids.size <= right.ids.size ? [left.ids, right.ids] : [right.ids, left.ids]
  for (const id of smaller) if (larger.has(id)) return true
  return false
}

export function createNodeCheckSession() {
  const operations = new Map<ScopeIndex, CheckState>()
  const listeners = new Set<() => void>()
  let snapshot = { hasPending: false }

  function publish() {
    snapshot = { hasPending: Array.from(operations.values()).includes('pending') }
    for (const listener of listeners) listener()
  }

  function getStatus(scope: ScopeIndex): CheckState | undefined {
    let pending = false
    for (const [active, status] of operations) {
      if (!overlaps(scope, active)) continue
      if (status === 'unknown') return status
      pending = true
    }
    return pending ? 'pending' : undefined
  }

  return {
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    getSnapshot: () => snapshot,
    getNodeStatus: (node: NodeIdentity) => getStatus(indexScope({ kind: 'nodes', nodes: [node] })),
    reserve(scope: NodeCheckScope): Reservation {
      const indexed = indexScope(scope)
      const conflict = getStatus(indexed)
      if (conflict) return { status: conflict }
      operations.set(indexed, 'pending')
      publish()
      return {
        status: 'reserved',
        finish(confirmed) {
          if (operations.get(indexed) !== 'pending') return
          if (confirmed) operations.delete(indexed)
          else operations.set(indexed, 'unknown')
          publish()
        },
      }
    },
  }
}
