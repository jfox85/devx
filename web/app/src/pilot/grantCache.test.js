import test from 'node:test'
import assert from 'node:assert/strict'
import {
  prefetchGrant,
  peekGrant,
  consumeGrant,
  evictGrant,
  prefetchSessionOpen,
  consumeSessionOpen,
  clearGrantCache,
} from './grantCache.js'

test('grant cache deduplicates in-flight calls, expires entries, evicts on 401, and clears on signout', async () => {
  clearGrantCache()
  let calls = 0
  const grantFn = async (_path, body) => {
    calls++
    return { origin: 'https://w.example', token: 'tok-' + calls, session: { name: body.ID }, expires: Date.now() / 1000 + 300 }
  }
  const [g1, g2] = await Promise.all([
    prefetchGrant('mac~si_1', { grantFn }),
    prefetchGrant('mac~si_1', { grantFn }),
  ])
  assert.equal(calls, 1)
  assert.equal(g1.token, g2.token)
  assert.equal(peekGrant('mac~si_1').token, 'tok-1')
  assert.equal(consumeGrant('mac~si_1').token, 'tok-1')
  assert.equal(peekGrant('mac~si_1'), null)

  await prefetchGrant('mac~si_2', { grantFn })
  evictGrant('mac~si_2')
  assert.equal(peekGrant('mac~si_2'), null)

  // Near-expiry grants are ignored.
  await prefetchGrant('mac~si_3', { grantFn: async () => ({ origin: 'https://w.example', token: 'soon', expires: Date.now() / 1000 + 5 }) })
  assert.equal(peekGrant('mac~si_3'), null)

  await prefetchGrant('mac~si_4', { grantFn })
  clearGrantCache()
  assert.equal(peekGrant('mac~si_4'), null)
})

test('prefetchSessionOpen is single-use and enforces 5s TTL', async () => {
  clearGrantCache()
  let opens = 0
  const grantFn = async () => ({ origin: 'https://w.example', token: 'tok', session: { name: 'tmux-slug' }, expires: Date.now() / 1000 + 300 })
  const fetchFn = async (url, opts) => {
    opens++
    assert.equal(url, 'https://w.example/api/session/open')
    const body = JSON.parse(opts.body)
    assert.equal(body.name, 'tmux-slug')
    assert.equal(body.tool_summary, true)
    return Response.json({ protocol: 1, windows: [{ index: 0, name: 'pi', active: true }] })
  }
  await prefetchSessionOpen('mac~si_open', 'Pretty Display Name', { grantFn, fetchFn })
  assert.equal(opens, 1)
  const first = await consumeSessionOpen('mac~si_open')
  assert.equal(first.protocol, 1)
  assert.equal(consumeSessionOpen('mac~si_open'), null)

  // 401 evicts cached grant, expires any consumed reference, and returns null.
  let sharedGrant
  const grant401 = async () => {
    sharedGrant = { origin: 'https://w.example', token: 'tok401', session: { name: 's401' }, expires: Date.now() / 1000 + 300 }
    return sharedGrant
  }
  const res401 = await prefetchSessionOpen('mac~si_401', 's401', {
    grantFn: grant401,
    fetchFn: async () => new Response('', { status: 401 }),
  })
  assert.equal(res401, null)
  assert.equal(peekGrant('mac~si_401'), null)
  assert.equal(sharedGrant.expires, 0)

  // A grant consumed while speculative open is in flight is still expired on 401.
  let releaseOpen
  const openGate = new Promise(resolve => { releaseOpen = resolve })
  let newerGrant = null
  const inflightGrant = { origin: 'https://w.example', token: 'tok-inflight', session: { name: 's2' }, expires: Date.now() / 1000 + 300 }
  await prefetchGrant('mac~si_race', { grantFn: async () => inflightGrant })
  const inflightPromise = prefetchSessionOpen('mac~si_race', 's2', {
    fetchFn: async () => {
      await openGate
      return new Response('', { status: 401 })
    },
  })
  const retained = consumeGrant('mac~si_race')
  assert.equal(retained, inflightGrant)
  newerGrant = { origin: 'https://w.example', token: 'tok-new', session: { name: 's2' }, expires: Date.now() / 1000 + 300 }
  await prefetchGrant('mac~si_race', { grantFn: async () => newerGrant })
  releaseOpen()
  assert.equal(await inflightPromise, null)
  assert.equal(retained.expires, 0)
  assert.equal(newerGrant.expires > 0, true)
  assert.equal(peekGrant('mac~si_race'), newerGrant)

  // Boat IDs and relay origins are never speculatively opened (avoids markOwnerUse).
  let boatOpens = 0
  assert.equal(prefetchSessionOpen('Boat-0123456789abcdef01234567~si_1', 'boat-s', {
    grantFn: async () => ({ origin: 'https://manager.example/pilot/relay/Boat-0123456789abcdef01234567', token: 't', expires: Date.now() / 1000 + 300 }),
    fetchFn: async () => { boatOpens++; return Response.json({ protocol: 1, windows: [] }) },
  }), null)
  assert.equal(boatOpens, 0)
  await prefetchSessionOpen('custom~si_relay', 'relay-s', {
    grantFn: async () => ({ origin: 'https://manager.example/pilot/relay/custom', token: 't', expires: Date.now() / 1000 + 300 }),
    fetchFn: async () => { boatOpens++; return Response.json({ protocol: 1, windows: [] }) },
  })
  assert.equal(boatOpens, 0)

  // TTL expiry drops stale entry.
  const origNow = Date.now
  try {
    let t = 1_000_000
    Date.now = () => t
    await prefetchSessionOpen('mac~si_ttl', 'alpha', {
      grantFn: async () => ({ origin: 'https://w.example', token: 'tok', expires: t / 1000 + 300 }),
      fetchFn,
    })
    t += 6000
    assert.equal(consumeSessionOpen('mac~si_ttl'), null)
  } finally {
    Date.now = origNow
    clearGrantCache()
  }
})
