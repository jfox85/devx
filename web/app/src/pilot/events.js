function createStore(initial) {
  let value = initial
  const listeners = new Set()
  return {
    get() { return value },
    subscribe(fn) {
      listeners.add(fn)
      fn(value)
      return () => listeners.delete(fn)
    },
    set(next) {
      if (value === next) return
      value = next
      for (const fn of listeners) fn(value)
    },
  }
}

export const pilotEventsConnected = createStore(false)

export function createPilotEvents({
  EventSourceImpl = globalThis.EventSource,
  win = typeof window !== 'undefined' ? window : null,
  doc = typeof document !== 'undefined' ? document : null,
  onDirectory = () => win?.dispatchEvent(new Event('devx:pilot-directory')),
  onBoats = () => win?.dispatchEvent(new Event('devx:pilot-boats')),
} = {}) {
  let running = false
  let es = null
  let hiddenTimer = null
  let unloadTimer = null
  let reconnectNeeded = false
  let bootstrapSeq = null

  function closeStream() {
    if (es) {
      try { es.close() } catch { /* ignore */ }
      es = null
    }
    pilotEventsConnected.set(false)
  }

  function openStream() {
    clearTimeout(unloadTimer)
    unloadTimer = null
    if (!running || es || !EventSourceImpl) return
    const stream = new EventSourceImpl('/pilot/api/events', { withCredentials: true })
    es = stream
    let reconciled = false
    stream.onopen = () => {
      if (es !== stream) return
      pilotEventsConnected.set(true)
      if (reconnectNeeded && !reconciled) {
        reconciled = true
        reconnectNeeded = false
        bootstrapSeq = null
        onDirectory()
        onBoats()
      }
    }
    stream.addEventListener('ready', (ev) => {
      if (es !== stream) return
      pilotEventsConnected.set(true)
      let seq = null
      try {
        const parsed = JSON.parse(ev?.data || '{}')
        if (Number.isInteger(parsed?.seq)) seq = parsed.seq
      } catch { /* treat malformed seq as stale */ }
      if (!reconciled) {
        reconciled = true
        const stale = reconnectNeeded || bootstrapSeq === null || seq === null || seq !== bootstrapSeq
        reconnectNeeded = false
        bootstrapSeq = null
        if (stale) {
          onDirectory()
          onBoats()
        }
      }
    })
    stream.addEventListener('directory', () => {
      if (es === stream) onDirectory()
    })
    stream.addEventListener('boats', () => {
      if (es === stream) onBoats()
    })
    stream.onerror = () => {
      if (es !== stream) return
      reconciled = false
      pilotEventsConnected.set(false)
      reconnectNeeded = true
    }
  }

  function suspend() {
    if (!running) return
    if (es) reconnectNeeded = true
    closeStream()
  }

  function wake() {
    if (!running || doc?.hidden) return
    openStream()
  }

  const handleVisibility = () => {
    clearTimeout(hiddenTimer)
    hiddenTimer = null
    if (doc?.hidden) {
      hiddenTimer = setTimeout(() => {
        hiddenTimer = null
        if (doc?.hidden) suspend()
      }, 10000)
      return
    }
    wake()
  }

  const handlePageHide = () => {
    clearTimeout(hiddenTimer); hiddenTimer = null
    clearTimeout(unloadTimer); unloadTimer = null
    suspend()
  }

  const handleBeforeUnload = () => {
    clearTimeout(hiddenTimer); hiddenTimer = null
    suspend()
    clearTimeout(unloadTimer)
    unloadTimer = setTimeout(() => {
      unloadTimer = null
      if (running && !doc?.hidden) openStream()
    }, 1500)
  }

  const handlePageShow = (event) => {
    if (event?.persisted && running && !doc?.hidden) openStream()
  }

  const handleSignout = () => stop()

  function start(initialSeq = null) {
    if (running) return
    running = true
    reconnectNeeded = false
    bootstrapSeq = Number.isInteger(initialSeq) ? initialSeq : null
    doc?.addEventListener('visibilitychange', handleVisibility)
    win?.addEventListener('pagehide', handlePageHide)
    win?.addEventListener('beforeunload', handleBeforeUnload)
    win?.addEventListener('pageshow', handlePageShow)
    win?.addEventListener('devx-signout', handleSignout)
    if (doc?.hidden) {
      hiddenTimer = setTimeout(() => {
        hiddenTimer = null
        if (doc?.hidden) suspend()
      }, 10000)
    } else {
      openStream()
    }
  }

  function stop() {
    if (!running) return
    running = false
    bootstrapSeq = null
    clearTimeout(hiddenTimer); hiddenTimer = null
    clearTimeout(unloadTimer); unloadTimer = null
    closeStream()
    doc?.removeEventListener('visibilitychange', handleVisibility)
    win?.removeEventListener('pagehide', handlePageHide)
    win?.removeEventListener('beforeunload', handleBeforeUnload)
    win?.removeEventListener('pageshow', handlePageShow)
    win?.removeEventListener('devx-signout', handleSignout)
  }

  return { start, stop, suspend, wake }
}

export const pilotEvents = createPilotEvents()
