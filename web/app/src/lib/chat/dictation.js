// Voice dictation for the chat composer: records the microphone, streams
// 24 kHz mono 16-bit PCM to DevX (which relays it to OpenAI), and reports
// levels for the waveform, live text and one final result.

import { isDesktop } from '../desktopBridge.js'

export const DICTATION_MAX_SECONDS = 120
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
export function insertDictation(value, text, start = value.length, end = start) {
  const before = value.slice(0, start), after = value.slice(end)
  const lead = before && !/\s$/.test(before) ? ' ' : ''
  const trail = after && !/^[\s.,;:!?)]/.test(after) ? ' ' : ''
  return { value: before + lead + text + trail + after, caret: (before + lead + text).length }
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

/**
 * Opens the microphone; call it from a click. Resolves to { flush, close }.
 * Aborting the signal releases the microphone however far this has got.
 */
export async function openMicrophone(onAudio, onLost, signal) {
  let stream, context, closed = false
  const close = () => {
    closed = true
    stream?.getTracks().forEach(track => track.stop())
    if (context && context.state !== 'closed') context.close().catch(() => {})
  }
  const stillWanted = () => { if (closed) throw new Error('cancelled') }
  signal?.addEventListener('abort', close)
  try {
    try { context = newContext({ sampleRate: 24000 }) } catch { context = newContext() }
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
 * Records one dictation. Returns { stop, cancel }.
 * onPhase('recording' | 'transcribing'), onLevel(0–1), onPartial(text), and
 * onDone once: { text }, { error } or null when cancelled.
 */
export function startDictation({ onPhase, onLevel, onPartial, onDone }, deps = {}) {
  const open = deps.openMicrophone ?? openMicrophone
  const Socket = deps.WebSocket ?? WebSocket
  const opening = new AbortController()
  let phase = 'starting', socket, microphone, limit, queued = [], queuedBytes = 0, stopSent = false

  function releaseMicrophone() {
    clearTimeout(limit)
    opening.abort()
    microphone?.close()
    microphone = null
  }
  function finish(result) {
    if (phase === 'done') return
    phase = 'done'
    queued = []
    releaseMicrophone()
    socket?.close()
    onDone(result)
  }
  const fail = kind => finish({ error: DICTATION_ERRORS[kind] || DICTATION_ERRORS.failed })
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
  async function stop() {
    if (phase === 'starting') return finish(null)
    if (phase !== 'recording') return
    phase = 'transcribing'
    onPhase(phase)
    await microphone.flush()
    if (phase !== 'transcribing') return
    releaseMicrophone()
    limit = setTimeout(() => fail('failed'), TRANSCRIBE_TIMEOUT)
    stopSent = true
    send('stop')
  }
  function connect() {
    socket = new Socket(location.origin.replace(/^http/, 'ws') + '/api/dictation/live')
    socket.onopen = () => { const waiting = queued; queued = []; waiting.forEach(send) }
    socket.onclose = () => fail('failed')
    socket.onmessage = event => {
      if (phase === 'done') return
      let message
      try { message = JSON.parse(event.data) } catch { return fail('failed') }
      if (typeof message.partial === 'string') onPartial(message.partial)
      else if (typeof message.text === 'string') finish({ text: message.text })
      else fail(message.error)
    }
  }

  open((audio, rms) => {
    if (stopSent || !['recording', 'transcribing'].includes(phase)) return
    send(audio)
    if (phase === 'recording') onLevel(levelFromRMS(rms))
  }, () => fail('capture'), opening.signal).then(opened => {
    // Permission can arrive after the owner has cancelled.
    if (phase !== 'starting') return opened.close()
    microphone = opened
    phase = 'recording'
    limit = setTimeout(stop, DICTATION_MAX_SECONDS * 1000)
    connect()
    onPhase(phase)
  }).catch(error => fail(['NotAllowedError', 'SecurityError'].includes(error?.name) ? 'permission' : 'capture'))

  return { stop, cancel: () => finish(null) }
}
