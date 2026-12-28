import test from 'node:test'
import assert from 'node:assert/strict'
import {branchFor, deliverPrompt, launchPrompt, managedStart} from './start.js'

test('prompt names are bounded and compatible with managed creation', () => {
  for (const text of ['🥳', 'fix / issue', '#'.repeat(120), 'a'.repeat(180)])
    assert.match(branchFor(text), /^[a-z0-9][a-z0-9-]{0,95}$/)
})

test('invalid branch never requests a worker grant', async () => {
  await assert.rejects(managedStart.prepare('Boat','devx','../x','task',()=>{}), /letters/)
})

function mockChat() {
  const state = {draft:'', messages:[], attachments:[], binding:{instance:'i',session_id:'s'}, snapshot:{state:'idle'}, canSend:true}
  return {state, sends:0, subscribe(fn){fn(state); return ()=>{}}, start(){}, setDraft(t){state.draft=t},
    async send(){this.sends++;state.pending={};state.draft='';setTimeout(()=>state.pending=null,10);return false}}
}

test('late receipt after a lost response never resends a prompt', async () => {
  const chat = mockChat()
  await deliverPrompt(chat, 'hello', Date.now()+1000)
  assert.equal(chat.sends,1)
})

test('a preexisting draft is preserved', async () => {
  const chat = mockChat()
  chat.state.draft='keep'
  await assert.rejects(deliverPrompt(chat, 'hello', Date.now()+1000),/activity/)
  assert.equal(chat.sends,0)
  assert.equal(chat.state.draft,'keep')
})

test('a worker startup failure hands back the prompt without repeating launch', async () => {
  let launches = 0
  const result = await launchPrompt({close(){}}, new AbortController().signal, assert.fail, async () => {
    launches++
    throw Error('Not enough free terminals.')
  })
  assert.equal(launches, 1)
  assert.equal(result.state, 'manual')
  assert.match(result.message, /free terminals/)
})

test('a persisted chat request takes over recovery exactly once even on a lost reply', async () => {
  const chat = mockChat()
  let emit, recorded = 0
  chat.subscribe = fn => { emit = fn; fn(chat.state); return () => {} }
  chat.send = async () => {
    chat.sends++
    chat.state.pending = {draft:chat.state.draft}
    emit(chat.state)
    emit(chat.state)
    throw Error('disconnected')
  }
  const result = await launchPrompt({close(){}}, new AbortController().signal, () => recorded++,
    save => deliverPrompt(chat, 'task', Date.now()+1000, save))
  assert.equal(recorded, 1)
  assert.equal(chat.sends, 1)
  assert.equal(result.state, 'recorded')
})

test('leaving the workspace cancels a queued launch', async () => {
  const result = await launchPrompt({close(){}}, AbortSignal.abort(), assert.fail, assert.fail)
  assert.equal(result.state, 'manual')
})
