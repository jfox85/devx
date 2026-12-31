export const SESSION_VIEW_KEY = 'devx_session_list_view_v1'
export const SESSION_VIEWS = new Set(['recent', 'projects'])

export function loadSessionView(storage = globalThis.localStorage) {
  try {
    const value = storage?.getItem(SESSION_VIEW_KEY)
    return SESSION_VIEWS.has(value) ? value : 'recent'
  } catch {
    return 'recent'
  }
}

const PINNED_FOLDED_KEY = 'devx_pinned_folded_v1'

export function loadPinnedFolded(storage = globalThis.localStorage) {
  try { return storage?.getItem(PINNED_FOLDED_KEY) === '1' } catch { return false }
}

export function savePinnedFolded(storage = globalThis.localStorage, folded) {
  try { storage?.setItem(PINNED_FOLDED_KEY, folded ? '1' : '0') } catch { /* browser storage may be disabled */ }
}

export function saveSessionView(storage = globalThis.localStorage, value) {
  if (!SESSION_VIEWS.has(value)) return
  try { storage?.setItem(SESSION_VIEW_KEY, value) } catch { /* browser storage may be disabled */ }
}

export function activityMillis(value) {
  if (typeof value !== 'string' || value.trim() === '') return null
  const parsed = Date.parse(value)
  return Number.isFinite(parsed) ? parsed : null
}

export function compareRecent(a, b) {
  const left = activityMillis(a.activity_at)
  const right = activityMillis(b.activity_at)
  if (left !== null && right !== null) {
    if (left !== right) return right - left
    return a.name.localeCompare(b.name)
  }
  if (left !== null) return -1
  if (right !== null) return 1
  return a.name.localeCompare(b.name)
}

export function comparePinnedRecent(a, b) {
  return Number(!!b.pinned) - Number(!!a.pinned) || compareRecent(a, b)
}

export function compareProjectStatus(a, b) {
  return (a.status?.priority ?? 99) - (b.status?.priority ?? 99) || a.name.localeCompare(b.name)
}

export function filterSessions(sessions, query) {
  const needle = query.trim().toLowerCase()
  if (!needle) return sessions
  return sessions.filter(s => [s.remote ? null : s.name, s.display_name, s.project_alias, s.branch, s.worker]
    .filter(Boolean)
    .some(value => value.toLowerCase().includes(needle)))
}

export function buildSessionSections(sessions, query = '', view = 'recent') {
  const filtered = filterSessions(sessions, query)
  const pinned = filtered.filter(s => s.pinned).sort(compareRecent)
  const unpinned = filtered.filter(s => !s.pinned)
  const sections = []
  if (pinned.length) sections.push({ key: '__pinned__', kind: 'pinned', label: 'Pinned', showProject: true, showActivity: true, sessions: pinned })

  if (view === 'projects') {
    const groups = new Map()
    for (const item of unpinned) {
      const key = item.project_alias ? `project:${encodeURIComponent(item.project_alias)}` : '__no_project__'
      if (!groups.has(key)) groups.set(key, [])
      groups.get(key).push(item)
    }
    const keys = [...groups.keys()].sort((a, b) => {
      if (a === '__no_project__') return 1
      if (b === '__no_project__') return -1
      return a.localeCompare(b)
    })
    for (const key of keys) {
      sections.push({
        key,
        kind: 'project',
        label: key === '__no_project__' ? 'No project' : decodeURIComponent(key.slice('project:'.length)),
        showProject: false,
        showActivity: false,
        sessions: groups.get(key).sort(compareProjectStatus),
      })
    }
  } else if (unpinned.length) {
    sections.push({ key: '__recent__', kind: 'recent', label: 'Recent', showProject: true, showActivity: true, sessions: unpinned.sort(compareRecent) })
  }
  return sections
}

// ---- Inbox layout -----------------------------------------------------------
//
// The Recent view sorts sessions by who has to act next. Sessions that need the
// owner sit on top; running, agent-created and finished sessions move to
// collapsed shelves so they stop competing for attention.

// Kinds that return an agent-created session to Needs you. A normal finish
// leaves it on the Background shelf with an unread mark.
const INTERRUPTING_KINDS = new Set(['question', 'permission', 'error', 'review'])
// Kinds that never move a session: it stays where it is with an unread mark.
// A new artifact is something to look at, not something waiting on the owner.
const UNREAD_ONLY_KINDS = new Set(['artifact'])
// Kinds that stay flagged after the session is opened, until answered or dismissed.
const STICKY_KINDS = new Set(['question', 'permission', 'review'])

export const SHELF_KEYS = ['working', 'background', 'snoozed', 'done']

export function needsOwner(session) {
  if (!session?.attention_flag) return false
  if (INTERRUPTING_KINDS.has(session.attention_kind)) return true
  if (UNREAD_ONLY_KINDS.has(session.attention_kind)) return false
  return !session.agent_created
}

export function isWorking(session) {
  if (!session?.working_since) return false
  // A host session with no tmux cannot have an agent running, whatever a missed
  // hook left behind. Container sessions keep tmux where this check cannot see it.
  const hostWithoutTmux = (session.target_type || 'host') === 'host' && session.status?.tmux_status === 'none'
  return !hostWithoutTmux
}

// hasUnread marks a shelved session with something the owner has not looked at.
export function hasUnread(session) {
  if (!session) return false
  if (session.attention_flag && (isSnoozed(session) || !needsOwner(session))) return true
  return (session.unseen_artifact_count || 0) > 0
}

// The server decides whether a snooze is in force and sends snoozed_until
// only while it is: a question, permission request or error raised after the
// snooze wakes the session, and one that was already open when the owner
// snoozed stays hidden, because that was their choice.
export function isSnoozed(session) {
  return !!session?.snoozed_until
}

export function sessionBucket(session, activeSessionName = null) {
  if (isSnoozed(session)) return 'snoozed'
  if (needsOwner(session)) return 'needs'
  if (session.done_at) return 'done'
  if (session.pinned) return 'pinned'
  if (session.name === activeSessionName) return 'recent'
  if (isWorking(session)) return 'working'
  if (session.agent_created) return 'background'
  return 'recent'
}

function compareTimeDesc(field) {
  return (a, b) => {
    const left = activityMillis(a[field])
    const right = activityMillis(b[field])
    if (left !== null && right !== null && left !== right) return right - left
    if (left !== null && right === null) return -1
    if (left === null && right !== null) return 1
    return compareRecent(a, b)
  }
}

// nextNeedingYou picks the session to open after you have dealt with the one
// you are in: the next row of Needs you below it, wrapping to the top. Rows
// you have not looked at come before questions you saw but left unanswered.
// It returns null when nothing else needs you.
export function nextNeedingYou(sessions, activeSessionName = null) {
  const waiting = (sessions || []).filter(item => sessionBucket(item, activeSessionName) === 'needs')
  waiting.sort(BUCKETS.needs.sort)
  const here = waiting.findIndex(item => item.name === activeSessionName)
  // Start after the open session and wrap, leaving the open session out.
  const order = here < 0 ? waiting : [...waiting.slice(here + 1), ...waiting.slice(0, here)]
  return order.find(item => !item.attention_seen) || order[0] || null
}

// topNeedingYou is the first row of Needs you, or null when it is empty.
export function topNeedingYou(sessions) {
  return (sessions || []).filter(item => sessionBucket(item) === 'needs').sort(BUCKETS.needs.sort)[0] || null
}

// Snoozed sessions list the next one to come back first.
function compareSnoozeEnd(a, b) {
  const left = activityMillis(a.snoozed_until)
  const right = activityMillis(b.snoozed_until)
  if (left !== null && right !== null && left !== right) return left - right
  return compareRecent(a, b)
}

const BUCKETS = {
  needs: { key: '__needs__', label: 'Needs you', sort: compareTimeDesc('attention_at') },
  pinned: { key: '__pinned__', label: 'Pinned', sort: compareRecent },
  recent: { key: '__recent__', label: 'Recent', sort: compareRecent },
  working: { key: '__working__', label: 'Working', sort: compareTimeDesc('working_since') },
  background: { key: '__background__', label: 'Background', sort: compareRecent },
  snoozed: { key: '__snoozed__', label: 'Snoozed', sort: compareSnoozeEnd },
  done: { key: '__done__', label: 'Done', sort: compareTimeDesc('done_at') },
}

function bucketSection(kind, sessions) {
  const meta = BUCKETS[kind]
  return { key: meta.key, kind, label: meta.label, showProject: true, showActivity: true, sessions: sessions.sort(meta.sort) }
}

// buildSidebar returns the sections shown in the list and the shelves docked
// under it. A search shows matching shelf sessions inline, so nothing is hidden
// from a filter. The Projects view keeps its project grouping and has no shelves.
export function buildSidebar(sessions, query = '', view = 'recent', { activeSessionName = null } = {}) {
  if (view === 'projects') return { sections: buildSessionSections(sessions, query, view), shelves: [] }
  const searching = query.trim() !== ''
  const grouped = Object.fromEntries(Object.keys(BUCKETS).map(kind => [kind, []]))
  // The open session sits alone at the very top, whatever its state, so it
  // does not jump away while you work in it (open a Needs-you row to delete
  // it, say). It goes back to its place when you open another.
  let open = null
  for (const item of filterSessions(sessions, query)) {
    if (activeSessionName && item.name === activeSessionName) open = item
    else grouped[sessionBucket(item, activeSessionName)].push(item)
  }

  const inline = searching ? Object.keys(BUCKETS) : ['needs', 'pinned', 'recent']
  const sections = inline.filter(kind => grouped[kind].length).map(kind => bucketSection(kind, grouped[kind]))
  if (open) sections.unshift({ key: '__open__', kind: 'open', label: 'Open', showProject: true, showActivity: true, sessions: [open] })
  // The Snoozed shelf appears only while something is snoozed.
  const shelves = searching ? [] : SHELF_KEYS.filter(kind => kind !== 'snoozed' || grouped.snoozed.length).map(kind => {
    const shelf = bucketSection(kind, grouped[kind])
    return { ...shelf, unread: shelf.sessions.filter(hasUnread).length }
  })
  return { sections, shelves }
}

// attentionLabel is the one-line reason shown under a flagged session's name.
export function attentionLabel(session) {
  if (!session?.attention_flag) return ''
  const reason = (session.attention_reason || '').trim()
  switch (session.attention_kind) {
    case 'turn_finished': {
      const agent = reason.match(/^(\S+) (?:is waiting for your input|done)$/i)
      return agent ? `${agent[1]} finished a turn` : 'Finished a turn'
    }
    case 'question': return reason || 'Asked a question'
    case 'permission': return reason || 'Needs a permission'
    case 'error': return reason || 'Stopped with an error'
    case 'artifact': return reason || 'New artifact'
    case 'review': return reason || 'Needs a decision'
    default: return reason && reason !== 'manual' ? reason : 'Flagged for you'
  }
}

export function staysUntilAnswered(session) {
  return !!session?.attention_flag && STICKY_KINDS.has(session.attention_kind)
}

export function relativeActivity(session, now = Date.now()) {
  const at = activityMillis(session.activity_at)
  if (at === null) return { short: 'never', display: 'Never opened', label: 'Never opened' }
  const seconds = Math.max(0, Math.floor((now - at) / 1000))
  let short = 'now'
  if (seconds >= 86400) short = `${Math.floor(seconds / 86400)}d`
  else if (seconds >= 3600) short = `${Math.floor(seconds / 3600)}h`
  else if (seconds >= 60) short = `${Math.floor(seconds / 60)}m`
  const prefix = session.last_opened_at ? 'Opened' : 'Created'
  const display = `${prefix} ${short === 'now' ? 'now' : `${short} ago`}`
  return { short, display, label: `${prefix} ${short === 'now' ? 'now' : `${short} ago`}` }
}
