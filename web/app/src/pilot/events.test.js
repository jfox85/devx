import test from 'node:test'
import assert from 'node:assert/strict'
import { createPilotEvents, pilotEventsConnected } from './events.js'

function makeTarget() {
  const listeners = new Map()
  return {
    hidden: false,
    addEventListener(name, fn) {
      const set = listeners.get(name) || new Set()
      set.add(fn)
      listeners.set(name, set)
    },
    removeEventListener(name, fn) {
      listeners.get(name)?.delete(fn)
    },
    dispatch(name, event = {}) {
      for (const fn of listeners.get(name) || []) fn(event)
    },
  }
}

test('pilot events stream dispatches updates, suspends on unload/hide, and refreshes on reconnect', () => {
  const win = makeTarget()
  const doc = makeTarget()
  const instances = []
  let dirEvents = 0
  let boatEvents = 0
  class FakeES {
    constructor(url, opts) {
      this.url = url
      this.opts = opts
      this.closed = false
      this.listeners = new Map()
      instances.push(this)
    }
    addEventListener(name, fn) { this.listeners.set(name, fn) }
    emit(name, data = '{}') { this.listeners.get(name)?.({ data }) }
    close() { this.closed = true }
  }
  const origSetTimeout = globalThis.setTimeout
  const origClearTimeout = globalThis.clearTimeout
  const timers = []
  globalThis.setTimeout = (fn, ms) => {
    const id = { fn, ms, cleared: false }
    timers.push(id)
    return id
  }
  globalThis.clearTimeout = (id) => { if (id) id.cleared = true }
  try {
    const ctrl = createPilotEvents({
      EventSourceImpl: FakeES,
      win,
      doc,
      onDirectory: () => dirEvents++,
      onBoats: () => boatEvents++,
    })
    ctrl.start()
    assert.equal(instances.length, 1)
    assert.equal(instances[0].url, '/pilot/api/events')
    assert.deepEqual(instances[0].opts, { withCredentials: true })

    instances[0].onopen?.()
    instances[0].emit('ready', '{"seq":1}')
    assert.equal(pilotEventsConnected.get(), true)
    assert.equal(dirEvents, 0)
    assert.equal(boatEvents, 0)
    instances[0].emit('directory')
    instances[0].emit('boats')
    assert.equal(dirEvents, 1)
    assert.equal(boatEvents, 1)

    // Hidden tab suspends after 10s.
    doc.hidden = true
    doc.dispatch('visibilitychange')
    const hideTimer = timers.find(t => t.ms === 10000 && !t.cleared)
    assert.ok(hideTimer)
    hideTimer.fn()
    assert.equal(instances[0].closed, true)
    assert.equal(pilotEventsConnected.get(), false)

    // Returning visible reopens and dispatches catch-up refresh once across onopen + ready.
    doc.hidden = false
    doc.dispatch('visibilitychange')
    assert.equal(instances.length, 2)
    instances[1].onopen?.()
    instances[1].emit('ready', '{"seq":2}')
    assert.equal(pilotEventsConnected.get(), true)
    assert.equal(dirEvents, 2)
    assert.equal(boatEvents, 2)

    // beforeunload closes immediately and schedules 1.5s cancelled-unload resume.
    win.dispatch('beforeunload')
    assert.equal(instances[1].closed, true)
    const unloadTimer = timers.find(t => t.ms === 1500 && !t.cleared)
    assert.ok(unloadTimer)
    unloadTimer.fn()
    assert.equal(instances.length, 3)

    // devx-signout tears down stream cleanly.
    win.dispatch('devx-signout')
    assert.equal(instances[2].closed, true)
    assert.equal(pilotEventsConnected.get(), false)
  } finally {
    globalThis.setTimeout = origSetTimeout
    globalThis.clearTimeout = origClearTimeout
  }
})
