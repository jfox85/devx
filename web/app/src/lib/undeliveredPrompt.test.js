import test from 'node:test'
import assert from 'node:assert/strict'
import { createUndeliveredPrompts } from './undeliveredPrompt.js'

function fakeStorage() {
  const data = new Map()
  return { getItem: key => data.has(key) ? data.get(key) : null, setItem: (key, value) => data.set(key, String(value)), removeItem: key => data.delete(key) }
}

test('a prompt that could not be sent waits for its session and survives a reload', () => {
  const storage = fakeStorage()
  const announced = []
  const prompts = createUndeliveredPrompts(storage, name => announced.push(name))
  prompts.set('fix-login', 'Fix the login redirect')
  assert.equal(prompts.get('fix-login'), 'Fix the login redirect')
  assert.deepEqual(announced, ['fix-login'])
  // A new page load reads the same storage.
  const reloaded = createUndeliveredPrompts(storage)
  assert.equal(reloaded.get('fix-login'), 'Fix the login redirect')
  assert.equal(reloaded.get('other'), '')
  reloaded.clear('fix-login')
  assert.equal(createUndeliveredPrompts(storage).get('fix-login'), '')
})

test('a prompt handed back with files names where they are, and can be taken back out', () => {
  const prompts = createUndeliveredPrompts(fakeStorage())
  prompts.set('a', 'Fix this layout', { files: ['/up/a/1.png', '/up/a/2-notes.md'] })
  const offered = prompts.get('a')
  assert.equal(offered, 'Fix this layout\n\nAttached files:\n/up/a/1.png\n/up/a/2-notes.md')
  prompts.clear('a')
  prompts.retract('a', 'Fix this layout', { files: ['/up/a/1.png', '/up/a/2-notes.md'] })
  assert.equal(prompts.takeBack('a', offered), true)
})

test('a prompt with files the owner already sent is not handed back', () => {
  const prompts = createUndeliveredPrompts(fakeStorage())
  prompts.hold('a', 'Fix this layout')
  prompts.sent('a', 'Fix this layout')
  prompts.set('a', 'Fix this layout', { files: ['/up/a/1.png'] })
  assert.equal(prompts.get('a'), '')
})

test('files for a retry stay in this page and never fill the browser storage', () => {
  const storage = fakeStorage()
  const prompts = createUndeliveredPrompts(storage)
  const files = [{ id: '1', name: 'shot.png', kind: 'image', data: 'BASE64DATA' }]
  prompts.hold('a', 'Fix this layout', { again: { prompt: 'Fix this layout', files, fileCount: 1 } })
  prompts.fail('a', 'no such project')
  assert.deepEqual(prompts.failures()[0].again.files, files)
  assert.ok(!storage.getItem('devx_undelivered_prompts_v1').includes('BASE64DATA'))
  // After a reload the prompt is there, and the count says files are missing.
  const again = createUndeliveredPrompts(storage).failures()[0].again
  assert.deepEqual(again, { prompt: 'Fix this layout', fileCount: 1 })
})

test('prompts for sessions that no longer exist are dropped', () => {
  const storage = fakeStorage()
  const prompts = createUndeliveredPrompts(storage)
  prompts.set('kept', 'a')
  prompts.set('gone', 'b')
  prompts.prune(['kept', 'unrelated'])
  assert.equal(prompts.get('kept'), 'a')
  assert.equal(prompts.get('gone'), '')
})

test('broken or missing storage never throws', () => {
  const broken = { getItem() { throw new Error('denied') }, setItem() { throw new Error('full') }, removeItem() {} }
  const prompts = createUndeliveredPrompts(broken)
  prompts.set('a', 'text')
  assert.equal(prompts.get('a'), 'text') // still held for this page
  const garbage = fakeStorage()
  garbage.setItem('devx_undelivered_prompts_v1', '{not json')
  assert.equal(createUndeliveredPrompts(garbage).get('a'), '')
  assert.equal(createUndeliveredPrompts(null).get('a'), '')
})

test('a prompt is held from the moment a start is requested, and offered only once released', () => {
  const storage = fakeStorage()
  const announced = []
  const prompts = createUndeliveredPrompts(storage, name => announced.push(name), () => 1_000)
  prompts.hold('fix-login', 'Fix the login redirect')
  // Held: the start may still deliver it, so no composer shows it yet.
  assert.equal(prompts.get('fix-login'), '')
  assert.deepEqual(announced, [])
  // A reload in the middle of the start finds it and can resume watching.
  const reloaded = createUndeliveredPrompts(storage, name => announced.push(name), () => 2_000)
  assert.deepEqual(reloaded.pending(), [{ name: 'fix-login', prompt: 'Fix the login redirect' }])
  // The session is not listed yet; pruning must not drop a start in progress.
  reloaded.prune(['other'])
  assert.equal(reloaded.pending().length, 1)
  // The start could not deliver it: now it is offered.
  reloaded.set('fix-login', 'Fix the login redirect')
  assert.equal(reloaded.get('fix-login'), 'Fix the login redirect')
  assert.deepEqual(reloaded.pending(), [])
  assert.deepEqual(announced, ['fix-login'])
})

test('a held prompt for a start nobody is following is given up after a while', () => {
  const storage = fakeStorage()
  let now = 1_000
  const prompts = createUndeliveredPrompts(storage, () => {}, () => now)
  prompts.hold('fix-login', 'Fix the login redirect')
  now += 31 * 60_000
  prompts.prune(['other'])
  assert.deepEqual(prompts.pending(), [])
})

test('a prompt DevX could not confirm is marked, and one the owner sent is dropped', () => {
  const prompts = createUndeliveredPrompts(fakeStorage())
  prompts.set('a', 'Fix the login redirect', { unconfirmed: true })
  prompts.set('b', 'Add a toggle')
  assert.equal(prompts.unconfirmed('a'), true)
  assert.equal(prompts.unconfirmed('b'), false)
  // The owner typed and sent the same prompt themselves: nothing waits any more.
  prompts.sent('a', '  Fix the login redirect\n')
  assert.equal(prompts.get('a'), '')
  // Sending something else leaves the waiting prompt alone.
  prompts.sent('b', 'Something different')
  assert.equal(prompts.get('b'), 'Add a toggle')
})

test('a prompt the owner sent while the start was still trying is not handed back later', () => {
  const prompts = createUndeliveredPrompts(fakeStorage())
  prompts.hold('a', 'Fix the login redirect')
  // The owner opened the session and sent it themselves.
  prompts.sent('a', 'Fix the login redirect')
  // Then the start gave up without knowing.
  prompts.set('a', 'Fix the login redirect', { unconfirmed: true })
  assert.equal(prompts.get('a'), '')
  // A different prompt for the same name is still offered.
  prompts.hold('b', 'one')
  prompts.sent('b', 'two')
  prompts.set('b', 'one')
  assert.equal(prompts.get('b'), 'one')
})

test('a prompt confirmed late is taken back out of the draft that copied it, once', () => {
  const storage = fakeStorage(), told = []
  const prompts = createUndeliveredPrompts(storage, name => told.push(name))
  prompts.set('s', 'Fix it', { unconfirmed: true })
  prompts.clear('s') // a composer copied it
  prompts.retract('s', 'Fix it')
  assert.deepEqual(told, ['s', 's'])
  assert.equal(prompts.get('s'), '') // never offered again
  assert.equal(prompts.takeBack('s', 'Fix it, but better'), false) // edited: kept
  // Another page load, when that composer is next shown.
  const later = createUndeliveredPrompts(storage)
  assert.equal(later.takeBack('s', 'Fix it\n'), true)
  assert.equal(later.takeBack('s', 'Fix it'), false)
})

test('the prompt of a failed start is kept with its settings until it is retried or discarded', () => {
  const storage = fakeStorage()
  const prompts = createUndeliveredPrompts(storage)
  prompts.hold('s', 'Fix it', { title: 'Fix it', again: { prompt: 'Fix it', project: 'web' } })
  prompts.fail('s', 'no such branch')
  prompts.prune([]) // its session was never made, so it is never listed
  const later = createUndeliveredPrompts(storage)
  assert.deepEqual(later.failures(), [{ name: 's', prompt: 'Fix it', title: 'Fix it', again: { prompt: 'Fix it', project: 'web' }, error: 'no such branch' }])
  assert.equal(later.get('s'), '') // not offered to a composer
  assert.deepEqual(later.pending(), []) // nor followed
  later.clear('s')
  assert.deepEqual(createUndeliveredPrompts(storage).failures(), [])
})

test('worker drafts survive local pruning and never follow a replaced session or another worker', () => {
  const storage = fakeStorage()
  const workerStore = () => createUndeliveredPrompts(storage, undefined, Date.now, 'worker')
  const key = '~Boat~si_one'
  workerStore().hold(key, 'task')
  const local = createUndeliveredPrompts(storage)
  assert.deepEqual(local.pending(), [])
  local.prune([])
  const reloaded = workerStore()
  const [held] = reloaded.pending()
  reloaded.set(held.name, held.prompt, {unconfirmed:true})
  assert.equal(reloaded.unconfirmed(key), true)
  assert.equal(reloaded.get('~Boat~si_two'), '')
  assert.equal(reloaded.get('~mac~si_one'), '')
  assert.equal(reloaded.get(key), 'task')
})
