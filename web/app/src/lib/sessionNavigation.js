import {nextNeedingYou, topNeedingYou} from './sessionOrdering.js'

// Keep the current row as the cursor. Suppress an answered flag only until
// its timestamp changes, including while a worker heartbeat is in flight.
function waiting(rows, answered, from) {
  return rows.filter(row => row.name === from || !Object.hasOwn(answered, row.name) ||
    (row.attention_at || '') !== answered[row.name])
}

export function nextWaiting(rows, answered, from) {
  return nextNeedingYou(waiting(rows, answered, from), from)
}

export function afterClose(rows, answered) {
  return topNeedingYou(waiting(rows, answered, null))
}

export function afterSend(rows, answered, active, from) {
  if (!from || active !== from) return null
  const current = rows.find(row => row.name === from)
  const next = nextWaiting(rows, answered, from)
  return {
    answered: {...answered, [from]: current?.attention_at || ''},
    next,
    message: next ? `Sent. Opened ${next.display_name || next.name}.` : 'Sent. Nothing else needs you.',
  }
}

// Only the manager can navigate across workers. Never use a worker-provided
// absolute URL for an automatic switch.
export function managedQueue(rows) {
  return rows.filter(s => s.online && s.href === '#session=' + s.name.slice(1) && s.name.startsWith('~'))
    .map(s => ({...s, display_name: s.display_name + ' · ' + s.worker}))
}
