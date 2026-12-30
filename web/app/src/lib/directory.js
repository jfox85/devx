// Directory records belong only to the sidebar. Never give remote records
// local names, pass them to the terminal API or use them to prune local drafts.
function openURL(row) {
  if (!row.online || !row.origin || !/^si_[a-f0-9]{24}$/.test(row.session_id)) return ''
  try {
    const url = new URL(row.origin)
    if (url.username || url.password || url.pathname !== '/' || url.search || url.hash) return ''
    if (url.protocol !== 'https:' && !(url.protocol === 'http:' && /^(127\.|\[::1\]$)/.test(url.hostname))) return ''
    url.hash = 'session=' + row.id
    return url.href
  } catch { return '' }
}

function remoteSession(row) {
  const activity = row.activity_ms ? new Date(row.activity_ms).toISOString() : null
  return {
    remote: true,
    name: '~' + row.id,
    display_name: row.name,
    project_alias: row.project,
    branch: row.branch,
    agent: row.agent,
    worker: row.worker,
    online: row.online,
    last_seen: row.last_seen,
    state: row.state,
    href: openURL(row),
    attention_flag: row.state === 'attention',
    working_since: row.online && row.state === 'working' ? activity || row.last_seen : null,
    done_at: row.state === 'done' ? activity || row.last_seen : null,
    activity_at: activity,
  }
}

export function parseDirectoryPage(page, worker, pilot = false) {
  const rows = []
  for (const row of page?.sessions || []) {
    if (row.worker === worker) continue
    // The pre-lease pilot has no wake endpoint. Retain its history on
    // Hermes, but don't offer dead rows as the main Boat destination.
    if (pilot && row.worker === 'Boat' && !row.online) continue
    const session = remoteSession(row)
    if (pilot && (session.href || /^Boat-[a-f0-9]{24}~si_[a-f0-9]{24}$/.test(row.id))) {
      session.href = '#session=' + row.id
      session.availability = page.availability?.[row.id] || 'unknown'
      const hints = page.sidebar?.[row.id]
      session.pinned = !!hints?.pinned
      session.editable = !!hints?.editable
      session.deletable = !!hints?.deletable
      session.hasRoutes = !!hints?.has_routes
      if (hints?.display_name) session.display_name = hints.display_name
      if (session.editable) session.done_at = hints.done ? (session.done_at || row.last_seen) : null
      session.attention_kind = hints?.attention_kind
      session.attention_at = hints?.attention_at
      session.attention_seen = !!hints?.attention_seen
      if (session.editable) session.attention_flag = !!hints.attention_kind
      if (Date.parse(hints?.snoozed_until) > Date.now()) session.snoozed_until = hints.snoozed_until
      if (session.availability === 'stopped') session.working_since = null
    }
    rows.push(session)
  }
  return rows
}

export async function readDirectory(worker, signal, pilot = false) {
  let cursor = ''
  const rows = new Map()
  do {
    const query = new URLSearchParams({ limit: '100' })
    if (cursor) query.set('cursor', cursor)
    const response = await fetch((pilot ? '/pilot/api/directory?' : '/api/directory?') + query, { signal, cache: pilot ? 'no-cache' : 'no-store' })
    if (pilot && response.status === 401) window.dispatchEvent(new Event('devx-signout'))
    if (!response.ok) throw new Error('Directory unavailable')
    const page = await response.json()
    for (const session of parseDirectoryPage(page, worker, pilot)) {
      rows.set(session.name.slice(1), session)
    }
    const next = page.next_cursor || ''
    if (next && next <= cursor) throw new Error('Invalid directory cursor')
    cursor = next
  } while (cursor)
  return Array.from(rows.values())
}

// Follow only a match on this worker and this incarnation. A stale link
// must never select a replacement session by name.
export function linkedSession(hash, worker, sessions) {
  const match = /^#session=([a-zA-Z0-9_-]+)~(si_[a-f0-9]{24})$/.exec(hash)
  if (match && match[1] === worker) {
    return sessions.find(s => !s.local_only && s.instance_id === match[2])
  }
}

// Synthetic filter only. Never use this value as a worker ID in grants.
export const boatGroup = '@boat'
export const managedBoat = worker => /^Boat-[a-f0-9]{24}$/.test(worker)
export function locationMatches(filter, worker) {
  return !filter || (filter === boatGroup ? managedBoat(worker) : worker === filter)
}
