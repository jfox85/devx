// Pi chat client state machine (framework-free; ChatView renders it).
//
// Responsibilities:
//  - Discovery (GET /api/pi-chat) and exactly one EventSource at a time on
//    /api/pi-chat/events, pinned to the discovered instance. Any stream error
//    or `offline` event closes the stream and *rediscovers* (with backoff)
//    rather than letting EventSource auto-reconnect to a possibly stale
//    binding. Every async callback is tagged with the stream/discovery it
//    belongs to and ignored once superseded or destroyed.
//  - Snapshots are complete and authoritative: each accepted snapshot
//    replaces the message list wholesale, so reconnects never duplicate.
//    Same-instance snapshots with an older revision are ignored.
//  - Commands only while the stream is live. Send is persisted (sessionStorage)
//    before POST; a network/5xx outcome is "unknown" and is *never* re-POSTed.
//    It is reconciled only via GET receipt. Even a 404 stays uncertain: an
//    earlier POST may still be in flight. Only an explicit receipt or a human
//    checking Terminal can resolve it.
//  - Stop pins the snapshot's run_id so a delayed stop can't abort a later run.
//  - Drafts are keyed by Pi session id and never clobbered by a late result.
//
// State is exposed through a Svelte-store-compatible subscribe().

import { createDraftStore, createPendingStore } from './chatStorage.js'

export const MAX_TEXT_BYTES = 64 * 1024
export const RECEIPT_GRACE_MS = 5000 // retained for consumers; never proves non-delivery
const DISCOVERY_TIMEOUT_MS = 5000
const COMMAND_TIMEOUT_MS = 8000
const RECEIPT_TIMEOUT_MS = 5000
const BACKOFF_MS = [1000, 2000, 5000, 10000, 15000]
const encoder = new TextEncoder()

function defaultUnauthorized() {
  try { localStorage.removeItem('devx_authed') } catch { /* ignore */ }
  try { window.location.reload() } catch { /* ignore */ }
}

function browserStorage(name) {
  try { return globalThis[name] ?? null } catch { return null }
}

function defaultUuid() {
  return globalThis.crypto.randomUUID()
}

function sameBinding(a, b) {
  return !!a && !!b && a.instance === b.instance && a.session_id === b.session_id
}

function isSnapshot(s) {
  return !!s && typeof s === 'object' && typeof s.instance === 'string' && Array.isArray(s.messages)
}

export function createPiChatController({ sessionName, windowIndex, initial = null, onBindingChange = null, deps = {} } = {}) {
  const fetchFn = deps.fetch || ((...args) => globalThis.fetch(...args))
  const EventSourceImpl = deps.EventSource || globalThis.EventSource
  const uuid = deps.uuid || defaultUuid
  const now = deps.now || (() => Date.now())
  const onUnauthorized = deps.onUnauthorized || defaultUnauthorized
  const logger = deps.logger || console
  const drafts = createDraftStore({ storage: deps.localStorage ?? browserStorage('localStorage'), logger })
  const pendingStore = createPendingStore({ storage: deps.sessionStorage ?? browserStorage('sessionStorage'), logger })

  const win = String(windowIndex ?? '')
  const baseQuery = () => new URLSearchParams({ name: sessionName, window: win })

  // ---- mutable internals -------------------------------------------------
  let destroyed = false
  let started = false
  let es = null
  let discovery = null // AbortController for the in-flight discovery
  let receiptAbort = null
  let reconnectTimer = null
  let receiptTimer = null
  let attempt = 0
  let checking = null
  let receiptAttempt = 0
  const commandsInFlight = new Set()
  let stopRequestedFor = null
  let echoBaseline = null // user message ids present when the echoed send was issued

  const listeners = new Set()
  let state = {
    phase: 'connecting', // connecting | live | reconnecting | offline | unavailable | error
    connected: false,
    binding: null,
    snapshot: null,
    messages: [],
    draft: '',
    error: '',
    failedText: null,
    pending: null, // { status: 'sending'|'unknown', command, draft, createdAt, instanceChanged }
    stopping: false,
    echo: null, // { text, request_id }
    tooLong: false,
    canSend: false,
    canStop: false,
  }

  function derive(s) {
    const snap = s.snapshot
    const tooLong = encoder.encode(s.draft).length > MAX_TEXT_BYTES
    const live = s.connected && s.phase === 'live' && !!s.binding && !!snap
    const pending = s.pending
      ? { ...s.pending, instanceChanged: !!s.binding && s.pending.command.instance !== s.binding.instance }
      : null
    return {
      ...s,
      pending,
      tooLong,
      canSend: live && snap.state === 'idle' && !snap.waiting && !!s.draft.trim() && !tooLong && !s.pending,
      canStop: live && snap.state !== 'idle' && typeof snap.run_id === 'string' && snap.run_id !== ''
        && !s.stopping && stopRequestedFor !== snap.run_id,
    }
  }

  function set(patch) {
    if (destroyed) return
    state = derive({ ...state, ...patch })
    for (const fn of listeners) fn(state)
  }

  // ---- drafts --------------------------------------------------------------
  function switchDraftSession(nextSessionId) {
    drafts.flush()
    return drafts.get(nextSessionId)
  }

  function adoptBinding(binding) {
    const prev = state.binding
    if (sameBinding(prev, binding)) {
      if (prev.pane_id !== binding.pane_id || prev.window_id !== binding.window_id) set({ binding: { ...binding } })
      return
    }
    const patch = { binding: { ...binding } }
    if (!prev || prev.session_id !== binding.session_id) {
      patch.draft = switchDraftSession(binding.session_id)
      patch.failedText = null
    }
    if (!prev || prev.instance !== binding.instance) {
      patch.snapshot = null
      stopRequestedFor = null
      patch.echo = null
    }
    set(patch)
    if (prev && onBindingChange) onBindingChange({ ...binding })
  }

  // ---- snapshots -----------------------------------------------------------
  function acceptSnapshot(snap) {
    const current = state.snapshot
    if (current && current.instance === snap.instance && snap.revision < current.revision) return false
    let echo = state.echo
    if (echo && echoBaseline) {
      // Any new user message clears the echo (Pi may normalize the text).
      const landed = snap.messages.some(m => m && m.role === 'user' && !echoBaseline.has(m.id))
      if (landed) { echo = null; echoBaseline = null }
    }
    if (stopRequestedFor && snap.run_id !== stopRequestedFor) stopRequestedFor = null
    set({ snapshot: snap, messages: snap.messages, echo })
    return true
  }

  // ---- stream --------------------------------------------------------------
  function closeStream() {
    if (es) {
      try { es.close() } catch { /* ignore */ }
      es = null
    }
  }

  function openStream() {
    closeStream()
    if (destroyed || !state.binding || !EventSourceImpl) return
    const q = baseQuery()
    q.set('instance', state.binding.instance)
    const stream = new EventSourceImpl(`/api/pi-chat/events?${q}`, { withCredentials: true })
    es = stream
    const isCurrent = () => !destroyed && es === stream

    stream.addEventListener('snapshot', event => {
      if (!isCurrent()) return
      let snap
      try { snap = JSON.parse(event.data) } catch { return }
      if (!isSnapshot(snap) || snap.instance !== state.binding?.instance) return
      if (typeof snap.session_id === 'string' && snap.session_id && snap.session_id !== state.binding.session_id) {
        adoptBinding({ ...state.binding, session_id: snap.session_id })
      }
      // A valid snapshot for our instance proves the stream is live even if
      // its revision is older than what discovery already showed us.
      acceptSnapshot(snap)
      attempt = 0
      set({ connected: true, phase: 'live', error: state.phase === 'live' ? state.error : '' })
      if (state.pending?.status === 'unknown') checkPending()
    })

    stream.addEventListener('offline', event => {
      if (!isCurrent()) return
      let message = 'Pi is offline'
      try {
        const data = JSON.parse(event.data)
        if (data && typeof data.error === 'string' && data.error) message = data.error
      } catch { /* keep default */ }
      closeStream()
      set({ connected: false, phase: 'offline', error: message })
      scheduleReconnect()
    })

    stream.onerror = () => {
      if (!isCurrent()) return
      closeStream()
      set({ connected: false, phase: state.phase === 'offline' ? 'offline' : 'reconnecting' })
      scheduleReconnect()
    }
  }

  function scheduleReconnect() {
    if (destroyed || reconnectTimer !== null || discovery) return
    const delay = BACKOFF_MS[Math.min(attempt, BACKOFF_MS.length - 1)]
    attempt++
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      discover()
    }, delay)
  }

  function applyDiscovery(data) {
    if (!data || data.available !== true || !data.binding || !isSnapshot(data.snapshot)) {
      closeStream()
      const hadBinding = !!state.binding
      set({ connected: false, phase: 'unavailable', binding: null })
      if (hadBinding && onBindingChange) onBindingChange(null)
      scheduleReconnect()
      return
    }
    adoptBinding(data.binding)
    acceptSnapshot(data.snapshot)
    if (state.phase !== 'offline') set({ phase: state.connected ? state.phase : (state.phase === 'connecting' ? 'connecting' : 'reconnecting') })
    openStream()
  }

  async function discover() {
    if (destroyed || discovery) return
    if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
    const controller = new AbortController()
    discovery = controller
    const deadline = setTimeout(() => controller.abort(), DISCOVERY_TIMEOUT_MS)
    let data = null
    let failure = ''
    try {
      const res = await fetchFn(`/api/pi-chat?${baseQuery()}`, { credentials: 'same-origin', signal: controller.signal })
      if (res.status === 401) { onUnauthorized(); failure = 'Signed out' }
      else if (!res.ok) failure = `Chat discovery failed (${res.status})`
      else data = await res.json()
    } catch (err) {
      failure = err?.name === 'AbortError' ? 'aborted' : 'Cannot reach DevX'
    }
    clearTimeout(deadline)
    if (discovery !== controller) return
    discovery = null
    if (destroyed) return
    if (failure === 'aborted') failure = 'Chat connection timed out'
    if (failure) {
      set({ connected: false, phase: 'error', error: failure })
      scheduleReconnect()
      return
    }
    applyDiscovery(data)
  }

  // ---- commands ------------------------------------------------------------
  async function postCommand(command) {
    const controller = new AbortController()
    commandsInFlight.add(controller)
    const deadline = setTimeout(() => controller.abort(), COMMAND_TIMEOUT_MS)
    try {
      const res = await fetchFn(`/api/pi-chat/commands?${baseQuery()}`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(command),
        signal: controller.signal,
      })
      let body = null
      try { body = await res.json() } catch { body = null }
      if (res.status === 401) onUnauthorized()
      if (body && (body.state === 'accepted' || body.state === 'rejected') && (!body.request_id || body.request_id === command.request_id)) {
        return { state: body.state, error: body.error || '' }
      }
      // A 4xx without a receipt means the API refused the command before
      // forwarding it (validation, binding mismatch, auth, size). Anything else
      // (5xx, gateway, malformed) is ambiguous.
      if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) {
        return { state: 'rejected', error: body?.error || `Rejected (${res.status})` }
      }
      return { state: 'unknown', error: body?.error || '' }
    } finally {
      clearTimeout(deadline)
      commandsInFlight.delete(controller)
    }
  }

  function restoreText(sessionId, text) {
    if (!text) return
    if (!destroyed && state.binding?.session_id === sessionId) {
      if (!state.draft) {
        drafts.set(sessionId, text)
        set({ draft: text, failedText: null })
      } else {
        set({ failedText: text })
      }
      return
    }
    // Different (or no longer mounted) session: only fill an empty draft.
    if (!drafts.get(sessionId)) { drafts.set(sessionId, text); drafts.flush() }
  }

  function storedPendingMatches(requestId) {
    return pendingStore.load(sessionName, windowIndex)?.command.request_id === requestId
  }

  function settle(record, outcome) {
    // A remounted controller now owns this window's draft and pending record.
    // Leave reconciliation to that owner; stale callbacks must not write.
    if (destroyed) return
    const id = record.command.request_id
    const isCurrent = state.pending?.command.request_id === id
    if (outcome.state === 'accepted') {
      receiptAttempt = 0
      if (storedPendingMatches(id)) pendingStore.clear(sessionName, windowIndex)
      if (isCurrent) set({ pending: null, error: '', echo: null })
      return
    }
    if (outcome.state === 'rejected') {
      receiptAttempt = 0
      if (storedPendingMatches(id)) pendingStore.clear(sessionName, windowIndex)
      if (isCurrent) set({ pending: null, echo: null, error: outcome.error || 'Pi did not accept the message' })
      restoreText(record.command.session_id, record.draft)
      return
    }
    if (isCurrent) set({ pending: { ...state.pending, status: 'unknown' } })
    receiptAttempt = 0
    scheduleReceiptCheck(record)
  }

  function scheduleReceiptCheck(record) {
    if (destroyed) return
    if (receiptTimer !== null) clearTimeout(receiptTimer)
    const wait = Math.min(250 * (2 ** Math.min(receiptAttempt++, 6)), 10000)
    receiptTimer = setTimeout(() => { receiptTimer = null; checkPending() }, wait)
  }

  async function send() {
    if (destroyed || !state.canSend) return false
    const text = state.draft
    const binding = state.binding
    const command = { instance: binding.instance, session_id: binding.session_id, request_id: uuid(), action: 'send', text }
    const record = { command, draft: text, createdAt: now() }
    // Persist before the request leaves the page: if the tab dies mid-POST,
    // the reload reconciles this request_id instead of offering a resend.
    pendingStore.save(sessionName, windowIndex, record)
    echoBaseline = new Set(state.messages.filter(m => m?.role === 'user').map(m => m.id))
    drafts.clear(binding.session_id)
    set({ draft: '', error: '', failedText: null, pending: { ...record, status: 'sending' }, echo: { text, request_id: command.request_id } })

    let outcome
    try {
      outcome = await postCommand(command)
    } catch {
      outcome = { state: 'unknown', error: '' }
    }
    settle(record, outcome)
    return outcome.state === 'accepted'
  }

  async function stop() {
    if (destroyed || !state.canStop) return false
    const binding = state.binding
    const runId = state.snapshot.run_id
    const command = { instance: binding.instance, session_id: binding.session_id, request_id: uuid(), action: 'stop', run_id: runId }
    set({ stopping: true, error: '' })
    let outcome
    try {
      outcome = await postCommand(command)
    } catch {
      outcome = { state: 'unknown', error: '' }
    }
    if (destroyed) return outcome.state === 'accepted'
    if (outcome.state === 'accepted') {
      stopRequestedFor = runId
      set({ stopping: false })
      return true
    }
    // Stop is run-bound, so an ambiguous stop is safe to retry by hand.
    set({ stopping: false, error: outcome.state === 'rejected' ? (outcome.error || 'Stop was rejected') : 'Stop may not have reached Pi — try again' })
    return false
  }

  async function runReceiptCheck() {
    const record = state.pending
    if (!record || record.status !== 'unknown' || !state.connected || !state.binding) return
    if (record.command.instance !== state.binding.instance) return // can't be checked; user must dismiss
    const q = baseQuery()
    q.set('instance', record.command.instance)
    q.set('request_id', record.command.request_id)
    const controller = new AbortController()
    receiptAbort = controller
    const deadline = setTimeout(() => controller.abort(), RECEIPT_TIMEOUT_MS)
    let res
    let body = null
    try {
      res = await fetchFn(`/api/pi-chat/commands?${q}`, { credentials: 'same-origin', signal: controller.signal })
      if (res.ok) body = await res.json()
    } catch {
      return // network: stay unknown
    } finally {
      clearTimeout(deadline)
      if (receiptAbort === controller) receiptAbort = null
    }
    if (destroyed || state.pending?.command.request_id !== record.command.request_id) return
    if (res.status === 401) { onUnauthorized(); return }
    // Absence is not a delivery fence. A delayed original POST can arrive
    // after this GET, so never restore/unlock the draft based on a 404.
    if (res.status === 404) return
    if (!res.ok) return
    if (body?.state === 'accepted' || body?.state === 'rejected') settle(record, { state: body.state, error: body.error || '' })
  }

  function checkPending() {
    if (destroyed) return Promise.resolve()
    if (!checking) checking = runReceiptCheck().finally(() => {
      checking = null
      const record = state.pending
      if (!destroyed && record?.status === 'unknown' && state.connected && record.command.instance === state.binding?.instance) scheduleReceiptCheck(record)
    })
    return checking
  }

  function dismissPending() {
    const record = state.pending
    if (!record || record.status !== 'unknown') return
    if (storedPendingMatches(record.command.request_id)) pendingStore.clear(sessionName, windowIndex)
    if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
    set({ pending: null, echo: null })
    restoreText(record.command.session_id, record.draft)
  }

  // ---- public API ----------------------------------------------------------
  return {
    subscribe(fn) {
      listeners.add(fn)
      fn(state)
      return () => listeners.delete(fn)
    },

    start() {
      if (started || destroyed) return
      started = true
      const stored = pendingStore.load(sessionName, windowIndex)
      if (stored) set({ pending: { ...stored, status: 'unknown' } })
      if (initial && typeof initial === 'object' && 'available' in initial) applyDiscovery(initial)
      else discover()
    },

    setDraft(text) {
      const value = typeof text === 'string' ? text : ''
      if (state.binding) drafts.set(state.binding.session_id, value)
      set({ draft: value })
    },

    send,
    stop,
    checkPending,
    dismissPending,

    restoreFailed() {
      const failed = state.failedText
      if (!failed) return
      const draft = state.draft ? `${state.draft}\n${failed}` : failed
      if (state.binding) drafts.set(state.binding.session_id, draft)
      set({ draft, failedText: null })
    },

    dismissError() { set({ error: '', failedText: null }) },

    offline() {
      if (destroyed || !started) return
      // Existing SSE connections can appear live after the browser goes
      // offline. Fence their callbacks immediately; keep history and drafts.
      closeStream()
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) receiptAbort.abort()
      if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
      if (state.pending?.status === 'sending') set({ pending: { ...state.pending, status: 'unknown' } })
      set({ connected: false, phase: 'offline' })
      drafts.flush()
    },

    // Called on visibility/online: reconnect promptly if we're not live.
    wake() {
      if (destroyed || !started) return
      // A suspended mobile browser can retain a live-looking but dead socket.
      // Replace it even without onerror and fetch an authoritative snapshot.
      closeStream()
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) receiptAbort.abort()
      if (state.pending?.status === 'sending') set({ pending: { ...state.pending, status: 'unknown' } })
      set({ connected: false, phase: 'reconnecting' })
      attempt = 0
      discover()
    },

    flushDrafts() { drafts.flush() },

    destroy() {
      if (destroyed) return
      drafts.flush()
      destroyed = true
      for (const controller of commandsInFlight) controller.abort()
      commandsInFlight.clear()
      closeStream()
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) { receiptAbort.abort(); receiptAbort = null }
      if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
      listeners.clear()
    },
  }
}
