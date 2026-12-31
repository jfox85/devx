// Voice dictation for the chat composer: records the microphone, streams
// 24 kHz mono 16-bit PCM to DevX (which relays it to OpenAI), and reports
// levels for the waveform, live text and one final result.

import { isDesktop } from '../desktopBridge.js'

export const DICTATION_MAX_SECONDS = 600
/** The countdown to the limit is shown for this long. */
export const DICTATION_WARN_SECONDS = 30
const MAX_BUFFERED = 1024 * 1024
// 15 seconds of audio, which is also what the server holds while connecting.
const MAX_QUEUED = 24000 * 2 * 15
const START_TIMEOUT = 5000
const FLUSH_TIMEOUT = 250
// A little over the server's own limit, for a connection that died silently.
const TRANSCRIBE_TIMEOUT = 40_000

export const DICTATION_ERRORS = {
  permission: 'Allow microphone access for this site in your browser, then try again.',
  capture: 'Couldn’t record. Check your microphone and try again.',
  silence: 'No speech detected. Try again.',
  busy: 'Too many recordings in the last minute. Try again shortly.',
  failed: 'Couldn’t transcribe. Check your connection and try again.',
  partial: 'Dictation was cut off. The words heard so far were kept, but the end may be missing.',
}

// Cleaning up is a choice kept in this browser. It sends names from the recent
// conversation to OpenAI, so it is off until the owner chooses one.
const CLEANUP_KEY = 'devx_dictation_cleanup'
export const CLEANUPS = [
  { mode: '', label: 'As spoken', title: 'Keep the words as they were heard', sends: '' },
  { mode: 'names', label: 'Fix names', title: 'Correct misheard names only.', sends: 'Sends OpenAI names from your messages, draft and projects.' },
  { mode: 'rewrite', label: 'Tidy', title: 'Take out fillers and fix punctuation and names, in your own words, to fit the text at the cursor.', sends: 'Sends OpenAI your draft near the cursor, and names from your messages, draft and projects.' },
]
const knownCleanup = mode => (CLEANUPS.some(choice => choice.mode === mode) ? mode : '')
export function loadCleanup() {
  try { return knownCleanup(localStorage.getItem(CLEANUP_KEY)) } catch { return '' }
}
export function saveCleanup(mode) {
  try { localStorage.setItem(CLEANUP_KEY, mode) } catch { /* applies to this recording only */ }
  for (const listener of cleanupListeners) listener(mode)
}
const cleanupListeners = new Set()
/** A Svelte store of the choice, for menus that stay open while it changes. */
export const dictationCleanup = {
  subscribe(listener) { cleanupListeners.add(listener); listener(loadCleanup()); return () => cleanupListeners.delete(listener) },
  set: saveCleanup,
}
// Chosen in another tab.
if (typeof window !== 'undefined') window.addEventListener('storage', event => { if (!event.key || event.key === CLEANUP_KEY) for (const listener of cleanupListeners) listener(loadCleanup()) })

/**
 * What a draft becomes when its cleaned up words go back to those spoken, or
 * null when they, or the text before them, have changed since.
 */
export function restoreSpoken(draft, { head, spoken }) {
  return draft.startsWith(head) ? spoken + draft.slice(head.length) : null
}

/**
 * Results that came when their conversation was not open, by its id. The words
 * are in its draft; this is for the notice and the way back.
 */
export const dictatedElsewhere = new Map()

/** What to tell the owner about a result, if anything. */
export function dictationNotice(result) {
  if (result?.error) return result.error
  if (result?.unchanged) return 'Couldn’t clean up the text. These are the words as spoken.'
  if (result?.check) return 'Tidying added or dropped a “no” or “not”. Check the text before you send it.'
  return ''
}

/**
 * What clean up is told: the conversation, for the names in it, and the text on
 * each side of the cursor, so that the words fit there.
 */
export function cleanupContext(messages, draft, at = draft.length) {
  return { context: dictationContext(messages, draft), before: draft.slice(0, at).slice(-4000), after: draft.slice(at, at + 1000) }
}

/**
 * Recent conversation text, oldest first, for the names in it. DevX removes
 * credentials and then shortens it, so messages go whole: a cut could hide what
 * a secret is.
 */
export function dictationContext(messages, draft = '') {
  let left = 36_000 // with the text at the cursor, within the server's message limit, however it is encoded
  const parts = []
  const add = text => { if (text && text.length <= left) { parts.unshift(text); left -= text.length + 1; return true } }
  add(draft)
  for (const message of [...(messages || [])].reverse()) {
    if (!['user', 'assistant'].includes(message?.role) || message.subagent_notice || !message.text) continue
    if (add(message.role + ': ' + message.text)) continue
    // The end of a long one, in whole lines.
    const end = message.text.slice(-Math.max(0, left - 100)), line = end.indexOf('\n')
    if (left > 1000 && line >= 0) add(message.role + ': ' + end.slice(line + 1))
    break
  }
  return parts.join('\n')
}

// Resamples to 24 kHz, since a browser may refuse to run the audio graph at
// that rate: each output sample is the average of the stretch of input it
// covers, which also works for slower inputs such as 16 kHz headsets. Posts
// 50 ms at a time with its loudness, and what is left when told to flush.
export const WORKLET = `
registerProcessor('devx-dictation', class extends AudioWorkletProcessor {
  constructor() {
    super()
    this.step = sampleRate / 24000
    this.sum = 0; this.covered = 0
    this.out = new Int16Array(1200); this.length = 0; this.energy = 0
    this.port.onmessage = () => { this.post(); this.port.postMessage({ flushed: true }) }
  }
  post() {
    if (!this.length) return
    const audio = this.out.slice(0, this.length).buffer
    this.port.postMessage({ audio, rms: Math.sqrt(this.energy / this.length) }, [audio])
    this.length = 0; this.energy = 0
  }
  process(inputs) {
    const channels = inputs[0]
    if (!channels.length) return true
    for (let i = 0; i < channels[0].length; i++) {
      let sample = 0
      for (const channel of channels) sample += channel[i]
      sample /= channels.length
      for (let left = 1; left > 1e-9;) {
        const part = Math.min(left, this.step - this.covered)
        this.sum += sample * part; this.covered += part; left -= part
        if (this.step - this.covered > 1e-9) continue
        const value = Math.max(-1, Math.min(1, this.sum / this.step))
        this.sum = 0; this.covered = 0
        this.energy += value * value
        this.out[this.length++] = value * 32767
        if (this.length === this.out.length) this.post()
      }
    }
    return true
  }
})`

/**
 * Loudness as a 0–1 bar height, from -50 to -6 dB. The curve spreads out normal
 * speech, which would otherwise sit at full height and look like a solid block.
 */
export function levelFromRMS(rms) {
  if (!(rms > 0)) return 0
  return Math.max(0, Math.min(1, (20 * Math.log10(rms) + 50) / 44)) ** 1.8
}

/** Puts dictated text at the selection, spaced from the words around it. */
export function insertDictation(value, text, at = value.length) {
  let before = value.slice(0, at)
  const after = value.slice(at)
  // Tidied words can start with the punctuation that the text before them lacks.
  // That goes right after the last word; .env and :8080 do not.
  const joins = /^[.,;:!?]+(\s|$)/.test(text)
  if (joins) before = before.replace(/[^\S\n]+$/, '')
  const lead = before && !joins && !/[\s([{]$/.test(before) ? ' ' : ''
  const trail = after && !/^[\s.,;:!?)\]}]/.test(after) ? ' ' : ''
  const head = before + lead + text
  return { value: head + trail + after, caret: head.length }
}

/**
 * A result put into a draft: { value, caret, cleaned }. cleaned is for
 * restoreSpoken, or null when the words are as spoken.
 */
export function placeDictation(draft, result, at) {
  const next = insertDictation(draft, result.text, at)
  if (!result.original) return { ...next, cleaned: null }
  const spoken = insertDictation(draft, result.original, at)
  return { ...next, cleaned: { head: next.value.slice(0, next.caret), spoken: spoken.value.slice(0, spoken.caret) } }
}

/** The desktop shell has no route for the audio stream, so it has no mic. */
export function dictationSupported() {
  return !isDesktop() && typeof navigator !== 'undefined' && !!navigator.mediaDevices?.getUserMedia
    && typeof AudioContext !== 'undefined' && typeof AudioWorkletNode !== 'undefined' && typeof WebSocket !== 'undefined'
}

function newContext(options) {
  const context = new AudioContext(options)
  // Asked for at once, while the click still counts: iOS needs that.
  context.resume().catch(() => {})
  return context
}

function within(promise, ms) {
  let timer
  return Promise.race([promise, new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('timed out')), ms) })]).finally(() => clearTimeout(timer))
}

// Settles when the microphone in use, if any, is let go. Opening a second one
// meanwhile can end the first, or fail, on phones and Bluetooth headsets.
let microphoneFree = null

/**
 * Opens the microphone; call it from a click. Resolves to { flush, close }.
 * close(true) plays a short falling tone: the recording ended by itself. It uses
 * the audio that the click allowed, since a new one may stay silent.
 * Aborting the signal releases the microphone however far this has got.
 */
export async function openMicrophone(onAudio, onLost, signal) {
  let stream, context, closed = false
  const close = sound => {
    // Every time: the stream can arrive after the first call.
    stream?.getTracks().forEach(track => track.stop())
    if (closed) return
    closed = true
    if (!context || context.state === 'closed') return
    const end = () => { context.close().catch(() => {}) }
    if (sound !== true) return end()
    try {
      const at = context.currentTime, tone = context.createOscillator(), volume = context.createGain()
      tone.frequency.setValueAtTime(660, at)
      tone.frequency.setValueAtTime(440, at + 0.12)
      volume.gain.setValueAtTime(0.12, at)
      volume.gain.exponentialRampToValueAtTime(0.001, at + 0.3)
      tone.connect(volume).connect(context.destination)
      tone.start(at)
      tone.stop(at + 0.3)
    } catch { /* the screen says so too */ }
    setTimeout(end, 500)
  }
  const stillWanted = () => { if (closed) throw new Error('cancelled') }
  signal?.addEventListener('abort', () => close())
  try {
    try { context = newContext({ sampleRate: 24000 }) } catch { context = newContext() }
    if (microphoneFree) {
      await within(microphoneFree, 1000).catch(() => {})
      stillWanted()
    }
    stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } })
    stillWanted()
    let source
    try { source = context.createMediaStreamSource(stream) } catch {
      // Firefox cannot connect a microphone to a graph at another rate.
      context.close().catch(() => {})
      context = newContext()
      source = context.createMediaStreamSource(stream)
    }
    const url = URL.createObjectURL(new Blob([WORKLET], { type: 'text/javascript' }))
    try { await within(context.audioWorklet.addModule(url), START_TIMEOUT) } finally { URL.revokeObjectURL(url) }
    stillWanted()
    const node = new AudioWorkletNode(context, 'devx-dictation', { numberOfOutputs: 1 })
    let flushed = () => {}
    node.port.onmessage = ({ data }) => {
      if (data.flushed) flushed()
      else if (!closed) onAudio(data.audio, data.rms)
    }
    // The node outputs silence; connecting it keeps the graph running.
    source.connect(node).connect(context.destination)
    stream.getAudioTracks()[0]?.addEventListener('ended', () => { if (!closed) onLost() })
    await within(context.resume(), START_TIMEOUT)
    stillWanted()
    // Delivers the last words still on their way, then resolves.
    const flush = () => within(new Promise(resolve => { flushed = resolve; node.port.postMessage('flush') }), FLUSH_TIMEOUT).catch(() => {})
    return { flush, close }
  } catch (error) {
    close()
    throw error
  }
}

/**
 * Records one dictation. Returns { stop, cancel, skipCleanup, setCleanup }.
 * onPhase('recording' | 'transcribing' | 'fixing'), onLevel(0–1),
 * onPartial(text), and onDone once: { text }, { error }, both when only some
 * of the words arrived, { discarded } with the words heard when cancelled, or
 * null when there were none.
 * With a cleanup, context() (see cleanupContext) is sent along, and text that
 * was changed comes with the original. unchanged says that cleaning up failed,
 * and check that a "not" came or went. stop(true) says that the owner did not
 * end the recording.
 */
export function startDictation({ onPhase, onLevel, onPartial, onDone, cleanup = '', context = () => ({ context: '' }) }, deps = {}) {
  const open = deps.openMicrophone ?? openMicrophone
  const Socket = deps.WebSocket ?? WebSocket
  const opening = new AbortController()
  let released = () => {}
  let phase = 'starting', socket, microphone, limit, queued = [], queuedBytes = 0, stopSent = false
  let heard = '', transcript = '', contextSent = false

  function releaseMicrophone(sound) {
    clearTimeout(limit)
    if (microphone) microphone.close(sound)
    else opening.abort()
    microphone = null
    released()
  }
  function finish(result) {
    if (phase === 'done') return
    const cutOff = phase === 'recording' && !!result && !result.discarded
    phase = 'done'
    queued = []
    releaseMicrophone(cutOff)
    socket?.close()
    onDone(result)
  }
  // Never lose words that already arrived.
  function fail(kind) {
    if (transcript) finish({ text: transcript, unchanged: true })
    else if (heard.trim()) finish({ text: heard.trim(), error: DICTATION_ERRORS.partial })
    else finish({ error: DICTATION_ERRORS[kind] || DICTATION_ERRORS.failed })
  }
  function sendContext() {
    if (!cleanup || contextSent || stopSent || !socket) return
    contextSent = true
    send(JSON.stringify(context()))
  }
  function send(data) {
    if (phase === 'done') return
    if (socket?.readyState === 1) {
      if (socket.bufferedAmount > MAX_BUFFERED) return fail('failed')
      socket.send(data)
    } else {
      queuedBytes += data.byteLength ?? 0
      if (queuedBytes > MAX_QUEUED) return fail('failed')
      queued.push(data)
    }
  }
  async function stop(byItself) {
    if (phase === 'starting') return finish(null)
    if (phase !== 'recording') return
    phase = 'transcribing'
    onPhase(phase)
    await microphone.flush()
    if (phase !== 'transcribing') return
    releaseMicrophone(byItself === true)
    limit = setTimeout(() => fail('failed'), TRANSCRIBE_TIMEOUT)
    stopSent = true
    send(cleanup ? 'stop+' + cleanup : 'stop')
  }
  function connect() {
    socket = new Socket(location.origin.replace(/^http/, 'ws') + '/api/dictation/live')
    socket.onopen = () => { const waiting = queued; queued = []; waiting.forEach(send) }
    sendContext() // before any audio, so its names are listened for
    socket.onclose = () => fail('failed')
    socket.onmessage = event => {
      if (phase === 'done') return
      let message
      try { message = JSON.parse(event.data) } catch { return fail('failed') }
      if (typeof message.partial === 'string') onPartial(heard = message.partial)
      else if (typeof message.transcript === 'string') {
        clearTimeout(limit)
        limit = setTimeout(() => fail('failed'), TRANSCRIBE_TIMEOUT)
        onPartial(transcript = message.transcript)
        onPhase('fixing')
      }
      else if (typeof message.text === 'string') {
        finish({ text: message.text, ...(transcript && transcript !== message.text && { original: transcript }), ...(message.cleanup === 'failed' && { unchanged: true }), ...(message.cleanup === 'check' && { check: true }) })
      }
      else fail(message.error)
    }
  }

  open((audio, rms) => {
    if (stopSent || !['recording', 'transcribing'].includes(phase)) return
    send(audio)
    if (phase === 'recording') onLevel(levelFromRMS(rms))
    // Once it is stopping, a lost microphone changes nothing: what it heard counts.
  }, () => { if (phase === 'recording') fail('capture') }, opening.signal).then(opened => {
    // Permission can arrive after the owner has cancelled.
    if (phase !== 'starting') return opened.close()
    microphone = opened
    const free = microphoneFree = new Promise(resolve => { released = resolve })
    free.then(() => { if (microphoneFree === free) microphoneFree = null })
    phase = 'recording'
    limit = setTimeout(() => stop(true), DICTATION_MAX_SECONDS * 1000)
    connect()
    onPhase(phase)
  }).catch(error => fail(['NotAllowedError', 'SecurityError'].includes(error?.name) ? 'permission' : 'capture'))

  return {
    stop,
    cancel() {
      const words = transcript || heard.trim()
      finish(words ? { discarded: words } : null)
    },
    /** Take the words as spoken instead of waiting. */
    skipCleanup() { if (transcript) finish({ text: transcript }) },
    setCleanup(mode) { cleanup = mode; sendContext() },
  }
}
