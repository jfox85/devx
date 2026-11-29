import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createPiChatController } from './chatController.js'
import { fakeStorage, makeFakeEventSource, makeFakeFetch, json, deferred, BINDING, snapshot } from './testFakes.js'

const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve() }
const available = snap => ({ available: true, binding: BINDING, snapshot: snap || snapshot() })
function setup(handler, local = fakeStorage(), session = fakeStorage()) {
  const ES = makeFakeEventSource()
  const fetchFn = makeFakeFetch(handler)
  const controller = createPiChatController({
    sessionName: 'alpha', windowIndex: 0, initial: available(),
    deps: { fetch: fetchFn, EventSource: ES, localStorage: local, sessionStorage: session, uuid: () => 'req-one', logger: { warn() {} } },
  })
  let state
  controller.subscribe(s => { state = s })
  controller.start()
  ES.instances[0].emit('snapshot', snapshot())
  return { controller, ES, fetchFn, local, session, get state() { return state } }
}

describe('Pi chat adversarial reconnect regressions', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('404 cannot prove a delayed POST will never arrive; keep uncertain even after a long grace', async () => {
    const t = setup(req => req.method === 'POST' ? json({ error: 'gateway' }, 502) : json({ error: 'not recorded yet' }, 404))
    t.controller.setDraft('delayed original')
    await t.controller.send()
    await vi.advanceTimersByTimeAsync(20000)
    await flush()
    expect(t.state.pending?.status).toBe('unknown')
    expect(t.state.draft).toBe('')
    expect(t.state.canSend).toBe(false)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
    t.controller.destroy()
  })

  it('accepted transformed or truncated user input clears the optimistic echo', async () => {
    const t = setup(() => json({ request_id: 'req-one', state: 'accepted' }))
    t.controller.setDraft('original before transform')
    await t.controller.send()
    expect(t.state.pending).toBe(null)
    expect(t.state.echo).toBe(null)
    t.controller.destroy()
  })

  it('unknown receipts are checked again until accepted without replaying the POST', async () => {
    let gets = 0
    const t = setup(req => req.method === 'POST' ? json({ request_id: 'req-one', state: 'unknown' }) : json({ request_id: 'req-one', state: ++gets >= 3 ? 'accepted' : 'unknown' }))
    t.controller.setDraft('once')
    await t.controller.send()
    await vi.advanceTimersByTimeAsync(20000)
    await flush()
    expect(t.state.pending).toBe(null)
    expect(gets).toBeGreaterThanOrEqual(3)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
    t.controller.destroy()
  })

  it('foreground wake replaces an apparently-live frozen stream', async () => {
    const t = setup(() => json(available(snapshot({ revision: 9, messages: [{ id: 'missed', role: 'assistant', text: 'missed while phone slept' }] }))))
    const old = t.ES.instances[0]
    expect(t.state.connected).toBe(true)
    t.controller.wake()
    await flush()
    expect(old.closed).toBe(true)
    expect(t.ES.instances).toHaveLength(2)
    expect(t.state.messages[0].text).toBe('missed while phone slept')
    old.emit('snapshot', snapshot({ revision: 99, messages: [] }))
    expect(t.state.messages).toHaveLength(1)
    t.controller.destroy()
  })

  it('a hung POST becomes uncertain and can reconcile after foreground without a reload', async () => {
    const t = setup(req => req.method === 'POST' ? deferred(req.signal).promise : json({ request_id: 'req-one', state: 'unknown' }))
    t.controller.setDraft('may be in flight')
    const send = t.controller.send()
    expect(t.state.pending.status).toBe('sending')
    await vi.advanceTimersByTimeAsync(12000)
    await flush()
    expect(t.state.pending?.status).toBe('unknown')
    expect(await send).toBe(false)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
    t.controller.destroy()
  })

  it('a destroyed controller cannot restore its old rejected draft over a remounted newer draft', async () => {
    const local = fakeStorage(), session = fakeStorage(), post = deferred()
    const first = setup(() => post.promise, local, session)
    first.controller.setDraft('old submitted text')
    const send = first.controller.send()
    first.controller.destroy()
    const second = setup(() => json({ state: 'unknown', request_id: 'req-one' }), local, session)
    second.controller.setDraft('newer draft')
    second.controller.flushDrafts()
    post.resolve(json({ state: 'rejected', request_id: 'req-one', error: 'rejected' }))
    await send
    expect(local.getItem('devx_pichat_draft_v1:pi-s1')).toBe('newer draft')
    expect(second.state.draft).toBe('newer draft')
    second.controller.destroy()
  })

  it('hung discovery is aborted and retried rather than blocking all later wake calls', async () => {
    const ES = makeFakeEventSource()
    let calls = 0
    const controller = createPiChatController({ sessionName: 'alpha', windowIndex: 0, deps: {
      fetch: (_url, options) => { calls++; return deferred(options.signal).promise },
      EventSource: ES, localStorage: fakeStorage(), sessionStorage: fakeStorage(),
    } })
    controller.start()
    await vi.advanceTimersByTimeAsync(20000)
    await flush()
    expect(calls).toBeGreaterThan(1)
    controller.destroy()
  })
})

describe('receipt transport body recovery', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())
  it('bounds a receipt body that stalls after successful response headers', async () => {
    let receiptGets = 0
    const t = setup(req => {
      if (req.method === 'POST') return json({ state: 'unknown', request_id: 'req-one' })
      receiptGets++
      return { ok: true, status: 200, json: () => deferred(req.signal).promise }
    })
    t.controller.setDraft('once despite a stalled receipt')
    await t.controller.send()
    await vi.advanceTimersByTimeAsync(20000)
    expect(receiptGets).toBeGreaterThan(1)
    expect(t.state.pending.status).toBe('unknown')
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
    t.controller.destroy()
  })
})
