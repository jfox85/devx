import test from 'node:test'
import assert from 'node:assert/strict'
import { quotaLabel, snoozeChoices, snoozeLabel } from './snooze.js'

// Local-time constructor: the choices are about the owner's clock.
const at = (y, m, d, h, min = 0) => new Date(y, m - 1, d, h, min)

test('choices are an hour, later today, tomorrow morning and next Monday', () => {
  const now = at(2026, 12, 16, 10, 20) // a Wednesday morning
  const choices = snoozeChoices(now)
  assert.deepEqual(choices.map(c => c.label), ['1 hour', 'This evening', 'Tomorrow', 'Next week'])
  assert.deepEqual(choices.map(c => c.until.getTime()), [
    at(2026, 12, 16, 11, 20).getTime(),
    at(2026, 12, 16, 18).getTime(),
    at(2026, 12, 17, 9).getTime(),
    at(2026, 12, 21, 9).getTime(),
  ])
})

test('every choice is in the future, whatever the time of day', () => {
  for (const now of [at(2026, 12, 16, 17, 30), at(2026, 12, 16, 23, 59), at(2026, 12, 20, 9), at(2026, 12, 21, 8, 59), at(2026, 12, 21, 9)]) {
    for (const choice of snoozeChoices(now)) {
      assert.ok(choice.until > now, `${choice.label} at ${now} gave ${choice.until}`)
    }
  }
})

test('this evening is dropped once the evening has started', () => {
  assert.deepEqual(snoozeChoices(at(2026, 12, 16, 17, 30)).map(c => c.label), ['1 hour', 'Tomorrow', 'Next week'])
})

test('next week on a Monday is the Monday after', () => {
  const monday = snoozeChoices(at(2026, 12, 21, 9)).find(c => c.label === 'Next week')
  assert.equal(monday.until.getTime(), at(2026, 12, 28, 9).getTime())
})

test('labels say when a session comes back', () => {
  const now = at(2026, 12, 16, 10, 20)
  assert.equal(snoozeLabel(at(2026, 12, 16, 18).toISOString(), now), 'until 6 PM')
  assert.equal(snoozeLabel(at(2026, 12, 16, 11, 20).toISOString(), now), 'until 11:20 AM')
  assert.equal(snoozeLabel(at(2026, 12, 17, 9).toISOString(), now), 'until tomorrow 9 AM')
  assert.equal(snoozeLabel(at(2026, 12, 21, 9).toISOString(), now), 'until Mon 21 Dec')
  assert.equal(snoozeLabel('', now), '')
  assert.equal(snoozeLabel('nonsense', now), '')
})

test('on a Sunday, next week is not offered twice as tomorrow', () => {
  const sunday = at(2026, 12, 20, 10)
  const choices = snoozeChoices(sunday)
  assert.deepEqual(choices.map(c => c.label), ['1 hour', 'This evening', 'Tomorrow'])
  assert.equal(new Set(choices.map(c => c.until.getTime())).size, choices.length)
})

test('a session out of quota says when it continues, or only when the quota is back', () => {
  const now = at(2026, 12, 25, 0, 20)
  const quota_resume_at = at(2026, 12, 25, 2, 24).toISOString()
  assert.equal(quotaLabel({ quota_resume_at, auto_resume: true }, now), 'Out of quota · continues 2:24 AM')
  assert.equal(quotaLabel({ quota_resume_at, auto_resume: false }, now), 'Out of quota until 2:24 AM')
  assert.equal(quotaLabel({ quota_resume_at, auto_resume: true }, at(2026, 12, 25, 2, 25)), 'Out of quota · continues shortly')
  assert.equal(quotaLabel({ quota_resume_at, auto_resume: false }, at(2026, 12, 25, 2, 25)), 'Stopped by a quota that is back now')
  assert.equal(quotaLabel({}, now), '')
})

test('after midnight, this morning is offered before tomorrow', () => {
  const late = at(2026, 12, 16, 0, 30)
  const choices = snoozeChoices(late)
  assert.deepEqual(choices.map(c => c.label), ['1 hour', 'This morning', 'This evening', 'Tomorrow', 'Next week'])
  assert.equal(choices[1].until.getTime(), at(2026, 12, 16, 9).getTime())
  assert.equal(choices[3].until.getTime(), at(2026, 12, 17, 9).getTime())
})

test('"1 hour" counts from the click; the other choices mean the time the menu showed', async () => {
  const { snoozeUntil } = await import('./snooze.js')
  const pick = (opened, key) => snoozeChoices(opened).find(choice => choice.key === key)
  // The menu opened at 10:20; the owner picks "1 hour" at 10:50.
  assert.equal(snoozeUntil(pick(at(2026, 12, 16, 10, 20), 'hour'), at(2026, 12, 16, 10, 50)).getTime(), at(2026, 12, 16, 11, 50).getTime())
  // Opened at 23:59 on the 16th, "Tomorrow" clicked just after midnight: it
  // still means the morning of the 17th, the time the menu showed.
  const tomorrow = pick(at(2026, 12, 16, 23, 59), 'tomorrow')
  assert.equal(snoozeUntil(tomorrow, at(2026, 12, 17, 0, 1)).getTime(), at(2026, 12, 17, 9).getTime())
  // "This evening" stays valid right up to 6 PM, not only until 5:30.
  const evening = pick(at(2026, 12, 16, 17, 20), 'evening')
  assert.equal(snoozeUntil(evening, at(2026, 12, 16, 17, 45)).getTime(), at(2026, 12, 16, 18).getTime())
  // Only a time that has really passed is refused.
  assert.equal(snoozeUntil(evening, at(2026, 12, 16, 18, 1)), null)
  assert.equal(snoozeUntil(null, at(2026, 12, 16, 18, 1)), null)
})
