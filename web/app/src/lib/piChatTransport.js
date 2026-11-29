// Keep Pi Chat credentials in the native host. Other browser/PWA requests use
// their existing authenticated HTTP transport.
function nativeHost() {
  return typeof window !== 'undefined' && window.__DEVX_DESKTOP ? window.go?.main?.Host : null
}

function requestTarget(path, options = {}) {
  if (typeof path !== 'string' || !path.startsWith('/api/')) return null
  const url = new URL(path, 'http://devx.invalid')
  const method = (options.method || 'GET').toUpperCase()
  let operation
  if (url.pathname === '/api/windows' && method === 'GET') operation = 'windows'
  else if (url.pathname === '/api/pi-chat' && method === 'GET') operation = 'discover'
  else if (url.pathname === '/api/pi-chat/commands') operation = method === 'POST' ? 'command' : method === 'GET' ? 'receipt' : null
  else if (url.pathname === '/api/pi-chat/capabilities' && method === 'GET') operation = 'capabilities'
  else if (url.pathname === '/api/pi-chat/image' && method === 'GET') operation = 'image'
  else if (url.pathname === '/api/pi-chat/history' && method === 'GET') operation = 'history'
  else if (url.pathname === '/api/pi-chat/events' && method === 'GET') operation = 'events'
  if (!operation) return null
  const query = url.searchParams
  const target = { operation, session: query.get('name') || '', window: Number(query.get('window') || 0) }
  if (query.has('instance')) target.instance = query.get('instance')
  if (query.has('request_id')) target.request_id = query.get('request_id')
  if (query.has('before')) target.before = query.get('before')
  if (query.has('limit')) target.limit = Number(query.get('limit'))
  if (operation === 'image') { target.session_id=query.get('session_id') || '';target.history_generation=Number(query.get('history_generation'));target.message_id=query.get('message_id') || '';target.index=Number(query.get('index')) }
  if (operation === 'command') target.payload = options.body
  return target
}

function abortError() { return new DOMException('Request aborted', 'AbortError') }

export async function piChatFetch(path, options = {}) {
  const host = nativeHost()
  const target = host?.PiChatRequest ? requestTarget(path, options) : null
  if (!target || target.operation === 'events') return globalThis.fetch(path, options)
  const signal = options.signal
  if (signal?.aborted) throw abortError()
  const result = await new Promise((resolve, reject) => {
    const abort = () => reject(abortError())
    signal?.addEventListener('abort', abort, { once: true })
    Promise.resolve().then(() => {
      if (signal?.aborted) throw abortError()
      return host.PiChatRequest(target)
    }).then(resolve, reject)
      .finally(() => signal?.removeEventListener('abort', abort))
  })
  if (signal?.aborted) throw abortError()
  return new Response(result.body, { status: result.status, headers: { 'Content-Type': 'application/json' } })
}

export class PiChatEventSource {
  constructor(path, options) {
    const host = nativeHost()
    const target = host?.PiChatSubscribe ? requestTarget(path) : null
    if (!target || target.operation !== 'events') return new globalThis.EventSource(path, options)
    this.id = `pi-chat-${globalThis.crypto.randomUUID()}`
    this.readyState = 0
    this.closed = false
    this.listeners = new Map()
    this.host = host
    this.listener = event => {
      const detail = event.detail
      if (this.closed || detail?.id !== this.id) return
      if (detail.type === 'snapshot') this.readyState = 1
      this.emit(detail.type, { data: detail.data, type: detail.type })
    }
    window.addEventListener('devx:pi-chat', this.listener)
    // Listeners are attached immediately after construction. Subscribe on the
    // next microtask so the first native snapshot cannot beat registration.
    Promise.resolve().then(() => {
      if (!this.closed) return host.PiChatSubscribe(this.id, target.session, target.window, target.instance)
    }).then(() => {
      if (this.closed) return host.PiChatUnsubscribe(this.id)
    }).catch(() => {
      if (!this.closed) this.emit('error', { type: 'error' })
    })
  }
  addEventListener(type, listener) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set())
    this.listeners.get(type).add(listener)
  }
  removeEventListener(type, listener) { this.listeners.get(type)?.delete(listener) }
  emit(type, event) {
    for (const listener of this.listeners.get(type) || []) listener(event)
    if (type === 'error') this.onerror?.(event)
  }
  close() {
    if (this.closed) return
    this.closed = true
    this.readyState = 2
    window.removeEventListener('devx:pi-chat', this.listener)
    this.listeners.clear()
    Promise.resolve().then(() => this.host.PiChatUnsubscribe(this.id)).catch(() => {})
  }
}
