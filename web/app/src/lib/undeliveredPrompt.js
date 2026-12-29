// Prompts DevX could not hand to a new session's agent. They wait here, by
// session name, until that session's composer shows them. Kept in
// sessionStorage so a reload does not lose the prompt.
//
// A prompt is held from the moment its start is requested, so a reload in the
// middle of a slow start still has it. A held prompt is not shown anywhere:
// the start may yet deliver it. It is offered to the composer only once the
// start reports that it could not.

const KEY = 'devx_undelivered_prompts_v1'
// How long a held prompt is kept for a start nobody is following any more.
const HELD_FOR_MS = 30 * 60_000

// The prompt as the composer shows it. The composer holds only text, so files
// that came with the prompt are named by where the agent can read them.
const withFiles = (prompt, files) => files?.length ? `${prompt}\n\nAttached files:\n${files.join('\n')}` : prompt

// File contents stay in this page: they could fill the browser's storage.
// again.fileCount still tells a reloaded page that there were some.
function storable(entry) {
  if (!entry.again?.files) return entry
  const { files: _files, ...again } = entry.again
  return { ...entry, again }
}

export function createUndeliveredPrompts(storage, announce = () => {}, now = () => Date.now(), key = KEY) {
  // name -> { prompt, held?, at?, unconfirmed? }. Older pages stored a bare string.
  let entries = {}
  try {
    const parsed = JSON.parse(storage?.getItem(key) || '{}')
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      for (const [name, value] of Object.entries(parsed)) {
        if (typeof value === 'string') entries[name] = { prompt: value }
        else if (value && typeof value.prompt === 'string') entries[name] = value
      }
    }
  } catch { entries = {} }

  function save() {
    try {
      if (Object.keys(entries).length) storage?.setItem(key, JSON.stringify(Object.fromEntries(Object.entries(entries).map(([name, entry]) => [name, storable(entry)]))))
      else storage?.removeItem(key)
    } catch { /* still held in memory for this page */ }
  }

  function drop(name) {
    if (!(name in entries)) return
    const { [name]: _dropped, ...rest } = entries
    entries = rest
    save()
  }

  const offered = name => (entries[name] && !entries[name].held && !entries[name].retracted && !entries[name].failed ? entries[name] : null)

  return {
    // get is the prompt waiting to be shown in this session's composer.
    get: name => offered(name)?.prompt || '',
    // unconfirmed: DevX does not know whether the agent got this prompt, so
    // sending it again may repeat it.
    unconfirmed: name => !!offered(name)?.unconfirmed,
    // hold keeps a prompt while its start is in progress.
    // details (title, again) are what a retry needs if the start fails.
    hold(name, prompt, details = {}) {
      if (!name || !prompt) return
      entries = { ...entries, [name]: { prompt, held: true, at: now(), ...details } }
      save()
    },
    // fail keeps the prompt of a start whose session was never made, until
    // the owner retries or discards it (clear).
    fail(name, error) {
      const entry = entries[name]
      if (!entry) return
      const { held: _held, at: _at, ...rest } = entry
      entries = { ...entries, [name]: { ...rest, failed: true, error } }
      save()
    },
    // failures lists those starts, for showing them again after a reload.
    failures: () => Object.entries(entries).filter(([, entry]) => entry.failed).map(([name, { failed: _failed, ...rest }]) => ({ name, ...rest })),
    // pending lists the held prompts, for resuming their starts after a reload.
    pending: () => Object.entries(entries).filter(([, entry]) => entry.held && !entry.sentByOwner).map(([name, { prompt, title, again }]) => ({ name, prompt, ...(title && { title }), ...(again && { again }) })),
    // set offers a prompt to the session's composer.
    set(name, prompt, { unconfirmed = false, files } = {}) {
      if (!name || !prompt) return
      // The owner already sent it while the start was still trying.
      if (entries[name]?.sentByOwner && entries[name].prompt === prompt) { drop(name); return }
      const text = withFiles(prompt, files)
      entries = { ...entries, [name]: unconfirmed ? { prompt: text, unconfirmed: true } : { prompt: text } }
      save()
      announce(name)
    },
    clear: drop,
    // retract: the agent got this prompt after all. A composer may already
    // have copied it into its draft, so the text is remembered until that
    // composer has taken it back out (it may not be on screen now).
    // files must be those it was handed back with.
    retract(name, prompt, { files } = {}) {
      if (!name || !prompt) return
      entries = { ...entries, [name]: { prompt: withFiles(prompt, files), retracted: true } }
      save()
      announce(name)
    },
    // takeBack reports whether draft is exactly a retracted prompt, once.
    takeBack(name, draft) {
      const entry = entries[name]
      if (!entry?.retracted || entry.prompt.trim() !== String(draft || '').trim()) return false
      drop(name)
      return true
    },
    // sent: the owner sent this text in that session. If it is the waiting
    // prompt, nothing waits any more.
    sent(name, text) {
      const entry = entries[name]
      if (!entry || entry.prompt.trim() !== String(text || '').trim()) return
      // A held prompt is remembered as sent, so the start's later report
      // does not hand it back; an offered one is simply done.
      if (entry.held) { entries = { ...entries, [name]: { ...entry, sentByOwner: true } }; save() }
      else drop(name)
    },
    // prune drops prompts whose session is gone. Call it only with a complete
    // list. A held prompt belongs to a session that may not be listed yet, so
    // it is kept until its start has clearly been abandoned.
    prune(names) {
      const alive = new Set(names)
      const kept = Object.fromEntries(Object.entries(entries).filter(([name, entry]) =>
        entry.failed ? true : entry.held ? now() - (entry.at || 0) < HELD_FOR_MS : alive.has(name)))
      if (Object.keys(kept).length === Object.keys(entries).length) return
      entries = kept
      save()
    },
  }
}

// The event a composer listens for to pick up a prompt that arrived while it
// was already on screen.
export const UNDELIVERED_PROMPT_EVENT = 'devx:undelivered-prompt'

function browserStorage() {
  try { return globalThis.sessionStorage } catch { return null }
}

function announce(name) {
  globalThis.window?.dispatchEvent?.(new CustomEvent(UNDELIVERED_PROMPT_EVENT, { detail: { name } }))
}

// Local list pruning and status requests must never see worker drafts.
export const undeliveredPrompts = createUndeliveredPrompts(browserStorage(), announce)
export const managedPrompts = createUndeliveredPrompts(browserStorage(), announce, Date.now, 'devx_managed_prompts_v1')
