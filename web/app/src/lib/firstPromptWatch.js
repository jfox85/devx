// Follows what happened to a prompt-first session's first prompt.
//
// The server reports `starting` while it waits for the agent, then `sent`,
// `skipped` (the prompt was already there), `manual` or `failed` (DevX did not
// send it), or `unknown` (the server no longer has a record). The page waits
// until `deadline`. If the prompt was not confirmed sent by then, it is handed
// back to the owner. When DevX does not know what happened (still starting, or
// no record), the page keeps asking for `lateFor` more, so a prompt the server
// sends after all can be taken out of the composer again.

const POLL_RAMP_MS = [300, 500, 800, 1500]
const POLL_MS = 1500
const SETTLED = new Set(['sent', 'skipped', 'manual', 'failed', 'unknown'])

export async function followFirstPrompt({
  getStatus,
  deadline,
  lateFor = 0,
  onHandBack,
  onLateSent = () => {},
  isCancelled = () => false,
  now = () => Date.now(),
  sleep = ms => new Promise(resolve => setTimeout(resolve, ms)),
}) {
  const giveUpAt = now() + deadline
  let status = { state: 'starting' }
  let attempt = 0
  while (!isCancelled() && now() < giveUpAt) {
    status = await ask(getStatus)
    if (isCancelled()) return null
    if (SETTLED.has(status.state)) break
    const delay = POLL_RAMP_MS[Math.min(attempt++, POLL_RAMP_MS.length - 1)]
    await sleep(delay)
  }
  if (isCancelled()) return null
  if (status.state === 'sent' || status.state === 'skipped') return status

  // manual and failed are DevX saying it did not send the prompt. Anything
  // else means it does not know.
  const known = status.state === 'manual' || status.state === 'failed'
  onHandBack(status, known)
  if (known || status.state === 'unknown' || lateFor <= 0) return status

  const lateUntil = now() + lateFor
  while (!isCancelled() && now() < lateUntil) {
    await sleep(POLL_MS)
    if (isCancelled()) return null
    const later = await ask(getStatus)
    if (later.state === 'sent') { onLateSent(later); return later }
    if (later.state !== 'starting') return status
  }
  return status
}

async function ask(getStatus) {
  try { return await getStatus() } catch { return { state: 'starting' } }
}
