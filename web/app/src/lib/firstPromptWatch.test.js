import test from 'node:test'
import assert from 'node:assert/strict'
import { followFirstPrompt } from './firstPromptWatch.js'

// A fake clock: sleep moves time on instead of waiting.
function clock(start = 0) {
  let t = start
  return { now: () => t, sleep: async ms => { t += ms } }
}

function statuses(...states) {
  const calls = []
  let i = 0
  return {
    calls,
    get: async () => {
      const state = states[Math.min(i++, states.length - 1)]
      calls.push(state)
      if (state instanceof Error) throw state
      return typeof state === 'string' ? { state, message: `${state} message` } : state
    },
  }
}

test('a prompt that was sent or skipped is not handed back', async () => {
  for (const final of ['sent', 'skipped']) {
    const c = clock()
    const s = statuses('starting', 'starting', final)
    const handed = []
    const result = await followFirstPrompt({ getStatus: s.get, ...c, deadline: 60_000, onHandBack: (...a) => handed.push(a) })
    assert.equal(result.state, final)
    assert.deepEqual(handed, [])
  }
})

test('a prompt DevX gave up on is handed back, marked when DevX does not know what happened', async () => {
  const c = clock()
  const handed = []
  await followFirstPrompt({ getStatus: statuses('starting', 'manual').get, ...c, deadline: 60_000, onHandBack: (status, known) => handed.push([status.state, known]) })
  assert.deepEqual(handed, [['manual', true]])
  handed.length = 0
  await followFirstPrompt({ getStatus: statuses('starting', 'unknown').get, ...c, deadline: 60_000, onHandBack: (status, known) => handed.push([status.state, known]) })
  assert.deepEqual(handed, [['unknown', false]])
})

test('a dropped status request is treated as still starting', async () => {
  const c = clock()
  const s = statuses(new Error('offline'), 'sent')
  const result = await followFirstPrompt({ getStatus: s.get, ...c, deadline: 60_000, onHandBack: () => assert.fail('handed back') })
  assert.equal(result.state, 'sent')
})

test('after handing back an unconfirmed prompt it keeps asking, and says so if the prompt arrived after all', async () => {
  const c = clock()
  // Still starting when the page stops waiting; the server sends it later.
  const s = statuses(...Array(10).fill('starting'), 'sent')
  const handed = []
  const late = []
  await followFirstPrompt({
    getStatus: s.get, ...c, deadline: 6_000, lateFor: 600_000,
    onHandBack: (status, known) => handed.push(known), onLateSent: () => late.push(c.now()),
  })
  assert.deepEqual(handed, [false])
  assert.equal(late.length, 1)
})

test('it stops asking once the late window is over, or the server forgets', async () => {
  const c = clock()
  const late = []
  const s = statuses('starting')
  await followFirstPrompt({ getStatus: s.get, ...c, deadline: 3_000, lateFor: 30_000, onHandBack: () => {}, onLateSent: () => late.push(1) })
  assert.deepEqual(late, [])
  assert.ok(c.now() <= 3_000 + 30_000 + 5_000, `kept going until ${c.now()}`)
  const forgotten = statuses('starting', 'starting', 'unknown', 'sent')
  await followFirstPrompt({ getStatus: forgotten.get, ...clock(), deadline: 1_000, lateFor: 600_000, onHandBack: () => {}, onLateSent: () => late.push(1) })
  assert.deepEqual(late, [])
})

test('cancelling stops it without handing anything back', async () => {
  const c = clock()
  let cancelled = false
  const s = { get: async () => { cancelled = true; return { state: 'starting' } } }
  const result = await followFirstPrompt({ getStatus: s.get, ...c, deadline: 60_000, isCancelled: () => cancelled, onHandBack: () => assert.fail('handed back') })
  assert.equal(result, null)
})
