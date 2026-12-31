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

function guardedStorage(storage, logger, retryQuota = false) {
  let ok = !!storage
  let warned = false
  function run(fn, fallback) {
    if (!ok) return fallback
    try {
      return fn()
    } catch (err) {
      // An attachment draft can shrink when the user removes an image.
      if (!retryQuota || err?.name !== 'QuotaExceededError') ok = false
      if (!warned) {
        warned = true
        try { logger?.warn?.('pi chat: storage unavailable, using memory only', err) } catch { /* never throw */ }
      }
      return fallback
    }
  }
  return {
    ok: () => ok,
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
      // Read again unless this store has unsaved changes: another chat may
      // have added to the draft. Memory serves when storage does not work.
      if (!dirty.has(id)) {
        const saved = store.get(keyFor(id))
        if (store.ok()) memory.set(id, saved || '')
      }
      return memory.get(id) || ''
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
    && ['send','stop','command','answer','set_model','set_thinking','queue_update','queue_remove','queue_resume'].includes(c.action)
}

export function createPendingStore({ storage = globalThis.sessionStorage, logger = console } = {}) {
  const store = guardedStorage(storage, logger)
  const memory = new Map() // fallback when storage is unavailable
  const keyFor = (name, win) => `${PENDING_PREFIX}${encodeURIComponent(name)}:${encodeURIComponent(String(win))}`

  return {
    save(name, win, record) {
      const key = keyFor(name, win)
      // Reconciliation needs identity, not another base64/file body copy.
      // Prepared files remain once in their Pi draft until acceptance.
      const command={...record.command}
      delete command.images;delete command.attachments
      const metadata={...record,command}
      const ids=record.attachment_ids || record.attachments?.map(file=>file.id)
      delete metadata.attachments
      if(ids?.length)metadata.attachment_ids=ids
      memory.set(key, metadata)
      return store.set(key, JSON.stringify(metadata))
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
        ...(parsed.origin&&['instance','session_id','pane_id','window_id'].every(key=>typeof parsed.origin[key]==='string') ? {origin:{instance:parsed.origin.instance,session_id:parsed.origin.session_id,pane_id:parsed.origin.pane_id,window_id:parsed.origin.window_id}} : {}),
        draft: typeof parsed.draft === 'string' ? parsed.draft : (parsed.command.text || ''),
        ...(Array.isArray(parsed.attachment_ids) ? {attachment_ids:parsed.attachment_ids} : {}),
        ...(Array.isArray(parsed.attachments) ? {attachments:parsed.attachments} : {}),
        createdAt: typeof parsed.createdAt === 'number' && Number.isFinite(parsed.createdAt) ? parsed.createdAt : 0,
      }
    },
    clear(name, win) {
      const key = keyFor(name, win)
      memory.delete(key)
      return store.remove(key)
    },
  }
}

// Prepared attachments belong to a Pi draft, never a second upload queue.
// Storage failure falls back to the same in-memory behavior as text drafts.
export function createAttachmentStore({storage=globalThis.sessionStorage,logger=console}={}) {
 const store=guardedStorage(storage,logger,true),memory=new Map()
 const key=id=>'devx_pichat_attachments_v1:'+encodeURIComponent(id)
 return {
  get(id){if(!id)return [];if(memory.has(id))return memory.get(id);let value=[];try{value=JSON.parse(store.get(key(id))||'[]')}catch{};if(!Array.isArray(value))value=[];memory.set(id,value);return value},
  set(id,value){if(!id)return false;memory.set(id,value);return value.length?store.set(key(id),JSON.stringify(value)):store.remove(key(id))},
 }
}
