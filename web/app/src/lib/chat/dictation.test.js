import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DICTATION_ERRORS, DICTATION_MAX_SECONDS, WORKLET, insertDictation, levelFromRMS, openMicrophone, startDictation } from './dictation.js'

class FakeSocket {
  constructor(url) { this.url = url; this.readyState = 0; this.bufferedAmount = 0; this.sent = []; FakeSocket.last = this }
  send(data) { this.sent.push(data) }
  close() { this.readyState = 3 }
  open() { this.readyState = 1; this.onopen() }
  reply(message) { this.onmessage({ data: JSON.stringify(message) }) }
}

function record() {
  const mic = { closed: 0, tail: null }
  const calls = { phases: [], levels: [], partials: [], done: [] }
  const session = startDictation({
    onPhase: phase => calls.phases.push(phase),
    onLevel: level => calls.levels.push(level),
    onPartial: text => calls.partials.push(text),
    onDone: result => calls.done.push(result),
  }, {
    WebSocket: FakeSocket,
    openMicrophone: (onAudio, onLost, signal) => new Promise((resolve, reject) => {
      const opened = { close: () => { mic.closed++ }, flush: async () => { if (mic.tail) onAudio(mic.tail, 0.1) } }
      Object.assign(mic, { onAudio, onLost, signal, refuse: name => reject(Object.assign(new Error(name), { name })), allow: () => resolve(opened) })
    }),
  })
  return { session, mic, calls }
}
const settle = async () => { for (let i = 0; i < 5; i++) await Promise.resolve() }

beforeEach(() => { vi.useFakeTimers(); FakeSocket.last = null })
afterEach(() => vi.useRealTimers())

describe('startDictation', () => {
  it('keeps audio recorded before the socket opens, then returns the transcript', async () => {
    const { session, mic, calls } = record()
    mic.allow(); await settle()
    mic.onAudio('one', 0.1)
    const socket = FakeSocket.last
    expect(socket.url).toMatch(/^ws.*\/api\/dictation\/live$/)
    socket.open()
    mic.onAudio('two', 0.1)
    socket.reply({ partial: 'hel' })
    mic.tail = 'last words'
    session.stop(); await settle()
    expect(mic.closed).toBe(1)
    mic.onAudio('too late', 0.1)
    expect(socket.sent).toEqual(['one', 'two', 'last words', 'stop'])
    socket.reply({ text: 'hello' })
    socket.onclose()
    expect(calls).toMatchObject({ phases: ['recording', 'transcribing'], partials: ['hel'], done: [{ text: 'hello' }] })
    expect(calls.levels).toHaveLength(2)
  })
  it('cancels without asking for a transcript', async () => {
    const { session, mic, calls } = record()
    mic.allow(); await settle()
    FakeSocket.last.open()
    session.cancel()
    expect(FakeSocket.last.sent).toEqual([])
    expect(FakeSocket.last.readyState).toBe(3)
    expect(mic.closed).toBe(1)
    expect(calls.done).toEqual([null])
  })
  it('releases a microphone allowed after cancelling', async () => {
    const { session, mic, calls } = record()
    session.cancel()
    expect(mic.signal.aborted).toBe(true)
    mic.allow(); await settle()
    expect(mic.closed).toBe(1)
    expect(FakeSocket.last).toBeNull()
    expect(calls.done).toEqual([null])
  })
  it('explains a refused microphone, a lost one and a lost connection', async () => {
    const refused = record()
    refused.mic.refuse('NotAllowedError'); await settle()
    expect(refused.calls.done).toEqual([{ error: DICTATION_ERRORS.permission }])
    const lost = record()
    lost.mic.allow(); await settle(); lost.mic.onLost()
    expect(lost.calls.done).toEqual([{ error: DICTATION_ERRORS.capture }])
    const offline = record()
    offline.mic.allow(); await settle(); FakeSocket.last.onclose()
    expect(offline.calls.done).toEqual([{ error: DICTATION_ERRORS.failed }])
    expect(offline.mic.closed).toBe(1)
  })
  it('finishes by itself at the time limit', async () => {
    const { mic, calls } = record()
    mic.allow(); await settle()
    FakeSocket.last.open()
    vi.advanceTimersByTime(DICTATION_MAX_SECONDS * 1000); await settle()
    expect(calls.phases).toEqual(['recording', 'transcribing'])
    expect(FakeSocket.last.sent).toEqual(['stop'])
  })
  it('gives up when no transcript comes, or when it never connects', async () => {
    const silent = record()
    silent.mic.allow(); await settle()
    FakeSocket.last.open()
    silent.session.stop(); await settle()
    vi.advanceTimersByTime(41_000)
    expect(silent.calls.done).toEqual([{ error: DICTATION_ERRORS.failed }])
    const stuck = record()
    stuck.mic.allow(); await settle()
    for (let i = 0; i < 400; i++) stuck.mic.onAudio(new ArrayBuffer(2400), 0.1)
    expect(stuck.calls.done).toEqual([{ error: DICTATION_ERRORS.failed }])
    expect(stuck.mic.closed).toBe(1)
  })
})

describe('openMicrophone', () => {
  let contexts, track, allow
  beforeEach(() => {
    contexts = []; track = { stop: vi.fn(), addEventListener() {} }
    vi.stubGlobal('AudioContext', class {
      constructor(options) { this.state = 'suspended'; this.options = options; contexts.push(this) }
      resume() { this.resumed = true; return new Promise(() => {}) }
      close() { this.state = 'closed'; return Promise.resolve() }
      createMediaStreamSource() { return { connect: node => node } }
      audioWorklet = { addModule: () => Promise.resolve() }
    })
    vi.stubGlobal('AudioWorkletNode', class { port = {}; connect() {} })
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: () => new Promise(resolve => { allow = () => resolve({ getTracks: () => [track], getAudioTracks: () => [track] }) }) } })
  })
  afterEach(() => vi.unstubAllGlobals())
  it('starts audio before asking for permission, as iOS needs', () => {
    openMicrophone(() => {}, () => {}).catch(() => {})
    expect(contexts[0].resumed).toBe(true)
  })
  it('releases the microphone when cancelled at any point while starting', async () => {
    for (const cancelFirst of [true, false]) {
      track.stop.mockClear()
      const abort = new AbortController()
      const opening = openMicrophone(() => {}, () => {}, abort.signal)
      opening.catch(() => {})
      if (cancelFirst) abort.abort()
      allow(); await settle(); await settle()
      // Now stuck in resume(), which never settles.
      if (!cancelFirst) { expect(track.stop).not.toHaveBeenCalled(); abort.abort() }
      expect(track.stop).toHaveBeenCalled()
      expect(contexts.at(-1).state).toBe('closed')
    }
  })
  it('gives up, releasing the microphone, when audio never starts', async () => {
    const opening = openMicrophone(() => {}, () => {})
    const failed = expect(opening).rejects.toThrow('timed out')
    allow(); await settle(); await settle()
    await vi.advanceTimersByTimeAsync(6000)
    await failed
    expect(track.stop).toHaveBeenCalled()
  })
})

describe('the audio worklet', () => {
  // Runs a tone through the real processor, in the browser's 128-sample steps.
  function run(rate, seconds, hz = 440) {
    let Processor
    const posts = []
    class Base { port = { postMessage: message => posts.push(message) } }
    new Function('registerProcessor', 'AudioWorkletProcessor', 'sampleRate', WORKLET)((_, value) => { Processor = value }, Base, rate)
    const processor = new Processor()
    for (let at = 0; at < rate * seconds; at += 128) {
      processor.process([[Float32Array.from({ length: Math.min(128, rate * seconds - at) }, (_, i) => 0.5 * Math.sin(2 * Math.PI * hz * (at + i) / rate))]])
    }
    processor.port.onmessage()
    expect(posts.at(-1)).toEqual({ flushed: true })
    return posts.slice(0, -1).flatMap(post => [...new Int16Array(post.audio)])
  }
  it.each([8000, 16000, 24000, 44100, 48000, 96000])('turns %i Hz into 24 kHz at the same pitch', rate => {
    const samples = run(rate, 1.01)
    expect(Math.abs(samples.length - 24240)).toBeLessThanOrEqual(1)
    const crossings = samples.filter((value, i) => i && value >= 0 && samples[i - 1] < 0).length
    expect(Math.abs(crossings - 440 * 1.01)).toBeLessThanOrEqual(2)
    expect(Math.max(...samples)).toBeGreaterThan(15000)
  })
})

it('spaces dictated text from the words around it', () => {
  expect(insertDictation('', 'Hi')).toEqual({ value: 'Hi', caret: 2 })
  expect(insertDictation('Fix', 'the bug')).toEqual({ value: 'Fix the bug', caret: 11 })
  expect(insertDictation('Fix  now', 'it', 4, 4)).toEqual({ value: 'Fix it now', caret: 6 })
  expect(insertDictation('Fix that.', 'this', 4, 8)).toEqual({ value: 'Fix this.', caret: 8 })
})
it('maps loudness to a bounded bar height', () => {
  expect(levelFromRMS(0)).toBe(0)
  expect(levelFromRMS(1)).toBe(1)
  // Quiet speech shows, and loud speech still has room to vary.
  expect(levelFromRMS(0.02)).toBeGreaterThan(0.1)
  expect(levelFromRMS(0.2)).toBeLessThan(0.8)
})
