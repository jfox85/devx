import test from 'node:test'
import assert from 'node:assert/strict'
import { handoffWaiting, startFromHandoff, waitingHandoff } from './handoff.js'

test('only a handoff review counts as a waiting handoff', () => {
  const flagged = { attention_flag: true, attention_kind: 'review', attention_reason: 'Handoff ready: Set up Access' }
  assert.equal(handoffWaiting(flagged), true)
  assert.equal(handoffWaiting({ ...flagged, attention_flag: false }), false)
  assert.equal(handoffWaiting({ ...flagged, attention_reason: 'PR merged' }), false)
})

test('the newest handoff that was not started is the one waiting', () => {
  const list = [
    { id: 'old', created: '2026-12-20T10:00:00Z', handoff: {} },
    { id: 'new', created: '2026-12-21T10:00:00Z', handoff: {} },
    { id: 'started', created: '2026-12-22T10:00:00Z', handoff: { started_as: ['x'] } },
    { id: 'plain', created: '2026-12-23T10:00:00Z' },
  ]
  assert.equal(waitingHandoff(list).id, 'new')
  assert.equal(waitingHandoff(list.slice(2)), null)
  assert.equal(waitingHandoff([{ id: 'stripped', created: '2026-12-21T10:00:00Z', folder: 'handoffs', tags: ['handoff'] }]).id, 'stripped')
  assert.equal(waitingHandoff([{ id: 'stripped-started', created: '2026-12-21T10:00:00Z', folder: 'handoffs', tags: ['handoff', 'handoff-started'] }]), null)
  assert.equal(waitingHandoff([{ id: 'about-handoffs', created: '2026-12-21T10:00:00Z', tags: ['handoff'] }]), null)
})

test('the start box opens with what the agent suggested', () => {
  const start = startFromHandoff('src', { id: 'a1', title: 'T', handoff: { project: 'docs', model: 'a/b' } }, 'Do it')
  assert.deepEqual(start, { prompt: 'Do it', project: 'docs', agent: '', model: 'a/b', target: '', name: '', title: 'T', handoff: { session: 'src', id: 'a1' } })
})
