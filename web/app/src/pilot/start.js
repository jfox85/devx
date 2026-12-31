import {managedPrompts} from '../lib/undeliveredPrompt.js'
import {queueBoat,refresh,label} from './boat.js'
import { createWorktree, owner, WorkerClient } from './worker.js'
import { createPiChatController } from '../lib/chat/chatController.js'

export function branchFor(text) {
  const stem = text.toLowerCase().replace(/[^a-z0-9]+/g, '-').slice(0, 52).replace(/^-|-$/g, '')
  return (stem || 'task') + '-' + crypto.randomUUID().slice(0, 6)
}

const delay = ms => new Promise(resolve => setTimeout(resolve, ms))

export const managedStart = {
  label,
  validateBranch(branch){
    if(branch && (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$/.test(branch) || branch.endsWith('-web')))
      throw Error('Use letters, numbers, underscores or hyphens, up to 96 characters. Avoid the -web suffix.')
  },
  projects: () => owner('launch-options'),
  branchFor,
  async enqueue(input,open){
    const job=await queueBoat(input)
    window.dispatchEvent(new CustomEvent('devx:queued',{detail:{job,open}}))
    refresh()
  },
  async prepare(worker, project, branch, text, status, options = {}) {
    const name = branch || branchFor(text)
    managedStart.validateBranch(name)
    status('Creating ' + name + ' on ' + worker + '…')
    const id = await createWorktree(worker, project, name, new AbortController().signal, options)
    // Cover the gap between worktree creation and the sidebar taking
    // ownership. Only this exact session can recover the unsent text.
    if (text) managedPrompts.hold('~'+id,text,{title:name})
    const client = new WorkerClient(id, () => {})
    const query = '?name=' + encodeURIComponent(name)
    try {
      status('Waiting for ' + worker + ' to report the worktree…')
      for (let i = 0; i < 45; i++) {
        try {
          await client.authorize()
          break
        } catch (e) {
          if (!e.message.includes('removed or replaced')) throw e
          await delay(1200)
        }
      }
      const session = client.grant?.session
      if (session?.name !== name || session.id !== id || session.agent !== (options.agent || 'pi'))
        throw Error('Could not confirm the worker session.')
      if (!text) { client.close(); return { id } }
      const {full} = await client.json('/api/resume-plan' + query)
      if (!full?.layout) throw Error('Full tmux startup is unavailable.')
      return {id, name, worker, full, cancel(){
        client.close()
        managedPrompts.set('~'+id,text)
      }, launch: (signal, onRecorded) =>
        launchPrompt(client, signal, onRecorded, async recorded => {
          await client.resume(full.layout)
          if (/^[!/]/.test(text)) throw Error('Commands require manual review in the composer.')
          const deadline = Date.now() + 45000
          do {
            const {windows} = await client.json('/api/windows' + query)
            for (const win of windows || []) {
              const initial = await client.json('/api/pi-chat' + query + '&window=' + win.index)
              if (!initial.available) continue
              const chat = createPiChatController({sessionName:name, windowIndex:win.index, initial, deps:client.deps(win.index)})
              try {
                await deliverPrompt(chat, text, deadline, recorded)
                return
              } finally { chat.destroy() }
            }
            await delay(1000)
          } while (Date.now() < deadline)
          throw Error('The agent has not connected yet.')
        })
      }
    } catch (e) {
      client.close()
      if (text) managedPrompts.set('~'+id,text)
      throw Object.assign(Error(name + ' was created. ' + e.message), {id})
    }
  }
}

// Once chat has persisted the request ID it owns recovery, including after
// reload. A second composer copy would bypass its receipt reconciliation.
export async function launchPrompt(client, signal, onRecorded, launch) {
  let recorded = false
  const close = () => client.close()
  signal.addEventListener('abort', close, {once:true})
  try {
    signal.throwIfAborted()
    await launch(() => {
      if (recorded) return
      recorded = true
      onRecorded()
    })
    return {state:'sent'}
  } catch (error) {
    return recorded
      ? {state:'recorded', message:'Check the chat for delivery status before sending again.'}
      : {state:'manual', message:error.message + ' Check the session for your draft.'}
  } finally {
    signal.removeEventListener('abort', close)
    close()
  }
}

// The POST may time out after Pi accepted it. Keep the controller alive
// for receipt reconciliation. Never repeat the POST on an ambiguous result.
export async function deliverPrompt(chat, text, deadline, recorded = () => {}) {
  let state
  let sending = false
  const off = chat.subscribe(value => {
    state = value
    if (sending && value.pending?.draft === text) recorded()
  })
  try {
    chat.start()
    if (state.draft || state.pending || state.messages.length || state.attachments.length)
      throw Error('Chat already has activity.')
    const binding = state.binding
    if (!binding) throw Error('The agent is not ready.')
    chat.setDraft(text)
    while (!state.canSend && Date.now() < deadline) await delay(200)
    if (!state.canSend || state.snapshot.state !== 'idle' || state.messages.length ||
        state.binding.instance !== binding.instance || state.binding.session_id !== binding.session_id ||
        state.draft !== text || state.attachments.length) throw Error('The agent is not ready.')
    sending = true
    if (await chat.send()) return
    const until = Date.now() + 15000
    while (state.pending && Date.now() < until) {
      await delay(250)
      if (state.binding?.instance !== binding.instance || state.binding?.session_id !== binding.session_id) break
      if (!state.pending && !state.error && !state.draft) return
      if (state.messages.some(m => m.role === 'user' && m.text === text)) return
    }
    throw Error(state.error || 'Prompt delivery was not confirmed.')
  } finally { off() }
}
