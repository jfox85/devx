// Snooze choices and labels. Times are in the owner's local time: "tomorrow"
// means tomorrow morning where they are.

const MORNING = 9
const EVENING = 18

function atHour(day, hour) {
  return new Date(day.getFullYear(), day.getMonth(), day.getDate(), hour)
}

function addDays(day, days) {
  return new Date(day.getFullYear(), day.getMonth(), day.getDate() + days, day.getHours(), day.getMinutes())
}

// snoozeChoices lists when a session can come back: in an hour, this morning
// (after midnight only), this evening (while that is still ahead), tomorrow
// morning and next Monday morning. Two choices never mean the same moment.
export function snoozeChoices(now = new Date()) {
  const choices = [{ key: 'hour', label: '1 hour', until: new Date(now.getTime() + 60 * 60 * 1000) }]
  const soon = 30 * 60 * 1000
  const morning = atHour(now, MORNING)
  if (morning - now > soon && now.getHours() < 5) choices.push({ key: 'morning', label: 'This morning', until: morning })
  const evening = atHour(now, EVENING)
  if (evening - now > soon) choices.push({ key: 'evening', label: 'This evening', until: evening })
  const tomorrow = atHour(addDays(now, 1), MORNING)
  choices.push({ key: 'tomorrow', label: 'Tomorrow', until: tomorrow })
  // Days until the next Monday, never today.
  const daysToMonday = ((8 - now.getDay()) % 7) || 7
  const monday = atHour(addDays(now, daysToMonday), MORNING)
  if (monday.getTime() !== tomorrow.getTime()) choices.push({ key: 'week', label: 'Next week', until: monday })
  return choices
}

// snoozeUntil is the time a choice from an open menu means when it is taken.
// "1 hour" counts from the click, since a menu can sit open for a while. Every
// other choice names a moment, and means the moment the menu showed: opening
// the menu before midnight and clicking "Tomorrow" after it must not add a
// day. It is null only when that moment has passed.
export function snoozeUntil(choice, now = new Date()) {
  if (!choice) return null
  if (choice.key === 'hour') return new Date(now.getTime() + 60 * 60 * 1000)
  return choice.until > now ? choice.until : null
}

function clock(date) {
  const hour = date.getHours() % 12 || 12
  const minutes = date.getMinutes()
  const suffix = date.getHours() < 12 ? 'AM' : 'PM'
  return minutes ? `${hour}:${String(minutes).padStart(2, '0')} ${suffix}` : `${hour} ${suffix}`
}

const DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

// quotaLabel says what happens to a session whose agent ran out of quota:
// "Out of quota · continues 2:24 AM", or when the quota is back if DevX will
// not continue it.
export function quotaLabel(session, now = new Date()) {
  const at = new Date(session?.quota_resume_at || NaN)
  if (Number.isNaN(at.getTime())) return ''
  if (at <= now) return session.auto_resume === false ? 'Stopped by a quota that is back now' : 'Out of quota · continues shortly'
  const when = snoozeLabel(session.quota_resume_at, now).replace(/^until /, '')
  return session.auto_resume === false ? `Out of quota until ${when}` : `Out of quota · continues ${when}`
}

// snoozeLabel says when a snoozed session comes back: "until 6 PM",
// "until tomorrow 9 AM" or "until Mon 21 Dec".
export function snoozeLabel(value, now = new Date()) {
  const until = new Date(value || NaN)
  if (Number.isNaN(until.getTime())) return ''
  const dayStart = date => atHour(date, 0).getTime()
  const days = Math.round((dayStart(until) - dayStart(now)) / 86_400_000)
  if (days <= 0) return `until ${clock(until)}`
  if (days === 1) return `until tomorrow ${clock(until)}`
  return `until ${DAYS[until.getDay()]} ${until.getDate()} ${MONTHS[until.getMonth()]}`
}
