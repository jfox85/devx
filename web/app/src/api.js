// web/app/src/api.js
const base = '/api'
import { piChatFetch } from './lib/piChatTransport.js'

let serverProtocol = 0
export function getServerProtocol() { return serverProtocol }

let sessionsCache = { etag: '', data: null }
const windowsCache = new Map()
let legacyDirectToolSummary = false

// handle401 clears the auth marker and reloads so the login form reappears.
function handle401() {
  localStorage.removeItem('devx_authed')
  window.location.reload()
}

// apiFetch sends requests relying on the httpOnly session cookie for auth.
// The bearer-token approach is intentionally omitted — storing the raw token
// in script-readable localStorage would expose it to XSS. The server's auth
// middleware checks the cookie that was set at login time.
async function apiFetch(path, options = {}) {
  const { ignore401 = false, ...fetchOptions } = options
  const res = await piChatFetch(base + path, {
    ...fetchOptions,
    credentials: 'same-origin',
    headers: {
      'Content-Type': 'application/json',
      ...fetchOptions.headers,
    },
  })
  if (res.status === 401 && !ignore401) {
    handle401()
    throw new Error('Unauthorized')
  }
  return res
}

export async function listSessions() {
  const data = await listSessionsWithSummary()
  return data.sessions || []
}

export async function getBootstrap() {
  try {
    const res = await apiFetch('/bootstrap', { ignore401: true })
    if (!res.ok) return null
    const data = await res.json().catch(() => null)
    if (!data || !(data.protocol >= 1) || !data.settings || !Array.isArray(data.sessions)) {
      return null
    }
    serverProtocol = data.protocol
    return data
  } catch {
    return null
  }
}

export async function openSession(sessionName, { preferredWindow = null, maxMessages = 40, ackAttention = false, includeArtifacts = true, includeCapabilities = true, toolSummary = true, signal } = {}) {
  const sendOpen = (withSummary) => {
    const body = { name: sessionName }
    if (preferredWindow != null && !Number.isNaN(preferredWindow)) body.preferred_window = Number(preferredWindow)
    if (maxMessages) body.max_messages = Number(maxMessages)
    if (ackAttention) body.ack_attention = true
    if (includeArtifacts) body.include_artifacts = true
    if (includeCapabilities) body.include_capabilities = true
    if (withSummary) body.tool_summary = true
    return apiFetch('/sessions/open', { method: 'POST', body: JSON.stringify(body), signal })
  }
  const useSummary = toolSummary && !legacyDirectToolSummary
  let res = await sendOpen(useSummary)
  if (res.status === 400 && useSummary) {
    await res.body?.cancel?.()
    res = await sendOpen(false)
    if (res.ok) legacyDirectToolSummary = true
  }
  if (!res.ok) return null
  const data = await res.json().catch(() => null)
  if (!data || !(data.protocol >= 1) || (!Array.isArray(data.windows) && !data.repair)) {
    return null
  }
  return data
}

export async function listSessionsWithSummary() {
  const headers = sessionsCache.etag ? { 'If-None-Match': sessionsCache.etag } : {}
  const res = await apiFetch('/sessions', { headers })
  if (res.status === 304 && sessionsCache.data) {
    return sessionsCache.data
  }
  await requireOK(res, 'Failed to list sessions')
  const data = await res.json()
  const etag = res.headers?.get?.('ETag') || ''
  if (etag) sessionsCache = { etag, data }
  return data
}

export async function getStaleSummary(days) {
  const suffix = days ? '?days=' + encodeURIComponent(days) : ''
  const res = await apiFetch('/sessions/stale' + suffix)
  if (!res.ok) throw new Error(`Failed to load stale summary: ${res.status}`)
  return res.json()
}

export async function listPendingAsks() {
  const res = await apiFetch('/asks/pending')
  await requireOK(res, 'Failed to list pending asks')
  const data = await res.json()
  return data.requests || []
}

export async function approveAsk(id, { always = false } = {}) {
  const res = await apiFetch('/asks/approve', { method: 'POST', body: JSON.stringify({ id, always }) })
  await requireOK(res, 'Failed to approve ask')
  return res.json()
}

export async function denyAsk(id) {
  const res = await apiFetch('/asks/deny', { method: 'POST', body: JSON.stringify({ id }) })
  await requireOK(res, 'Failed to deny ask')
  return res.json()
}

// listModels returns the models to offer for a new session of agent 'pi' or 'agy'.
export async function listModels(agent = 'pi') {
  const res = await apiFetch(agent === 'pi' ? '/models' : '/models?agent=' + encodeURIComponent(agent))
  await requireOK(res, 'Failed to list models')
  return res.json()
}

// getArtifactText reads a text artifact by its own URL.
export async function getArtifactText(artifact) {
  const res = await fetch(artifact.url, { credentials: 'same-origin' })
  if (!res.ok) throw new Error(`Could not read ${artifact.title}: ${res.status}`)
  return res.text()
}

export async function createSession(name, project, options = {}) {
  const body = { name, project }
  if (options.target) body.target = options.target
  if (options.agent) body.agent = options.agent
  if (options.yolo) body.yolo = true
  if (options.model) body.model = options.model
  if (options.effort) body.effort = options.effort
  const res = await apiFetch('/sessions', {
    method: 'POST',
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    const err = await res.json()
    throw new Error(err.error || 'Failed to create session')
  }
  // 202 Accepted = async creation in progress; poll until done.
  if (res.status === 202) {
    return pollSessionCreate(name, options?.onProgress)
  }
  return res.json()
}

// startSession starts a session from a prompt. The server names it from the
// prompt and answers at once with { name, display_name }; creation, the agent
// start and the first prompt carry on in the background.
export async function startSession(prompt, project, options = {}) {
  const body = { prompt, project }
  if (options.name) body.name = options.name
  if (options.target) body.target = options.target
  if (options.agent) body.agent = options.agent
  if (options.yolo) body.yolo = true
  if (options.model) body.model = options.model
  if (options.effort) body.effort = options.effort
  if (options.title) body.title = options.title
  if (options.handoff) body.handoff = options.handoff
  if (options.images) body.images = options.images
  if (options.attachments) body.attachments = options.attachments
  const res = await apiFetch('/sessions/start', { method: 'POST', body: JSON.stringify(body) })
  if (!res.ok) {
    const err = await res.json().catch(() => ({}))
    throw new Error(err.error || 'Failed to start session')
  }
  return res.json()
}

export function prefetchProject(project) {
  const q = project ? '?project=' + encodeURIComponent(project) : ''
  return apiFetch('/projects/prefetch' + q, { method: 'POST' }).catch(() => {})
}

export function waitForSessionCreate(name, onProgress, options = {}) {
  return pollSessionCreate(name, onProgress, options)
}

// getStartStatus reports what happened to a prompt-first session's first
// prompt. `unknown` means the server no longer has a record of it.
export async function getStartStatus(name) {
  const res = await apiFetch('/sessions/start-status?name=' + encodeURIComponent(name))
  if (res.status === 404) return { state: 'unknown', message: '' }
  await requireOK(res, 'Failed to read start status')
  return res.json()
}

// pollSessionCreate waits for an asynchronous session create. A dropped
// request or a gateway error is retried: reporting it as a failed start would
// invite a second session for the same prompt. A 404 a few times in a row
// means the server has no record of the create (it restarted), which is final.
//
// An error with createFailed set means the server said the create itself
// failed. Any other error means this page could not find out; the session may
// well exist, so the caller should look before offering a retry.
const CREATE_POLL_RAMP_MS = [150, 250, 400, 750, 1200, 2000]

async function pollSessionCreate(name, onProgress, { timeoutMs = 300000, intervalMs = null } = {}) {
  const deadline = Date.now() + timeoutMs
  let missing = 0
  let attempt = 0
  // The deadline is checked after each answer, never before asking: a laptop
  // that slept through the allowance still asks once more before giving up.
  for (let last = false; ; ) {
    const delay = intervalMs ?? CREATE_POLL_RAMP_MS[Math.min(attempt, CREATE_POLL_RAMP_MS.length - 1)]
    attempt++
    await new Promise(r => setTimeout(r, delay))
    let res
    try {
      res = await apiFetch('/sessions/create-status?name=' + encodeURIComponent(name))
    } catch (e) {
      if (e?.message === 'Unauthorized') throw e
      res = null
    }
    if (res?.ok && res.status !== 202) {
      // Created. A body that cannot be read does not undo that.
      return res.json().catch(() => ({ name }))
    }
    if (res?.status === 202) {
      missing = 0
      const data = await res.json().catch(() => ({}))
      if (onProgress && data.messages?.length) onProgress(data.messages)
    } else if (res?.status === 500) {
      const err = await res.json().catch(() => ({}))
      throw Object.assign(new Error(err.error || 'Session creation failed'), { createFailed: true })
    } else if (res?.status === 404) {
      if (++missing >= 3) throw new Error('DevX no longer knows about this session. Check the list before starting it again.')
    } else if (res && res.status >= 400 && res.status < 500) {
      // A refusal will not change by asking again.
      const err = await res.json().catch(() => ({}))
      throw new Error(err.error || `Could not check on the session (${res.status})`)
    }
    if (last) break
    last = Date.now() >= deadline
  }
  throw new Error('Timed out waiting for session to be created')
}

export async function deleteSession(name) {
  const res = await apiFetch('/sessions?name=' + encodeURIComponent(name), { method: 'DELETE' })
  if (!res.ok) throw new Error(`Failed to delete session: ${res.status}`)
}

// removeRemoteSessions takes offline sessions of other workers off this
// machine's list. A row comes back if its worker reports again.
export async function removeRemoteSessions(rows) {
  const sessions = Object.fromEntries(rows.map(row => [row.name.slice(1), row.last_seen]))
  const res = await apiFetch('/directory/remove', { method: 'POST', body: JSON.stringify({ sessions }) })
  await requireOK(res, 'Failed to remove')
}

// getWorktreeRepair says what is left of a session whose worktree folder is
// gone, or null when it has its worktree.
export async function getWorktreeRepair(name) {
  const res = await apiFetch('/sessions/repair?name=' + encodeURIComponent(name))
  if (res.status === 404) return null
  await requireOK(res, 'Failed to check the worktree')
  const body = await res.json().catch(() => null)
  // Only a real diagnosis counts; anything else opens the terminal as before.
  return body && ['nothing_left', 'unmerged_branch', 'remote_branch', 'unknown'].includes(body.kind) ? body : null
}

// repairWorktree restores the worktree from its branch, or removes the session.
export async function repairWorktree(name, action, { discard = false } = {}) {
  const query = `?name=${encodeURIComponent(name)}&action=${action}${discard ? '&discard=1' : ''}`
  const res = await apiFetch('/sessions/repair' + query, { method: 'POST' })
  await requireOK(res, action === 'restore' ? 'Failed to restore the worktree' : 'Failed to remove the session')
  return res.status === 204 ? null : res.json()
}

export async function pruneStaleCleanSessions(days) {
  const suffix = days ? '?days=' + encodeURIComponent(days) : ''
  const res = await apiFetch('/sessions/stale-clean' + suffix, { method: 'DELETE' })
  if (!res.ok) throw new Error(`Failed to clean stale sessions: ${res.status}`)
}

export async function markSessionReviewed(name) {
  const res = await apiFetch('/sessions/reviewed?name=' + encodeURIComponent(name), { method: 'POST' })
  if (!res.ok) throw new Error(`Failed to mark reviewed: ${res.status}`)
}

export async function reviewSession(name, { base = '' } = {}) {
  const res = await apiFetch('/sessions/review?name=' + encodeURIComponent(name), {
    method: 'POST',
    body: JSON.stringify({ base }),
  })
  if (!res.ok) {
    const err = await res.json().catch(() => ({}))
    throw new Error(err.error || 'Session review failed')
  }
  return res.json()
}

export async function pinSession(name) {
  const res = await apiFetch('/sessions/pin?name=' + encodeURIComponent(name), { method: 'POST' })
  await requireOK(res, 'Failed to pin session')
}

export async function unpinSession(name) {
  const res = await apiFetch('/sessions/pin?name=' + encodeURIComponent(name), { method: 'DELETE' })
  await requireOK(res, 'Failed to unpin session')
}

// Done files a session on the Done shelf. Its worktree, branch and tmux stay.
// markSessionDone and dismissSession answer { undo, undo_seconds } when the
// click can be taken back with undoSessionAction.
export async function markSessionDone(name) {
  const res = await apiFetch('/sessions/done?name=' + encodeURIComponent(name), { method: 'POST' })
  await requireOK(res, 'Failed to mark session done')
  return res.json().catch(() => ({}))
}

export async function dismissSession(name) {
  const res = await apiFetch('/sessions/dismiss?name=' + encodeURIComponent(name), { method: 'POST' })
  await requireOK(res, 'Failed to dismiss')
  return res.json().catch(() => ({}))
}

// undoSessionAction answers { restored }. restored is false when the session
// moved on in the meantime; it throws when the undo has expired.
export async function undoSessionAction(name, token) {
  const res = await apiFetch('/sessions/undo?name=' + encodeURIComponent(name) + '&token=' + encodeURIComponent(token), { method: 'POST' })
  if (res.status === 410) throw new Error('Too late to undo')
  await requireOK(res, 'Failed to undo')
  return res.json()
}

// snoozeSession hides a session until `until` (a Date); wakeSession ends it.
export async function snoozeSession(name, until) {
  const res = await apiFetch('/sessions/snooze?name=' + encodeURIComponent(name) + '&until=' + encodeURIComponent(until.toISOString()), { method: 'POST' })
  await requireOK(res, 'Failed to snooze session')
  return res.json()
}

export async function wakeSession(name) {
  const res = await apiFetch('/sessions/snooze?name=' + encodeURIComponent(name), { method: 'DELETE' })
  await requireOK(res, 'Failed to wake session')
}

// setAutoResume chooses whether DevX continues the session's agent when its
// provider quota comes back.
export async function setAutoResume(name, on) {
  const res = await apiFetch('/sessions/auto-resume?name=' + encodeURIComponent(name), { method: on ? 'POST' : 'DELETE' })
  await requireOK(res, 'Failed to change auto-resume')
}

// keepSession reopens a session DevX filed by itself and keeps it out of
// automatic filing.
export async function keepSession(name) {
  const res = await apiFetch('/sessions/keep?name=' + encodeURIComponent(name), { method: 'POST' })
  await requireOK(res, 'Failed to keep session')
}

export async function reopenSession(name) {
  const res = await apiFetch('/sessions/done?name=' + encodeURIComponent(name), { method: 'DELETE' })
  await requireOK(res, 'Failed to reopen session')
}

// markSessionSeen records that the session was opened. A finished turn or a
// new artifact clears; a question or permission request stays until it is
// answered or dismissed. Resolves to { still_flagged }.
export async function markSessionSeen(name) {
  const res = await apiFetch('/sessions/seen?name=' + encodeURIComponent(name), { method: 'POST' })
  await requireOK(res, 'Failed to mark session seen')
  return res.json()
}

export async function renameSession(name, displayName) {
  const params = new URLSearchParams({ name })
  if (displayName != null) params.set('display_name', displayName)
  const res = await apiFetch('/sessions/rename?' + params.toString(), { method: 'POST' })
  if (!res.ok) {
    const err = await res.json().catch(() => ({}))
    throw new Error(err.error || 'Rename failed')
  }
}

export async function login(token) {
  const res = await fetch(base + '/login', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token }),
  })
  if (!res.ok) {
    throw new Error('Invalid token')
  }
  // Store a non-sensitive marker so the app knows to show the session list.
  // The actual auth token lives only in the httpOnly cookie set by the server.
  localStorage.setItem('devx_authed', '1')
}

export async function listWindows(sessionName, { signal } = {}) {
  const cached = windowsCache.get(sessionName)
  const headers = cached?.etag ? { 'If-None-Match': cached.etag } : {}
  const res = await apiFetch('/windows?name=' + encodeURIComponent(sessionName), { signal, headers })
  if (res.status === 304 && cached) {
    return cached.windows.slice()
  }
  const data = await res.json()
  const windows = data.windows || []
  const etag = res.headers?.get?.('ETag') || ''
  if (etag) {
    if (windowsCache.size >= 32) windowsCache.delete(windowsCache.keys().next().value)
    windowsCache.set(sessionName, { etag, windows })
  }
  return windows
}

export async function getActivePane(sessionName) {
  const res = await apiFetch('/active-pane?name=' + encodeURIComponent(sessionName))
  const data = await res.json()
  return data.pane
}

export async function switchWindow(sessionName, windowIndex) {
  await apiFetch(
    '/switch-window?name=' + encodeURIComponent(sessionName) + '&window=' + windowIndex,
    { method: 'POST' }
  )
}

export async function listProjects() {
  const res = await apiFetch('/projects')
  const data = await res.json()
  return { projects: data.projects || [], targets: data.targets || {}, agents: data.agents || {}, no_worktree: data.no_worktree || [], names: data.names || {} }
}

// askProject resolves to the project a prompt seems to be about, or ''. It runs
// while the owner types, so an expired login must not reload the page here.
export async function askProject(prompt, signal) {
  const res = await apiFetch('/projects/guess', { method: 'POST', body: JSON.stringify({ prompt }), signal, ignore401: true })
  if (!res.ok) throw new Error('Could not guess the project')
  return (await res.json()).project || ''
}

// getTidyPlan says what is lying around in a project's main folder. plan is
// null for a project that has no such folder to tidy.
export async function getTidyPlan(project) {
  const res = await apiFetch('/projects/tidy?project=' + encodeURIComponent(project))
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.error || 'Could not check the project folder')
  return data
}

// tidyProject resolves to { branches, warnings, review_prompt, review_name }.
export async function tidyProject(body) {
  const res = await apiFetch('/projects/tidy', { method: 'POST', body: JSON.stringify(body) })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.error || 'Could not tidy the project folder')
  return data
}

export async function getSettings() {
  const res = await apiFetch('/settings')
  if (!res.ok) return { artifact_trigger_key: 'Ctrl+Space', default_session_target: 'host' }
  return res.json()
}

export async function refreshTerminal(sessionName) {
  await apiFetch('/refresh?name=' + encodeURIComponent(sessionName), { method: 'POST' })
}

export async function prewarmTerminal(sessionName) {
  const res = await apiFetch('/terminal/prewarm', {
    method: 'POST',
    body: JSON.stringify({ session: sessionName }),
  })
  await requireOK(res, 'Failed to prewarm terminal')
  return res.json()
}

export async function recordSessionActivity(sessionName, attempt, stillCurrent = () => true) {
  if (serverProtocol >= 1) {
    const res = await apiFetch('/terminal/activity', {
      method: 'POST',
      body: JSON.stringify({ session: sessionName, attempt }),
    })
    try {
      await requireOK(res, 'Terminal frame is not ready')
    } catch (error) {
      error.stage = 'receipt'
      throw error
    }
    return true
  }
  const receiptRes = await apiFetch('/terminal/activity-receipt', {
    method: 'POST',
    body: JSON.stringify({ session: sessionName, attempt }),
  })
  try {
    await requireOK(receiptRes, 'Terminal frame is not ready')
  } catch (error) {
    error.stage = 'receipt'
    throw error
  }
  const { receipt } = await receiptRes.json()
  if (!stillCurrent()) return false
  const res = await apiFetch('/sessions/activity', {
    method: 'POST',
    body: JSON.stringify({ session: sessionName, receipt }),
  })
  try {
    await requireOK(res, 'Failed to record session activity')
  } catch (error) {
    error.stage = 'activity'
    throw error
  }
  return true
}

export async function sendInput(sessionName, text, { submit = false, mode = 'paste-buffer' } = {}) {
  const res = await apiFetch('/terminal/send-input', {
    method: 'POST',
    body: JSON.stringify({ session: sessionName, text, submit, mode }),
  })
  await requireOK(res, 'Failed to send input')
}

async function requireOK(res, fallbackMessage) {
  if (res.ok) return
  const e = await res.json().catch(() => ({}))
  const error = new Error(e.error || fallbackMessage || `Request failed: ${res.status}`)
  error.status = res.status
  throw error
}

export async function sendKeys(sessionName, keys) {
  const res = await apiFetch(
    '/send-keys?name=' + encodeURIComponent(sessionName) + '&keys=' + encodeURIComponent(keys),
    { method: 'POST' }
  )
  await requireOK(res, 'Failed to send keys')
}

// sendLiteral injects text verbatim into the active pane — spaces are preserved.
// Use this for file paths; use sendKeys for named tmux key sequences (C-b, Enter, etc.).
export async function sendLiteral(sessionName, text) {
  const res = await apiFetch(
    '/send-keys?mode=literal&name=' + encodeURIComponent(sessionName) + '&keys=' + encodeURIComponent(text),
    { method: 'POST' }
  )
  await requireOK(res, 'Failed to send text')
}

export async function uploadImage(file, sessionName) {
  const form = new FormData()
  form.append('image', file)
  if (sessionName) form.append('session', sessionName)
  const res = await fetch(base + '/upload-image', {
    method: 'POST',
    credentials: 'same-origin',
    body: form,
  })
  if (res.status === 401) {
    handle401()
    throw new Error('Unauthorized')
  }
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Upload failed')
  }
  return res.json()  // { path: '/Users/.../.devx/uploads/abc123.png' }
}

export async function listArtifacts(sessionName, filters = {}) {
  const params = new URLSearchParams({ session: sessionName })
  for (const [key, value] of Object.entries(filters)) {
    if (value) params.set(key, value)
  }
  const res = await apiFetch('/artifacts?' + params.toString())
  if (!res.ok) throw new Error(`Failed to list artifacts: ${res.status}`)
  const data = await res.json()
  return data.artifacts || []
}

export async function markArtifactsSeen(sessionName) {
  const res = await apiFetch('/artifacts/seen?session=' + encodeURIComponent(sessionName), { method: 'POST' })
  if (!res.ok) throw new Error(`Failed to mark artifacts seen: ${res.status}`)
}

export async function uploadArtifacts(sessionName, files, { title = '', tags = '', retention = 'session', type = '', summary = '' } = {}) {
  const form = new FormData()
  for (const file of files || []) form.append('file', file)
  if (title) form.append('title', title)
  if (tags) form.append('tags', tags)
  if (retention) form.append('retention', retention)
  if (type) form.append('type', type)
  if (summary) form.append('summary', summary)
  const res = await fetch(base + '/artifacts/upload?session=' + encodeURIComponent(sessionName), {
    method: 'POST',
    credentials: 'same-origin',
    body: form,
  })
  if (res.status === 401) {
    handle401()
    throw new Error('Unauthorized')
  }
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Artifact upload failed')
  }
  const data = await res.json()
  return data.artifacts || []
}

export async function createTextArtifact(sessionName, { title, text, format = 'md', tags = '', retention = 'session', type = 'document' }) {
  const form = new FormData()
  form.append('title', title)
  form.append('text', text)
  form.append('format', format)
  form.append('type', type)
  if (tags) form.append('tags', tags)
  if (retention) form.append('retention', retention)
  const res = await fetch(base + '/artifacts/upload?session=' + encodeURIComponent(sessionName), {
    method: 'POST',
    credentials: 'same-origin',
    body: form,
  })
  if (res.status === 401) {
    handle401()
    throw new Error('Unauthorized')
  }
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Artifact creation failed')
  }
  const data = await res.json()
  return data.artifacts || []
}

export async function archiveArtifact(sessionName, id) {
  const res = await apiFetch('/artifacts/archive?session=' + encodeURIComponent(sessionName) + '&id=' + encodeURIComponent(id), { method: 'POST' })
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Artifact archive failed')
  }
  return res.json()
}

export async function removeArtifact(sessionName, id) {
  const res = await apiFetch('/artifacts/item?session=' + encodeURIComponent(sessionName) + '&id=' + encodeURIComponent(id), { method: 'DELETE' })
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Artifact remove failed')
  }
}

export async function clearArtifactFocus(sessionName) {
  const res = await apiFetch('/artifacts/focus?session=' + encodeURIComponent(sessionName), { method: 'DELETE' })
  if (!res.ok) throw new Error(`Failed to clear artifact focus: ${res.status}`)
}

export async function renameArtifact(sessionName, id, patch) {
  const res = await apiFetch('/artifacts/rename?session=' + encodeURIComponent(sessionName) + '&id=' + encodeURIComponent(id), {
    method: 'POST',
    body: JSON.stringify(patch),
  })
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Artifact rename failed')
  }
  return res.json()
}

export async function getShareIntent(id) {
  const res = await apiFetch('/share-intents/' + encodeURIComponent(id))
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Shared content not found')
  }
  return res.json()
}

export async function commitShareIntent(id, payload) {
  const res = await apiFetch('/share-intents/' + encodeURIComponent(id), {
    method: 'POST',
    body: JSON.stringify(payload),
  })
  if (!res.ok) {
    const e = await res.json().catch(() => ({}))
    throw new Error(e.error || 'Failed to create artifact from shared content')
  }
  const data = await res.json()
  return data.artifacts || []
}

export async function getUsage() {
  const res = await apiFetch('/usage')
  await requireOK(res, 'Failed to load provider usage')
  return res.json()
}

// refreshUsage triggers a live Redline refresh. The backend ALWAYS returns
// the Usage shape in the body — even on 202 (throttled), 404 (disabled), and
// 502 (rejected token) — so this deliberately does not throw on those status
// codes; callers get a Usage object to render regardless of outcome.
export async function refreshUsage() {
  const res = await apiFetch('/usage/refresh', { method: 'POST' })
  const data = await res.json().catch(() => null)
  if (!data) throw new Error(`Failed to refresh usage: ${res.status}`)
  return { usage: data, status: res.status, retryAfter: Number(res.headers.get('Retry-After')) || 0 }
}

export function isLoggedIn() {
  return !!localStorage.getItem('devx_authed')
}

// subscribeToEvents opens an SSE connection to /api/events and registers
// handlers for each named event type in the handlers map.
// Example: subscribeToEvents({ show: fn, flag: fn }, { sinceId, sinceEpoch, onOpen, onError, onMeta })
// Returns a cleanup function that closes the connection.
export function subscribeToEvents(handlers, options = {}) {
  const params = new URLSearchParams()
  if (options.sinceId != null && Number.isInteger(options.sinceId) && options.sinceId >= 0) {
    params.set('since_id', String(options.sinceId))
  }
  if (options.sinceEpoch) {
    params.set('since_epoch', String(options.sinceEpoch))
  }
  const url = params.size ? '/api/events?' + params.toString() : '/api/events'
  const es = new EventSource(url, { withCredentials: true })
  let closed = false
  es.onopen = () => { if (!closed) options.onOpen?.() }
  es.onerror = () => { if (!closed) options.onError?.() }
  es.addEventListener('ready', (e) => {
    if (closed) return
    try {
      const meta = JSON.parse(e.data)
      if (meta && typeof meta === 'object') options.onMeta?.(meta)
    } catch { /* ignore malformed ready metadata */ }
    if (!closed) options.onOpen?.()
  })
  for (const [event, fn] of Object.entries(handlers)) {
    es.addEventListener(event, (e) => {
      if (closed) return
      if (typeof e?.lastEventId === 'string' && /^\d+$/.test(e.lastEventId)) {
        options.onMeta?.({ seq: Number(e.lastEventId) })
      }
      try {
        if (!closed) fn(JSON.parse(e.data))
      } catch { /* ignore malformed events */ }
    })
  }
  return () => {
    closed = true
    es.close()
  }
}


export async function getPiChat(sessionName, windowIndex, { signal, probe = false, maxMessages = 40, toolSummary = true } = {}) {
  const params = new URLSearchParams({ name: sessionName, window: String(windowIndex) })
  if (probe) params.set('probe', '1')
  else {
    if (maxMessages) params.set('max_messages', String(maxMessages))
    if (toolSummary) params.set('tool_summary', '1')
  }
  const res = await apiFetch('/pi-chat?' + params, { signal })
  await requireOK(res, 'Could not discover Pi Chat')
  return res.json()
}
