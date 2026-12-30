import { owner } from './worker.js'

const MAX_CACHE_ENTRIES = 8
const OPEN_PREFETCH_TTL_MS = 5000

const grants = new Map() // id -> { grant, controller }
const inFlightGrants = new Map() // id -> { promise, controller }
const openPrefetches = new Map() // id -> { promise, at, controller }
const preconnectedOrigins = new Set()

function isValidGrant(grant) {
  return !!grant && typeof grant.expires === 'number' && grant.expires * 1000 - Date.now() > 30000
}

function pruneMap(map, max = MAX_CACHE_ENTRIES) {
  while (map.size > max) {
    const oldest = map.keys().next().value
    const entry = map.get(oldest)
    entry?.controller?.abort?.()
    map.delete(oldest)
  }
}

export function preconnectOrigin(origin) {
  if (!origin || preconnectedOrigins.has(origin) || typeof document === 'undefined' || !document.head) return
  try {
    const parsed = new URL(origin)
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return
    preconnectedOrigins.add(parsed.origin)
    const link = document.createElement('link')
    link.rel = 'preconnect'
    link.href = parsed.origin
    link.crossOrigin = 'anonymous'
    document.head.appendChild(link)
  } catch { /* ignore invalid origin */ }
}

export function prefetchGrant(id, { grantFn = owner } = {}) {
  if (!id || typeof id !== 'string') return null
  const existing = grants.get(id)
  if (existing && isValidGrant(existing.grant)) return Promise.resolve(existing.grant)
  if (existing) grants.delete(id)
  const pending = inFlightGrants.get(id)
  if (pending) return pending.promise

  const controller = new AbortController()
  const promise = Promise.resolve()
    .then(() => grantFn('grant', { ID: id }, controller.signal))
    .then((grant) => {
      if (inFlightGrants.get(id)?.promise !== promise) return grant
      inFlightGrants.delete(id)
      if (isValidGrant(grant)) {
        grants.set(id, { grant })
        pruneMap(grants)
        preconnectOrigin(grant.origin)
      }
      return grant
    })
    .catch((err) => {
      if (inFlightGrants.get(id)?.promise === promise) inFlightGrants.delete(id)
      throw err
    })
  inFlightGrants.set(id, { promise, controller })
  pruneMap(inFlightGrants)
  promise.catch(() => {})
  return promise
}

export function peekGrant(id) {
  const existing = grants.get(id)
  if (existing && isValidGrant(existing.grant)) return existing.grant
  if (existing) grants.delete(id)
  const pending = inFlightGrants.get(id)
  if (pending) return pending.promise
  return null
}

export function consumeGrant(id) {
  const existing = grants.get(id)
  if (existing && isValidGrant(existing.grant)) {
    grants.delete(id)
    return existing.grant
  }
  if (existing) grants.delete(id)
  const pending = inFlightGrants.get(id)
  if (pending) {
    inFlightGrants.delete(id)
    return pending.promise
  }
  return null
}

export function evictGrant(id, expectedGrant = null) {
  if (expectedGrant) {
    const existing = grants.get(id)
    if (existing && existing.grant === expectedGrant) grants.delete(id)
    return
  }
  grants.delete(id)
  const pending = inFlightGrants.get(id)
  if (pending) {
    pending.controller?.abort?.()
    inFlightGrants.delete(id)
  }
  const open = openPrefetches.get(id)
  if (open) {
    open.controller?.abort?.()
    openPrefetches.delete(id)
  }
}

export function prefetchSessionOpen(id, name, { grantFn = owner, fetchFn = globalThis.fetch } = {}) {
  if (!id || !name || typeof fetchFn !== 'function') return null
  // Boat relay POSTs call markOwnerUse; never run speculative opens against Boats.
  if (/^Boat-[a-f0-9]{24}~/.test(id)) return null
  const existing = openPrefetches.get(id)
  if (existing && Date.now() - existing.at <= OPEN_PREFETCH_TTL_MS) return existing.promise
  if (existing) {
    existing.controller?.abort?.()
    openPrefetches.delete(id)
  }

  const controller = new AbortController()
  const grantSource = peekGrant(id) || prefetchGrant(id, { grantFn })
  const promise = Promise.resolve(grantSource).then(async (grant) => {
    const sessionName = grant?.session?.name || name
    if (!grant?.origin || !grant?.token || !sessionName || grant.origin.includes('/pilot/relay/')) return null
    const res = await fetchFn(grant.origin + '/api/session/open', {
      method: 'POST',
      headers: {
        Authorization: 'Bearer ' + grant.token,
        'Content-Type': 'application/json',
      },
      credentials: 'omit',
      redirect: 'error',
      mode: 'cors',
      cache: 'no-store',
      signal: AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]),
      body: JSON.stringify({
        name: sessionName,
        max_messages: 40,
        include_capabilities: true,
        include_artifacts: true,
        tool_summary: true,
      }),
    })
    if (res.status === 401) {
      grant.expires = 0
      evictGrant(id, grant)
      return null
    }
    if (!res.ok) return null
    const data = await res.json().catch(() => null)
    if (!data || data.protocol !== 1 || !Array.isArray(data.windows)) return null
    return data
  }).catch(() => null)

  openPrefetches.set(id, { promise, at: Date.now(), controller })
  pruneMap(openPrefetches)
  promise.catch(() => {})
  return promise
}

export function consumeSessionOpen(id) {
  const entry = openPrefetches.get(id)
  if (!entry) return null
  openPrefetches.delete(id)
  if (Date.now() - entry.at > OPEN_PREFETCH_TTL_MS) {
    entry.controller?.abort?.()
    return null
  }
  return entry.promise
}

export function clearGrantCache() {
  for (const pending of inFlightGrants.values()) pending.controller?.abort?.()
  for (const open of openPrefetches.values()) open.controller?.abort?.()
  grants.clear()
  inFlightGrants.clear()
  openPrefetches.clear()
}
