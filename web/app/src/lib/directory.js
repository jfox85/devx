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

export async function readDirectory(worker, signal) {
  let cursor = ''
  const rows = new Map()
  do {
    const query = new URLSearchParams({ limit: '100' })
    if (cursor) query.set('cursor', cursor)
    const response = await fetch('/api/directory?' + query, { signal, cache: 'no-store' })
    if (!response.ok) throw new Error('Directory unavailable')
    const page = await response.json()
    for (const row of page.sessions) {
      if (row.worker !== worker) rows.set(row.id, remoteSession(row))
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
