// Shared test doubles for the Pi chat client tests (not imported by app code).

export function fakeStorage() {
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

export function makeFakeEventSource() {
  const instances = []
  class FakeEventSource {
    constructor(url, opts) {
      this.url = url
      this.opts = opts
      this.closed = false
      this.listeners = {}
      this.onerror = null
      this.onopen = null
      instances.push(this)
    }
    addEventListener(type, fn) {
      ;(this.listeners[type] ||= []).push(fn)
    }
    removeEventListener(type, fn) {
      this.listeners[type] = (this.listeners[type] || []).filter(f => f !== fn)
    }
    close() { this.closed = true }
    // Test helpers. Deliberately still deliver after close() so tests can
    // prove the client ignores late events from a stale stream.
    emit(type, data) {
      const event = { data: typeof data === 'string' ? data : JSON.stringify(data) }
      for (const fn of this.listeners[type] || []) fn(event)
    }
    fail() {
      if (this.onerror) this.onerror({ type: 'error' })
      for (const fn of this.listeners.error || []) fn({ type: 'error' })
    }
  }
  FakeEventSource.instances = instances
  FakeEventSource.open = () => instances.filter(es => !es.closed)
  return FakeEventSource
}

export function json(body, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

// Router-style fake fetch. `handler(req)` receives {method, url, path, query,
// body, signal} and returns a Response, a Promise, or throws. Every call is
// recorded in `calls`.
export function makeFakeFetch(handler) {
  const calls = []
  const fetchFn = async (input, init = {}) => {
    const url = new URL(String(input), 'http://localhost')
    const req = {
      method: (init.method || 'GET').toUpperCase(),
      url: String(input),
      path: url.pathname,
      query: Object.fromEntries(url.searchParams),
      body: init.body ? JSON.parse(init.body) : undefined,
      signal: init.signal,
      init,
    }
    calls.push(req)
    return handler(req)
  }
  fetchFn.calls = calls
  return fetchFn
}

// A promise whose resolution the test controls; rejects with AbortError when
// the given signal aborts (mirrors real fetch).
export function deferred(signal) {
  let resolve, reject
  const promise = new Promise((res, rej) => { resolve = res; reject = rej })
  if (signal) {
    signal.addEventListener('abort', () => {
      const err = new Error('aborted')
      err.name = 'AbortError'
      reject(err)
    })
  }
  return { promise, resolve, reject }
}

export const BINDING = { instance: 'inst-1', session_id: 'pi-s1', pane_id: '%3', window_id: '@1' }

export function snapshot(overrides = {}) {
  return {
    instance: 'inst-1',
    session_id: 'pi-s1',
    revision: 1,
    state: 'idle',
    model: 'claude-opus-5-5',
    messages: [],
    ...overrides,
  }
}
