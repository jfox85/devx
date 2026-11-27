// Browser storage for Pi chat.
//
//  - Drafts live in localStorage, one key per *Pi session id*, so a draft
//    follows the Pi conversation rather than the tmux pane it happens to be
//    in. Writes are debounced; flush() forces them (pagehide / unmount).
//  - Unresolved commands live in sessionStorage, one key per DevX session +
//    window. A record holds the exact command that was POSTed (including its
//    request_id) so the page can reconcile it via GET receipt after a reload
//    instead of ever re-POSTing it.
//
// Every storage access is guarded; the first failure degrades that store to
// memory-only without throwing.

const DRAFT_PREFIX = 'devx_pichat_draft_v1:'
const PENDING_PREFIX = 'devx_pichat_pending_v1:'

function guardedStorage(storage, logger) {
  let ok = !!storage
  let warned = false
  function run(fn, fallback) {
    if (!ok) return fallback
    try {
      return fn()
    } catch (err) {
      ok = false
      if (!warned) {
        warned = true
        try { logger?.warn?.('pi chat: storage unavailable, using memory only', err) } catch { /* never throw */ }
      }
      return fallback
    }
  }
  return {
    get: key => run(() => storage.getItem(key), null),
    set: (key, value) => run(() => { storage.setItem(key, value); return true }, false),
    remove: key => run(() => { storage.removeItem(key); return true }, false),
  }
}

export function createDraftStore({ storage = globalThis.localStorage, debounceMs = 400, logger = console } = {}) {
  const store = guardedStorage(storage, logger)
  const memory = new Map()
  const dirty = new Set()
  let timer = null

  const keyFor = id => DRAFT_PREFIX + encodeURIComponent(id)

  function writeOne(id) {
    const text = memory.get(id) || ''
    if (text) store.set(keyFor(id), text)
    else store.remove(keyFor(id))
  }

  function flush() {
    if (timer !== null) { clearTimeout(timer); timer = null }
    for (const id of dirty) writeOne(id)
    dirty.clear()
  }

  return {
    get(id) {
      if (!id) return ''
      if (!memory.has(id)) memory.set(id, store.get(keyFor(id)) || '')
      return memory.get(id)
    },
    set(id, text) {
      if (!id) return
      memory.set(id, typeof text === 'string' ? text : '')
      dirty.add(id)
      if (timer !== null) clearTimeout(timer)
      timer = setTimeout(() => { timer = null; flush() }, debounceMs)
    },
    clear(id) {
      if (!id) return
      memory.set(id, '')
      dirty.delete(id)
      store.remove(keyFor(id))
    },
    flush,
  }
}

function validCommand(c) {
  return !!c && typeof c === 'object'
    && typeof c.request_id === 'string' && c.request_id !== ''
    && typeof c.instance === 'string' && c.instance !== ''
    && typeof c.session_id === 'string'
    && (c.action === 'send' || c.action === 'stop')
}

export function createPendingStore({ storage = globalThis.sessionStorage, logger = console } = {}) {
  const store = guardedStorage(storage, logger)
  const memory = new Map() // fallback when storage is unavailable
  const keyFor = (name, win) => `${PENDING_PREFIX}${encodeURIComponent(name)}:${encodeURIComponent(String(win))}`

  return {
    save(name, win, record) {
      const key = keyFor(name, win)
      memory.set(key, record)
      return store.set(key, JSON.stringify(record))
    },
    load(name, win) {
      const key = keyFor(name, win)
      const raw = store.get(key)
      let parsed = null
      if (raw) {
        try { parsed = JSON.parse(raw) } catch { parsed = null }
      } else if (memory.has(key)) {
        parsed = memory.get(key)
      }
      if (!parsed || !validCommand(parsed.command)) return null
      return {
        command: parsed.command,
        draft: typeof parsed.draft === 'string' ? parsed.draft : (parsed.command.text || ''),
        createdAt: typeof parsed.createdAt === 'number' && Number.isFinite(parsed.createdAt) ? parsed.createdAt : 0,
      }
    },
    clear(name, win) {
      const key = keyFor(name, win)
      memory.delete(key)
      store.remove(key)
    },
  }
}
