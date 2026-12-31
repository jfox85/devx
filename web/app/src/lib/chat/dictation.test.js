import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DICTATION_ERRORS, DICTATION_MAX_SECONDS, WORKLET, cleanupContext, dictationContext, dictationNotice, insertDictation, placeDictation, restoreSpoken, levelFromRMS, openMicrophone, startDictation } from './dictation.js'

class FakeSocket {
  constructor(url) { this.url = url; this.readyState = 0; this.bufferedAmount = 0; this.sent = []; FakeSocket.last = this }
  send(data) { this.sent.push(data) }
  close() { this.readyState = 3 }
  open() { this.readyState = 1; this.onopen() }
  reply(message) { this.onmessage({ data: JSON.stringify(message) }) }
}

function record(options = {}) {
  const mic = { closed: 0, tail: null }
  const calls = { phases: [], levels: [], partials: [], done: [] }
  const session = startDictation({
    onPhase: phase => calls.phases.push(phase),
    onLevel: level => calls.levels.push(level),
    onPartial: text => calls.partials.push(text),
    onDone: result => calls.done.push(result),
    ...options,
  }, {
    WebSocket: FakeSocket,
    openMicrophone: (onAudio, onLost, signal) => new Promise((resolve, reject) => {
      const opened = { close: sound => { mic.closed++; mic.sound = sound }, flush: async () => { if (mic.tail) onAudio(mic.tail, 0.1) } }
      Object.assign(mic, { onAudio, onLost, signal, refuse: name => reject(Object.assign(new Error(name), { name })), allow: () => resolve(opened) })
    }),
  })
  sessions.push(session)
  return { session, mic, calls }
}
const settle = async () => { for (let i = 0; i < 5; i++) await Promise.resolve() }

beforeEach(() => { vi.useFakeTimers(); FakeSocket.last = null })
// Every recording ends, as in the page, so that the next can have the microphone.
const sessions = []
afterEach(async () => { for (const session of sessions.splice(0)) session.cancel(); await settle(); vi.useRealTimers() })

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
  it('gives back the words heard when cancelled', async () => {
    const { session, mic, calls } = record()
    mic.allow(); await settle()
    FakeSocket.last.open()
    FakeSocket.last.reply({ partial: ' Run the tests ' })
    session.cancel()
    expect(FakeSocket.last.sent).toEqual([])
    expect(calls.done).toEqual([{ discarded: 'Run the tests' }])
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
    expect(mic.sound).toBe(true)
    const owner = record()
    owner.mic.allow(); await settle(); owner.session.stop(); await settle()
    expect(owner.mic.sound).toBe(false)
    const cancelled = record()
    cancelled.mic.allow(); await settle(); cancelled.session.cancel()
    expect(cancelled.mic.sound).toBe(false)
    const lost = record()
    lost.mic.allow(); await settle(); lost.mic.onLost()
    expect(lost.mic.sound).toBe(true)
    expect(calls.phases).toEqual(['recording', 'transcribing'])
  })
  it('sends the conversation first, and only when names are to be fixed', async () => {
    const { session, mic, calls } = record({ cleanup: 'names', context: () => ({ context: 'about Gatepost' }) })
    mic.allow(); await settle()
    mic.onAudio('one', 0.1)
    FakeSocket.last.open()
    session.stop(); await settle()
    expect(FakeSocket.last.sent).toEqual(['{"context":"about Gatepost"}', 'one', 'stop+names'])
    FakeSocket.last.reply({ transcript: 'the gate post' })
    FakeSocket.last.reply({ text: 'the Gatepost' })
    expect(calls).toMatchObject({ phases: ['recording', 'transcribing', 'fixing'], done: [{ text: 'the Gatepost', original: 'the gate post' }] })

    const later = record({ context: () => ({ context: 'about Gatepost' }) })
    later.mic.allow(); await settle()
    FakeSocket.last.open()
    later.mic.onAudio('one', 0.1)
    expect(FakeSocket.last.sent).toEqual(['one'])
    later.session.setCleanup('names'); later.session.setCleanup(''); later.session.setCleanup('rewrite')
    later.session.stop(); await settle()
    expect(FakeSocket.last.sent).toEqual(['one', '{"context":"about Gatepost"}', 'stop+rewrite'])
  })
  it('keeps the words that arrived when the connection is lost', async () => {
    const partly = record()
    partly.mic.allow(); await settle()
    FakeSocket.last.open(); FakeSocket.last.reply({ partial: 'a long thought ' }); FakeSocket.last.onclose()
    expect(partly.calls.done).toEqual([{ text: 'a long thought', error: DICTATION_ERRORS.partial }])
    const unfixed = record({ cleanup: 'names' })
    unfixed.mic.allow(); await settle()
    FakeSocket.last.open(); unfixed.session.stop(); await settle()
    FakeSocket.last.reply({ transcript: 'all of it' }); FakeSocket.last.onclose()
    expect(unfixed.calls.done).toEqual([{ text: 'all of it', unchanged: true }])
  })
  it('keeps what a microphone heard when it is lost while stopping', async () => {
    const { session, mic, calls } = record()
    mic.allow(); await settle()
    FakeSocket.last.open(); mic.onAudio('one', 0.1)
    session.stop(); mic.onLost(); await settle()
    expect(FakeSocket.last.sent).toEqual(['one', 'stop'])
    FakeSocket.last.reply({ text: 'all of it' })
    expect(calls.done).toEqual([{ text: 'all of it' }])
  })
  it('takes the words as spoken instead of waiting, and says when cleaning up failed', async () => {
    const skipped = record({ cleanup: 'rewrite' })
    skipped.mic.allow(); await settle()
    FakeSocket.last.open(); skipped.session.skipCleanup(); skipped.session.stop(); await settle()
    skipped.session.skipCleanup()
    expect(skipped.calls.done).toEqual([])
    FakeSocket.last.reply({ transcript: 'um yes' }); skipped.session.skipCleanup()
    FakeSocket.last.reply({ text: 'Yes.' })
    expect(skipped.calls.done).toEqual([{ text: 'um yes' }])
    const failed = record({ cleanup: 'rewrite' })
    failed.mic.allow(); await settle()
    FakeSocket.last.open(); failed.session.stop(); await settle()
    FakeSocket.last.reply({ transcript: 'um yes' }); FakeSocket.last.reply({ text: 'um yes', cleanup: 'failed' })
    expect(failed.calls.done).toEqual([{ text: 'um yes', unchanged: true }])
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
  it('waits for the last microphone to be let go', async () => {
    const first = record()
    first.mic.allow(); await settle()
    allow = null
    openMicrophone(() => {}, () => {}).catch(() => {}); await settle()
    expect(allow).toBeNull()
    first.session.cancel(); await settle()
    expect(allow).toBeTruthy()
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

it('takes the newest conversation text, within a limit', () => {
  const messages = Array.from({ length: 50 }, (_, i) => ({ role: i % 2 ? 'user' : 'assistant', text: 'n' + i + ' ' + 'x'.repeat(900) }))
  const context = dictationContext(messages, 'my draft')
  expect(context.length).toBeLessThanOrEqual(40_000)
  expect(context.split('\n').slice(0, -1).every(line => line.endsWith('x'.repeat(900)))).toBe(true) // whole messages
  expect(context).toContain('n49')
  expect(context).not.toContain('n1 ')
  expect(context.endsWith('my draft')).toBe(true)
  expect(dictationContext(undefined)).toBe('')
  // The end of a very long message, not nothing.
  const long = dictationContext([{ role: 'assistant', text: 'start\n' + ('line of text\n'.repeat(5000)) + 'the end' }], 'draft')
  expect(long).toMatch(/^assistant: line of text\n[\s\S]*the end\ndraft$/)
  expect(dictationContext([{ role: 'tool', text: 'raw' }, { role: 'assistant', text: 'raw', subagent_notice: {} }])).toBe('')
})
it('goes back to the spoken words only while nothing before them or in them changed', () => {
  const cleaned = { head: 'Yes. Yes.', spoken: 'Yes. um yes' }
  expect(restoreSpoken('Yes. Yes. No.', cleaned)).toBe('Yes. um yes No.')
  expect(restoreSpoken('Yes. Yes, please.', cleaned)).toBeNull()
  expect(restoreSpoken('So: Yes. Yes.', cleaned)).toBeNull()
  expect(restoreSpoken('Yes.', cleaned)).toBeNull()
})
it('gives back the spoken words with their own spacing', () => {
  const next = placeDictation('Run it  now', { text: '. Then stop', original: 'um then stop' }, 7)
  expect(next.value).toBe('Run it. Then stop now')
  expect(restoreSpoken(next.value, next.cleaned)).toBe('Run it um then stop now')
  expect(placeDictation('', { text: 'Yes.' }, 0)).toEqual({ value: 'Yes.', caret: 4, cleaned: null })
})
it('tells clean up what is on each side of the cursor', () => {
  expect(cleanupContext([], 'Run it now', 6)).toEqual({ context: 'Run it now', before: 'Run it', after: ' now' })
  expect(cleanupContext([], '')).toEqual({ context: '', before: '', after: '' })
  const long = cleanupContext([{ role: 'user', text: 'x'.repeat(50_000) }], 'é'.repeat(30_000), 15_000)
  expect(long.before).toHaveLength(4000)
  expect(long.after).toHaveLength(1000)
  expect(new TextEncoder().encode(JSON.stringify(long)).length).toBeLessThan(256 * 1024)
})
it('tells the owner what did not go as asked', () => {
  expect(dictationNotice(null)).toBe('')
  expect(dictationNotice({ text: 'x' })).toBe('')
  expect(dictationNotice({ text: 'x', check: true })).toContain('not')
  expect(dictationNotice({ text: 'x', unchanged: true, error: 'lost' })).toBe('lost')
})
it('spaces dictated text from the words around it', () => {
  expect(insertDictation('', 'Hi')).toEqual({ value: 'Hi', caret: 2 })
  expect(insertDictation('Fix', 'the bug')).toEqual({ value: 'Fix the bug', caret: 11 })
  expect(insertDictation('Fix  now', 'it', 4)).toEqual({ value: 'Fix it now', caret: 6 })
  expect(insertDictation('Fix (', 'it', 5).value).toBe('Fix (it')
  expect(insertDictation('Fix ()', 'it', 5).value).toBe('Fix (it)')
  // Punctuation joins the word before it.
  expect(insertDictation('Run it', '. Then stop.').value).toBe('Run it. Then stop.')
  expect(insertDictation('Run it ', ', but not today.').value).toBe('Run it, but not today.')
  for (const code of ['.env', '!important', ':8080', '?debug=1']) expect(insertDictation('Add ', code).value).toBe('Add ' + code)
})
it('maps loudness to a bounded bar height', () => {
  expect(levelFromRMS(0)).toBe(0)
  expect(levelFromRMS(1)).toBe(1)
  // Quiet speech shows, and loud speech still has room to vary.
  expect(levelFromRMS(0.02)).toBeGreaterThan(0.1)
  expect(levelFromRMS(0.2)).toBeLessThan(0.8)
})
