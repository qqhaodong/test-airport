import { describe, expect, it } from 'vitest'
import { createNodeCheckSession, isAcceptedNodeCheck } from './node-check-session'

describe('node check session', () => {
  const first = { id: 'first', subscriptionId: 'one' }
  const second = { id: 'second', subscriptionId: 'one' }
  const other = { id: 'other', subscriptionId: 'two' }

  it('reserves all members atomically and keeps an uncertain result locked', () => {
    const session = createNodeCheckSession()
    const batch = session.reserve({ kind: 'nodes', nodes: [first, second] })
    expect(batch.status).toBe('reserved')
    if (batch.status !== 'reserved') throw new Error('Expected a reservation')
    expect(session.reserve({ kind: 'nodes', nodes: [second, other] }).status).toBe('pending')
    expect(session.getNodeStatus(other)).toBeUndefined()
    batch.finish(false)
    expect(session.getNodeStatus(second)).toBe('unknown')
    expect(session.reserve({ kind: 'nodes', nodes: [second] }).status).toBe('unknown')
    batch.finish(true)
    expect(session.getNodeStatus(second)).toBe('unknown')
    expect(session.reserve({ kind: 'nodes', nodes: [other] }).status).toBe('reserved')
  })

  it('checks subscription overlap in both orders, without blocking unrelated subscriptions', () => {
    const session = createNodeCheckSession()
    const manual = session.reserve({ kind: 'nodes', nodes: [first] })
    if (manual.status !== 'reserved') throw new Error('Expected a reservation')
    expect(session.reserve({ kind: 'subscription', subscriptionId: 'one' }).status).toBe('pending')
    manual.finish(true)
    const group = session.reserve({ kind: 'subscription', subscriptionId: 'one' })
    if (group.status !== 'reserved') throw new Error('Expected a reservation')
    expect(session.getNodeStatus(second)).toBe('pending')
    expect(session.reserve({ kind: 'nodes', nodes: [second] }).status).toBe('pending')
    expect(session.reserve({ kind: 'nodes', nodes: [{ id: 'missing-membership' }] }).status).toBe('pending')
    expect(session.reserve({ kind: 'nodes', nodes: [other] }).status).toBe('reserved')
    group.finish(false)
    expect(session.reserve({ kind: 'subscription', subscriptionId: 'one' }).status).toBe('unknown')
  })

  it('notifies on reservations and settlement, and keeps snapshots stable between changes', () => {
    const session = createNodeCheckSession()
    const initial = session.getSnapshot()
    const observed: Array<'pending' | 'unknown' | undefined> = []
    const unsubscribe = session.subscribe(() => observed.push(session.getNodeStatus(first)))
    const start = session.reserve({ kind: 'nodes', nodes: [first] })
    if (start.status !== 'reserved') throw new Error('Expected a reservation')
    expect(session.getSnapshot()).not.toBe(initial)
    expect(session.getSnapshot()).toBe(session.getSnapshot())
    start.finish(true)
    expect(observed).toEqual(['pending', undefined])
    expect(session.reserve({ kind: 'nodes', nodes: [first] }).status).toBe('reserved')
    unsubscribe()
    expect(observed).toEqual(['pending', undefined, 'pending'])
  })

  it('accepts real run statuses, not an empty body or a legacy pending status', () => {
    for (const status of ['queued', 'running', 'done', 'canceled', 'failed', 'interrupted']) {
      expect(isAcceptedNodeCheck({ id: 'run-1', status })).toBe(true)
    }
    for (const value of [undefined, null, [], {}, { id: 2, status: 'queued' }, { id: ' ', status: 'queued' }, { id: 'run-1', status: 'pending' }]) {
      expect(isAcceptedNodeCheck(value)).toBe(false)
    }
  })
})
