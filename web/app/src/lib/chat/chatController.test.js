import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createPiChatController, MAX_TEXT_BYTES, RECEIPT_GRACE_MS } from './chatController.js'
import { imageKey } from './chatImages.js'
import { createDraftStore } from './chatStorage.js'
import { fakeStorage, makeFakeEventSource, makeFakeFetch, json, deferred, BINDING, snapshot } from './testFakes.js'

const flush = async () => { for (let i = 0; i < 10; i++) await Promise.resolve() }

function setup({ initial, handler, local = fakeStorage(), session = fakeStorage(), sessionName = 'alpha', windowIndex = 0, onBindingChange, now } = {}) {
  const ES = makeFakeEventSource()
  let n = 0
  const fetchFn = makeFakeFetch(handler || (() => json({ available: false })))
  const controller = createPiChatController({
    sessionName,
    windowIndex,
    initial,
    onBindingChange,
    deps: {
      fetch: fetchFn,
      EventSource: ES,
      localStorage: local,
      sessionStorage: session,
      uuid: () => `req-${++n}`,
      ...(now ? { now } : {}),
      logger: { warn() {} },
    },
  })
  let state
  controller.subscribe(s => { state = s })
  return { controller, ES, fetchFn, local, session, get state() { return state } }
}

const available = (snap = snapshot(), binding = BINDING) => ({ available: true, binding, snapshot: snap })
const msgs = (...texts) => texts.map((t, i) => ({ id: `m${i}`, role: i % 2 ? 'assistant' : 'user', text: t }))

describe('createPiChatController — discovery and streaming', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('explicit offline closes a live-looking stream and fences late updates until waking', async () => {
    const t = setup({ initial: available(), handler: () => json(available()) })
    t.controller.start()
    const stale = t.ES.instances[0]
    stale.emit('snapshot', snapshot({ revision: 2, state: 'running', run_id: 'run-1', activity: 'thinking' }))
    expect(t.state.canStop).toBe(true)
    t.controller.offline()
    expect(stale.closed).toBe(true)
    expect(t.state.phase).toBe('offline')
    expect(t.state.connected).toBe(false)
    expect(t.state.canStop).toBe(false)
    stale.emit('snapshot', snapshot({ revision: 3, state: 'running', run_id: 'run-1' }))
    await vi.advanceTimersByTimeAsync(10000)
    expect(t.state.connected).toBe(false)
    expect(t.ES.instances).toHaveLength(1)
    t.controller.wake()
    await flush()
    expect(t.ES.instances).toHaveLength(2)
    t.ES.instances[1].emit('snapshot', snapshot({ revision: 4 }))
    expect(t.state.connected).toBe(true)
    expect(t.state.snapshot.state).toBe('idle')
  })

  it('keeps text another chat added to the draft while this one was disconnected', async () => {
    let up = false
    const t = setup({ initial: available(), handler: () => json(up ? available() : { available: false }) })
    t.controller.start()
    t.ES.instances[0].fail()
    await vi.advanceTimersByTimeAsync(900)
    t.controller.setDraft('typed') // not saved yet when the chat goes away
    await vi.advanceTimersByTimeAsync(100); await flush()
    expect(t.state.phase).toBe('unavailable')
    const other = createDraftStore({ storage: t.local })
    other.set('pi-s1', other.get('pi-s1') + ' dictated'); other.flush()
    up = true
    await vi.advanceTimersByTimeAsync(20_000)
    expect(t.state.draft).toBe('typed dictated')
    expect(createDraftStore({ storage: t.local }).get('pi-s1')).toBe('typed dictated')
    t.controller.destroy()
  })

  it('renders the initial discovery snapshot immediately but enables Send only after the stream opens', async () => {
    const t = setup({ initial: available(snapshot({ messages: msgs('hi') })) })
    t.controller.start()
    t.controller.setDraft('hello')
    expect(t.state.messages).toHaveLength(1)
    expect(t.state.connected).toBe(false)
    expect(t.state.canSend).toBe(false)
    expect(t.ES.instances).toHaveLength(1)
    const url = new URL(t.ES.instances[0].url, 'http://x')
    expect(url.pathname).toBe('/api/pi-chat/events')
    expect(Object.fromEntries(url.searchParams)).toEqual({
      name: 'alpha',
      window: '0',
      instance: 'inst-1',
      delta: '1',
      max_messages: '40',
      tool_summary: '1',
      since_revision: '1',
      since_session_id: 'pi-s1',
    })
    expect(t.ES.instances[0].opts).toEqual({ withCredentials: true })

    t.ES.instances[0].emit('snapshot', snapshot({ revision: 2, messages: msgs('hi', 'yo') }))
    expect(t.state.connected).toBe(true)
    expect(t.state.phase).toBe('live')
    expect(t.state.messages).toHaveLength(2)
    expect(t.state.canSend).toBe(true)
  })

  it('discovers on start when no initial value was provided', async () => {
    const t = setup({ handler: () => json(available()) })
    t.controller.start()
    await flush()
    expect(t.fetchFn.calls[0].path).toBe('/api/pi-chat')
    expect(t.fetchFn.calls[0].query).toEqual({ name: 'alpha', window: '0', max_messages: '40', tool_summary: '1' })
    expect(t.ES.open()).toHaveLength(1)
  })

  it('complete snapshots replace all messages: reconnect never duplicates', async () => {
    const t = setup({ initial: available(), handler: () => json(available(snapshot({ revision: 3, messages: msgs('a', 'b') }))) })
    t.controller.start()
    t.ES.instances[0].emit('snapshot', snapshot({ revision: 3, messages: msgs('a', 'b') }))
    t.ES.instances[0].fail()
    expect(t.ES.instances[0].closed).toBe(true)
    expect(t.state.connected).toBe(false)
    expect(t.state.canSend).toBe(false)
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(t.ES.open()).toHaveLength(1)
    t.ES.open()[0].emit('snapshot', snapshot({ revision: 4, messages: msgs('a', 'b', 'c') }))
    expect(t.state.messages.map(m => m.text)).toEqual(['a', 'b', 'c'])
  })

  it('reconnect rediscovers a fresh binding, reports it, and ignores the stale stream', async () => {
    const fresh = { instance: 'inst-2', session_id: 'pi-s2', pane_id: '%3', window_id: '@1' }
    const onBindingChange = vi.fn()
    const t = setup({
      initial: available(),
      onBindingChange,
      handler: () => json(available(snapshot({ instance: 'inst-2', session_id: 'pi-s2', revision: 1, messages: msgs('new') }), fresh)),
    })
    t.controller.start()
    const stale = t.ES.instances[0]
    stale.emit('snapshot', snapshot({ revision: 9, messages: msgs('old') }))
    stale.fail()
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(onBindingChange).toHaveBeenLastCalledWith(fresh)
    const live = t.ES.open()
    expect(live).toHaveLength(1)
    expect(new URL(live[0].url, 'http://x').searchParams.get('instance')).toBe('inst-2')
    // Revision went backwards but it is a new instance: accept it.
    live[0].emit('snapshot', snapshot({ instance: 'inst-2', session_id: 'pi-s2', revision: 1, messages: msgs('new') }))
    expect(t.state.messages.map(m => m.text)).toEqual(['new'])
    stale.emit('snapshot', snapshot({ revision: 10, messages: msgs('zombie') }))
    expect(t.state.messages.map(m => m.text)).toEqual(['new'])
  })

  it('ignores snapshots for another instance and stale revisions on the same instance', () => {
    const t = setup({ initial: available() })
    t.controller.start()
    const es = t.ES.instances[0]
    es.emit('snapshot', snapshot({ revision: 5, messages: msgs('five') }))
    es.emit('snapshot', snapshot({ revision: 4, messages: msgs('four') }))
    es.emit('snapshot', snapshot({ instance: 'other', revision: 6, messages: msgs('other') }))
    es.emit('snapshot', '{not json')
    expect(t.state.messages.map(m => m.text)).toEqual(['five'])
  })

  it('goes live even when the first stream snapshot is older than discovery', () => {
    const t = setup({ initial: available(snapshot({ revision: 7, messages: msgs('newer') })) })
    t.controller.start()
    t.ES.instances[0].emit('snapshot', snapshot({ revision: 6, messages: msgs('older') }))
    expect(t.state.connected).toBe(true)
    expect(t.state.messages.map(m => m.text)).toEqual(['newer'])
  })

  it('offline event disconnects, shows the error and rediscovers', async () => {
    const t = setup({ initial: available(), handler: () => json({ available: false }) })
    t.controller.start()
    t.ES.instances[0].emit('snapshot', snapshot({ messages: msgs('kept') }))
    t.ES.instances[0].emit('offline', { error: 'pi exited' })
    expect(t.ES.instances[0].closed).toBe(true)
    expect(t.state.phase).toBe('offline')
    expect(t.state.error).toBe('pi exited')
    expect(t.state.messages).toHaveLength(1) // offline output still visible
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(t.fetchFn.calls.some(c => c.path === '/api/pi-chat')).toBe(true)
    expect(t.state.phase).toBe('unavailable')
  })

  it('never holds more than one open EventSource across repeated failures', async () => {
    const t = setup({ initial: available(), handler: () => json(available()) })
    t.controller.start()
    for (let i = 0; i < 4; i++) {
      t.ES.open()[0].fail()
      t.controller.wake() // visibility/online wake must not stack streams
      await vi.advanceTimersByTimeAsync(20000)
      await flush()
      expect(t.ES.open().length).toBeLessThanOrEqual(1)
    }
    expect(t.ES.open()).toHaveLength(1)
  })

  it('destroy closes the stream, aborts discovery and stops state updates', async () => {
    let pending
    const t = setup({ initial: available(), handler: req => { pending = deferred(req.signal); return pending.promise } })
    t.controller.start()
    t.ES.instances[0].fail()
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending).toBeTruthy()
    const signal = t.fetchFn.calls.at(-1).signal
    const before = t.state
    t.controller.destroy()
    expect(signal.aborted).toBe(true)
    expect(t.ES.open()).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(60000)
    expect(t.ES.instances).toHaveLength(1)
    expect(t.state).toBe(before)
  })
})

describe('createPiChatController — commands', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function live(opts = {}) {
    const t = setup({ initial: available(), ...opts })
    t.controller.start()
    t.ES.instances[0].emit('snapshot', snapshot({ revision: 2, ...(opts.snap || {}) }))
    return t
  }

  it('keeps notes separate on rejection, renumbers marked images, and clears on acceptance', async () => {
    const t = live({handler: req => json({request_id:req.body.request_id, state:req.body.request_id==='req-1'?'rejected':'accepted'})})
    const image = {kind:'image', size:3, mimeType:'image/png', data:'YWJj'}
    t.controller.setDraft('Overall')
    t.controller.addAttachment({...image,id:'photo'})
    t.controller.addAttachment({...image,id:'mark',review:{source:'shot',note:'move up'}})
    t.controller.addAttachment({kind:'note',id:'note',review:{source:'report',note:'revise'}})
    await t.controller.send()
    expect(t.fetchFn.calls[0].body.text).toBe('Overall\n\nMarked image 2: shot\nmove up\n\nArtifact: report\nrevise')
    expect(t.state.draft).toBe('Overall')
    expect(t.state.attachments).toHaveLength(3)
    t.controller.removeAttachment('photo')
    t.controller.editReview('note','fix')
    await t.controller.send()
    expect(t.fetchFn.calls[1].body.text).toBe('Overall\n\nMarked image 1: shot\nmove up\n\nArtifact: report\nfix')
    expect(t.fetchFn.calls[1].body.images).toEqual([{type:'image',mimeType:'image/png',data:'YWJj'}])
    expect(t.state.attachments).toEqual([])
  })

  it('retries a quota-blocked review on send after space is freed', async () => {
    const session = fakeStorage()
    const write = session.setItem
    const t = live({session, handler:req=>json({request_id:req.body.request_id,state:'accepted'})})
    session.setItem = () => { throw new DOMException('full','QuotaExceededError') }
    expect(t.controller.addAttachment({kind:'note',id:'note',review:{source:'report',note:'fix'}})).toBe(false)
    expect(await t.controller.send()).toBe(false)
    session.setItem = write
    await t.controller.send()
    expect(t.fetchFn.calls.map(r=>r.body.text)).toEqual(['Artifact: report\nfix'])
    expect(t.state.attachments).toHaveLength(0)
  })

  it('counts artifact references and notes against the turn byte limit', () => {
    const t = live()
    t.controller.addAttachment({kind:'note',id:'note',review:{source:'report',note:'é'.repeat(MAX_TEXT_BYTES/2)}})
    expect(t.state.tooLong).toBe(true)
    expect(t.state.canSend).toBe(false)
    t.controller.editReview('note','fix')
    expect(t.state.canSend).toBe(true)
  })

  it('refuses commands while disconnected', async () => {
    const t = setup({ initial: available() })
    t.controller.start()
    t.controller.setDraft('hi')
    expect(await t.controller.send()).toBe(false)
    expect(t.fetchFn.calls).toHaveLength(0)
  })

  it('persists the pending command before POSTing, then clears it on accept', async () => {
    let savedDuringPost
    const t = live({
      handler: req => {
        if (req.method === 'POST') {
          savedDuringPost = JSON.parse(t.session.getItem('devx_pichat_pending_v1:alpha:0'))
          return json({ request_id: req.body.request_id, state: 'accepted' })
        }
        return json({ available: false })
      },
    })
    t.controller.setDraft('hello pi')
    await t.controller.send()
    const post = t.fetchFn.calls.find(c => c.method === 'POST')
    expect(post.path).toBe('/api/pi-chat/commands')
    expect(post.query).toEqual({ name: 'alpha', window: '0' })
    expect(post.body).toEqual({ instance: 'inst-1', session_id: 'pi-s1', request_id: 'req-1', action: 'send', text: 'hello pi' })
    expect(savedDuringPost.command.request_id).toBe('req-1')
    expect(t.session.getItem('devx_pichat_pending_v1:alpha:0')).toBe(null)
    expect(t.state.pending).toBe(null)
    expect(t.state.draft).toBe('')
    expect(t.state.echo).toBe(null)
  })

  it('does not clobber a newer draft typed while the send was in flight', async () => {
    let post
    const t = live({ handler: req => { post = deferred(); return post.promise } })
    t.controller.setDraft('first')
    const sending = t.controller.send()
    expect(t.state.draft).toBe('')
    expect(t.state.canSend).toBe(false)
    t.controller.setDraft('second thought')
    post.resolve(json({ request_id: 'req-1', state: 'rejected', error: 'busy' }))
    await sending
    expect(t.state.draft).toBe('second thought')
    expect(t.state.error).toMatch(/busy/)
    expect(t.state.failedText).toBe('first')
    t.controller.restoreFailed()
    expect(t.state.draft).toBe('second thought\nfirst')
  })

  it('restores the draft on rejection when the editor is empty', async () => {
    const t = live({ handler: () => json({ request_id: 'req-1', state: 'rejected', error: 'Pi is busy' }) })
    t.controller.setDraft('retry me')
    await t.controller.send()
    expect(t.state.draft).toBe('retry me')
    expect(t.state.error).toBe('Pi is busy')
    expect(t.state.pending).toBe(null)
  })

  it('lets Send + next wait for a confirmed receipt without repeating the POST', async () => {
    const t = live({handler: req => json({request_id:'req-1', state:req.method === 'POST' ? 'unknown' : 'accepted'})})
    t.controller.setDraft('hello')
    const result = t.controller.send({waitForAcceptance:true})
    await vi.waitFor(() => expect(t.state.pending?.status).toBe('unknown'))
    await t.controller.checkPending()
    expect(await result).toBe(true)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
  })

  it('does not move on when a send is dismissed before its receipt arrives', async () => {
    const t = live({ handler: req => json({ request_id: 'req-1', state: req.method === 'POST' ? 'unknown' : 'accepted' }) })
    t.controller.setDraft('hello')
    const result = t.controller.send({ waitForAcceptance: true })
    await vi.waitFor(() => expect(t.state.pending?.status).toBe('unknown'))
    t.controller.dismissPending()
    expect(await result).toBe(false)
    expect(t.state.draft).toBe('hello')
  })

  it('cannot send while Pi waits in the terminal, even when it can queue', () => {
    const t = live({ snap: { state: 'waiting', capabilities: { queue: true } } })
    t.controller.setDraft('hello')
    expect(t.state.canSend).toBe(false)
  })

  it('treats network failure as uncertain: persisted, never re-POSTed, resolved via GET receipt', async () => {
    let receipt = { status: 200, body: { request_id: 'req-1', state: 'unknown' } }
    const t = live({
      handler: req => {
        if (req.method === 'POST') throw new TypeError('network down')
        if (req.path === '/api/pi-chat/commands') return json(receipt.body, receipt.status)
        return json({ available: false })
      },
    })
    t.controller.setDraft('maybe sent')
    await t.controller.send()
    expect(t.state.pending?.status).toBe('unknown')
    expect(JSON.parse(t.session.getItem('devx_pichat_pending_v1:alpha:0')).command.text).toBe('maybe sent')
    t.controller.setDraft('another')
    expect(t.state.canSend).toBe(false)
    expect(await t.controller.send()).toBe(false)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)

    await t.controller.checkPending()
    const get = t.fetchFn.calls.at(-1)
    expect(get.method).toBe('GET')
    expect(get.query).toEqual({ name: 'alpha', window: '0', instance: 'inst-1', request_id: 'req-1' })
    expect(t.state.pending?.status).toBe('unknown')

    receipt = { status: 200, body: { request_id: 'req-1', state: 'accepted' } }
    await t.controller.checkPending()
    expect(t.state.pending).toBe(null)
    expect(t.session.getItem('devx_pichat_pending_v1:alpha:0')).toBe(null)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
  })

  it('a 404 receipt remains uncertain because the original POST may still arrive', async () => {
    const t = live({
      handler: req => {
        if (req.method === 'POST') return json({ error: 'gateway' }, 502)
        return json({ error: 'not found' }, 404)
      },
    })
    t.controller.setDraft('lost')
    await t.controller.send()
    expect(t.state.pending?.status).toBe('unknown')
    // An early 404 may just mean the POST has not reached the server yet.
    await t.controller.checkPending()
    expect(t.state.pending?.status).toBe('unknown')
    expect(t.state.draft).toBe('')
    // Continued absence still cannot fence the original POST.
    await vi.advanceTimersByTimeAsync(RECEIPT_GRACE_MS + 100)
    await flush()
    expect(t.state.pending?.status).toBe('unknown')
    expect(t.state.draft).toBe('')
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(1)
  })

  it('a pending command whose instance is gone stays uncertain and can only be dismissed', async () => {
    const session = fakeStorage()
    session.setItem('devx_pichat_pending_v1:alpha:0', JSON.stringify({
      command: { instance: 'dead-inst', session_id: 'pi-s1', request_id: 'old-req', action: 'send', text: 'ghost' },
      draft: 'ghost', createdAt: 1,
    }))
    const t = live({ session, handler: () => json({ error: 'not found' }, 404) })
    await flush()
    expect(t.state.pending?.status).toBe('unknown')
    expect(t.state.pending?.instanceChanged).toBe(true)
    expect(t.fetchFn.calls.filter(c => c.method === 'POST')).toHaveLength(0)
    t.controller.dismissPending()
    expect(t.state.pending).toBe(null)
    expect(t.state.draft).toBe('ghost')
    expect(session.getItem('devx_pichat_pending_v1:alpha:0')).toBe(null)
  })

  it('reconciles a persisted pending command automatically once live (GET, never POST)', async () => {
    const session = fakeStorage()
    session.setItem('devx_pichat_pending_v1:alpha:0', JSON.stringify({
      command: { instance: 'inst-1', session_id: 'pi-s1', request_id: 'old-req', action: 'send', text: 'from before reload' },
      draft: 'from before reload', createdAt: 1,
    }))
    const t = setup({ initial: available(), session, handler: () => json({ request_id: 'old-req', state: 'accepted' }) })
    t.controller.start()
    expect(t.state.pending?.status).toBe('unknown')
    expect(t.fetchFn.calls).toHaveLength(0) // not before the stream is live
    t.ES.instances[0].emit('snapshot', snapshot())
    await flush()
    expect(t.fetchFn.calls[0].method).toBe('GET')
    expect(t.fetchFn.calls[0].query.request_id).toBe('old-req')
    expect(t.state.pending).toBe(null)
  })

  it('a late POST result after destroy leaves reconciliation to the mounted owner', async () => {
    let post
    const t = live({ handler: () => { post = deferred(); return post.promise } })
    t.controller.setDraft('bye')
    const sending = t.controller.send()
    const before = t.state
    t.controller.destroy()
    expect(t.fetchFn.calls.at(-1).signal?.aborted ?? false).toBe(true)
    post.resolve(json({ request_id: 'req-1', state: 'accepted' }))
    await sending
    expect(t.session.getItem('devx_pichat_pending_v1:alpha:0')).not.toBe(null)
    expect(t.state).toBe(before)
  })

  it('stop pins the observed run_id and is unavailable without one', async () => {
    const t = live({ snap: { state: 'running', run_id: 'run-7' }, handler: () => json({ request_id: 'req-1', state: 'accepted' }) })
    expect(t.state.canStop).toBe(true)
    expect(t.state.canSend).toBe(false)
    await t.controller.stop()
    const post = t.fetchFn.calls.find(c => c.method === 'POST')
    expect(post.body).toEqual({ instance: 'inst-1', session_id: 'pi-s1', request_id: 'req-1', action: 'stop', run_id: 'run-7' })

    t.ES.instances[0].emit('snapshot', snapshot({ revision: 9, state: 'running' }))
    expect(t.state.canStop).toBe(false)
    expect(await t.controller.stop()).toBe(false)
  })

  it('surfaces a rejected stop', async () => {
    const t = live({ snap: { state: 'running', run_id: 'run-7' }, handler: () => json({ request_id: 'req-1', state: 'rejected', error: 'run already finished' }) })
    await t.controller.stop()
    expect(t.state.error).toBe('run already finished')
    expect(t.state.stopping).toBe(false)
  })

  it('disables Send while Pi is waiting on a UI prompt and over the size limit', () => {
    const t = live({ snap: { state: 'waiting', waiting: { kind: 'confirm', title: 'Allow bash?' } } })
    t.controller.setDraft('hi')
    expect(t.state.canSend).toBe(false)
    t.ES.instances[0].emit('snapshot', snapshot({ revision: 10 }))
    expect(t.state.canSend).toBe(true)
    t.controller.setDraft('x'.repeat(MAX_TEXT_BYTES + 1))
    expect(t.state.canSend).toBe(false)
    expect(t.state.tooLong).toBe(true)
    t.controller.setDraft('   ')
    expect(t.state.canSend).toBe(false)
  })
})

describe('createPiChatController — drafts', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('keeps drafts per Pi session and switches when the binding changes', async () => {
    const local = fakeStorage()
    const t = setup({ initial: available(), local, handler: () => json(available(snapshot({ instance: 'inst-2', session_id: 'pi-s2' }), { ...BINDING, instance: 'inst-2', session_id: 'pi-s2' })) })
    t.controller.start()
    t.controller.setDraft('for s1')
    t.ES.instances[0].fail()
    await vi.advanceTimersByTimeAsync(1000)
    await flush()
    expect(t.state.draft).toBe('')
    t.controller.setDraft('for s2')
    t.controller.destroy()

    const again = setup({ initial: available(), local })
    again.controller.start()
    expect(again.state.draft).toBe('for s1')
  })

  it('switches drafts when the stream reports a new Pi session in the same instance', () => {
    const t = setup({ initial: available() })
    t.controller.start()
    t.controller.setDraft('old session text')
    t.ES.instances[0].emit('snapshot', snapshot({ revision: 2, session_id: 'pi-new' }))
    expect(t.state.draft).toBe('')
    expect(t.state.binding.session_id).toBe('pi-new')
  })
})

describe('createPiChatController — interrupted capability discovery', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  for (const interruption of ['wake', 'offline']) {
    it(`retries the unfinished catalog after ${interruption} and fences its late completion`, async () => {
      // Ignore abort here to model a native request that can finish after its
      // caller cancels. The second request must retain ownership throughout.
      const oldRequest=deferred(),freshRequest=deferred()
      const requests=[]
      const snap=snapshot({capabilities:{commands:true,models:true}})
      const freshCatalog={...BINDING,commands:[{name:'help',native:true}],models:[{provider:'faux',id:'fresh'}]}
      const staleCatalog={...BINDING,commands:[{name:'stale',native:true}],models:[]}
      const t=setup({initial:available(snap),handler:req=>{
        if(req.path==='/api/pi-chat/capabilities'){
          requests.push(req)
          return requests.length===1?oldRequest.promise:freshRequest.promise
        }
        return json(available(snap))
      }})
      t.controller.start()
      expect(t.state.catalogLoading).toBe(true)
      expect(requests).toHaveLength(1)
      if(interruption==='offline')t.controller.offline()
      t.controller.wake()
      await flush()
      expect(requests[0].signal.aborted).toBe(true)
      expect(requests).toHaveLength(2)
      expect(t.state.catalogLoading).toBe(true)
      expect(t.state.catalog).toBeNull()

      oldRequest.resolve(json(staleCatalog))
      await flush()
      expect(t.state.catalogLoading).toBe(true)
      expect(t.state.catalog).toBeNull()
      t.ES.open()[0].emit('snapshot',snapshot({revision:2,capabilities:snap.capabilities}))
      expect(requests).toHaveLength(2)

      freshRequest.resolve(json(freshCatalog))
      await flush()
      expect(t.state.catalog).toEqual(freshCatalog)
      expect(t.state.catalogLoading).toBe(false)
      expect(t.state.catalogError).toBe('')

      // A successfully loaded catalog survives ordinary same-instance wakes;
      // reconnecting should not discard it or fetch a third copy.
      t.controller.wake()
      await flush()
      expect(t.state.catalog).toEqual(freshCatalog)
      expect(requests).toHaveLength(2)
      t.controller.destroy()
    })
  }
})

describe('createPiChatController — delta streaming and fast wake', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('goes live on matching ready event without re-receiving snapshot', () => {
    const t = setup({ initial: available(snapshot({ revision: 3, messages: msgs('hi') })) })
    t.controller.start()
    t.controller.setDraft('yo')
    t.ES.instances[0].emit('ready', { instance: 'inst-1', session_id: 'pi-s1', revision: 3 })
    expect(t.state.connected).toBe(true)
    expect(t.state.phase).toBe('live')
    expect(t.state.canSend).toBe(true)
    expect(t.state.messages.map(m => m.text)).toEqual(['hi'])
  })

  it('applies append_text, upsert_messages/message_ids, clear_waiting, and rediscovers on gap', async () => {
    const t = setup({
      initial: available(snapshot({ revision: 1, state: 'waiting', waiting: { kind: 'confirm', title: 'ok?' }, messages: [{ id: 'a1', role: 'assistant', text: 'hel', streaming: true }] })),
      handler: () => json(available(snapshot({ revision: 9, messages: msgs('recovered') }))),
    })
    t.controller.start()
    const es = t.ES.instances[0]
    es.emit('ready', { instance: 'inst-1', session_id: 'pi-s1', revision: 1 })
    es.emit('delta', {
      instance: 'inst-1',
      session_id: 'pi-s1',
      base_revision: 1,
      revision: 2,
      state: 'running',
      model: 'claude-opus-5-5',
      clear_waiting: true,
      append_text: { id: 'a1', chunk: 'lo', streaming: true },
    })
    expect(t.state.messages[0].text).toBe('hello')
    expect(t.state.snapshot.waiting).toBeUndefined()
    expect(t.state.snapshot.revision).toBe(2)

    es.emit('delta', {
      instance: 'inst-1',
      session_id: 'pi-s1',
      base_revision: 2,
      revision: 3,
      state: 'idle',
      model: 'claude-opus-5-5',
      message_ids: ['a1', 'u2'],
      upsert_messages: [
        { id: 'a1', role: 'assistant', text: 'hello' },
        { id: 'u2', role: 'user', text: 'next' },
      ],
    })
    expect(t.state.messages.map(m => m.id)).toEqual(['a1', 'u2'])
    expect(t.state.messages[0].streaming).toBeUndefined()

    // Base revision gap triggers rediscovery.
    es.emit('delta', {
      instance: 'inst-1',
      session_id: 'pi-s1',
      base_revision: 99,
      revision: 100,
      state: 'idle',
      model: 'claude-opus-5-5',
      messages_unchanged: true,
    })
    await flush()
    expect(es.closed).toBe(true)
    expect(t.fetchFn.calls.some(c => c.path === '/api/pi-chat')).toBe(true)
    expect(t.state.messages.map(m => m.text)).toEqual(['recovered'])
  })

  it('uses initialCatalog without fetching /api/pi-chat/capabilities', async () => {
    const initialCatalog = { instance: 'inst-cache', session_id: 'pi-cache', commands: [{ name: 'help', native: true }], models: [] }
    const binding = { ...BINDING, instance: 'inst-cache', session_id: 'pi-cache' }
    const snap = snapshot({ instance: 'inst-cache', session_id: 'pi-cache', capabilities: { commands: true, models: true } })
    const t = setup({
      initial: { available: true, binding, snapshot: snap, capabilities: initialCatalog },
      handler: () => { throw new Error('unexpected fetch') },
    })
    t.controller.start()
    await flush()
    expect(t.state.catalog).toEqual(initialCatalog)
    expect(t.fetchFn.calls).toHaveLength(0)
  })

  it('wake rediscovers with max_messages=40 and reopens stream with since_revision and delta=1', async () => {
    const t = setup({
      initial: available(snapshot({ revision: 5 })),
      handler: () => json(available(snapshot({ revision: 5 }))),
    })
    t.controller.start()
    t.ES.instances[0].emit('ready', { instance: 'inst-1', session_id: 'pi-s1', revision: 5 })
    t.controller.wake()
    await flush()
    expect(t.fetchFn.calls[0].path).toBe('/api/pi-chat')
    expect(t.fetchFn.calls[0].query.max_messages).toBe('40')
    expect(t.ES.instances).toHaveLength(2)
    const u = new URL(t.ES.instances[1].url, 'http://x')
    expect(u.searchParams.get('since_revision')).toBe('5')
    expect(u.searchParams.get('delta')).toBe('1')
  })

  it('rejects binary image responses missing history generation or index headers even at 0', async () => {
    const png = Uint8Array.from([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82])
    const run = async (omit) => {
      const headers = new Map([
        ['content-type', 'image/png'],
        ['x-pi-chat-instance', BINDING.instance],
        ['x-pi-chat-session-id', BINDING.session_id],
        ['x-pi-chat-history-generation', '0'],
        ['x-pi-chat-message-id', 'm0'],
        ['x-pi-chat-image-index', '0'],
      ])
      if (omit) headers.delete(omit)
      const ES = makeFakeEventSource()
      const controller = createPiChatController({
        sessionName: 'alpha',
        windowIndex: 0,
        initial: available(snapshot({ history_generation: 0, messages: [{ id: 'm0', role: 'user', text: '', images: [{ index: 0, mime_type: 'image/png' }] }] })),
        deps: {
          fetch: async () => ({ ok: true, status: 200, headers: { get: k => headers.get(k.toLowerCase()) ?? null }, arrayBuffer: async () => png.buffer }),
          EventSource: ES,
          localStorage: fakeStorage(),
          sessionStorage: fakeStorage(),
          uuid: () => 'req-1',
          logger: { warn() {} },
          imagePreview: { createURL: () => 'blob:ok', revokeURL: () => {} },
        },
      })
      let state
      controller.subscribe(s => { state = s })
      controller.start()
      await controller.loadImage('m0', 0)
      await flush()
      return state.imagePreviews[imageKey('m0', 0)]?.status
    }
    expect(await run(null)).toBe('ready')
    for (const omitted of ['x-pi-chat-history-generation', 'x-pi-chat-image-index']) {
      expect(await run(omitted)).toBe('error')
    }
  })

  it('suspend closes the stream without entering offline and wake resumes with since_revision', async () => {
    const t = setup({
      initial: available(snapshot({ revision: 7 })),
      handler: () => json(available(snapshot({ revision: 7 }))),
    })
    t.controller.start()
    const first = t.ES.instances[0]
    first.emit('ready', { instance: 'inst-1', session_id: 'pi-s1', revision: 7 })
    expect(t.state.phase).toBe('live')

    t.controller.suspend()
    expect(first.closed).toBe(true)
    expect(t.state.phase).toBe('live')
    expect(t.state.error).toBe('')

    t.controller.wake()
    await flush()
    expect(t.ES.instances).toHaveLength(2)
    const u = new URL(t.ES.instances[1].url, 'http://x')
    expect(u.searchParams.get('since_revision')).toBe('7')
    expect(u.searchParams.get('tool_summary')).toBe('1')
  })

  it('loads summarized tool outputs on demand and refetches when streaming completes', async () => {
    const requested = []
    let call = 0
    const t = setup({
      initial: available(snapshot({
        revision: 1,
        history_generation: 3,
        messages: [{ id: 'tool:1', role: 'tool', name: 'bash', text: 'line1', text_omitted: true, text_bytes: 500, streaming: true }],
      })),
      handler: (req) => {
        if (req.path.startsWith('/api/pi-chat/tool-output')) {
          requested.push(req.path)
          call++
          return json({
            instance: BINDING.instance,
            session_id: BINDING.session_id,
            history_generation: 3,
            outputs: {
              'tool:1': { text: call === 1 ? 'partial-full' : 'final-full', streaming: call === 1 },
            },
          })
        }
        return json(available(snapshot({ revision: 1, history_generation: 3 })))
      },
    })
    t.controller.start()
    await t.controller.loadToolOutputs(['tool:1'])
    expect(t.state.toolOutputs['tool:1']).toEqual({ status: 'ready', text: 'partial-full', truncated: false, streaming: true })
    expect(requested).toHaveLength(1)

    // Streaming finishes -> controller automatically refetches final output once.
    t.ES.instances[0].emit('snapshot', snapshot({
      revision: 2,
      history_generation: 3,
      messages: [{ id: 'tool:1', role: 'tool', name: 'bash', text: 'line1\nline2', text_omitted: true, text_bytes: 900, streaming: false }],
    }))
    await flush()
    expect(requested).toHaveLength(2)
    expect(t.state.toolOutputs['tool:1']).toEqual({ status: 'ready', text: 'final-full', truncated: false, streaming: false })
  })

  it('fences out-of-order streaming tool outputs and marks aborted requests retryable', async () => {
    const pending = []
    const t = setup({
      initial: available(snapshot({
        revision: 1,
        history_generation: 0,
        messages: [{ id: 'tool:race', role: 'tool', name: 'bash', text: 'p', text_omitted: true, text_bytes: 500, streaming: true }],
      })),
      handler: (req) => {
        if (req.path.startsWith('/api/pi-chat/tool-output')) {
          return new Promise((resolve, reject) => pending.push({ resolve, reject }))
        }
        return json(available(snapshot({ revision: 1, history_generation: 0 })))
      },
    })
    t.controller.start()
    const firstCall = t.controller.loadToolOutputs(['tool:race'])
    // Streaming completes while first fetch is still in flight.
    t.ES.instances[0].emit('snapshot', snapshot({
      revision: 2,
      history_generation: 0,
      messages: [{ id: 'tool:race', role: 'tool', name: 'bash', text: 'p', text_omitted: true, text_bytes: 800, streaming: false }],
    }))
    // Resolve the second (final) response first, then the slower stale streaming response.
    pending[1].resolve(json({ instance: BINDING.instance, session_id: BINDING.session_id, history_generation: 0, outputs: { 'tool:race': { text: 'final' } } }))
    await flush()
    pending[0].resolve(json({ instance: BINDING.instance, session_id: BINDING.session_id, history_generation: 0, outputs: { 'tool:race': { text: 'stale', streaming: true } } }))
    await firstCall
    await flush()
    expect(t.state.toolOutputs['tool:race'].text).toBe('final')

    // Aborted refresh preserves already-loaded ready output and clears refreshing.
    const abortCall = t.controller.loadToolOutputs(['tool:race'], { force: true })
    expect(t.state.toolOutputs['tool:race'].refreshing).toBe(true)
    expect(t.state.toolOutputs['tool:race'].text).toBe('final')
    pending[2].reject(Object.assign(new Error('Aborted'), { name: 'AbortError' }))
    await abortCall
    await flush()
    expect(t.state.toolOutputs['tool:race'].status).toBe('ready')
    expect(t.state.toolOutputs['tool:race'].refreshing).toBe(false)
    expect(t.state.toolOutputs['tool:race'].text).toBe('final')

    // Aborted initial load transitions to retryable error instead of staying loading.
    const initAbort = t.controller.loadToolOutputs(['tool:init-abort'])
    pending[3].reject(Object.assign(new Error('Aborted'), { name: 'AbortError' }))
    await initAbort
    await flush()
    expect(t.state.toolOutputs['tool:init-abort'].status).toBe('error')
  })

  it('throttles expanded streaming tool refreshes without flickering ready text and forwards history before cursors', async () => {
    let clock = 1000
    const toolReqs = []
    const t = setup({
      now: () => clock,
      initial: available(snapshot({
        revision: 1,
        history_generation: 2,
        history_cursor: 'cur-50',
        history_has_more: true,
        messages: [{ id: 'tool:live', role: 'tool', name: 'bash', text: 'chunk1', text_omitted: true, text_bytes: 300, streaming: true }],
      })),
      handler: (req) => {
        if (req.path.startsWith('/api/pi-chat/tool-output')) {
          toolReqs.push(req.url)
          const text = toolReqs.length === 1 ? 'full-1' : toolReqs.length === 2 ? 'full-2' : 'deep-full'
          return json({ instance: BINDING.instance, session_id: BINDING.session_id, history_generation: 2, outputs: { 'tool:live': { text, streaming: true }, 'tool:deep': { text } } })
        }
        if (req.path.startsWith('/api/pi-chat/history')) {
          return json({
            instance: BINDING.instance,
            session_id: BINDING.session_id,
            history_generation: 2,
            revision: 1,
            messages: [{ id: 'tool:deep', role: 'tool', name: 'bash', text: 'deep-preview', text_omitted: true, text_bytes: 600 }],
            before: 'cur-100',
            has_more: false,
          })
        }
        return json(available(snapshot({ revision: 1, history_generation: 2 })))
      },
    })
    t.controller.start()
    await t.controller.loadToolOutputs(['tool:live'])
    expect(t.state.toolOutputs['tool:live'].text).toBe('full-1')
    expect(toolReqs).toHaveLength(1)

    // Update within 500ms throttle window -> deferred to trailing timer when tool pauses.
    clock += 200
    t.ES.instances[0].emit('snapshot', snapshot({
      revision: 2,
      history_generation: 2,
      history_cursor: 'cur-50',
      history_has_more: true,
      messages: [{ id: 'tool:live', role: 'tool', name: 'bash', text: 'chunk2', text_omitted: true, text_bytes: 400, streaming: true }],
    }))
    await flush()
    expect(toolReqs).toHaveLength(1)

    // Tool pauses -> trailing timer fires and catches up without another snapshot.
    clock += 300
    await vi.advanceTimersByTimeAsync(300)
    await flush()
    expect(toolReqs).toHaveLength(2)
    expect(t.state.toolOutputs['tool:live'].text).toBe('full-2')

    // History page tool messages carry their requested before cursor on /tool-output.
    await t.controller.loadOlder()
    await t.controller.loadToolOutputs(['tool:deep'])
    expect(toolReqs[2]).toContain('before=cur-50')
    expect(toolReqs[2]).toContain('message_id=tool%3Adeep')
    expect(t.state.toolOutputs['tool:deep'].text).toBe('deep-full')
  })
})
