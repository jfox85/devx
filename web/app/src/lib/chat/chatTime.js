// Display source timestamps in the reader's local timezone. Missing historical
// timestamps stay missing: opening a conversation must never invent a time.
const clock = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' })
const day = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })
const full = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeStyle: 'long' })

export function formatMessageTime(value) {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(value)) return null
  const [year, month, dateOfMonth] = value.slice(0, 10).split('-').map(Number)
  const calendar = new Date(0)
  calendar.setUTCFullYear(year, month - 1, dateOfMonth)
  if (calendar.getUTCFullYear() !== year || calendar.getUTCMonth() !== month - 1 || calendar.getUTCDate() !== dateOfMonth) return null
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return null
  const today = date.toDateString() === new Date().toDateString()
  return { iso: date.toISOString(), label: `${today ? '' : day.format(date) + ' · '}${clock.format(date)}`, title: full.format(date) }
}
