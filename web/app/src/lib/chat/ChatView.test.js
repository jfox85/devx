// DOM tests for ChatView.svelte. vitest.config.js deliberately omits the
// Svelte vite plugin, so this test compiles the component itself with
// svelte/compiler and mounts it with the client runtime (the bare `svelte`
// specifier resolves to the server build under vitest's node conditions).
import { describe, it, expect, vi, beforeAll, afterEach } from 'vitest'
import { compile } from 'svelte/compiler'
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { join, dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fakeStorage, makeFakeEventSource, makeFakeFetch, json, BINDING, snapshot } from './testFakes.js'

const here = dirname(fileURLToPath(import.meta.url))
const appRoot = resolve(here, '../../..')
const svelteClient = join(appRoot, 'node_modules/svelte/src/index-client.js')

let ChatView, ChatViewHost, mount, unmount, flushSync

beforeAll(async () => {
  const outDir = join(appRoot, 'node_modules/.vitest-svelte')
  mkdirSync(outDir, { recursive: true })
  function compileComponent(filename) {
    const source = readFileSync(filename, 'utf8')
    const { js } = compile(source, { generate: 'client', filename, dev: false })
    // This native-ESM harness bypasses Vite asset transforms. PDF worker
    // loading/rendering is exercised by the real browser gallery tests.
    const code = js.code
      .replace(/import (\w+) from ['"]([^'"]+\?url)['"];?/g, (_, name) => `const ${name} = '/unit-assets/pdf-worker.mjs';`)
      .replace(/from ['"]svelte['"]/g, `from ${JSON.stringify(svelteClient)}`)
      .replace(/from ['"](\.\.?\/[^'"]+)['"]/g, (_, rel) => {
        const dependency = resolve(dirname(filename), rel)
        return `from ${JSON.stringify(dependency.endsWith('.svelte') ? compileComponent(dependency) : dependency)}`
      })
      .replace(/import\(['"](\.\.?\/[^'"]+)['"]\)/g, (_, rel) => {
        const dependency = resolve(dirname(filename), rel)
        return `import(/* @vite-ignore */ ${JSON.stringify(dependency.endsWith('.svelte') ? compileComponent(dependency) : dependency)})`
      })
    const output = join(outDir, filename.split('/').pop().replace('.svelte', '.compiled.js'))
    writeFileSync(output, code)
    return output
  }
  const outFile = compileComponent(join(here, 'ChatView.svelte'))
  ChatView = (await import(/* @vite-ignore */ outFile)).default
  const hostSrc = compile(
    `<script>
      export let Comp
      export let props = {}
      export let eventsConnected = false
      export function setConnected(v) { eventsConnected = v }
    </script>
    <svelte:component this={Comp} {...props} {eventsConnected} />`,
    { generate: 'client', filename: 'ChatViewHost.svelte', dev: false },
  ).js.code.replace(/from ['"]svelte['"]/g, `from ${JSON.stringify(svelteClient)}`)
  const hostFile = join(outDir, 'ChatViewHost.compiled.js')
  writeFileSync(hostFile, hostSrc)
  ChatViewHost = (await import(/* @vite-ignore */ hostFile)).default
  ;({ mount, unmount, flushSync } = await import(/* @vite-ignore */ svelteClient))
})

const flush = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); flushSync() }
let mounted = []

afterEach(() => {
  for (const m of mounted) unmount(m.component)
  mounted = []
  document.body.innerHTML = ''
  delete navigator.clipboard
})

function render(props = {}, handler = () => json({ request_id: 'req-1', state: 'accepted' })) {
  const ES = makeFakeEventSource()
  const fetchFn = makeFakeFetch(handler)
  const target = document.createElement('div')
  document.body.appendChild(target)
  const onTerminal = vi.fn()
  const component = mount(ChatView, {
    target,
    props: {
      sessionName: 'alpha',
      windowIndex: 0,
      initial: { available: true, binding: BINDING, snapshot: snapshot() },
      onTerminal,
      ...props,
      deps: {listArtifacts:async()=>[],fetch:fetchFn,EventSource:ES,localStorage:fakeStorage(),sessionStorage:fakeStorage(),uuid:()=> 'req-1',logger:{warn(){}},...props.deps},
    },
  })
  flushSync()
  const m = { component, target, ES, fetchFn, onTerminal }
  mounted.push(m)
  return m
}

const q = (t, sel) => t.querySelector(sel)
const byLabel = (t, label) => t.querySelector(`[aria-label="${label}"]`)
const buttonByText = (t, text) => [...t.querySelectorAll('button')].find(b => b.textContent.trim() === text)

function type(el, value) {
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  flushSync()
}

describe('expanded ChatView', () => {
  it('renders the artifact shelf and inline artifact links from initialArtifacts on first render', () => {
    const artifact = { id: 'report', title: 'Report', file: 'report.md', url: '/sessions/alpha/artifacts/report.md', type: 'document' }
    const { target } = render({
      initial: { available: true, binding: BINDING, snapshot: snapshot({ messages: [{ id: 'm1', role: 'assistant', text: 'See [Report](/sessions/alpha/artifacts/report.md)' }] }) },
      initialArtifacts: [artifact],
    })
    const wantHref = new URL(artifact.url, window.location.origin).href
    expect(byLabel(target, 'View artifact: Report').title).toBe(wantHref)
    expect(byLabel(target, 'Open artifact link: Report').title).toBe(wantHref)
  })

  it('closes EventSource on beforeunload/pagehide and suspends after staying hidden for 10s', async () => {
    vi.useFakeTimers()
    try {
      const { ES } = render({}, () => json({ available: true, binding: BINDING, snapshot: snapshot() }))
      expect(ES.open()).toHaveLength(1)

      window.dispatchEvent(new Event('beforeunload'))
      expect(ES.open()).toHaveLength(0)

      await vi.advanceTimersByTimeAsync(1500)
      await flush()
      expect(ES.open()).toHaveLength(1)

      Object.defineProperty(document, 'hidden', { value: true, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(9999)
      expect(ES.open()).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(ES.open()).toHaveLength(0)

      // Connectivity returning while still hidden must not reopen a background stream.
      window.dispatchEvent(new Event('offline'))
      window.dispatchEvent(new Event('online'))
      await flush()
      expect(ES.open()).toHaveLength(0)

      Object.defineProperty(document, 'hidden', { value: false, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flush()
      expect(ES.open()).toHaveLength(1)

      window.dispatchEvent(new Event('pagehide'))
      expect(ES.open()).toHaveLength(0)
    } finally {
      Object.defineProperty(document, 'hidden', { value: false, configurable: true })
      vi.useRealTimers()
    }
  })

  it('suspends after 10s when mounted in a hidden tab', async () => {
    vi.useFakeTimers()
    try {
      Object.defineProperty(document, 'hidden', { value: true, configurable: true })
      const { ES } = render({}, () => json({ available: true, binding: BINDING, snapshot: snapshot() }))
      expect(ES.open()).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(10000)
      expect(ES.open()).toHaveLength(0)
    } finally {
      Object.defineProperty(document, 'hidden', { value: false, configurable: true })
      vi.useRealTimers()
    }
  })

  const capabilities={commands:true,questions:true,queue:true,models:true,thinking:true,history:true,images:true,text_attachments:true}
  const catalog={...BINDING,commands:[{name:'help',description:'Help',native:true},{name:'editor',description:'Terminal editor',native:false}],models:[{provider:'faux',id:'one',name:'One'}],thinking_levels:['off','high']}
  it('advances from the managed composer only after acceptance',async()=>{
    const onSendNext = vi.fn()
    const {target,ES,fetchFn}=render({
      nextSession:{display_name:'Next · Boat'}, onSendNext,
      deps:{managed:true,promptKey:'~Boat~session'}
    },req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities}))
    await flush()
    type(byLabel(target,'Message Pi'),'continue')
    byLabel(target,'Send, then open Next · Boat').click()
    expect(onSendNext).not.toHaveBeenCalled()
    await flush()
    expect(onSendNext).toHaveBeenCalledWith('alpha')
    expect(fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(1)
  })
  const altEnter=element=>{element.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',altKey:true,bubbles:true,cancelable:true}));flushSync()}
  const busyChat=async(props,handler,extra={})=>{
    const onSendNext=vi.fn(()=>true)
    const m=render({nextSession:{display_name:'Beta'},onSendNext,...props},req=>req.path.endsWith('capabilities')?json(catalog):handler(req))
    m.ES.instances[0].emit('snapshot',snapshot({revision:2,state:'running',run_id:'run-1',capabilities,...extra}))
    await flush()
    return {...m,onSendNext,posts:()=>m.fetchFn.calls.filter(c=>c.method==='POST')}
  }
  it('Alt+Enter does not send or leave while Pi works and cannot queue',async()=>{
    const m=await busyChat({},()=>json({request_id:'req-1',state:'accepted'}),{capabilities:{...capabilities,queue:false}})
    type(byLabel(m.target,'Message Pi'),'later');altEnter(byLabel(m.target,'Message Pi'));await flush()
    expect(m.posts()).toHaveLength(0)
    expect(m.onSendNext).not.toHaveBeenCalled()
  })
  it('stays with the draft when Pi rejects a queued send and next',async()=>{
    const m=await busyChat({},()=>json({request_id:'req-1',state:'rejected',error:'Queue is full'}))
    type(byLabel(m.target,'Message Pi'),'later');altEnter(byLabel(m.target,'Message Pi'));await flush()
    expect(m.posts()).toHaveLength(1)
    expect(m.onSendNext).not.toHaveBeenCalled()
    expect(m.target.textContent).toContain('Queue is full')
  })
  it('stays when the owner starts another message before Pi accepts',async()=>{
    let accept
    const m=await busyChat({},()=>new Promise(resolve=>{accept=()=>resolve(json({request_id:'req-1',state:'accepted'}))}))
    type(byLabel(m.target,'Message Pi'),'first');altEnter(byLabel(m.target,'Message Pi'));await flush()
    type(byLabel(m.target,'Message Pi'),'second thought');accept();await flush()
    expect(m.onSendNext).not.toHaveBeenCalled()
  })
  it('stays while a file for the next message is still being prepared',async()=>{
    let accept
    const m=await busyChat({},()=>new Promise(resolve=>{accept=()=>resolve(json({request_id:'req-1',state:'accepted'}))}))
    type(byLabel(m.target,'Message Pi'),'first');altEnter(byLabel(m.target,'Message Pi'));await flush()
    const file=new File(['notes'],'notes.md',{type:'text/markdown'})
    file.text=file.arrayBuffer=()=>new Promise(()=>{})
    m.component.addFiles([file]);await flush()
    expect(m.target.textContent).toContain('Preparing attachments')
    accept();await flush()
    expect(m.onSendNext).not.toHaveBeenCalled()
  })
  it('names a slash command Send, not Queue, while Pi works',async()=>{
    const m=await busyChat({},()=>json({request_id:'req-1',state:'accepted'}))
    type(byLabel(m.target,'Message Pi'),'later')
    expect(byLabel(m.target,'Queue, then open Beta')).not.toBeNull()
    type(byLabel(m.target,'Message Pi'),'/help')
    expect(byLabel(m.target,'Queue, then open Beta')).toBeNull()
    expect(byLabel(m.target,'Send, then open Beta')).not.toBeNull()
  })
  it('offers slash commands and queues a busy message through an explicit delivery choice',async()=>{
    const {target,ES,fetchFn}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities,state:'running',run_id:'run'}));await flush()
    type(byLabel(target,'Message Pi'),'/he')
    expect(byLabel(target,'Pi commands').textContent).toContain('/help')
    type(byLabel(target,'Message Pi'),'follow up')
    expect(buttonByText(target,'Queue')).toBeTruthy()
    buttonByText(target,'Queue').click();await flush()
    expect(fetchFn.calls.find(call=>call.method==='POST').body.delivery).toBe('followUp')
  })
  it('answers the current inline question once and keeps terminal-only prompts actionable',async()=>{
    const {target,ES,fetchFn}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities,state:'waiting',waiting:{id:'prompt-one',kind:'confirm',title:'Allow this?'}}));await flush()
    expect(byLabel(target,'Pi question').textContent).toContain('Allow this?')
    buttonByText(target,'Confirm').click();await flush()
    expect(fetchFn.calls.find(call=>call.method==='POST').body).toMatchObject({action:'answer',prompt_id:'prompt-one',value:true})
    expect(target.textContent).toContain('Answer sent')
    ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities,state:'waiting',waiting:{kind:'custom',title:'Custom interaction'}}));await flush()
    expect(byLabel(target,'Pi question')).toBeNull()
    expect(buttonByText(target,'Answer in terminal')).toBeTruthy()
  })
})

describe('voice dictation', () => {
  function voice(props = {}, first = {}) {
    let session
    const startDictation = vi.fn(callbacks => (session = { ...callbacks, stop: vi.fn(), cancel: vi.fn(() => callbacks.onDone(null)) }))
    const m = render({ dictationEnabled: true, deps: { startDictation }, ...props })
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 2, ...first })); flushSync()
    return { ...m, startDictation, session: () => session, posts: () => m.fetchFn.calls.filter(call => call.method === 'POST') }
  }
  const agents = [['Pi', {}], ['Antigravity', { agent: 'agy', capabilities: { queue: false } }]]
  it.each(agents)('finishes and sends directly to %s', async (label, first) => {
    const m = voice({}, first)
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); m.session().onLevel(0.5); m.session().onPartial('Run the'); await flush()
    expect(byLabel(m.target, 'Microphone level')).toBeTruthy()
    expect(byLabel(m.target, 'Live transcript').textContent).toBe('Run the')
    byLabel(m.target, 'Finish and send').click()
    expect(m.session().stop).toHaveBeenCalled()
    m.session().onDone({ text: 'Run the tests' }); await flush()
    expect(m.posts()).toHaveLength(1)
    expect(m.posts()[0].body).toMatchObject({ action: 'send', text: 'Run the tests' })
    expect(byLabel(m.target, 'Voice dictation')).toBeNull()
    expect(document.activeElement).toBe(byLabel(m.target, 'Message ' + label))
  })
  it('keeps words still being transcribed when another session is opened', async () => {
    const localStorage = fakeStorage()
    const leave = async text => {
      const m = voice()
      unmount(m.component); mounted = mounted.filter(item => item.component !== m.component)
      const old = render({ dictationEnabled: true, deps: { localStorage, startDictation: callbacks => (old.session = { ...callbacks, stop: vi.fn(), cancel: vi.fn() }) } })
      byLabel(old.target, 'Dictate message').click(); await flush()
      old.session.onPhase('recording'); await flush()
      byLabel(old.target, 'Finish and send').click()
      unmount(old.component); mounted = mounted.filter(item => item.component !== old.component)
      expect(old.session.cancel).not.toHaveBeenCalled()
      return () => { old.session.onDone({ text }); return old.fetchFn.calls.filter(call => call.method === 'POST') }
    }
    // Nothing has the conversation open: the words wait in its draft.
    const first = await leave('first words')
    expect(first()).toHaveLength(0)
    // It is open again by the time they come: they join its draft.
    const second = await leave('second words')
    const back = render({ deps: { localStorage } })
    expect(byLabel(back.target, 'Message Pi').value).toBe('first words')
    expect(second()).toHaveLength(0); await flush()
    expect(byLabel(back.target, 'Message Pi').value).toBe('first words second words')
  })
  it('leaves Escape to a dialog opened over the recording', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    const dialog = document.createElement('div')
    dialog.setAttribute('aria-modal', 'true'); document.body.append(dialog)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    expect(m.session().cancel).not.toHaveBeenCalled()
  })
  it('puts finished text in the draft without sending it', async () => {
    const m = voice()
    type(byLabel(m.target, 'Message Pi'), 'Please')
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    byLabel(m.target, 'Finish dictation').click()
    m.session().onDone({ text: 'run the tests' }); await flush()
    expect(byLabel(m.target, 'Message Pi').value).toBe('Please run the tests')
    expect(m.posts()).toHaveLength(0)
  })
  it('keeps the draft in view and only ever adds to it', async () => {
    const m = voice()
    const editor = byLabel(m.target, 'Message Pi')
    type(editor, 'Keep all of this')
    editor.dispatchEvent(new Event('focusin', { bubbles: true }))
    editor.setSelectionRange(0, 4) // selected text is not replaced
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    expect(byLabel(m.target, 'Voice dictation').textContent).toContain('Adding to your draft')
    expect(editor.value).toBe('Keep all of this')
    expect(editor.getAttribute('contenteditable')).toBe('false')
    byLabel(m.target, 'Finish dictation').click()
    m.session().onDone({ text: 'and' }); await flush()
    expect(editor.value).toBe('Keep and all of this')
    expect(editor.getAttribute('contenteditable')).toBe('true')
  })
  it('keeps, but does not send, the words heard before a recording broke', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    byLabel(m.target, 'Finish and send').click()
    m.session().onDone({ text: 'half of', error: 'Dictation was cut off.' }); await flush()
    expect(byLabel(m.target, 'Message Pi').value).toBe('half of')
    expect(m.target.querySelector('[role=alert]').textContent).toContain('cut off')
    expect(m.posts()).toHaveLength(0)
  })
  it('taps the shortcut to start and to finish, and holds it to talk', async () => {
    const m = voice()
    const key = type => { window.dispatchEvent(Object.assign(new KeyboardEvent(type, { code: 'KeyD', key: '∂', altKey: true, cancelable: true }), { getModifierState: () => false })) }
    key('keydown'); key('keyup'); await flush()
    m.session().onPhase('recording'); await flush()
    expect(m.session().stop).not.toHaveBeenCalled()
    key('keydown'); key('keyup')
    expect(m.session().stop).toHaveBeenCalledTimes(1)
    m.session().onDone({ text: 'one' }); await flush()
    key('keydown'); await flush()
    m.session().onPhase('recording')
    await new Promise(resolve => setTimeout(resolve, 450)); await flush()
    expect(byLabel(m.target, 'Voice dictation').textContent).toContain('Let go to finish')
    key('keyup')
    expect(m.session().stop).toHaveBeenCalledTimes(1)
    m.session().onDone({ text: 'two' }); await flush()
    expect(byLabel(m.target, 'Message Pi').value).toBe('one two')
    expect(m.posts()).toHaveLength(0)
  })
  it('counts down to the limit', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    try {
      const m = voice()
      byLabel(m.target, 'Dictate message').click(); await flush()
      m.session().onPhase('recording'); await flush()
      vi.advanceTimersByTime(569_000); await flush()
      expect(m.target.querySelector('.dictation-time').textContent).toBe('9:29')
      vi.advanceTimersByTime(11_000); await flush()
      expect(m.target.querySelector('.dictation-time').textContent).toBe('20s left')
    } finally { vi.useRealTimers() }
  })
  it('never sends the shown draft, or replaces it, while recording', async () => {
    const m = voice()
    const editor = byLabel(m.target, 'Message Pi')
    type(editor, 'Do not delete')
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    for (const init of [{ key: 'Enter' }, { key: 'Enter', metaKey: true }, { key: 'Enter', altKey: true }, { key: 'ArrowUp' }]) editor.dispatchEvent(new KeyboardEvent('keydown', { ...init, bubbles: true, cancelable: true }))
    m.target.querySelector('form').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); await flush()
    expect(m.posts()).toHaveLength(0)
    expect(editor.value).toBe('Do not delete')
  })
  it.each([['unchanged', 'as spoken'], ['check', 'Check the text']])('says what a result marked %s means', async (mark, notice) => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onDone({ text: 'merge it', original: 'do not merge it', [mark]: true }); await flush()
    expect(byLabel(m.target, 'Message Pi').value).toBe('merge it')
    expect(m.target.querySelector('[role=alert]').textContent).toContain(notice)
  })
  it('keeps a dictation notice through a reconnect, until it is dismissed', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.ES.instances[0].fail(); await flush() // reconnecting
    m.session().onDone({ text: 'merge it', original: 'do not merge it', check: true }); await flush()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 3 })); await flush()
    expect(m.target.textContent).toContain('Check the text before you send it')
    byLabel(m.target, 'Dismiss dictation notice').click(); await flush()
    expect(m.target.textContent).not.toContain('Check the text before you send it')
  })
  it('keeps plain keys from the page while the words are on their way', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    m.session().onPhase('transcribing'); await flush()
    const seen = []
    const listen = event => seen.push(event.key)
    window.addEventListener('keydown', listen)
    for (const key of ['Enter', 'ArrowDown', 'u', '/', 'Escape', 'Tab']) document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }))
    for (const modifier of ['metaKey', 'ctrlKey', 'altKey']) for (const key of ['Enter', 'ArrowUp', '/', 'k']) document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key, [modifier]: true, bubbles: true, cancelable: true }))
    window.removeEventListener('keydown', listen)
    expect(seen).toEqual(['Escape', 'Tab', 'k', 'k', 'k'])
  })
  it('offers to send at once only for words as spoken', async () => {
    globalThis.localStorage?.removeItem('devx_dictation_cleanup')
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    expect(byLabel(m.target, 'Finish and send')).toBeTruthy()
    m.target.querySelector('[aria-label="Clean up"] input[value="names"]').click(); await flush()
    expect(byLabel(m.target, 'Finish and send')).toBeNull()
    globalThis.localStorage?.removeItem('devx_dictation_cleanup')
  })
  it('finishes when something covers the recording', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    const overlay = document.createElement('div'); overlay.dataset.overlay = ''; document.body.append(overlay)
    await new Promise(resolve => setTimeout(resolve, 300))
    expect(m.session().stop).toHaveBeenCalledWith(true)
  })
  it('does not leave the focus on Cancel once the recording has ended', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    m.session().onPhase('transcribing'); await flush()
    expect(document.activeElement.textContent).toContain('Transcribing')
  })
  it('puts words in the draft of a conversation that is briefly gone', async () => {
    const localStorage = fakeStorage()
    let session
    const m = render({ dictationEnabled: true, deps: { localStorage, startDictation: callbacks => (session = { ...callbacks, stop: vi.fn(), cancel: vi.fn() }) } })
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 3, session_id: 'pi-s2' })); await flush()
    session.onDone({ text: 'long thought', original: 'um long thought' }); await flush()
    const back = render({ deps: { localStorage } })
    expect(byLabel(back.target, 'Message Pi').value).toBe('long thought')
    // With the way back, once it is connected.
    back.ES.instances[0].emit('snapshot', snapshot({ revision: 2 })); await flush()
    buttonByText(back.target, 'Use my exact words').click(); await flush()
    expect(byLabel(back.target, 'Message Pi').value).toBe('um long thought')
  })
  it('sends the conversation only when a clean up is chosen, and remembers that', async () => {
    globalThis.localStorage?.removeItem('devx_dictation_cleanup')
    const m = voice({}, { messages: [{ id: 'a1', role: 'assistant', text: 'Gatepost is running' }, { id: 't1', role: 'tool', text: 'raw output' }] })
    byLabel(m.target, 'Dictate message').click(); await flush()
    const choice = mode => m.target.querySelector(`[aria-label="Clean up"] input[value="${mode}"]`)
    expect(m.session().cleanup).toBe('')
    expect(choice('').checked).toBe(true)
    m.session().setCleanup = vi.fn()
    choice('rewrite').click(); await flush()
    expect(m.session().setCleanup).toHaveBeenCalledWith('rewrite')
    expect(m.session().context().context).toContain('Gatepost is running')
    expect(m.session().context().context).not.toContain('raw output')
    m.session().onDone(null); await flush()
    byLabel(m.target, 'Dictate message').click(); await flush()
    expect(m.session().cleanup).toBe('rewrite')
    m.session().onDone(null); await flush()
    // It can be turned off before anything is sent.
    byLabel(m.target, 'Add attachment or command').click(); await flush()
    const before = byLabel(m.target, 'Dictation clean up')
    expect(before.value).toBe('rewrite')
    before.value = ''; before.dispatchEvent(new Event('change', { bubbles: true }))
    byLabel(m.target, 'Dictate message').click(); await flush()
    expect(m.session().cleanup).toBe('')
    globalThis.localStorage?.removeItem('devx_dictation_cleanup')
  })
  it('offers the exact words back until the cleaned up ones are edited', async () => {
    const m = voice()
    const editor = byLabel(m.target, 'Message Pi')
    const dictate = async () => { byLabel(m.target, 'Dictate message').click(); await flush(); m.session().onDone({ text: 'Run the tests.', original: 'um run the the tests' }); await flush() }
    type(editor, 'Please.')
    await dictate()
    expect(editor.value).toBe('Please. Run the tests.')
    buttonByText(m.target, 'Use my exact words').click(); await flush()
    expect(editor.value).toBe('Please. um run the the tests')
    expect(buttonByText(m.target, 'Use my exact words')).toBeFalsy()
    type(editor, ''); await dictate()
    type(editor, 'Run some tests.'); await flush()
    expect(buttonByText(m.target, 'Use my exact words')).toBeFalsy()
    // Sent: the same words typed later are not the dictated ones.
    type(editor, ''); await dictate()
    byLabel(m.target, 'Send').click(); await flush()
    type(editor, 'Run the tests.'); await flush()
    expect(buttonByText(m.target, 'Use my exact words')).toBeFalsy()
  })
  it('fits the words to the cursor, and puts them there even after another session was open', async () => {
    const localStorage = fakeStorage()
    let session
    const m = render({ dictationEnabled: true, deps: { localStorage, startDictation: callbacks => (session = { ...callbacks, stop: vi.fn(), cancel: vi.fn() }) } })
    const editor = byLabel(m.target, 'Message Pi')
    type(editor, 'Update the before release.')
    editor.dispatchEvent(new Event('focusin', { bubbles: true }))
    editor.setSelectionRange(10, 10)
    byLabel(m.target, 'Dictate message').click(); await flush()
    expect(session.context()).toMatchObject({ before: 'Update the', after: ' before release.' })
    session.onPhase('recording'); await flush()
    byLabel(m.target, 'Finish dictation').click()
    unmount(m.component); mounted = mounted.filter(item => item.component !== m.component)
    session.onDone({ text: 'session list', original: 'Um, session list.' })
    const back = render({ deps: { localStorage } })
    expect(byLabel(back.target, 'Message Pi').value).toBe('Update the session list before release.')
  })
  it('says when cleaning up failed', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onDone({ text: 'um yes', unchanged: true }); await flush()
    expect(byLabel(m.target, 'Message Pi').value).toBe('um yes')
    expect(m.target.querySelector('[role=alert]').textContent).toContain('words as spoken')
  })
  it('neither sends nor adds text to a conversation that changed while recording', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    byLabel(m.target, 'Finish and send').click()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 3, session_id: 'pi-s2' })); await flush()
    m.session().onDone({ text: 'for the old one' }); await flush()
    expect(m.posts()).toHaveLength(0)
    expect(byLabel(m.target, 'Message Pi').value).toBe('')
    // The words are shown, not lost.
    expect(m.target.querySelector('[role=alert]').textContent).toContain('for the old one')
  })
  it('cannot send directly to a busy Antigravity, but can still dictate', async () => {
    const m = voice({}, { agent: 'agy', state: 'running', run_id: 'r1', capabilities: { queue: false } })
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onPhase('recording'); await flush()
    expect(byLabel(m.target, 'Finish and send').disabled).toBe(true)
    expect(byLabel(m.target, 'Finish dictation').disabled).toBe(false)
  })
  it('can put back what a discarded recording heard, until the draft is edited', async () => {
    const m = voice()
    const editor = byLabel(m.target, 'Message Pi')
    const discard = async () => {
      byLabel(m.target, 'Dictate message').click(); await flush()
      m.session().onDone({ discarded: 'Run the tests' }); await flush()
    }
    type(editor, 'Please'); await discard()
    expect(editor.value).toBe('Please')
    expect(byLabel(m.target, 'Last dictation').textContent).toContain('Recording discarded.')
    buttonByText(m.target, 'Restore text').click(); await flush()
    expect(editor.value).toBe('Please Run the tests')
    expect(buttonByText(m.target, 'Restore text')).toBeFalsy()
    await discard()
    type(editor, 'Something else'); await flush()
    expect(buttonByText(m.target, 'Restore text')).toBeFalsy()
    // Sent and typed again: not offered again.
    await discard()
    byLabel(m.target, 'Send').click(); await flush()
    expect(m.posts()).toHaveLength(1)
    type(editor, 'Something else'); await flush()
    expect(byLabel(m.target, 'Last dictation').textContent.trim()).toBe('')
  })
  it('does not offer discarded words to another conversation, or old clean up news again', async () => {
    const m = voice()
    const last = () => byLabel(m.target, 'Last dictation').textContent.trim()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onDone({ text: 'Yes.', original: 'um yes' }); await flush()
    expect(last()).toContain('cleaned up')
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onDone(null); await flush()
    expect(last()).toBe('')
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 3, session_id: 'pi-s2' })); await flush()
    m.session().onDone({ discarded: 'for the old one' }); await flush()
    expect(last()).toBe('')
    expect(m.posts()).toHaveLength(0)
  })
  it('tidies with the conversation it was recorded in', async () => {
    const m = voice({}, { messages: [{ id: 'a1', role: 'assistant', text: 'About Gatepost' }] })
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 3, session_id: 'pi-s2', messages: [{ id: 'b1', role: 'assistant', text: 'About Caddy' }] })); await flush()
    expect(m.session().context().context).toContain('Gatepost')
    expect(m.session().context().context).not.toContain('Caddy')
  })
  it.each([[false, 'gives up'], [true, 'goes on']])('with the page left while the microphone started, and focus back: %s, it %s', async back => {
    vi.useFakeTimers()
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(back)
    try {
      const m = voice()
      window.dispatchEvent(Object.assign(new KeyboardEvent('keydown', { code: 'KeyD', key: '∂', altKey: true, cancelable: true }), { getModifierState: () => false })); flushSync()
      vi.advanceTimersByTime(500); window.dispatchEvent(new Event('blur')); flushSync()
      expect(m.session().cancel).not.toHaveBeenCalled()
      m.session().onPhase('recording'); flushSync()
      vi.advanceTimersByTime(1100); flushSync()
      expect(m.session().cancel).toHaveBeenCalledTimes(back ? 0 : 1)
      expect(m.target.textContent.includes('You let go before the microphone was ready')).toBe(!back)
    } finally { hasFocus.mockRestore(); vi.useRealTimers() }
  })
  it('cancels on Escape and shows errors', async () => {
    const m = voice()
    byLabel(m.target, 'Dictate message').click(); await flush()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })); await flush()
    expect(m.session().cancel).toHaveBeenCalled()
    expect(byLabel(m.target, 'Voice dictation')).toBeNull()
    byLabel(m.target, 'Dictate message').click(); await flush()
    m.session().onDone({ error: 'No speech detected. Try again.' }); await flush()
    expect(m.target.querySelector('[role=alert]').textContent).toContain('No speech detected')
  })
  it('offers no microphone when dictation is off or the chat is read-only', () => {
    expect(byLabel(voice({ dictationEnabled: false }).target, 'Dictate message')).toBeNull()
    expect(byLabel(voice({}, { read_only: true }).target, 'Dictate message')).toBeNull()
  })
})

describe('Antigravity ChatView', () => {
  const capabilities={commands:true,questions:true,queue:true,queue_edit:true,models:true,thinking:false,history:true,images:true,text_attachments:true,runtime_updates:false}
  const catalog={...BINDING,agent_version:'Antigravity 1.6.0',commands:[{name:'mode',description:'Switch agent mode',native:true,source:'devx'}],models:[{provider:'agy',id:'gemini-4-neon-high',name:'Gemini 4 Neon (High)'}],thinking_levels:[]}
  it('labels the agent, answers a permission prompt and hides Pi-only controls',async()=>{
    const {target,ES,fetchFn}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    ES.instances[0].emit('snapshot',snapshot({agent:'agy',revision:2,capabilities,model:'agy/gemini-4-neon-high',state:'waiting',waiting:{id:'prompt-one',kind:'select',title:'Allow: echo hi',options:['Allow','Deny']}}));await flush()
    expect(byLabel(target,'Message Antigravity')).toBeTruthy()
    expect(byLabel(target,'Message Pi')).toBeNull()
    expect(byLabel(target,'Antigravity question').textContent).toContain('Allow: echo hi')
    // agy has no hot-updatable bridge; the Pi "needs an update" banner must not show.
    expect(byLabel(target,'Pi connection update')).toBeNull()
    const allow=[...target.querySelectorAll('input[type=radio]')].find(input=>input.value==='Allow')
    allow.click();flushSync()
    buttonByText(target,'Choose').click();await flush()
    expect(fetchFn.calls.find(call=>call.method==='POST').body).toMatchObject({action:'answer',prompt_id:'prompt-one',value:'Allow'})
  })
  it('queues or redirects a message while agy works',async()=>{
    const {target,ES,fetchFn}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    const running={agent:'agy',capabilities,model:'agy/gemini-4-neon-high',state:'running',run_id:'run'}
    const sends=()=>fetchFn.calls.filter(call=>call.method==='POST').map(call=>[call.body.text,call.body.delivery])
    ES.instances[0].emit('snapshot',snapshot({...running,revision:3}));await flush()
    type(byLabel(target,'Message Antigravity'),'follow up')
    const delivery=byLabel(target,'Message delivery')
    expect(delivery.closest('div').textContent).toContain('While working')
    buttonByText(target,'Queue').click();await flush()
    ES.instances[0].emit('snapshot',snapshot({...running,revision:4,queued_followups:[{id:'queued-1',version:1,text:'follow up',status:'queued',image_count:0,text_attachment_count:0}]}));await flush()
    expect(byLabel(target,'Queued messages').textContent).toContain('until Antigravity is ready')
    type(byLabel(target,'Message Antigravity'),'change of plan')
    const select=byLabel(target,'Message delivery')
    select.value='steer';select.dispatchEvent(new Event('change',{bubbles:true}));flushSync()
    buttonByText(target,'Redirect').click();await flush()
    expect(sends()).toEqual([['follow up','followUp'],['change of plan','steer']])
  })
  it('offers only what Antigravity accepts while it works, and keeps Resume in view',async()=>{
    const {target,ES}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    const running={agent:'agy',capabilities,model:'agy/gemini-4-neon-high',state:'running',run_id:'run'}
    ES.instances[0].emit('snapshot',snapshot({...running,revision:3}));await flush()
    type(byLabel(target,'Message Antigravity'),'/mode plan')
    expect(target.querySelector('button.composer-send').disabled).toBe(true)
    expect(target.textContent).toContain('Commands are available when Antigravity is idle')
    type(byLabel(target,'Message Antigravity'),'change of plan')
    const select=byLabel(target,'Message delivery')
    select.value='steer';select.dispatchEvent(new Event('change',{bubbles:true}));flushSync()
    expect(target.querySelector('button.composer-send').disabled).toBe(false)
    buttonByText(target,'Stop').click();await flush()
    expect(target.querySelector('button.composer-send').disabled).toBe(true)
    const queued=[{id:'queued-1',version:1,text:'later',status:'queued',image_count:0,text_attachment_count:0}]
    ES.instances[0].emit('snapshot',snapshot({agent:'agy',revision:4,capabilities,state:'idle',queued_followups:queued,queue_paused:true,queue_error:'It was not sent.'}));await flush()
    const resume=buttonByText(target,'Resume queue')
    expect(resume.closest('details')).toBeNull()
    expect(resume.disabled).toBe(false)
    expect(target.textContent).not.toContain('Check Terminal before repeating')
  })
  it('turns local file links into previews and never into raw file:// hrefs',async()=>{
    const {target,ES}=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}))
    const text='Wrote [Implementation plan](file:///Users/me/.gemini/antigravity-cli/brain/c1/implementation_plan.md) and saved file:///tmp/x.md. See [shot](file:///Users/me/w/shot.png) and [tool](file:///Users/me/w/tool.bin).'
    ES.instances[0].emit('snapshot',snapshot({agent:'agy',revision:2,capabilities,messages:[{id:'a1',role:'assistant',text}]}));await flush()
    expect([...target.querySelectorAll('a')].some(a=>/^(file|devx-file):/i.test(a.getAttribute('href')||''))).toBe(false)
    expect(target.textContent).not.toContain('](file:')
    const link=byLabel(target,'Open file: implementation_plan.md')
    expect(link.textContent).toContain('Implementation plan')
    // An unpreviewable type stays a plain name.
    expect(byLabel(target,'Open file: tool.bin')).toBeNull()
    expect(target.textContent).toContain('tool')
    const strip=byLabel(target,'Linked files')
    expect([...strip.querySelectorAll('button')].map(b=>b.getAttribute('aria-label'))).toEqual(['View file: Implementation plan','View file: shot'])
    const img=strip.querySelector('img')
    const url=new URL(img.getAttribute('src'),'http://x')
    expect(url.pathname).toBe('/api/pi-chat/file')
    expect(Object.fromEntries(url.searchParams)).toEqual({name:'alpha',window:'0',instance:BINDING.instance,path:'/Users/me/w/shot.png'})
    link.click();await flush()
    await vi.waitFor(() => { expect(document.querySelector('[aria-label="close viewer"]')).toBeTruthy() })
    expect(document.body.textContent).toContain('implementation_plan.md')
    // The inline chip opens the reply's whole file set.
    expect(document.body.textContent).toContain('1/2')
    expect(document.querySelector('[aria-label="next artifact"]')).toBeTruthy()
  })
})

describe('ChatView', () => {
  it('copies raw completed messages, shows real timestamps, and reports clipboard failure', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    const { target, ES } = render()
    ES.instances[0].emit('snapshot', snapshot({ revision: 2, messages: [
      { id: 'u1', role: 'user', text: 'Please explain', timestamp: '2026-11-26T20:30:00.000Z' },
      { id: 'a1', role: 'assistant', text: '**Hello**\n\n`world`', timestamp: '2026-11-26T20:30:01.000Z' },
      { id: 'a2', role: 'assistant', text: 'Old history without a timestamp' },
    ] }))
    flushSync()
    const responses = target.querySelectorAll('article[aria-label="Pi response"]')
    expect(responses).toHaveLength(2)
    expect(responses[0].querySelector('time')?.dateTime).toBe('2026-11-26T20:30:01.000Z')
    expect(responses[1].querySelector('time')).toBeNull()
    byLabel(responses[0], 'Copy response').click()
    await flush()
    expect(writeText).toHaveBeenLastCalledWith('**Hello**\n\n`world`')
    expect(byLabel(responses[0], 'Copy response').textContent).toContain('Copied')
    byLabel(target, 'Copy message').click()
    await flush()
    expect(writeText).toHaveBeenLastCalledWith('Please explain')
    writeText.mockRejectedValueOnce(new Error('permission denied'))
    byLabel(responses[1], 'Copy response').click()
    await flush()
    expect(responses[1].textContent).toMatch(/select.*text.*copy/i)
  })

  it('streams incremental text without offering partial-copy and labels shortened output honestly', () => {
    const { target, ES } = render()
    const stream = ES.instances[0]
    stream.emit('snapshot', snapshot({ revision: 2, state: 'running', activity: 'writing', run_id: 'run-1', messages: [{ id: 'a1', role: 'assistant', text: 'Hello', streaming: true }] }))
    flushSync()
    expect(byLabel(target, 'Copy response')).toBeNull()
    expect(target.textContent).toContain('Streaming response')
    stream.emit('snapshot', snapshot({ revision: 3, state: 'running', activity: 'writing', run_id: 'run-1', messages: [{ id: 'a1', role: 'assistant', text: 'Hello world', streaming: true }] }))
    flushSync()
    expect(target.querySelectorAll('article[aria-label="Pi response"]')).toHaveLength(1)
    expect(target.textContent).toContain('Hello world')
    stream.emit('snapshot', snapshot({ revision: 4, messages: [{ id: 'a1', role: 'assistant', text: 'Hello world', truncated: true }] }))
    flushSync()
    expect(target.textContent).not.toContain('Streaming response')
    expect(byLabel(target, 'Copy visible text')).toBeTruthy()
    expect(target.textContent).toMatch(/full.*terminal/i)
  })
  it('shows live activity near the composer and removes stale activity on disconnect, waiting and idle', () => {
    const { target, ES } = render()
    const stream = ES.instances[0]
    for (const [revision, activity, label] of [[2, 'thinking', 'Thinking…'], [3, 'writing', 'Writing…'], [4, 'working', 'Working…']]) {
      stream.emit('snapshot', snapshot({ revision, state: 'running', run_id: 'run-1', activity }))
      flushSync()
      expect(byLabel(target, 'Pi activity')?.textContent).toContain(label)
    }
    stream.emit('snapshot', snapshot({ revision: 5, state: 'running', run_id: 'run-1', messages: [{ id: 't1', role: 'tool', name: 'bash', text: '', streaming: true }] }))
    flushSync()
    expect(byLabel(target, 'Pi activity')?.textContent).toContain('bash')
    stream.onerror()
    flushSync()
    expect(byLabel(target, 'Pi activity')).toBeNull()
  })

  it('never presents an idle or waiting Pi as still thinking', () => {
    const { target, ES } = render()
    for (const [revision, state] of [[2, 'idle'], [3, 'waiting']]) {
      ES.instances[0].emit('snapshot', snapshot({ revision, state, activity: 'thinking', waiting: { title: 'Confirm' } }))
      flushSync()
      expect(byLabel(target, 'Pi activity')).toBeNull()
    }
  })
  it('exposes accessible Message Pi / Send / Terminal controls and gates Send on the live stream', () => {
    const { target, ES } = render()
    const box = byLabel(target, 'Message Pi')
    expect(box?.getAttribute('contenteditable')).toBe('true')
    const send = buttonByText(target, 'Send') || byLabel(target, 'Send')
    expect(send).toBeTruthy()
    expect(byLabel(target, 'Terminal') || buttonByText(target, 'Terminal')).toBeTruthy()
    type(box, 'hello')
    expect(send.disabled).toBe(true)
    expect(target.textContent).toMatch(/connecting/i)

    ES.instances[0].emit('snapshot', snapshot({ revision: 2 }))
    flushSync()
    expect(send.disabled).toBe(false)
    expect(target.textContent).toMatch(/live/i)
  })

  it('renders message text and markdown safely (no HTML injection)', () => {
    const { target, ES } = render()
    ES.instances[0].emit('snapshot', snapshot({
      revision: 2,
      messages: [
        { id: 'u1', role: 'user', text: '<img src=x onerror="window.__pwned=1">' },
        { id: 'a1', role: 'assistant', text: 'Here **bold** and `code`\n\n```html\n<script>alert(1)</script>\n```\n[bad](javascript:alert(1)) [ok](https://example.com)' },
      ],
    }))
    flushSync()
    expect(q(target, 'img[src="x"]')).toBe(null)
    expect(q(target, 'img[onerror]')).toBe(null)
    expect([...target.querySelectorAll('img')].every(image=>image.closest('.chat-link-icon') && image.getAttribute('referrerpolicy')==='no-referrer')).toBe(true)
    expect(q(target, 'script')).toBe(null)
    expect(target.textContent).toContain('<img src=x onerror="window.__pwned=1">')
    expect(q(target, 'strong')?.textContent).toBe('bold')
    expect(q(target, 'strong').parentElement.textContent.replace(/\s+$/, '')).toMatch(/^Here bold and code$/)
    expect(q(target, 'pre code')?.textContent).toBe('<script>alert(1)</script>')
    const links = [...target.querySelectorAll('a')]
    expect(links).toHaveLength(1)
    expect(links[0].getAttribute('href')).toBe('https://example.com/')
    expect(links[0].getAttribute('rel')).toContain('noopener')
  })

  it('collapses tool activity by default and flags running tools', () => {
    const { target, ES } = render()
    ES.instances[0].emit('snapshot', snapshot({
      revision: 2,
      state: 'running',
      run_id: 'run-1',
      messages: [
        { id: 't1', role: 'tool', name: 'read', text: 'file body' },
        { id: 't2', role: 'tool', name: 'bash', text: 'npm test', streaming: true },
      ],
    }))
    flushSync()
    const details = q(target, 'details')
    expect(details).toBeTruthy()
    expect(details.open).toBe(false)
    expect(q(details, 'summary').textContent).toMatch(/2 tools/)
    expect(q(details, 'summary').textContent).toMatch(/running/i)
  })

  it('shows Stop while a run is active and posts a run-bound stop', async () => {
    const { target, ES, fetchFn } = render()
    ES.instances[0].emit('snapshot', snapshot({ revision: 2, state: 'running', run_id: 'run-9' }))
    flushSync()
    const stop = buttonByText(target, 'Stop') || byLabel(target, 'Stop')
    expect(stop).toBeTruthy()
    expect(stop.disabled).toBe(false)
    stop.click()
    await flush()
    expect(fetchFn.calls[0].body).toMatchObject({ action: 'stop', run_id: 'run-9' })
  })

  it('shows waiting and offline states and keeps the Terminal escape hatch', () => {
    const { target, ES, onTerminal } = render()
    ES.instances[0].emit('snapshot', snapshot({ revision: 2, state: 'waiting', waiting: { kind: 'select', title: 'Pick a model' } }))
    flushSync()
    expect(target.textContent).toContain('Pick a model')
    ES.instances[0].emit('offline', { error: 'Pi exited' })
    flushSync()
    expect(target.textContent).toMatch(/offline/i)
    expect(target.textContent).toContain('Pi exited')
    const term = byLabel(target, 'Terminal') || buttonByText(target, 'Terminal')
    term.click()
    expect(onTerminal).toHaveBeenCalled()
  })

  it('sends with the button, clears the box, and closes the stream on unmount', async () => {
    const m = render()
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 2 }))
    flushSync()
    const box = byLabel(m.target, 'Message Pi')
    type(box, 'ship it')
    ;(buttonByText(m.target, 'Send') || byLabel(m.target, 'Send')).click()
    await flush()
    expect(m.fetchFn.calls[0].body).toMatchObject({ action: 'send', text: 'ship it' })
    expect(box.value).toBe('')
    unmount(m.component)
    mounted = mounted.filter(x => x !== m)
    expect(m.ES.open()).toHaveLength(0)
  })

  it('auto-scroll does not re-trigger itself (no reactive scroll loop)', async () => {
    const { target, ES } = render()
    const log = target.querySelector('[role="log"]')
    let writes = 0
    let value = 0
    Object.defineProperty(log, 'scrollTop', { configurable: true, get: () => value, set: v => { writes++; value = v } })
    Object.defineProperty(log, 'scrollHeight', { configurable: true, get: () => 1000 })
    ES.instances[0].emit('snapshot', snapshot({ revision: 2, messages: [{ id: 'a', role: 'assistant', text: 'hi' }] }))
    for (let i = 0; i < 20; i++) await flush()
    expect(writes).toBeGreaterThan(0)
    expect(writes).toBeLessThan(5)
  })

  it('shows an uncertain-send banner instead of offering a resend', async () => {
    const m = render({}, req => { if (req.method === 'POST') throw new TypeError('offline'); return json({ request_id: 'req-1', state: 'unknown' }) })
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 2 }))
    flushSync()
    type(byLabel(m.target, 'Message Pi'), 'did it land?')
    ;(buttonByText(m.target, 'Send') || byLabel(m.target, 'Send')).click()
    await flush()
    expect(m.target.textContent).toMatch(/not sure|may have/i)
    const receiptChecks = () => m.fetchFn.calls.filter(c => c.method !== 'POST' && c.path.endsWith('/commands')).length
    const before = receiptChecks()
    buttonByText(m.target, 'Check again').click()
    expect(receiptChecks()).toBe(before + 1)
    expect([...m.target.querySelectorAll('button')].some(b => /resend/i.test(b.textContent))).toBe(false)
  })
})

describe('inline slash autocomplete',()=>{
 const capabilities={commands:true}
 const catalog={...BINDING,commands:[{name:'help',description:'Discover available commands.',usage:'/help',native:true},{name:'name',description:'Give this conversation a memorable name without changing its history.',usage:'/name [name]',argument_hint:'[name]',native:true},{name:'new',description:'Start a fresh conversation.',usage:'/new',native:true}]}
 async function ready(){
  const m=render({},req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'}));m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities}));await flush();return m
 }
 function key(box,key,extra={}){box.dispatchEvent(new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true,...extra}));flushSync()}
 it('completes with arrows and Enter without submitting, then shows full usage while typing arguments',async()=>{
  const m=await ready(),box=byLabel(m.target,'Message Pi');type(box,'/n');key(box,'ArrowDown');key(box,'Enter');await flush()
  expect(box.value).toBe('/new ');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
  type(box,'/name Pixel work');expect(byLabel(m.target,'Command documentation').textContent).toContain('/name [name]');expect(byLabel(m.target,'Command documentation').textContent).toContain('without changing its history');expect(m.target.querySelector('[role="listbox"]')).toBeNull()
 })
 it('Tab completes, Escape dismisses, and IME Enter never completes or sends',async()=>{
  const m=await ready(),box=byLabel(m.target,'Message Pi');type(box,'/na');key(box,'Enter',{isComposing:true});expect(box.value).toBe('/na');key(box,'Enter',{keyCode:229});expect(box.value).toBe('/na');key(box,'Tab');await flush();expect(box.value).toBe('/name ')
  type(box,'\n/new');expect(m.target.querySelector('[role="listbox"]')).toBeNull();type(box,'/n');key(box,'Escape');expect(m.target.querySelector('[role="listbox"]')).toBeNull();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
 it('exposes a selected accessible option and touch completion without dispatch',async()=>{
  const m=await ready(),box=byLabel(m.target,'Message Pi');type(box,'/na');const option=m.target.querySelector('[role="option"][aria-selected="true"]');expect(option).toBeTruthy();expect(box.getAttribute('aria-activedescendant')).toBe(option.id);option.click();await flush();expect(box.value).toBe('/name ');expect(byLabel(m.target,'Command documentation')).toBeTruthy();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
})

describe('editable follow-up queue',()=>{
 const queued={id:'queued-one',version:1,text:'Original follow-up',status:'queued'}
 const queuedSnapshot=patch=>snapshot({revision:2,state:'running',run_id:'run-one',capabilities:{queue:true,queue_edit:true},queued_followups:[queued],...patch})
 async function ready(handler){const m=render({},handler|| (req=>json({request_id:req.body?.request_id,state:'accepted'})));m.ES.instances[0].emit('snapshot',queuedSnapshot());await flush();return m}
 it('edits only the selected version, keeping the composer and attachment payload untouched',async()=>{
  const m=await ready();type(byLabel(m.target,'Message Pi'),'Next draft');byLabel(m.target,'Edit queued message 1').click();await flush();type(byLabel(m.target,'Edit queued message'),'Revised follow-up');buttonByText(m.target,'Save queued message').click();await flush();expect(m.fetchFn.calls.find(c=>c.method==='POST').body).toMatchObject({action:'queue_update',queue_id:'queued-one',expected_version:1,text:'Revised follow-up'});expect(byLabel(m.target,'Message Pi').value).toBe('Next draft')
 })
 it('retains an edit if the message starts while editing instead of resending it',async()=>{
  const m=await ready();byLabel(m.target,'Edit queued message 1').click();await flush();type(byLabel(m.target,'Edit queued message'),'Keep this edit');m.ES.instances[0].emit('snapshot',queuedSnapshot({revision:3,queued_followups:[]}));await flush();expect(byLabel(m.target,'Edit queued message').value).toBe('Keep this edit');expect(buttonByText(m.target,'Save queued message').disabled).toBe(true);expect(buttonByText(m.target,'Copy edit to composer')).toBeTruthy();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
 it('shows pause/resume and sends a version-bound removal',async()=>{
  const m=await ready();m.ES.instances[0].emit('snapshot',queuedSnapshot({revision:3,queue_paused:true}));await flush();expect(buttonByText(m.target,'Resume queue')).toBeTruthy();byLabel(m.target,'Remove queued message 1').click();await flush();expect(m.fetchFn.calls.find(c=>c.method==='POST').body).toMatchObject({action:'queue_remove',queue_id:'queued-one',expected_version:1})
 })
 it('explains why slash commands are unavailable on an older live bridge',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2}));await flush();expect(m.target.textContent).toContain('devx pi --continue');expect(m.target.textContent).toContain('needs an update');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
})

it('keeps text typed after a queue save while its receipt is delayed',async()=>{
 let resolveSend;const reply=new Promise(resolve=>{resolveSend=resolve})
 const m=render({},req=>req.method==='POST'?reply:json({request_id:'req-1',state:'unknown'}))
 m.ES.instances[0].emit('snapshot',snapshot({revision:2,state:'running',capabilities:{queue:true,queue_edit:true},queued_followups:[{id:'q',version:1,text:'original',status:'queued'}]}));await flush()
 byLabel(m.target,'Edit queued message 1').click();await flush();type(byLabel(m.target,'Edit queued message'),'submitted edit');buttonByText(m.target,'Save queued message').click();await flush();type(byLabel(m.target,'Edit queued message'),'newer unsaved edit');resolveSend(json({request_id:'req-1',state:'accepted'}));await flush();expect(byLabel(m.target,'Edit queued message').value).toBe('newer unsaved edit')
})

it('keeps prepared attachments visible and removable alongside the editable queue',async()=>{
 const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities:{queue:true,queue_edit:true,text_attachments:true},queued_followups:[{id:'q',version:1,status:'queued',text:'later'}]}));await flush()
 await m.component.addFiles([{name:'notes.md',type:'text/markdown',size:4,text:async()=> 'note'}]);await flush();expect(byLabel(m.target,'Attachments')).toBeTruthy();expect(byLabel(m.target,'Remove notes.md')).toBeTruthy();byLabel(m.target,'Remove notes.md').click();await flush();expect(byLabel(m.target,'Attachments')).toBeNull();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
})

it('explains deferred bridge updates and keeps a typed draft intact',async()=>{
 const m=render();const capabilities={commands:true,queue:true,queue_edit:true,runtime_updates:true};m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities,bridge_update:{state:'waiting',reason:'Waiting for the active turn to finish',current_version:'one',available_version:'two'}}));await flush();type(byLabel(m.target,'Message Pi'),'keep my draft');expect(byLabel(m.target,'Chat connection update').textContent).toContain('Waiting for the active turn');m.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities,bridge_update:{state:'error',reason:'Update failed; retry after a newer version is installed'}}));await flush();expect(byLabel(m.target,'Message Pi').value).toBe('keep my draft');expect(byLabel(m.target,'Chat connection update').textContent).toContain('Update failed');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
})
it('shows a one-time updater hint even if the older bridge already supports commands and queue editing',async()=>{
 const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities:{commands:true,queue:true,queue_edit:true}}));await flush();expect(byLabel(m.target,'Pi connection update').textContent).toContain('automatic bridge updates');expect(byLabel(m.target,'Pi connection update').textContent).toContain('devx pi --continue')
})

describe('subagent activity',()=>{
 const activity={available:true,state:'live',active_count:2,omitted:0,items:[{id:'one',agent:'reviewer',status:'running',task:'Review the queue safety boundaries',current_tool:'read',progress:'Checking cancellation',model:'faux/reviewer',source:'async'},{id:'two',agent:'tester',status:'paused',task:'Exercise mobile flows',summary:'Waiting for fixture access',source:'foreground'}]}
 async function ready(){const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,state:'idle',subagents:activity}));await flush();return m}
 it('keeps background agents visible while the parent is idle and opens read-only details',async()=>{
  const m=await ready();expect(byLabel(m.target,'Subagents').textContent).toContain('2 active');byLabel(m.target,'Subagents').click();await flush();const panel=byLabel(m.target,'Subagent activity');expect(panel).toBeTruthy();expect(panel.textContent).toContain('reviewer');expect(panel.textContent).toContain('Checking cancellation');expect(panel.textContent).toContain('Review the queue safety boundaries');expect(panel.textContent).toContain('Paused');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0);byLabel(m.target,'Close subagent activity').click();await flush();expect(byLabel(m.target,'Subagent activity')).toBeNull();expect(document.activeElement).toBe(byLabel(m.target,'Subagents'))
 })
 it('retains failed and completed work, and labels stale data without inventing completion',async()=>{
  const m=await ready();byLabel(m.target,'Subagents').click();await flush();m.ES.instances[0].emit('snapshot',snapshot({revision:3,subagents:{...activity,active_count:0,items:[{...activity.items[0],status:'failed',summary:'Fixture failed'},{...activity.items[1],status:'completed',summary:'Checks passed'}]}}));await flush();const panel=byLabel(m.target,'Subagent activity');expect(panel.textContent).toContain('Failed');expect(panel.textContent).toContain('Completed');m.ES.instances[0].emit('snapshot',snapshot({revision:4,subagents:{...activity,state:'stale'}}));await flush();expect(panel.textContent).toContain('last known');expect(panel.textContent).toContain('Running')
 })
 it('explains an unavailable provider and never exposes raw metadata',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,subagents:{available:false,state:'unavailable',active_count:0,items:[],error:'No supported subagent status provider',private_path:'/private/internal.json',reasoning:'PRIVATE_REASONING'}}));await flush();byLabel(m.target,'Subagents').click();await flush();const panel=byLabel(m.target,'Subagent activity');expect(panel.textContent).toContain('No supported subagent status provider');expect(panel.textContent).not.toContain('PRIVATE_REASONING');expect(panel.textContent).not.toContain('/private/internal.json');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
})

it('never calls unknown or paused subagents finished when no live count is available',async()=>{
 const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,subagents:{available:true,state:'live',active_count:0,items:[{id:'unknown',agent:'worker',status:'unknown'}]}}));await flush();expect(byLabel(m.target,'Subagents').textContent).not.toContain('finished');m.ES.instances[0].emit('snapshot',snapshot({revision:3,subagents:{available:true,state:'live',active_count:0,items:[{id:'paused',agent:'worker',status:'paused'}]}}));await flush();expect(byLabel(m.target,'Subagents').textContent).toContain('paused')
})

describe('compact model picker',()=>{
 const models=[{provider:'anthropic',id:'opus',name:'Claude Opus'},{provider:'anthropic',id:'sonnet',name:'Claude Sonnet'},{provider:'openai',id:'codex',name:'GPT Codex'}]
 async function ready(handler){const m=render({},handler || (req=>json(req.path.endsWith('capabilities')?{...BINDING,agent_version:'1.6.1',models,commands:[],thinking_levels:['off','low','medium','high']}:{request_id:req.body?.request_id,state:'accepted'})));m.ES.instances[0].emit('snapshot',snapshot({revision:2,model:'anthropic/opus',thinking_level:'medium',capabilities:{models:true,thinking:true}}));await flush();byLabel(m.target,'Session settings').click();await flush();return m}
 it('shows provider navigation, selected model rows and effort without issuing commands',async()=>{
  const m=await ready();expect(byLabel(m.target,'Model providers')).toBeTruthy();expect(byLabel(m.target,'Pi version').textContent).toBe('Pi 1.6.1');expect(byLabel(m.target,'Provider Anthropic').querySelector('img')).toBeTruthy();expect(byLabel(m.target,'Model controls').contains(buttonByText(m.target,'Apply'))).toBe(true);expect(byLabel(m.target,'Claude Opus · Anthropic').checked).toBe(true);expect(byLabel(m.target,'Search models')).toBeTruthy();expect(byLabel(m.target,'Thinking level').value).toBe('medium');byLabel(m.target,'Provider OpenAI').click();await flush();expect(byLabel(m.target,'GPT Codex · OpenAI')).toBeTruthy();expect(byLabel(m.target,'Claude Opus · Anthropic')).toBeNull();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
 it('offers the effort levels of the chosen model, and sets them after switching to it',async()=>{
  const own=[{...models[0],thinking_levels:['off','low','medium','high']},{...models[1],thinking_levels:['off']},{...models[2],thinking_levels:['medium','xhigh']}]
  const m=await ready(req=>json(req.path.endsWith('capabilities')?{...BINDING,models:own,commands:[],thinking_levels:['off','low','medium','high']}:{request_id:req.body?.request_id,state:'accepted'}))
  byLabel(m.target,'Claude Sonnet · Anthropic').click();await flush()
  expect(byLabel(m.target,'Thinking level')).toBeNull();expect(byLabel(m.target,'Model controls').textContent).toContain('can’t be changed')
  byLabel(m.target,'Provider OpenAI').click();await flush();byLabel(m.target,'GPT Codex · OpenAI').click();await flush()
  const select=byLabel(m.target,'Thinking level');expect([...select.options].map(o=>o.value)).toEqual(['medium','xhigh']);expect(select.value).toBe('medium')
  buttonByText(m.target,'Apply').click();await flush();await flush();await flush()
  expect(m.fetchFn.calls.filter(c=>c.method==='POST').map(c=>[c.body.action,c.body.model_id||c.body.level])).toEqual([['set_model','codex'],['set_thinking','medium']])
 })
 it('keeps the effort while looking at other models',async()=>{
  const own=[{...models[0],thinking_levels:['off','medium','max']},{...models[1],thinking_levels:['off']},{...models[2],thinking_levels:['off','low']}]
  const m=await ready(req=>json(req.path.endsWith('capabilities')?{...BINDING,models:own,commands:[],thinking_levels:['off','medium','max']}:{request_id:req.body?.request_id,state:'accepted'}))
  const select=byLabel(m.target,'Thinking level');select.value='max';select.dispatchEvent(new Event('change',{bubbles:true}));await flush()
  byLabel(m.target,'Claude Sonnet · Anthropic').click();await flush()
  byLabel(m.target,'Provider OpenAI').click();await flush();byLabel(m.target,'GPT Codex · OpenAI').click();await flush()
  expect(byLabel(m.target,'Thinking level').value).toBe('low')
  byLabel(m.target,'Provider Anthropic').click();await flush();byLabel(m.target,'Claude Opus · Anthropic').click();await flush()
  expect(byLabel(m.target,'Thinking level').value).toBe('max')
 })
 it('leaves the effort to Pi when moving on from a model that has none',async()=>{
  const own=[{...models[0],thinking_levels:['off']},{...models[1],thinking_levels:['off','low','high']}]
  const m=render({},req=>json(req.path.endsWith('capabilities')?{...BINDING,models:own,commands:[],thinking_levels:['off']}:{request_id:req.body?.request_id,state:'accepted'}))
  m.ES.instances[0].emit('snapshot',snapshot({revision:2,model:'anthropic/opus',thinking_level:'off',capabilities:{models:true,thinking:true}}));await flush();byLabel(m.target,'Session settings').click();await flush()
  byLabel(m.target,'Claude Sonnet · Anthropic').click();await flush()
  const select=byLabel(m.target,'Thinking level');expect(select.value).toBe('');expect(select.options[0].textContent).toBe('Default')
  buttonByText(m.target,'Apply').click();await flush();await flush();await flush()
  expect(m.fetchFn.calls.filter(c=>c.method==='POST').map(c=>c.body.action)).toEqual(['set_model'])
 })
 it('offers levels the current model gained since Pi loaded it, and loads it again on apply',async()=>{
  const own=[{...models[0],thinking_levels:['low','high']}]
  const m=render({},req=>json(req.path.endsWith('capabilities')?{...BINDING,models:own,commands:[],thinking_levels:['low','high']}:{request_id:req.body?.request_id,state:'accepted'}))
  m.ES.instances[0].emit('snapshot',snapshot({revision:2,model:'anthropic/opus',thinking_level:'off',capabilities:{models:true,thinking:true}}));await flush();byLabel(m.target,'Session settings').click();await flush()
  const select=byLabel(m.target,'Thinking level');expect([...select.options].map(o=>o.textContent)).toEqual(['Default','Low','High']);expect(select.value).toBe('')
  select.value='high';select.dispatchEvent(new Event('change',{bubbles:true}));await flush()
  buttonByText(m.target,'Apply').click();await flush();await flush();await flush()
  expect(m.fetchFn.calls.filter(c=>c.method==='POST').map(c=>[c.body.action,c.body.model_id||c.body.level])).toEqual([['set_model','opus'],['set_thinking','high']])
 })
 it('refreshes the Pi catalog on reopen and finds new Claude and Astra models across providers',async()=>{
  let available=models
  const m=await ready(()=>json({...BINDING,models:available,commands:[],thinking_levels:['medium']}))
  byLabel(m.target,'Close session settings').click();await flush()
  const added=[
   {provider:'anthropic-cli',id:'claude-opus-5-6',name:'Claude Opus 5.6'},
   {provider:'anthropic-cli',id:'claude-sonnet-5-6',name:'Claude Sonnet 5.6'},
   {provider:'openai-codex',id:'gpt-6.3-astra',name:'GPT-6.3 Astra'}
  ]
  available=[...models,...added]
  byLabel(m.target,'Session settings').click();await flush()
  for(const model of added){
   type(byLabel(m.target,'Search models'),model.name);await flush()
   expect(m.target.textContent).toContain(model.name)
  }
  expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
 it('searches across providers, gives an empty state, and dismisses without applying the draft',async()=>{
  const m=await ready();type(byLabel(m.target,'Search models'),'codex');await flush();expect(byLabel(m.target,'GPT Codex · OpenAI')).toBeTruthy();type(byLabel(m.target,'Search models'),'no such model');await flush();expect(m.target.textContent).toContain('No models found');byLabel(m.target,'Close session settings').click();await flush();expect(m.target.querySelector('[role="dialog"]')).toBeNull();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })


})

describe('sent image previews',()=>{
 afterEach(()=>vi.unstubAllGlobals())
 const png='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg=='
 const message={id:'photo',role:'user',text:'Please review this',images:[{index:0,mime_type:'image/png'}]}
 async function ready(handler){vi.stubGlobal('IntersectionObserver',undefined);const revokeURL=vi.fn();const m=render({deps:{imagePreview:{createURL:()=> 'blob:unit-image',revokeURL}}},handler|| (req=>json(req.path.endsWith('/image') ? {...BINDING,history_generation:0,message_id:'photo',index:0,mime_type:'image/png',data:png} : {...BINDING,models:[],commands:[]})));m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities:{image_previews:true},messages:[message]}));await flush();return{...m,revokeURL}}
 it('loads and expands the submitted image, then restores thumbnail focus on Escape',async()=>{
  const m=await ready();const tile=byLabel(m.target,'Open attached image 1');expect(tile).toBeTruthy();expect(tile.querySelector('img').src).toBe('blob:unit-image');expect(m.target.textContent).toContain('Please review this');tile.click();await flush();const viewer=byLabel(m.target,'Attached image');expect(viewer).toBeTruthy();viewer.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}));await flush();expect(byLabel(m.target,'Attached image')).toBeNull();expect(document.activeElement).toBe(tile);expect(m.fetchFn.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 })
 it('offers a read-only retry when an image is unavailable and hides empty-text copy',async()=>{
  const m=await ready(req=>json(req.path.endsWith('/image') ? {error:'Not available'} : {...BINDING,models:[],commands:[]},req.path.endsWith('/image')?404:200));expect(byLabel(m.target,'Retry attached image 1')).toBeTruthy();expect(m.target.textContent).toContain('Image unavailable');m.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:{image_previews:true},messages:[{...message,text:''}]}));await flush();expect(byLabel(m.target,'Copy message')).toBeNull()
 })
})

describe('subagent notice cards',()=>{
 const raw='Subagent needs attention: worker\nRun: 9ce95429-d020-4a8e-a74f-d64886f8dc6b step 1\nSignal: worker has had tool bash open for 240s\nRecovery: inspect the command before deciding whether to interrupt.\nStatus: subagent({ action: "status" })'
 const notice={kind:'attention',agent:'worker',signal:'tool_open_threshold',reason:'Long-running tool',current_tool:'bash',tool_duration_ms:240000,turns:80,tokens:133846,tool_count:93}
 it('shows a concise read-only card and keeps full diagnostics collapsed',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'notice',role:'assistant',text:raw,subagent_notice:notice}],subagents:{available:true,state:'live',active_count:1,items:[]}}));await flush();const card=byLabel(m.target,'Subagent notice');expect(card).toBeTruthy();expect(card.textContent).toContain('bash had been running for 4m.');expect(card.textContent).toContain('133.8k tokens');expect(card.querySelector('details').open).toBe(false);expect(card.querySelector('pre').textContent).toBe(raw);byLabel(m.target,'View subagents').click();await flush();expect(byLabel(m.target,'Subagent activity')).toBeTruthy();expect(m.fetchFn.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 })
 it('does not reinterpret ordinary assistant text that quotes a control notice',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'quoted',role:'assistant',text:raw}]}));await flush();expect(byLabel(m.target,'Subagent notice')).toBeNull();expect(byLabel(m.target,'Pi response').textContent).toContain('Subagent needs attention')
 })
})

describe('subagent result cards',()=>{
 const raw='Background tasks completed (2): planner, reviewer\nPrivate run diagnostics and recovery instructions'
 it('shows each grouped outcome and does not call mixed results completed',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'results',role:'assistant',text:raw,subagent_notice:{kind:'results',agent:'Subagents',runs:[{agent:'planner',status:'completed',duration_ms:12000},{agent:'reviewer',status:'failed',summary:'The test suite failed.'}]}}]}));await flush();const card=byLabel(m.target,'Subagent notice');expect(card).toBeTruthy();expect(card.textContent).toContain('Mixed results');expect(byLabel(card,'Result for planner').textContent).toContain('Completed');expect(byLabel(card,'Result for reviewer').textContent).toContain('The test suite failed.');expect(card.querySelector('details').open).toBe(false);expect(card.querySelector('pre').textContent).toBe(raw)
 })
 it('keeps unresolved findings visible even when execution completed',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'blocked',role:'assistant',text:raw,subagent_notice:{kind:'results',agent:'reviewer',runs:[{agent:'reviewer',status:'completed',has_issues:true,blockers:[{agent:'reviewer',summary:'A regression still needs fixing.',addressed:false}]}]}}]}));await flush();const card=byLabel(m.target,'Subagent notice');expect(card.textContent).toContain('Needs review');expect(card.textContent).toContain('A regression still needs fixing.')
 })
})

describe('table output',()=>{
 it('renders semantic table cells and keeps plain table spacing',async()=>{
  const raw="| Name | Count |\n| :--- | ---: |\n| **worker** | `12` |\n\n+-------+-------+\n| Name  | Count |\n+-------+-------+\n| alpha |     2 |\n+-------+-------+"
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'table',role:'assistant',text:raw}]}));await flush();const table=m.target.querySelector('table');expect(table).toBeTruthy();expect(table.querySelector('th').textContent).toBe('Name');expect(table.querySelector('td strong').textContent).toBe('worker');expect(table.querySelector('td code').textContent).toBe('12');expect(table.querySelectorAll('th')[1].style.textAlign).toBe('right');expect(byLabel(m.target,'Plain text table').textContent).toContain('| alpha |     2 |')
 })
})

describe('compact chat toolbar',()=>{
 it('keeps model version and full provider context without a duplicate embedded terminal action',async()=>{
  const m=render({showTerminal:false},req=>json(req.path.endsWith('capabilities')?{...BINDING,models:[{provider:'anthropic',id:'claude-opus-5-5',name:'Claude Opus 5.5 via CLIProxyAPI Anthropic'}],commands:[],thinking_levels:['off','high']}:{state:'accepted'}))
  m.ES.instances[0].emit('snapshot',snapshot({revision:2,model:'anthropic/claude-opus-5-5',capabilities:{models:true,thinking:true},thinking_level:'high'}));await flush()
  const toolbar=byLabel(m.target,'Chat toolbar');expect(toolbar).toBeTruthy()
  const model=byLabel(toolbar,'Session settings');expect(model.textContent).toContain('Claude Opus 5.5');expect(model.textContent).not.toContain('CLIProxyAPI');expect(model.title).toContain('CLIProxyAPI')
  expect(buttonByText(toolbar,'Terminal')).toBeUndefined();expect(byLabel(toolbar,'Search messages')).toBeTruthy()
  model.click();await flush();expect(m.target.querySelector('[role="dialog"][aria-label="Session settings"]')).toBeTruthy();expect(m.fetchFn.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 })
 it('keeps standalone terminal escape and moves subagent status into the same toolbar',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,subagents:{available:true,state:'live',active_count:2,items:[{agent:'reviewer',status:'failed'}]}}));await flush()
  const toolbar=byLabel(m.target,'Chat toolbar');expect(toolbar).toBeTruthy();expect(byLabel(toolbar,'Subagents').textContent).toContain('2 active');expect(byLabel(toolbar,'Subagents').textContent).toContain('1 failed')
  buttonByText(toolbar,'Terminal').click();expect(m.onTerminal).toHaveBeenCalledOnce()
 })
})

describe('provider identity and prompt history entry point',()=>{
 it('identifies the literal Pi provider while keeping the compact toolbar',async()=>{
  const models=[{provider:'anthropic',id:'claude-opus-5-5',name:'Claude Opus 5.5'},{provider:'anthropic-cli',id:'claude-opus-5-5',name:'Claude Opus 5.5 via CLIProxyAPI Anthropic'}]
  const m=render({},req=>json(req.path.endsWith('capabilities')?{...BINDING,models,commands:[],thinking_levels:['high']}:{state:'accepted'}));m.ES.instances[0].emit('snapshot',snapshot({revision:2,model:'anthropic-cli/claude-opus-5-5',capabilities:{models:true,thinking:true}}));await flush()
  expect(byLabel(m.target,'Session settings').title).toContain('anthropic-cli');byLabel(m.target,'Session settings').click();await flush()
  expect(byLabel(m.target,'Pi provider').textContent).toContain('anthropic-cli');expect(byLabel(m.target,'Provider Anthropic CLI')).toBeTruthy();byLabel(m.target,'Provider Anthropic').click();await flush();expect(byLabel(m.target,'Pi provider').textContent).toContain('anthropic');expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
 it('offers text history even without attachment or command capabilities',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities:{runtime_updates:true},messages:[]}));await flush()
  byLabel(m.target,'Add attachment or command').click();await flush();buttonByText(m.target,'Prompt history').click();await flush()
  expect(byLabel(m.target,'Prompt history')).toBeTruthy();expect(byLabel(m.target,'Remember prompt history')).toBeTruthy();expect(m.fetchFn.calls.filter(c=>c.method==='POST')).toHaveLength(0)
 })
})

describe('compact clickable chat links',()=>{
 const url='https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ'
 it('links user and assistant URLs with compact service labels while preserving copy text',async()=>{
  const m=render();m.ES.instances[0].emit('snapshot',snapshot({revision:2,messages:[{id:'u-link',role:'user',text:'Please open '+url},{id:'a-link',role:'assistant',text:'Use [the design]('+url+').'}]}));await flush()
  const user=byLabel(m.target,'Your message').querySelector('a');expect(user).toBeTruthy();expect(user.href).toBe(url);expect(user.textContent).toContain('Agent Library');expect(user.querySelector('img').getAttribute('src')).toBe('/service-icons/agent-library.png');expect(user.rel).toContain('noreferrer')
  expect([...m.target.querySelectorAll('a')].some(a=>a.textContent.trim()==='the design')).toBe(true)
 })
 it('shows compact URL tokens inside the editable composer without a preview row',async()=>{
  const m=render();await flush();const input=byLabel(m.target,'Message Pi');type(input,'Review '+url);await flush()
  expect(byLabel(m.target,'Links in draft')).toBeNull();expect(input.getAttribute('contenteditable')).toBe('true');expect(input.querySelector('[data-inline-url]')).toBeTruthy();expect(input.value).toBe('Review '+url);expect(m.fetchFn.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 })
})

it('keeps the desktop native image-paste fallback when WebKit omits DOM files',async()=>{
 const native=vi.fn();window.__DEVX_DESKTOP=true;window.addEventListener('devx:pasteImage',native)
 try{
  const m=render();await flush();const event=new Event('paste',{bubbles:true,cancelable:true});Object.defineProperty(event,'clipboardData',{value:{files:[],getData:()=>'',types:[]}})
  byLabel(m.target,'Message Pi').dispatchEvent(event);await flush();expect(native).toHaveBeenCalledOnce();expect(m.fetchFn.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 }finally{delete window.__DEVX_DESKTOP;window.removeEventListener('devx:pasteImage',native)}
})

it('recovers only a matching worker draft with an explicit warning and no automatic send', async () => {
  const {WorkerClient} = await import('../../pilot/worker.js')
  const boat = new WorkerClient('Boat~si_one').deps(0)
  const mac = new WorkerClient('Mac~si_one').deps(0)
  const {managedPrompts} = await import(/* @vite-ignore */ resolve(here, '../undeliveredPrompt.js'))
  const key = '~Boat~si_one'
  managedPrompts.set(key, 'review task', {unconfirmed:true})
  const other = render({deps:{managed:true, promptKey:mac.promptKey}})
  const match = render({deps:{managed:true, promptKey:boat.promptKey}})
  await flush()
  expect(byLabel(other.target,'Message Pi').value).toBe('')
  expect(byLabel(match.target,'Message Pi').value).toBe('review task')
  expect(byLabel(match.target,'dismiss may-already-have-been-sent warning')).toBeTruthy()
  expect(match.fetchFn.calls.filter(c => c.method==='POST')).toHaveLength(0)
  expect(managedPrompts.get(key)).toBe('')
})

it('fetches full tool output lazily when a summarized tool group opens', async () => {
  const m = render({
    initial: {
      available: true,
      binding: BINDING,
      snapshot: snapshot({
        revision: 2,
        history_generation: 0,
        messages: [
          { id: 'tool:big', role: 'tool', name: 'bash', text: 'preview line', text_omitted: true, text_bytes: 2048 },
        ],
      }),
    },
  }, req => {
    if (req.path.startsWith('/api/pi-chat/tool-output')) {
      return json({
        instance: BINDING.instance,
        session_id: BINDING.session_id,
        history_generation: 0,
        outputs: { 'tool:big': { text: 'full expanded output body' } },
      })
    }
    return json({ available: true, binding: BINDING, snapshot: snapshot() })
  })
  await flush()
  expect(m.fetchFn.calls.filter(c => c.path.startsWith('/api/pi-chat/tool-output'))).toHaveLength(0)
  const details = m.target.querySelector('details')
  details.open = true
  details.dispatchEvent(new Event('toggle'))
  await flush()
  expect(m.fetchFn.calls.filter(c => c.path.startsWith('/api/pi-chat/tool-output'))).toHaveLength(1)
  expect(m.target.textContent).toContain('full expanded output body')
  expect(m.target.textContent).toContain('2.0 KB')

  // Search matches text inside loaded full tool output, not just preview.
  byLabel(m.target, 'Search messages').click()
  await flush()
  const search = m.target.querySelector('input[type="search"], input[placeholder*="Search"]')
  search.value = 'expanded output'
  search.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
  expect(byLabel(m.target, 'Search loaded history').textContent).toContain('full expanded output body')
})

it('does not loop retrying a failed tool output while its group stays open', async () => {
  let toolCalls = 0
  const m = render({
    initial: {
      available: true,
      binding: BINDING,
      snapshot: snapshot({
        revision: 2,
        history_generation: 0,
        messages: [{ id: 'tool:fail', role: 'tool', name: 'bash', text: 'preview', text_omitted: true, text_bytes: 512 }],
      }),
    },
  }, req => {
    if (req.path.startsWith('/api/pi-chat/tool-output')) {
      toolCalls++
      return new Response(JSON.stringify({ error: 'boom' }), { status: 500, headers: { 'Content-Type': 'application/json' } })
    }
    return json({ available: true, binding: BINDING, snapshot: snapshot() })
  })
  await flush()
  const details = m.target.querySelector('details')
  details.open = true
  details.dispatchEvent(new Event('toggle'))
  await flush()
  await flush()
  expect(toolCalls).toBe(1)
  expect(m.target.textContent).toContain('Retry')
})

it('does not poll artifacts periodically and refreshes on focus and managed turn completion', async () => {
  vi.useFakeTimers()
  try {
    let artifactCalls = 0
    const m = render({
      initialArtifacts: [],
      deps: {
        managed: true,
        listArtifacts: async () => {
          artifactCalls++
          return []
        },
      },
      initial: {
        available: true,
        binding: BINDING,
        snapshot: snapshot({ revision: 1, state: 'running', messages: [] }),
      },
    })
    await flush()
    expect(artifactCalls).toBe(0)

    await vi.advanceTimersByTimeAsync(60_000)
    await flush()
    expect(artifactCalls).toBe(0)

    // Focus wakes refresh once.
    window.dispatchEvent(new Event('focus'))
    await flush()
    expect(artifactCalls).toBe(1)

    // Managed turn completion (running -> idle) refreshes once.
    m.ES.instances[0].emit('snapshot', snapshot({ revision: 2, state: 'idle', messages: [] }))
    await flush()
    expect(artifactCalls).toBe(2)
  } finally {
    vi.useRealTimers()
  }
})

it('refreshes artifacts for direct sessions when the event stream reconnects', async () => {
  const renderHosted = async (managed) => {
    let artifactCalls = 0
    const ES = makeFakeEventSource()
    const fetchFn = makeFakeFetch(() => json({ request_id: 'req-1', state: 'accepted' }))
    const target = document.createElement('div')
    document.body.appendChild(target)
    const component = mount(ChatViewHost, {
      target,
      props: {
        Comp: ChatView,
        eventsConnected: true,
        props: {
          sessionName: 'alpha',
          windowIndex: 0,
          initial: { available: true, binding: BINDING, snapshot: snapshot({ revision: 1, state: 'idle', messages: [] }) },
          initialArtifacts: [],
          deps: {
            managed,
            listArtifacts: async () => {
              artifactCalls++
              return []
            },
            fetch: fetchFn,
            EventSource: ES,
            localStorage: fakeStorage(),
            sessionStorage: fakeStorage(),
            uuid: () => 'req-1',
            logger: { warn() {} },
          },
        },
      },
    })
    mounted.push({ component, target, ES, fetchFn })
    await flush()
    return { component, getCalls: () => artifactCalls }
  }

  const direct = await renderHosted(false)
  expect(direct.getCalls()).toBe(0)
  direct.component.setConnected(false)
  await flush()
  expect(direct.getCalls()).toBe(0)
  direct.component.setConnected(true)
  await flush()
  expect(direct.getCalls()).toBe(1)

  const managed = await renderHosted(true)
  expect(managed.getCalls()).toBe(0)
  managed.component.setConnected(false)
  await flush()
  managed.component.setConnected(true)
  await flush()
  expect(managed.getCalls()).toBe(0)
})

it('runs a queued managed artifact refresh when turn completion occurs during an active request', async () => {
  let artifactCalls = 0
  let releaseFirst
  const firstGate = new Promise(resolve => { releaseFirst = resolve })
  const m = render({
    initialArtifacts: [],
    deps: {
      managed: true,
      listArtifacts: async () => {
        artifactCalls++
        if (artifactCalls === 1) await firstGate
        return []
      },
    },
    initial: {
      available: true,
      binding: BINDING,
      snapshot: snapshot({ revision: 1, state: 'running', messages: [] }),
    },
  })
  await flush()
  // Start a focus-triggered fetch, then finish the turn before it resolves.
  window.dispatchEvent(new Event('focus'))
  await flush()
  expect(artifactCalls).toBe(1)

  m.ES.instances[0].emit('snapshot', snapshot({ revision: 2, state: 'idle', messages: [] }))
  await flush()
  expect(artifactCalls).toBe(1)

  releaseFirst()
  await flush()
  expect(artifactCalls).toBe(2)
})

it('queues a direct-session artifact refresh when SSE reconnects during an active request', async () => {
  let artifactCalls = 0
  let releaseFirst
  const firstGate = new Promise(resolve => { releaseFirst = resolve })
  const ES = makeFakeEventSource()
  const fetchFn = makeFakeFetch(() => json({ request_id: 'req-1', state: 'accepted' }))
  const target = document.createElement('div')
  document.body.appendChild(target)
  const component = mount(ChatViewHost, {
    target,
    props: {
      Comp: ChatView,
      eventsConnected: false,
      props: {
        sessionName: 'alpha',
        windowIndex: 0,
        initial: { available: true, binding: BINDING, snapshot: snapshot({ revision: 1, state: 'idle', messages: [] }) },
        initialArtifacts: [],
        deps: {
          managed: false,
          listArtifacts: async () => {
            artifactCalls++
            if (artifactCalls === 1) await firstGate
            return []
          },
          fetch: fetchFn,
          EventSource: ES,
          localStorage: fakeStorage(),
          sessionStorage: fakeStorage(),
          uuid: () => 'req-1',
          logger: { warn() {} },
        },
      },
    },
  })
  mounted.push({ component, target, ES, fetchFn })
  await flush()
  window.dispatchEvent(new Event('focus'))
  await flush()
  expect(artifactCalls).toBe(1)

  component.setConnected(true)
  await flush()
  expect(artifactCalls).toBe(1)

  releaseFirst()
  await flush()
  expect(artifactCalls).toBe(2)
})
