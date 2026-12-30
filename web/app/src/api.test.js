import test from 'node:test'
import assert from 'node:assert/strict'
import { recordSessionActivity, waitForSessionCreate, subscribeToEvents } from './api.js'

test('activity receipt is not consumed after the frame becomes stale', async () => {
  const requests = []
  globalThis.window = { location: { reload() {} }, localStorage: { removeItem() {} } }
  globalThis.fetch = async (url) => {
    requests.push(url)
    return { ok: true, status: 200, json: async () => ({ receipt: 'one-time' }) }
  }

  const recorded = await recordSessionActivity('alpha', 'attempt-12345678', () => false)
  assert.equal(recorded, false)
  assert.deepEqual(requests, ['/api/terminal/activity-receipt'])
})

test('activity API errors retain HTTP status for lifecycle decisions', async () => {
  globalThis.fetch = async () => ({
    ok: false,
    status: 409,
    json: async () => ({ error: 'terminal frame is not active' }),
  })
  await assert.rejects(
    () => recordSessionActivity('alpha', 'attempt-12345678'),
    error => error.status === 409 && error.stage === 'receipt' && error.message === 'terminal frame is not active'
  )
})

test('activity persistence errors are distinguishable from receipt readiness', async () => {
  let request = 0
  globalThis.fetch = async () => {
    request++
    if (request === 1) return { ok: true, status: 200, json: async () => ({ receipt: 'one-time' }) }
    return { ok: false, status: 500, json: async () => ({ error: 'disk full' }) }
  }
  await assert.rejects(
    () => recordSessionActivity('alpha', 'attempt-12345678'),
    error => error.status === 500 && error.stage === 'activity' && error.message === 'disk full'
  )
})

test('current frame consumes its one-time activity receipt', async () => {
  const requests = []
  globalThis.fetch = async (url) => {
    requests.push(url)
    if (url.endsWith('activity-receipt')) {
      return { ok: true, status: 200, json: async () => ({ receipt: 'one-time' }) }
    }
    return { ok: true, status: 204, json: async () => ({}) }
  }

  const recorded = await recordSessionActivity('alpha', 'attempt-12345678', () => true)
  assert.equal(recorded, true)
  assert.deepEqual(requests, ['/api/terminal/activity-receipt', '/api/sessions/activity'])
})

test('waiting for a session to be created rides out a dropped request', async () => {
  const answers = [
    () => { throw new TypeError('Failed to fetch') },
    () => ({ ok: false, status: 502, json: async () => ({}) }),
    () => ({ ok: true, status: 202, json: async () => ({ messages: ['creating worktree'] }) }),
    () => ({ ok: true, status: 200, json: async () => ({ name: 'alpha' }) }),
  ]
  let call = 0
  globalThis.fetch = async () => answers[Math.min(call++, answers.length - 1)]()
  const progress = []
  const created = await waitForSessionCreate('alpha', lines => progress.push(...lines), { intervalMs: 1 })
  assert.deepEqual(created, { name: 'alpha' })
  assert.deepEqual(progress, ['creating worktree'])
  assert.equal(call, 4)
})

test('waiting for a session reports a create failure and a create that vanished', async () => {
  globalThis.fetch = async () => ({ ok: false, status: 500, json: async () => ({ error: "project 'alpha' not found" }) })
  await assert.rejects(() => waitForSessionCreate('alpha', null, { intervalMs: 1 }), /project 'alpha' not found/)
  // The server no longer knows the session (it restarted): stop, do not poll for minutes.
  let calls = 0
  globalThis.fetch = async () => { calls++; return { ok: false, status: 404, json: async () => ({ error: 'session not found' }) } }
  await assert.rejects(() => waitForSessionCreate('alpha', null, { intervalMs: 1 }), /no longer knows/)
  assert.ok(calls <= 6, `polled ${calls} times`)
})

test('waiting for a session asks once more when the last request before the deadline was dropped', async () => {
  // The laptop slept through the allowance and the request in flight died
  // with the connection. The create finished long ago; ask before giving up.
  let calls = 0
  globalThis.fetch = async () => {
    if (++calls === 1) throw new TypeError('Failed to fetch')
    return { ok: true, status: 200, json: async () => ({ name: 'alpha' }) }
  }
  const created = await waitForSessionCreate('alpha', null, { intervalMs: 20, timeoutMs: 1 })
  assert.equal(created.name, 'alpha')
  assert.equal(calls, 2)
})

test('waiting for a session gives up after the allowance when it is still creating', async () => {
  globalThis.fetch = async () => ({ ok: false, status: 202, json: async () => ({ messages: [] }) })
  await assert.rejects(() => waitForSessionCreate('alpha', null, { intervalMs: 5, timeoutMs: 20 }), /Timed out/)
})

test('a created session whose answer cannot be read still counts as created', async () => {
  globalThis.fetch = async () => ({ ok: true, status: 200, json: async () => { throw new Error('connection reset') } })
  const created = await waitForSessionCreate('alpha', null, { intervalMs: 1 })
  assert.equal(created.name, 'alpha')
})

test('a refusal ends the wait with its message; only a create failure is marked as one', async () => {
  let calls = 0
  globalThis.fetch = async () => { calls++; return { ok: false, status: 403, json: async () => ({ error: 'same-origin request required' }) } }
  await assert.rejects(() => waitForSessionCreate('alpha', null, { intervalMs: 1 }), err => /same-origin/.test(err.message) && !err.createFailed)
  assert.equal(calls, 1)
  globalThis.fetch = async () => ({ ok: false, status: 500, json: async () => ({ error: 'worktree add failed' }) })
  await assert.rejects(() => waitForSessionCreate('alpha', null, { intervalMs: 1 }), err => err.createFailed === true)
})

test('subscribeToEvents passes since params and tracks ready/lastEventId metadata', () => {
  const created = []
  const origES = globalThis.EventSource
  globalThis.EventSource = class {
    constructor(url, opts) {
      this.url = url
      this.opts = opts
      this.listeners = new Map()
      this.closed = false
      created.push(this)
    }
    addEventListener(type, fn) { this.listeners.set(type, fn) }
    close() { this.closed = true }
  }
  try {
    const metas = []
    const shows = []
    let opened = 0
    let errored = 0
    const unsub = subscribeToEvents(
      { show: (ev) => shows.push(ev) },
      {
        sinceId: 4,
        sinceEpoch: 'abc123',
        onOpen: () => opened++,
        onError: () => errored++,
        onMeta: (m) => metas.push(m),
      },
    )
    assert.equal(created.length, 1)
    assert.equal(created[0].url, '/api/events?since_id=4&since_epoch=abc123')
    assert.deepEqual(created[0].opts, { withCredentials: true })
    created[0].listeners.get('ready')({ data: JSON.stringify({ epoch: 'abc123', seq: 6 }) })
    created[0].listeners.get('show')({ lastEventId: '7', data: JSON.stringify({ url: '/uploads/x.png', name: 'x.png' }) })
    created[0].onerror()
    assert.equal(opened, 1)
    assert.equal(errored, 1)
    assert.deepEqual(metas, [{ epoch: 'abc123', seq: 6 }, { seq: 7 }])
    assert.deepEqual(shows, [{ url: '/uploads/x.png', name: 'x.png' }])
    unsub()
    assert.equal(created[0].closed, true)

    // SinceId=0 is included explicitly; omitted options omit query string.
    subscribeToEvents({}, { sinceId: 0 })
    assert.equal(created[1].url, '/api/events?since_id=0')
    subscribeToEvents({})
    assert.equal(created[2].url, '/api/events')

    // Closing inside onMeta (e.g. recreating on epoch change) suppresses onOpen and later callbacks.
    let reopened = false
    let closedOpens = 0
    let closedErrors = 0
    let closedShows = 0
    let unsubOld
    unsubOld = subscribeToEvents(
      { show: () => closedShows++ },
      {
        sinceId: 5,
        sinceEpoch: 'e1',
        onOpen: () => closedOpens++,
        onError: () => closedErrors++,
        onMeta: ({ epoch }) => {
          if (epoch === 'e1') return
          unsubOld()
          reopened = true
        },
      },
    )
    created[3].listeners.get('ready')({ data: JSON.stringify({ epoch: 'e2', seq: 1 }) })
    created[3].onopen()
    created[3].onerror()
    created[3].listeners.get('show')({ lastEventId: '2', data: JSON.stringify({ url: '/uploads/y.png', name: 'y.png' }) })
    assert.equal(reopened, true)
    assert.equal(created[3].closed, true)
    assert.equal(closedOpens, 0)
    assert.equal(closedErrors, 0)
    assert.equal(closedShows, 0)
  } finally {
    globalThis.EventSource = origES
  }
})
