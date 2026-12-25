import test from 'node:test'
import assert from 'node:assert/strict'
import {
  SESSION_VIEW_KEY,
  loadSessionView,
  saveSessionView,
  buildSessionSections,
  buildSidebar,
  isSnoozed,
  sessionBucket,
  attentionLabel,
  staysUntilAnswered,
  hasUnread,
  compareRecent,
  nextNeedingYou,
  topNeedingYou,
} from './sessionOrdering.js'

const session = (name, activity, project, extra = {}) => ({
  name,
  activity_at: activity,
  project_alias: project,
  status: { priority: 5 },
  ...extra,
})

test('recent view is global with pinned sessions in one leading section', () => {
  const sessions = [
    session('older-a', '2026-08-18T10:00:00Z', 'alpha'),
    session('newer-b', '2026-08-18T12:00:00Z', 'beta'),
    session('pinned-a', '2026-08-18T09:00:00Z', 'alpha', { pinned: true }),
  ]
  const sections = buildSessionSections(sessions, '', 'recent')
  assert.deepEqual(sections.map(s => [s.key, s.sessions.map(x => x.name)]), [
    ['__pinned__', ['pinned-a']],
    ['__recent__', ['newer-b', 'older-a']],
  ])
})

test('projects view keeps unpinned project/status ordering and no duplicates', () => {
  const sessions = [
    session('low', '2026-08-18T12:00:00Z', 'beta', { status: { priority: 8 } }),
    session('urgent', '2026-08-18T10:00:00Z', 'beta', { status: { priority: 1 } }),
    session('pinned', '2026-08-18T09:00:00Z', 'alpha', { pinned: true }),
    session('loose', null, ''),
  ]
  const sections = buildSessionSections(sessions, '', 'projects')
  assert.deepEqual(sections.map(s => [s.key, s.sessions.map(x => x.name)]), [
    ['__pinned__', ['pinned']],
    ['project:beta', ['urgent', 'low']],
    ['__no_project__', ['loose']],
  ])
  assert.equal(sections.flatMap(s => s.sessions).length, sessions.length)
})

test('reserved section names cannot collide with project aliases', () => {
  const sections = buildSessionSections([
    session('favorite', '2026-08-18T12:00:00Z', 'alpha', { pinned: true }),
    session('project-row', '2026-08-18T11:00:00Z', 'pinned'),
  ], '', 'projects')
  assert.equal(new Set(sections.map(s => s.key)).size, sections.length)
  assert.deepEqual(sections.map(s => s.key), ['__pinned__', 'project:pinned'])

  const noProjectCollision = buildSessionSections([
    session('real-alias', '2026-08-18T12:00:00Z', '__no_project__'),
    session('loose', '2026-08-18T11:00:00Z', ''),
  ], '', 'projects')
  assert.deepEqual(noProjectCollision.map(s => s.key), ['project:__no_project__', '__no_project__'])
})

test('equal valid activity timestamps use deterministic name ties', () => {
  const values = [
    session('beta', '2026-08-18T12:00:00Z', ''),
    session('alpha', '2026-08-18T12:00:00Z', ''),
  ]
  assert.ok(compareRecent(values[0], values[1]) > 0)
  assert.ok(compareRecent(values[1], values[0]) < 0)
  assert.deepEqual(values.sort(compareRecent).map(s => s.name), ['alpha', 'beta'])
})

test('invalid activity sorts last with deterministic name ties', () => {
  const values = [session('zeta', null, ''), session('beta', 'bad', ''), session('alpha', '2026-08-18T12:00:00Z', '')]
  assert.deepEqual(values.sort(compareRecent).map(s => s.name), ['alpha', 'beta', 'zeta'])
})

test('view preference validates storage and survives inaccessible storage', () => {
  const values = new Map()
  const storage = {
    getItem: key => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
  }
  assert.equal(loadSessionView(storage), 'recent')
  saveSessionView(storage, 'projects')
  assert.equal(values.get(SESSION_VIEW_KEY), 'projects')
  assert.equal(loadSessionView(storage), 'projects')
  values.set(SESSION_VIEW_KEY, 'invalid')
  assert.equal(loadSessionView(storage), 'recent')
  assert.equal(loadSessionView({ getItem: () => { throw new Error('blocked') } }), 'recent')
})

const flagged = (kind, extra = {}) => ({ attention_flag: true, attention_kind: kind, attention_at: '2026-08-18T12:30:00Z', ...extra })
const names = groups => groups.map(g => [g.kind, g.sessions.map(x => x.name)])

test('sessions without the new state keep the Pinned and Recent layout', () => {
  const sidebar = buildSidebar([
    session('older-a', '2026-08-18T10:00:00Z', 'alpha'),
    session('newer-b', '2026-08-18T12:00:00Z', 'beta'),
    session('pinned-a', '2026-08-18T09:00:00Z', 'alpha', { pinned: true }),
  ], '', 'recent')
  assert.deepEqual(names(sidebar.sections), [['pinned', ['pinned-a']], ['recent', ['newer-b', 'older-a']]])
  // No Snoozed shelf until something is snoozed.
  assert.deepEqual(names(sidebar.shelves), [['working', []], ['background', []], ['done', []]])
})

test('your own sessions return to Needs you for every flag but a new artifact; agent-created ones only when they interrupt', () => {
  const mine = kind => sessionBucket(session('s', null, '', flagged(kind)))
  const bot = kind => sessionBucket(session('s', null, '', { agent_created: true, ...flagged(kind) }))
  for (const kind of ['turn_finished', 'question', 'permission', 'error', 'manual']) {
    assert.equal(mine(kind), 'needs', `own ${kind}`)
  }
  // A new artifact is unread, not waiting on you: the session keeps its place.
  assert.equal(mine('artifact'), 'recent')
  assert.equal(sessionBucket(session('s', null, '', { pinned: true, ...flagged('artifact') })), 'pinned')
  assert.equal(hasUnread(session('s', null, '', flagged('artifact'))), true)
  assert.equal(hasUnread(session('s', null, '', flagged('question'))), false)
  for (const kind of ['question', 'permission', 'error', 'review']) assert.equal(bot(kind), 'needs', `agent ${kind}`)
  // A review request stays put until it is dealt with, on your sessions and on agents'.
  assert.equal(mine('review'), 'needs')
  assert.equal(staysUntilAnswered(session('s', null, '', flagged('review'))), true)
  for (const kind of ['turn_finished', 'artifact', 'manual']) assert.equal(bot(kind), 'background', `agent ${kind}`)
})

test('a snoozed session waits on its own shelf, whatever else it is', () => {
  const snoozed = { snoozed_until: '2026-08-19T09:00:00Z' }
  assert.equal(sessionBucket(session('s', null, '', snoozed)), 'snoozed')
  assert.equal(sessionBucket(session('s', null, '', { ...snoozed, pinned: true })), 'snoozed')
  assert.equal(sessionBucket(session('s', null, '', { ...snoozed, agent_created: true })), 'snoozed')
  assert.equal(sessionBucket(session('s', null, '', snoozed), 's'), 'snoozed')
  // What arrives while it sleeps is kept for later and shown as unread.
  for (const kind of ['turn_finished', 'artifact', 'review', 'manual']) {
    const item = session('s', null, '', { ...snoozed, ...flagged(kind) })
    assert.equal(sessionBucket(item), 'snoozed', kind)
    assert.equal(hasUnread(item), true, kind)
  }
  // A blocked or failed agent wakes it: the server then stops reporting the
  // snooze, also for a flag an older build set.
  for (const kind of ['question', 'permission', 'error']) {
    assert.equal(sessionBucket(session('s', null, '', flagged(kind))), 'needs', kind)
  }
  const sidebar = buildSidebar([session('a', null, '', snoozed), session('b', '2026-08-18T12:00:00Z', '')], '', 'recent')
  assert.deepEqual(names(sidebar.sections), [['recent', ['b']]])
  assert.deepEqual(names(sidebar.shelves), [['working', []], ['background', []], ['snoozed', ['a']], ['done', []]])
})

test('running sessions move to the Working shelf unless pinned or open', () => {
  const working = { working_since: '2026-08-18T12:00:00Z', status: { tmux_status: 'detached' } }
  assert.equal(sessionBucket(session('s', null, '', working)), 'working')
  assert.equal(sessionBucket(session('s', null, '', { ...working, pinned: true })), 'pinned')
  assert.equal(sessionBucket(session('s', null, '', working), 's'), 'recent')
  assert.equal(sessionBucket(session('s', null, '', { ...working, agent_created: true })), 'working')
  // A working mark left behind after a host session's tmux is gone is not trusted.
  assert.equal(sessionBucket(session('s', null, '', { ...working, status: { tmux_status: 'none' } })), 'recent')
  assert.equal(sessionBucket(session('s', null, '', { ...working, target_type: 'docker', status: { tmux_status: 'none' } })), 'working')
})

test('needing you beats Done, and Done beats everything else', () => {
  const done = { done_at: '2026-08-18T11:00:00Z' }
  assert.equal(sessionBucket(session('s', null, '', done)), 'done')
  assert.equal(sessionBucket(session('s', null, '', { ...done, agent_created: true })), 'done')
  assert.equal(sessionBucket(session('s', null, '', done), 's'), 'done')
  assert.equal(sessionBucket(session('s', null, '', { ...done, ...flagged('permission') })), 'needs')
})

test('an open agent-created session shows in Recent so its row stays visible', () => {
  assert.equal(sessionBucket(session('bot', null, '', { agent_created: true }), 'bot'), 'recent')
  assert.equal(sessionBucket(session('bot', null, '', { agent_created: true })), 'background')
})

test('sections and shelves are ordered by what happened most recently', () => {
  const sidebar = buildSidebar([
    session('asked-early', null, '', flagged('question', { attention_at: '2026-08-18T09:00:00Z' })),
    session('failed-late', null, '', flagged('error', { attention_at: '2026-08-18T13:00:00Z', agent_created: true })),
    session('run-old', null, '', { working_since: '2026-08-18T08:00:00Z' }),
    session('run-new', null, '', { working_since: '2026-08-18T12:00:00Z' }),
    session('bot-read', '2026-08-18T10:00:00Z', '', { agent_created: true }),
    session('bot-unread', '2026-08-18T11:00:00Z', '', { agent_created: true, ...flagged('artifact') }),
    session('done-old', null, '', { done_at: '2026-08-01T00:00:00Z' }),
    session('done-new', null, '', { done_at: '2026-08-17T00:00:00Z' }),
  ], '', 'recent')
  assert.deepEqual(names(sidebar.sections), [['needs', ['failed-late', 'asked-early']]])
  assert.deepEqual(names(sidebar.shelves), [
    ['working', ['run-new', 'run-old']],
    ['background', ['bot-unread', 'bot-read']],
    ['done', ['done-new', 'done-old']],
  ])
  assert.deepEqual(sidebar.shelves.map(s => s.unread), [0, 1, 0])
})

test('a search lists shelf matches inline and every session lands in exactly one place', () => {
  const all = [
    session('alpha-run', null, 'alpha', { working_since: '2026-08-18T12:00:00Z' }),
    session('alpha-done', null, 'alpha', { done_at: '2026-08-17T00:00:00Z' }),
    session('alpha-bot', null, 'alpha', { agent_created: true }),
    session('beta-idle', '2026-08-18T12:00:00Z', 'beta'),
  ]
  const found = buildSidebar(all, 'alpha', 'recent')
  assert.deepEqual(names(found.sections), [['working', ['alpha-run']], ['background', ['alpha-bot']], ['done', ['alpha-done']]])
  assert.deepEqual(found.shelves, [])

  const idle = buildSidebar(all, '', 'recent')
  const placed = [...idle.sections, ...idle.shelves].flatMap(g => g.sessions.map(x => x.name))
  assert.deepEqual(placed.sort(), all.map(x => x.name).sort())
})

test('the Projects view keeps its grouping and has no shelves', () => {
  const sidebar = buildSidebar([
    session('run', null, 'beta', { working_since: '2026-08-18T12:00:00Z' }),
    session('pinned', null, 'alpha', { pinned: true }),
  ], '', 'projects')
  assert.deepEqual(sidebar.sections.map(s => s.key), ['__pinned__', 'project:beta'])
  assert.deepEqual(sidebar.shelves, [])
})

test('reason lines say a turn finished, not that the task is done', () => {
  const label = (kind, reason) => attentionLabel({ attention_flag: true, attention_kind: kind, attention_reason: reason })
  assert.equal(label('turn_finished', 'Pi is waiting for your input'), 'Pi finished a turn')
  assert.equal(label('turn_finished', 'Claude Done'), 'Claude finished a turn')
  assert.equal(label('turn_finished', 'something else'), 'Finished a turn')
  assert.equal(label('question', 'agy has a question for you'), 'agy has a question for you')
  assert.equal(label('question', ''), 'Asked a question')
  assert.equal(label('artifact', 'New artifact: Plan'), 'New artifact: Plan')
  assert.equal(label('manual', 'manual'), 'Flagged for you')
  assert.equal(attentionLabel({ attention_flag: false, attention_reason: 'stale text' }), '')
})

test('only questions and permission requests stay after the session is opened', () => {
  assert.equal(staysUntilAnswered(flagged('question')), true)
  assert.equal(staysUntilAnswered(flagged('permission')), true)
  assert.equal(staysUntilAnswered(flagged('turn_finished')), false)
  assert.equal(staysUntilAnswered(flagged('error')), false)
  assert.equal(staysUntilAnswered({ attention_flag: false, attention_kind: 'question' }), false)
})

test('next needing you follows the Needs you order and skips where you are', () => {
  const at = hour => `2026-08-18T${String(hour).padStart(2, '0')}:00:00Z`
  const all = [
    session('plain', at(12), ''),
    session('asked-9', null, '', flagged('question', { attention_at: at(9) })),
    session('done-turn-11', null, '', flagged('turn_finished', { attention_at: at(11) })),
    session('failed-10', null, '', flagged('error', { attention_at: at(10) })),
    session('bot-finished', null, '', flagged('turn_finished', { attention_at: at(13), agent_created: true })),
    session('report', null, '', flagged('artifact', { attention_at: at(14) })),
  ]
  // Needs you lists the newest first: done-turn-11, failed-10, asked-9.
  assert.equal(nextNeedingYou(all, 'plain')?.name, 'done-turn-11')
  assert.equal(nextNeedingYou(all, null)?.name, 'done-turn-11')
  assert.equal(nextNeedingYou(all, 'done-turn-11')?.name, 'failed-10')
  assert.equal(nextNeedingYou(all, 'failed-10')?.name, 'asked-9')
  // After the last one it wraps to the top.
  assert.equal(nextNeedingYou(all, 'asked-9')?.name, 'done-turn-11')
})

test('next needing you is nothing when only the open session needs you', () => {
  const only = [session('here', null, '', flagged('question')), session('plain', '2026-08-18T12:00:00Z', '')]
  assert.equal(nextNeedingYou(only, 'here'), null)
  assert.equal(nextNeedingYou([], 'here'), null)
  assert.equal(nextNeedingYou(only, 'plain')?.name, 'here')
})

test('next needing you prefers what you have not looked at yet', () => {
  const at = hour => `2026-08-18T${String(hour).padStart(2, '0')}:00:00Z`
  const all = [
    session('here', null, '', flagged('question', { attention_at: at(12) })),
    session('seen-question', null, '', flagged('question', { attention_at: at(11), attention_seen: true })),
    session('new-error', null, '', flagged('error', { attention_at: at(10) })),
    session('snoozed', null, '', flagged('turn_finished', { attention_at: at(13), snoozed_until: at(23) })),
  ]
  assert.equal(nextNeedingYou(all, 'here')?.name, 'new-error')
  // The top of the list is the first row, seen or not.
  assert.equal(topNeedingYou(all.slice(1))?.name, 'seen-question')
  assert.equal(topNeedingYou([]), null)
  // With nothing new left, a question you saw but did not answer is next.
  assert.equal(nextNeedingYou(all.filter(s => s.name !== 'new-error'), 'here')?.name, 'seen-question')
})

test('a snooze the server reports is in force, even over an open question', () => {
  // The server drops snoozed_until when a question, permission request or
  // error raised after the snooze wakes the session. While it still sends
  // the time, the owner chose to hide that question.
  const hidden = session('s', null, '', { snoozed_until: '2026-08-19T09:00:00Z', ...flagged('question') })
  assert.equal(isSnoozed(hidden), true)
  assert.equal(sessionBucket(hidden), 'snoozed')
  assert.equal(hasUnread(hidden), true)
  assert.equal(isSnoozed(session('s', null, '', flagged('question'))), false)
})

test('the open session sits alone at the very top, wherever it would otherwise go', () => {
  const all = [
    session('waiting', '2026-08-18T10:00:00Z', '', flagged('turn_finished')),
    session('asked', '2026-08-18T09:00:00Z', '', flagged('question')),
    session('pinned-a', '2026-08-18T09:00:00Z', '', { pinned: true }),
    session('plain', '2026-08-18T11:00:00Z', ''),
    session('bot', '2026-08-18T08:00:00Z', '', { agent_created: true }),
    session('filed', '2026-08-18T08:00:00Z', '', { done_at: '2026-08-18T09:00:00Z' }),
    session('sleeping', '2026-08-18T08:00:00Z', '', { snoozed_until: '2026-08-19T09:00:00Z' }),
  ]
  for (const open of ['waiting', 'asked', 'pinned-a', 'plain', 'bot', 'filed', 'sleeping']) {
    const sidebar = buildSidebar(all, '', 'recent', { activeSessionName: open })
    assert.deepEqual(names(sidebar.sections.slice(0, 1)), [['open', [open]]], open)
    const elsewhere = [...sidebar.sections.slice(1), ...sidebar.shelves].flatMap(g => g.sessions.map(x => x.name))
    assert.ok(!elsewhere.includes(open), `${open} is listed twice`)
  }
  // Nothing open: no Open section.
  assert.notEqual(buildSidebar(all, '', 'recent').sections[0].kind, 'open')
  // A name that matches no session adds nothing.
  assert.notEqual(buildSidebar(all, '', 'recent', { activeSessionName: 'gone' }).sections[0].kind, 'open')
  // A search shows the open session only if it matches.
  const found = buildSidebar(all, 'plain', 'recent', { activeSessionName: 'waiting' })
  assert.deepEqual(found.sections.map(s => s.kind).includes('open'), false)
  // The Projects view keeps its own grouping.
  assert.ok(!buildSidebar(all, '', 'projects', { activeSessionName: 'waiting' }).sections.some(s => s.kind === 'open'))
})
