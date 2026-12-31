import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createDraftStore, createPendingStore } from './chatStorage.js'

function fakeStorage() {
  const map = new Map()
  return {
    getItem: k => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => { map.set(k, String(v)) },
    removeItem: k => { map.delete(k) },
    get length() { return map.size },
    key: i => [...map.keys()][i] ?? null,
    _map: map,
  }
}

describe('createDraftStore', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('keeps drafts per Pi session id and persists after debounce', () => {
    const storage = fakeStorage()
    const drafts = createDraftStore({ storage, debounceMs: 100 })
    drafts.set('pi-a', 'alpha')
    drafts.set('pi-b', 'beta')
    expect(drafts.get('pi-a')).toBe('alpha')
    expect(drafts.get('pi-b')).toBe('beta')
    expect(storage.getItem('devx_pichat_draft_v1:pi-a')).toBe(null)
    vi.advanceTimersByTime(100)
    expect(createDraftStore({ storage }).get('pi-a')).toBe('alpha')
    expect(createDraftStore({ storage }).get('pi-b')).toBe('beta')
  })

  it('flush writes immediately and clear removes immediately', () => {
    const storage = fakeStorage()
    const drafts = createDraftStore({ storage, debounceMs: 1000 })
    drafts.set('pi-a', 'x')
    drafts.flush()
    expect(createDraftStore({ storage }).get('pi-a')).toBe('x')
    drafts.clear('pi-a')
    expect(createDraftStore({ storage }).get('pi-a')).toBe('')
  })

  it('sees what another store added to a draft it has read, but keeps its own unsaved text', () => {
    const storage = fakeStorage()
    const open = createDraftStore({ storage, debounceMs: 100 }), other = createDraftStore({ storage })
    expect(open.get('pi-a')).toBe('')
    other.set('pi-a', 'dictated'); other.flush()
    expect(open.get('pi-a')).toBe('dictated')
    open.set('pi-a', 'dictated and typed')
    expect(open.get('pi-a')).toBe('dictated and typed')
  })

  it('degrades to memory when storage throws', () => {
    const storage = { getItem() { throw new Error('nope') }, setItem() { throw new Error('nope') }, removeItem() { throw new Error('nope') } }
    const drafts = createDraftStore({ storage, debounceMs: 0, logger: { warn() {} } })
    drafts.set('pi-a', 'mem')
    drafts.flush()
    expect(drafts.get('pi-a')).toBe('mem')
  })
})

describe('createPendingStore', () => {
  const command = { instance: 'i1', session_id: 's1', request_id: 'r1', action: 'send', text: 'hello' }

  it('round-trips a pending command keyed by DevX session + window', () => {
    const storage = fakeStorage()
    const pending = createPendingStore({ storage })
    pending.save('alpha', 0, { command, draft: 'hello', createdAt: 5 })
    expect(createPendingStore({ storage }).load('alpha', 0)).toEqual({ command, draft: 'hello', createdAt: 5 })
    expect(createPendingStore({ storage }).load('alpha', 1)).toBe(null)
    expect(createPendingStore({ storage }).load('beta', 0)).toBe(null)
    pending.clear('alpha', 0)
    expect(createPendingStore({ storage }).load('alpha', 0)).toBe(null)
  })

  it('ignores corrupt or malformed records', () => {
    const storage = fakeStorage()
    storage.setItem('devx_pichat_pending_v1:alpha:0', '{bad json')
    expect(createPendingStore({ storage }).load('alpha', 0)).toBe(null)
    storage.setItem('devx_pichat_pending_v1:alpha:0', JSON.stringify({ command: { action: 'send' } }))
    expect(createPendingStore({ storage }).load('alpha', 0)).toBe(null)
  })
})
