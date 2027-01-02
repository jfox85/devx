// Pi chat client state machine (framework-free; ChatView renders it).
//
// Responsibilities:
//  - Discovery (GET /api/pi-chat) and exactly one EventSource at a time on
//    /api/pi-chat/events, pinned to the discovered instance. Any stream error
//    or `offline` event closes the stream and *rediscovers* (with backoff)
//    rather than letting EventSource auto-reconnect to a possibly stale
//    binding. Every async callback is tagged with the stream/discovery it
//    belongs to and ignored once superseded or destroyed.
//  - Snapshots are complete and authoritative: each accepted snapshot
//    replaces the message list wholesale, so reconnects never duplicate.
//    Same-instance snapshots with an older revision are ignored.
//  - Commands only while the stream is live. Send is persisted (sessionStorage)
//    before POST; a network/5xx outcome is "unknown" and is *never* re-POSTed.
//    It is reconciled only via GET receipt. Even a 404 stays uncertain: an
//    earlier POST may still be in flight. Only an explicit receipt or a human
//    checking Terminal can resolve it.
//  - Stop pins the snapshot's run_id so a delayed stop can't abort a later run.
//  - Drafts are keyed by Pi session id and never clobbered by a late result.
//
// State is exposed through a Svelte-store-compatible subscribe().

import { createPromptHistory } from './promptHistory.js'
import { createDraftStore, createPendingStore, createAttachmentStore } from './chatStorage.js'

import { piChatFetch, PiChatEventSource } from '../piChatTransport.js'
import { classifySlash, slashName } from './chatCommands.js'
import { attachmentPayload, validateAttachments, turnText } from './chatAttachments.js'
import { createMessageImageCache } from './chatImages.js'
import { applyPiChatDelta } from './chatDelta.js'

export const MAX_TEXT_BYTES = 64 * 1024
export const RECEIPT_GRACE_MS = 5000 // retained for consumers; never proves non-delivery
const DISCOVERY_TIMEOUT_MS = 5000
const COMMAND_TIMEOUT_MS = 8000
const RECEIPT_TIMEOUT_MS = 5000
const COMMAND_NOTE_MS = 4000
const BACKOFF_MS = [1000, 2000, 5000, 10000, 15000]
const encoder = new TextEncoder()

function defaultUnauthorized() {
  try { localStorage.removeItem('devx_authed') } catch { /* ignore */ }
  try { window.location.reload() } catch { /* ignore */ }
}

export function browserStorage(name) {
  try { return globalThis[name] ?? null } catch { return null }
}

function defaultUuid() {
  return globalThis.crypto.randomUUID()
}

function sameBinding(a, b) {
  return !!a && !!b && a.instance === b.instance && a.session_id === b.session_id
}

function isSnapshot(s) {
  return !!s && typeof s === 'object' && typeof s.instance === 'string' && Array.isArray(s.messages)
}

// The bridge replaces live:<sequence> user/assistant projections with persisted
// entry IDs at turn_end. Completed tool:<callId> rows keep their stable IDs,
// but an evicted in-progress tool row is only a partial projection too.
function persistedPrefix(messages) {
  return messages.filter(message => !message.streaming && !/^live:\d+$/.test(message.id))
}

function mergeHistory(prefix, current) {
  const currentIDs = new Set(current.map(message => message.id))
  // Matching IDs belong in the authoritative window's order, not their old
  // prefix positions (e.g. a tool beside a newly persisted assistant entry).
  return [...new Map([...prefix.filter(message => !currentIDs.has(message.id)), ...current].map(message => [message.id, message])).values()]
}

export function createPiChatController({ sessionName, windowIndex, initial = null, initialCatalog = null, onBindingChange = null, deps = {} } = {}) {
  const fetchFn = deps.fetch || piChatFetch
  const EventSourceImpl = deps.EventSource || PiChatEventSource
  const uuid = deps.uuid || defaultUuid
  const now = deps.now || (() => Date.now())
  const onUnauthorized = deps.onUnauthorized || defaultUnauthorized
  const logger = deps.logger || console
  const drafts = createDraftStore({ storage: deps.localStorage ?? browserStorage('localStorage'), logger })
  const promptHistory=createPromptHistory({storage:deps.localStorage ?? browserStorage('localStorage'),now,logger})
  let promptHistoryIndex=-1,promptNavigation=null,promptDraft='',promptPolicy='',lastPromptUsers=''
  const pendingStore = createPendingStore({ storage: deps.sessionStorage ?? browserStorage('sessionStorage'), logger })

  const attachmentDrafts = createAttachmentStore({ storage: deps.sessionStorage ?? browserStorage('sessionStorage'), logger })
  const controlKey = String(windowIndex) + ':control'
  let catalogAbort = null, historyAbort = null, historyGeneration = 0, olderMessages = [], catalogAttemptedInstance = null
  const STREAMING_TOOL_REFRESH_MS = 500
  const expandedToolIds = new Set()
  const toolOutputAborts = new Set()
  const toolOutputSeq = new Map()
  const streamingToolRefreshAt = new Map()
  const streamingToolTimers = new Map()
  const pendingStreamingToolIds = new Set()
  const toolPageCursor = new Map()
  function clearStreamingToolState() {
    streamingToolRefreshAt.clear()
    for (const timer of streamingToolTimers.values()) clearTimeout(timer)
    streamingToolTimers.clear()
    pendingStreamingToolIds.clear()
  }
  const win = String(windowIndex ?? '')
  const baseQuery = () => new URLSearchParams({ name: sessionName, window: win })

  // ---- mutable internals -------------------------------------------------
  let destroyed = false
  let started = false
  let es = null
  let discovery = null // AbortController for the in-flight discovery
  let receiptAbort = null
  let reconnectTimer = null
  let receiptTimer = null
  let commandNoteTimer = null
  let attempt = 0
  let checking = null
  let receiptAttempt = 0
  const commandsInFlight = new Set()
  const completionWaiters = new Map()
  let stopRequestedFor = null
  let echoBaseline = null // user message ids present when the echoed send was issued

  const listeners = new Set()
  let state = {
    phase: 'connecting', // connecting | live | reconnecting | offline | unavailable | error
    connected: false,
    binding: null,
    snapshot: null,
    messages: [], imagePreviews: {}, toolOutputs: {},
    draft: '',promptHistory:[],promptHistoryEnabled:promptHistory.enabled(),promptHistoryIndex:-1,
    error: '',
    failedText: null,
    pending: null, // { status: 'sending'|'unknown', command, draft, createdAt, instanceChanged }
    stopping: false,
    echo: null, // { text, request_id }
    tooLong: false,
    canSend: false,
    canStop: false,
    attachments: [], delivery: 'followUp', catalog: null, catalogLoading: false, catalogError: '',
    commandResult: '', commandNote: '', commandHandoff: '', controlPending: null, answeredPromptId: null,
    historyLoading: false, historyError: '', historyBefore: null, historyHasMore: false,
  }

  const imageCache=createMessageImageCache({
    ...deps.imagePreview,
    getOwner:()=>state.binding&&state.snapshot?.instance===state.binding.instance&&state.snapshot?.session_id===state.binding.session_id ? {instance:state.binding.instance,session_id:state.binding.session_id,history_generation:state.snapshot.history_generation??0} : null,
    fetchImage:async(owner,messageId,index,signal)=>{
      const query=baseQuery();for(const [key,value]of Object.entries({...owner,message_id:messageId,index}))query.set(key,String(value))
      const response=await fetchFn(`/api/pi-chat/image?${query}`,{credentials:'same-origin',headers:{Accept:'image/*, application/json;q=0.9'},signal})
      if(response.status===401)onUnauthorized()
      if(!response.ok)throw Error('Image unavailable')
      const contentType=(response.headers?.get?.('content-type')||'').split(';',1)[0].trim().toLowerCase()
      if(contentType.startsWith('image/')){
        const parseNonNegInt = (raw) => (/^\d+$/.test(raw || '') ? Number(raw) : NaN)
        const bytes=new Uint8Array(await response.arrayBuffer())
        return {
          binary:true,
          instance:response.headers.get('x-pi-chat-instance')||'',
          session_id:response.headers.get('x-pi-chat-session-id')||'',
          history_generation:parseNonNegInt(response.headers.get('x-pi-chat-history-generation')),
          message_id:response.headers.get('x-pi-chat-message-id')||'',
          index:parseNonNegInt(response.headers.get('x-pi-chat-image-index')),
          mime_type:contentType,
          bytes,
        }
      }
      return response.json()
    },
    onChange:imagePreviews=>set({imagePreviews}),
  })

  function derive(s) {
    const snap = s.snapshot
    const tooLong = encoder.encode(turnText(s.draft, s.attachments)).length > MAX_TEXT_BYTES
    const live = s.connected && s.phase === 'live' && !!s.binding && !!snap && !snap.read_only
    const pending = s.pending
      ? { ...s.pending, instanceChanged: !!s.binding && s.pending.command.instance !== s.binding.instance }
      : null
    // What the agy bridge refuses mid-turn: slash commands, a redirect once
    // Stop was pressed, and anything while it switches model or conversation.
    const busyAgy = snap?.agent === 'agy' && snap.state === 'running'
    const stopRequested = s.stopping || (!!snap?.run_id && stopRequestedFor === snap.run_id)
    const busyReason = !busyAgy ? '' : !snap.run_id ? 'switching' : slashName(s.draft) !== null ? 'command' : stopRequested && s.delivery === 'steer' ? 'stopping' : ''
    return {
      ...s,
      pending,
      tooLong,
      busyReason,
      canSend: !busyReason && live && !snap.waiting && snap.state !== 'waiting' && (snap.state === 'idle' || !!snap.capabilities?.queue) && (!!s.draft.trim() || s.attachments.length > 0) && !tooLong && !s.pending && !s.controlPending && !validateAttachments(s.attachments),
      canStop: live && snap.state !== 'idle' && typeof snap.run_id === 'string' && snap.run_id !== ''
        && !s.stopping && stopRequestedFor !== snap.run_id,
    }
  }

  function set(patch) {
    if (destroyed) return
    state = derive({ ...state, ...patch })
    for (const fn of listeners) fn(state)
  }

  function promptPatch(sid=state.binding?.session_id) {
    const enabled=promptHistory.enabled()
    return {promptHistory:enabled?(promptNavigation??promptHistory.list(sid)):[],promptHistoryEnabled:enabled,promptHistoryIndex:enabled?promptHistoryIndex:-1,promptHistoryPersistent:promptHistory.isPersistent()}
  }
  function resetPromptNavigation(){promptHistoryIndex=-1;promptNavigation=null;promptDraft='';promptPolicy=''}
  function writePromptDraft(text,persist=true){if(persist&&state.binding)drafts.set(state.binding.session_id,text);set({draft:text,...promptPatch()})}
  function restorePromptDraft(){if(promptHistoryIndex<0)return false;const text=promptDraft;resetPromptNavigation();writePromptDraft(text);return true}
  function refreshPromptHistory(){
    const sid=state.binding?.session_id,enabled=promptHistory.enabled(),policy=promptHistory.policyKey(sid)
    if(promptNavigation&&(!enabled||policy!==promptPolicy)){const text=promptDraft;resetPromptNavigation();writePromptDraft(text)}
    set(promptPatch(sid));return enabled
  }
  function seedPrompts(sid,messages,generation){
    const users=messages.filter(message=>message?.role==='user').slice(-100)
    const signature=sid+'|'+generation+'|'+users.map(message=>message.id).join(',')
    if(signature===lastPromptUsers)return;lastPromptUsers=signature
    promptHistory.seed(sid,users);refreshPromptHistory()
  }
  function acceptedPrompt(record){
    if(!['send','command'].includes(record.command.action))return
    // Match the transcript, including review notes. Only rejection restores the raw draft.
    promptHistory.record(record.command.session_id,'request:'+record.command.instance+':'+record.command.request_id,record.command.text,record.createdAt>0?record.createdAt:undefined)
  }
  function recallPrompt(direction){
    if(direction==='restore')return restorePromptDraft()
    refreshPromptHistory();if(!state.promptHistoryEnabled||state.snapshot?.read_only||!['older','newer'].includes(direction))return false
    if(!promptNavigation){if(direction==='newer'||!state.promptHistory.length)return false;promptNavigation=state.promptHistory.map(entry=>({...entry}));promptDraft=state.draft;promptPolicy=promptHistory.policyKey(state.binding?.session_id)}
    if(direction==='newer'&&promptHistoryIndex===0)return restorePromptDraft()
    const index=promptHistoryIndex+(direction==='older'?1:-1);if(index<0||index>=promptNavigation.length)return false
    promptHistoryIndex=index;writePromptDraft(promptNavigation[index].text,false);return true
  }
  function selectPromptHistory(index){
    refreshPromptHistory();if(!state.promptHistoryEnabled||state.snapshot?.read_only||!Number.isInteger(index)||index<0||index>=state.promptHistory.length)return false
    if(!promptNavigation){promptNavigation=state.promptHistory.map(entry=>({...entry}));promptDraft=state.draft;promptPolicy=promptHistory.policyKey(state.binding?.session_id)}
    promptHistoryIndex=index;writePromptDraft(promptNavigation[index].text,false);return true
  }

  // ---- drafts --------------------------------------------------------------
  // Avoid serializing megabytes of marked images on every note keystroke.
  let reviewTimer = null
  function flushReviews() {
    if (reviewTimer === null) return
    clearTimeout(reviewTimer)
    reviewTimer = null
    if (!attachmentDrafts.set(state.binding?.session_id, state.attachments)) {
      set({error:'Could not save this note. Free browser storage before sending.'})
    }
  }

  function switchDraftSession(nextSessionId) {
    flushReviews()
    drafts.flush()
    return drafts.get(nextSessionId)
  }

  function adoptBinding(binding) {
    const prev = state.binding
    if (sameBinding(prev, binding)) {
      if (prev.pane_id !== binding.pane_id || prev.window_id !== binding.window_id) set({ binding: { ...binding } })
      return
    }
    imageCache.reset();resetPromptNavigation();lastPromptUsers=''
    const patch = { binding: { ...binding } }
    const pending=state.pending
    const origin=pending?.origin || prev
    const nativeNew=pending?.command.action==='command'&&/^\s*\/new(?:\s|$)/.test(pending.command.text||'')
    const sourceMatches=origin&&origin.session_id===pending?.command.session_id&&(
      pending?.origin ? origin.instance===pending.command.instance : true
    )
    const samePane=origin?.pane_id===binding.pane_id&&origin?.window_id===binding.window_id
    if(nativeNew&&sourceMatches&&samePane&&binding.session_id!==pending.command.session_id&&binding.instance!==pending.command.instance){
      // The host remounts Chat on a launch change. The durable origin, rather
      // than the previous transient discovery result, proves this /new intent
      // belongs to the same pane. Never infer delivery for other commands or
      // ordinary sends, or for a different pane merely shown in this window.
      if(storedPendingMatches(pending.command.request_id)&&pendingStore.clear(sessionName,windowIndex)){
        acceptedPrompt(pending)
        patch.pending=null;patch.echo=null
        Object.assign(patch,commandNotePatch('New conversation started'))
      }
    }
    if (!prev || prev.session_id !== binding.session_id) {
      patch.draft = switchDraftSession(binding.session_id)
      patch.failedText = null
      patch.attachments = attachmentDrafts.get(binding.session_id)
    }
    if (!prev || prev.instance !== binding.instance) {
      for(const waiter of completionWaiters.values()){clearTimeout(waiter.timer);waiter.resolve(false)}
      completionWaiters.clear()
      patch.snapshot = null
      if (patch.commandNote === undefined) Object.assign(patch,commandNotePatch(''))
      stopRequestedFor = null
      patch.echo = null
      patch.catalog = null; patch.catalogLoading=false; patch.historyLoading=false; catalogAttemptedInstance=null
      olderMessages = []; historyGeneration++
      patch.historyBefore = null; patch.historyHasMore = false
      patch.toolOutputs = {}; expandedToolIds.clear(); toolOutputSeq.clear(); clearStreamingToolState(); toolPageCursor.clear()
      for (const c of toolOutputAborts) c.abort()
      toolOutputAborts.clear()
      catalogAbort?.abort(); catalogAbort = null; historyAbort?.abort(); historyAbort = null
    }
    Object.assign(patch,promptPatch(binding.session_id))
    set(patch)
    if (prev && onBindingChange) onBindingChange({ ...binding })
  }

  // ---- snapshots -----------------------------------------------------------
  function acceptSnapshot(snap) {
    const current = state.snapshot
    if (current && current.instance === snap.instance && snap.revision < current.revision) return false
    if(current&&current.history_generation!==snap.history_generation){imageCache.reset();expandedToolIds.clear();toolOutputSeq.clear();clearStreamingToolState();toolPageCursor.clear();for(const c of toolOutputAborts)c.abort();toolOutputAborts.clear();set({toolOutputs:{}})}
    const finishedExpanded = []
    const streamingExpanded = []
    if (current && expandedToolIds.size) {
      const prevByID = new Map()
      for (const m of current.messages) if (m && m.role === 'tool') prevByID.set(m.id, m)
      for (const m of snap.messages) {
        if (m && m.role === 'tool' && m.text_omitted && expandedToolIds.has(m.id)) {
          const prev = prevByID.get(m.id)
          if (prev?.streaming && !m.streaming) {
            streamingToolRefreshAt.delete(m.id)
            const t = streamingToolTimers.get(m.id)
            if (t !== undefined) { clearTimeout(t); streamingToolTimers.delete(m.id) }
            pendingStreamingToolIds.delete(m.id)
            finishedExpanded.push(m.id)
          } else if (m.streaming && prev && (m.text !== prev.text || m.text_bytes !== prev.text_bytes)) {
            const loaded = state.toolOutputs[m.id]
            const ts = now()
            const elapsed = ts - (streamingToolRefreshAt.get(m.id) || 0)
            if (!loaded?.refreshing && loaded?.status !== 'loading' && elapsed >= STREAMING_TOOL_REFRESH_MS) {
              const t = streamingToolTimers.get(m.id)
              if (t !== undefined) { clearTimeout(t); streamingToolTimers.delete(m.id) }
              pendingStreamingToolIds.delete(m.id)
              streamingToolRefreshAt.set(m.id, ts)
              streamingExpanded.push(m.id)
            } else if (loaded?.refreshing || loaded?.status === 'loading') {
              pendingStreamingToolIds.add(m.id)
            } else if (!streamingToolTimers.has(m.id)) {
              const binding = state.binding ? { ...state.binding } : null
              const gen = snap.history_generation ?? 0
              const delay = Math.max(0, STREAMING_TOOL_REFRESH_MS - elapsed)
              const timer = setTimeout(() => {
                streamingToolTimers.delete(m.id)
                if (destroyed || !expandedToolIds.has(m.id) || !binding || !sameBinding(binding, state.binding) || (state.snapshot?.history_generation ?? 0) !== gen) return
                if (state.toolOutputs[m.id]?.refreshing || state.toolOutputs[m.id]?.status === 'loading') {
                  pendingStreamingToolIds.add(m.id)
                  return
                }
                loadToolOutputs([m.id], { force: true })
              }, delay)
              streamingToolTimers.set(m.id, timer)
            }
          }
        }
      }
    }
    let echo = state.echo
    if (echo && echoBaseline) {
      // Any new user message clears the echo (Pi may normalize the text).
      const landed = snap.messages.some(m => m && m.role === 'user' && !echoBaseline.has(m.id))
      if (landed) { echo = null; echoBaseline = null }
    }
    if (stopRequestedFor && snap.run_id !== stopRequestedFor) stopRequestedFor = null
    const historyChanged = current && (!sameBinding(current, snap) || current.history_generation !== snap.history_generation)
    // Older bridges lack a generation fence, so retain their conservative
    // disjoint-window reset. Versioned windows can advance without overlap.
    const legacyReplacement = current && current.history_generation == null && snap.history_generation == null
      && olderMessages.length && current.history_cursor !== snap.history_cursor
      && !current.messages.some(old => snap.messages.some(message => message.id === old.id))
    if (historyChanged || legacyReplacement) {
      olderMessages = []; historyGeneration++; historyAbort?.abort(); historyAbort = null
      set({ historyBefore: null, historyHasMore: !!snap.history_has_more, historyLoading: false })
    } else if (olderMessages.length && current) {
      // Once earlier history is requested, keep the previous live window too:
      // the next bounded snapshot may evict its leading messages. Incoming
      // snapshots still replace matching IDs with the latest streaming text.
      olderMessages = persistedPrefix(mergeHistory(olderMessages, current.messages))
    }
    set({ snapshot: snap, messages: mergeHistory(olderMessages, snap.messages), echo,
      ...(!olderMessages.length ? { historyBefore: snap.history_cursor || null, historyHasMore: !!snap.history_has_more } : {}),
    })
    seedPrompts(snap.session_id,state.messages,snap.history_generation)
    // Bridges that report catalog_revision (agy) change commands and modes live.
    if (state.catalog && current && snap.catalog_revision !== current.catalog_revision && !catalogAbort) { catalogAttemptedInstance = null; loadCatalog() }
    else if (snap.capabilities && !state.catalog && !catalogAbort && catalogAttemptedInstance!==snap.instance) loadCatalog()
    const toRefresh = finishedExpanded.length || streamingExpanded.length ? [...finishedExpanded, ...streamingExpanded] : []
    if (toRefresh.length) loadToolOutputs(toRefresh, { force: true })

    return true
  }

  // ---- stream --------------------------------------------------------------
  function closeStream() {
    if (es) {
      try { es.close() } catch { /* ignore */ }
      es = null
    }
  }

  function openStream() {
    closeStream()
    if (destroyed || !state.binding || !EventSourceImpl) return
    const q = baseQuery()
    q.set('instance', state.binding.instance)
    q.set('delta', '1')
    q.set('max_messages', '40')
    q.set('tool_summary', '1')
    if (state.snapshot && state.snapshot.instance === state.binding.instance) {
      q.set('since_revision', String(state.snapshot.revision))
      q.set('since_session_id', state.binding.session_id)
    }
    const stream = new EventSourceImpl(`/api/pi-chat/events?${q}`, { withCredentials: true })
    es = stream
    const isCurrent = () => !destroyed && es === stream

    stream.addEventListener('ready', event => {
      if (!isCurrent()) return
      let meta
      try { meta = JSON.parse(event.data) } catch { return }
      if (
        !meta ||
        meta.instance !== state.binding?.instance ||
        meta.session_id !== state.binding?.session_id ||
        meta.revision !== state.snapshot?.revision
      ) {
        closeStream()
        set({ connected: false, phase: 'reconnecting' })
        discover()
        return
      }
      attempt = 0
      set({ connected: true, phase: 'live', error: state.phase === 'live' ? state.error : '' })
      if (state.pending?.status === 'unknown' || state.controlPending?.status === 'unknown') checkPending()
    })

    stream.addEventListener('delta', event => {
      if (!isCurrent()) return
      let delta
      try { delta = JSON.parse(event.data) } catch { return }
      const nextSnap = applyPiChatDelta(state.snapshot, delta)
      if (!nextSnap) {
        closeStream()
        set({ connected: false, phase: 'reconnecting' })
        discover()
        return
      }
      acceptSnapshot(nextSnap)
      attempt = 0
      set({ connected: true, phase: 'live', error: state.phase === 'live' ? state.error : '' })
      if (state.pending?.status === 'unknown' || state.controlPending?.status === 'unknown') checkPending()
    })

    stream.addEventListener('snapshot', event => {
      if (!isCurrent()) return
      let snap
      try { snap = JSON.parse(event.data) } catch { return }
      if (!isSnapshot(snap) || snap.instance !== state.binding?.instance) return
      if (typeof snap.session_id === 'string' && snap.session_id && snap.session_id !== state.binding.session_id) {
        adoptBinding({ ...state.binding, session_id: snap.session_id })
      }
      // A valid snapshot for our instance proves the stream is live even if
      // its revision is older than what discovery already showed us.
      acceptSnapshot(snap)
      attempt = 0
      set({ connected: true, phase: 'live', error: state.phase === 'live' ? state.error : '' })
      if (state.pending?.status === 'unknown' || state.controlPending?.status==='unknown') checkPending()
    })

    stream.addEventListener('offline', event => {
      if (!isCurrent()) return
      let message = 'Pi is offline'
      try {
        const data = JSON.parse(event.data)
        if (data && typeof data.error === 'string' && data.error) message = data.error
      } catch { /* keep default */ }
      closeStream()
      set({ connected: false, phase: 'offline', error: message })
      scheduleReconnect()
    })

    stream.onerror = () => {
      if (!isCurrent()) return
      closeStream()
      set({ connected: false, phase: state.phase === 'offline' ? 'offline' : 'reconnecting' })
      scheduleReconnect()
    }
  }

  function scheduleReconnect() {
    if (destroyed || reconnectTimer !== null || discovery) return
    const delay = BACKOFF_MS[Math.min(attempt, BACKOFF_MS.length - 1)]
    attempt++
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      discover()
    }, delay)
  }

  function applyDiscovery(data) {
    if (!data || data.available !== true || !data.binding || !isSnapshot(data.snapshot)) {
      closeStream()
      const hadBinding = !!state.binding
      // Without a conversation, a late write could undo another chat's.
      flushReviews()
      drafts.flush()
      set({ connected: false, phase: 'unavailable', binding: null })
      if (hadBinding && onBindingChange) onBindingChange(null)
      scheduleReconnect()
      return
    }
    const providedCatalog = initialCatalog || data.capabilities || null
    adoptBinding(data.binding)
    if (
      providedCatalog &&
      providedCatalog.instance === data.binding.instance &&
      providedCatalog.session_id === data.binding.session_id &&
      !state.catalog
    ) {
      catalogAttemptedInstance = data.binding.instance
      set({ catalog: providedCatalog })
    }
    acceptSnapshot(data.snapshot)
    if (state.phase !== 'offline') set({ phase: state.connected ? state.phase : (state.phase === 'connecting' ? 'connecting' : 'reconnecting') })
    openStream()
  }

  async function discover() {
    if (destroyed || discovery) return
    if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
    const controller = new AbortController()
    discovery = controller
    const deadline = setTimeout(() => controller.abort(), DISCOVERY_TIMEOUT_MS)
    let data = null
    let failure = ''
    try {
      const q = baseQuery()
      q.set('max_messages', '40')
      q.set('tool_summary', '1')
      const res = await fetchFn(`/api/pi-chat?${q}`, { credentials: 'same-origin', signal: controller.signal })
      if (res.status === 401) { onUnauthorized(); failure = 'Signed out' }
      else if (!res.ok) failure = `Chat discovery failed (${res.status})`
      else data = await res.json()
    } catch (err) {
      failure = err?.name === 'AbortError' ? 'aborted' : 'Cannot reach DevX'
    }
    clearTimeout(deadline)
    if (discovery !== controller) return
    discovery = null
    if (destroyed) return
    if (failure === 'aborted') failure = 'Chat connection timed out'
    if (failure) {
      set({ connected: false, phase: 'error', error: failure })
      scheduleReconnect()
      return
    }
    applyDiscovery(data)
  }

  // ---- commands ------------------------------------------------------------
  async function postCommand(command) {
    const controller = new AbortController()
    commandsInFlight.add(controller)
    const deadline = setTimeout(() => controller.abort(), COMMAND_TIMEOUT_MS)
    try {
      const res = await fetchFn(`/api/pi-chat/commands?${baseQuery()}`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(command),
        signal: controller.signal,
      })
      let body = null
      try { body = await res.json() } catch { body = null }
      if (res.status === 401) onUnauthorized()
      if (body && (body.state === 'accepted' || body.state === 'rejected') && (!body.request_id || body.request_id === command.request_id)) {
        return { state: body.state, error: body.error || '', result: body.result }
      }
      // A 4xx without a receipt means the API refused the command before
      // forwarding it (validation, binding mismatch, auth, size). Anything else
      // (5xx, gateway, malformed) is ambiguous.
      if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) {
        return { state: 'rejected', error: body?.error || `Rejected (${res.status})` }
      }
      return { state: 'unknown', error: body?.error || '' }
    } finally {
      clearTimeout(deadline)
      commandsInFlight.delete(controller)
    }
  }

  function restoreText(sessionId, text) {
    if (!text) return
    if (!destroyed && state.binding?.session_id === sessionId) {
      if (!state.draft) {
        drafts.set(sessionId, text)
        set({ draft: text, failedText: null })
      } else {
        set({ failedText: text })
      }
      return
    }
    // Different (or no longer mounted) session: only fill an empty draft.
    if (!drafts.get(sessionId)) { drafts.set(sessionId, text); drafts.flush() }
  }

  function storedPendingMatches(requestId, control = false) {
    return pendingStore.load(sessionName, control ? controlKey : windowIndex)?.command.request_id === requestId
  }
  function pendingKey(record) { return record.channel === 'control' ? controlKey : windowIndex }

  // A command may finish without output or a model turn. Say briefly that it
  // went through; unlike a result, this clears itself. Returns a patch so the
  // note changes in the same update as the state it describes.
  function commandNotePatch(text) {
    clearTimeout(commandNoteTimer)
    commandNoteTimer = text && !destroyed ? setTimeout(() => set(commandNotePatch('')), COMMAND_NOTE_MS) : null
    return { commandNote: text }
  }

  function settle(record, outcome) {
    // A remounted controller now owns this window's draft and pending record.
    // Leave reconciliation to that owner; stale callbacks must not write.
    if (destroyed) return
    const id = record.command.request_id
    const control = record.channel === 'control'
    const field = control ? 'controlPending' : 'pending'
    const isCurrent = state[field]?.command.request_id === id
    if (outcome.state === 'accepted') {
      acceptedPrompt(record);refreshPromptHistory()
      receiptAttempt = 0
      const ownsJournal=storedPendingMatches(id,control)
      if(isCurrent&&ownsJournal) {
        // Remove only this request's file IDs before removing its receipt.
        // If storage becomes unavailable, keep the receipt for a later GET.
        const ids=new Set(record.attachment_ids || record.attachments?.map(file=>file.id) || [])
        const remaining=attachmentDrafts.get(record.command.session_id).filter(file=>!ids.has(file.id))
        const filesSaved=!ids.size || attachmentDrafts.set(record.command.session_id,remaining)
        const receiptCleared=filesSaved&&pendingStore.clear(sessionName,pendingKey(record))
        if(!receiptCleared){set({[field]:{...state[field],status:'unknown'},error:'Pi received this request, but its saved record could not be updated. Reload before sending again.'});resolveCompletion(record,false);return}
        if(!control&&state.binding?.session_id===record.command.session_id)set({attachments:remaining})
      }
      if (isCurrent) set({ [field]: null, error: '', ...(!control ? {echo:null} : {}), ...(outcome.result?.text ? {commandResult:outcome.result.text} : record.command.action==='command' ? commandNotePatch('Sent /'+slashName(record.command.text)) : {}), ...(record.command.action==='answer' ? {answeredPromptId:record.command.prompt_id} : {}) })
      resolveCompletion(record,sameBinding(record.command,state.binding))
      return
    }
    if (outcome.state === 'rejected') {
      receiptAttempt = 0
      if (storedPendingMatches(id, control)) pendingStore.clear(sessionName, pendingKey(record))
      if (isCurrent) set({ [field]: null, ...(!control ? {echo:null} : {}), error: outcome.error || 'Pi did not accept the request' })
      if (!control) { restoreText(record.command.session_id, record.draft); restoreAttachments(record) }
      resolveCompletion(record,false)
      return
    }
    if (isCurrent) set({ [field]: { ...state[field], status: 'unknown' } })
    receiptAttempt = 0
    scheduleReceiptCheck(record)
  }

  function scheduleReceiptCheck(record) {
    if (destroyed) return
    if (receiptTimer !== null) clearTimeout(receiptTimer)
    const wait = Math.min(250 * (2 ** Math.min(receiptAttempt++, 6)), 10000)
    receiptTimer = setTimeout(() => { receiptTimer = null; checkPending() }, wait)
  }

  function waitForReceipt(command) {
    return new Promise(resolve=>{
      const timer=setTimeout(()=>{completionWaiters.delete(command.request_id);resolve(false)},30000)
      completionWaiters.set(command.request_id,{resolve,timer})
    })
  }

  async function send({waitForAcceptance = false} = {}) {
    if (destroyed || !state.canSend) return false
    const text = turnText(state.draft, state.attachments)
    const binding = state.binding
    const slash = classifySlash(state.draft, state.catalog?.commands)
    if (slash === 'unknown' || slash === 'terminal') {
      set({ commandHandoff: text, error: slash === 'unknown' ? 'This command is not available in Chat. Use Terminal to run it.' : 'This command needs Terminal.' })
      return false
    }
    const action = slash === 'native' ? 'command' : 'send'
    if (action==='command' && !state.snapshot.capabilities?.commands) return false
    if (action==='command' && state.attachments.length) {set({error:'Remove attachments before running a command.'});return false}
    const command = { instance: binding.instance, session_id: binding.session_id, request_id: uuid(), action, text,
      ...(action==='send' ? attachmentPayload(state.attachments) : {}),
      ...(action==='send' && state.snapshot.state!=='idle' ? {delivery:state.delivery} : {}),
    }
    const record = { command, origin:{instance:binding.instance,session_id:binding.session_id,pane_id:binding.pane_id,window_id:binding.window_id}, draft: state.draft, attachment_ids: state.attachments.map(file=>file.id), createdAt: now() }

    // Persist before the request leaves the page: if the tab dies mid-POST,
    // the reload reconciles this request_id instead of offering a resend.
    clearTimeout(reviewTimer)
    reviewTimer = null
    if(state.attachments.length&&!attachmentDrafts.set(binding.session_id,state.attachments)) {
      set({error:'Could not save the attachments safely. Remove files or free browser storage before sending.'});return false
    }
    if(!pendingStore.save(sessionName,windowIndex,record)) {
      set({error:'Could not save this send safely. Nothing was sent. Free browser storage or reload and try again.'});return false
    }
    // Send + next also needs the eventual receipt when the POST is ambiguous.
    // Never repeat the send. A session switch or timeout cancels navigation.
    const completion = waitForAcceptance ? waitForReceipt(command) : null
    echoBaseline = new Set(state.messages.filter(m => m?.role === 'user').map(m => m.id))
    drafts.clear(binding.session_id)
    resetPromptNavigation()
    set({ ...promptPatch(), ...commandNotePatch(''), draft: '', error: '', commandHandoff: '', commandResult: '', failedText: null, pending: { ...record, status: 'sending' }, echo: { text, images:command.images || [], request_id: command.request_id } })

    let outcome
    try {
      outcome = await postCommand(command)
    } catch {
      outcome = { state: 'unknown', error: '' }
    }
    settle(record, outcome)
    return completion ?? (outcome.state === 'accepted')
  }

  async function stop() {
    if (destroyed || !state.canStop) return false
    const binding = state.binding
    const runId = state.snapshot.run_id
    const command = { instance: binding.instance, session_id: binding.session_id, request_id: uuid(), action: 'stop', run_id: runId }
    set({ stopping: true, error: '' })
    let outcome
    try {
      outcome = await postCommand(command)
    } catch {
      outcome = { state: 'unknown', error: '' }
    }
    if (destroyed) return outcome.state === 'accepted'
    if (outcome.state === 'accepted') {
      stopRequestedFor = runId
      set({ stopping: false })
      return true
    }
    // Stop is run-bound, so an ambiguous stop is safe to retry by hand.
    set({ stopping: false, error: outcome.state === 'rejected' ? (outcome.error || 'Stop was rejected') : 'Stop may not have reached Pi — try again' })
    return false
  }

  async function runReceiptCheck(record) {
    if (!record || record.status !== 'unknown' || !state.connected || !state.binding) return
    if (record.command.instance !== state.binding.instance) return // can't be checked; user must dismiss
    const q = baseQuery()
    q.set('instance', record.command.instance)
    q.set('request_id', record.command.request_id)
    const controller = new AbortController()
    receiptAbort = controller
    const deadline = setTimeout(() => controller.abort(), RECEIPT_TIMEOUT_MS)
    let res
    let body = null
    try {
      res = await fetchFn(`/api/pi-chat/commands?${q}`, { credentials: 'same-origin', signal: controller.signal })
      if (res.ok) body = await res.json()
    } catch {
      return // network: stay unknown
    } finally {
      clearTimeout(deadline)
      if (receiptAbort === controller) receiptAbort = null
    }
    if (destroyed || (record.channel==='control' ? state.controlPending : state.pending)?.command.request_id !== record.command.request_id) return
    if (res.status === 401) { onUnauthorized(); return }
    // Absence is not a delivery fence. A delayed original POST can arrive
    // after this GET, so never restore/unlock the draft based on a 404.
    if (res.status === 404) return
    if (!res.ok) return
    if (body?.state === 'accepted' || body?.state === 'rejected') settle(record, { state: body.state, error: body.error || '', result:body.result })
  }

  function checkPending() {
    if (destroyed) return Promise.resolve()
    if (!checking) checking = Promise.all([state.pending,state.controlPending].filter(Boolean).map(runReceiptCheck)).finally(() => {
      checking = null
      const record = [state.pending,state.controlPending].find(record=>record?.status==='unknown'&&record.command.instance===state.binding?.instance)
      if (!destroyed && record?.status === 'unknown' && state.connected && record.command.instance === state.binding?.instance) scheduleReceiptCheck(record)
    })
    return checking
  }

  function dismissPending() {
    const record = state.pending
    if (!record || record.status !== 'unknown') return
    // A late receipt must not move the owner on from a send they dismissed.
    resolveCompletion(record, false)
    if (storedPendingMatches(record.command.request_id)) pendingStore.clear(sessionName, windowIndex)
    if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
    set({ pending: null, echo: null })
    restoreText(record.command.session_id, record.draft)
    restoreAttachments(record)
  }

  function restoreAttachments(record) {
    if (!record.attachments?.length) return
    const existing=attachmentDrafts.get(record.command.session_id)
    const merged=[...new Map([...record.attachments,...existing].map(file=>[file.id,file])).values()]
    if(validateAttachments(merged)){set({error:'The previous attachments were not sent. Check Terminal before adding them again.'});return}
    attachmentDrafts.set(record.command.session_id,merged)
    if(state.binding?.session_id===record.command.session_id)set({attachments:merged})
  }
  function resolveCompletion(record,accepted) {
    const waiter=completionWaiters.get(record.command.request_id)
    if(waiter){clearTimeout(waiter.timer);completionWaiters.delete(record.command.request_id);waiter.resolve(accepted)}
  }
  async function controlCommand(fields) {
    if(destroyed||!state.connected||!state.binding||state.snapshot?.read_only||state.controlPending)return false
    const flag={answer:'questions',set_model:'models',set_thinking:'thinking',queue_update:'queue_edit',queue_remove:'queue_edit',queue_resume:'queue_edit'}[fields.action]
    if(flag&&!state.snapshot?.capabilities?.[flag])return false
    const command={instance:state.binding.instance,session_id:state.binding.session_id,request_id:uuid(),...fields}
    const record={command,draft:'',createdAt:now(),channel:'control'}
    if(!pendingStore.save(sessionName,controlKey,record)) {set({error:'Could not save this request safely. Nothing was sent. Free browser storage or reload and try again.'});return false}
    const completion = waitForReceipt(command)
    set({controlPending:{...record,status:'sending'},error:''})
    let outcome
    try{outcome=await postCommand(command)}catch{outcome={state:'unknown'}}
    settle(record,outcome)
    return completion
  }
  function cancelCatalog() {
    if (!catalogAbort) return
    const controller = catalogAbort
    // Detach before aborting so a late native/fetch completion cannot clear a
    // replacement request. Only an unfinished first load needs another attempt.
    catalogAbort = null
    if (!state.catalog) catalogAttemptedInstance = null
    controller.abort()
  }
  async function loadCatalog() {
    if(destroyed||!state.binding||catalogAbort)return
    const binding={...state.binding},controller=new AbortController();catalogAbort=controller;catalogAttemptedInstance=binding.instance
    set({catalogLoading:true,catalogError:''})
    const deadline=setTimeout(()=>controller.abort(),5000)
    try {
      const q=baseQuery();q.set('instance',binding.instance)
      const response=await fetchFn(`/api/pi-chat/capabilities?${q}`,{credentials:'same-origin',signal:controller.signal})
      if(!response.ok)throw new Error('Could not load Pi controls. Try again.')
      const data=await response.json()
      if(destroyed||catalogAbort!==controller||!sameBinding(binding,state.binding))return
      if(data.instance!==binding.instance||data.session_id!==binding.session_id)throw new Error('Pi changed. Reconnect to load its controls.')
      set({catalog:data})
    }catch(error){if(!destroyed&&catalogAbort===controller)set({catalogError:error.message||'Could not load Pi controls.'})}
    finally{clearTimeout(deadline);if(catalogAbort===controller){catalogAbort=null;if(!destroyed)set({catalogLoading:false})}}
  }
  async function loadOlder() {
    if(destroyed||!state.connected||!state.binding||!state.historyHasMore||historyAbort)return false
    const binding={...state.binding},generation=historyGeneration,controller=new AbortController();historyAbort=controller
    // Start retaining the visible prefix before awaiting the page; streaming
    // may evict it while the request is in flight, or before a failed-page retry.
    olderMessages=persistedPrefix(mergeHistory(olderMessages,state.snapshot.messages))
    const requestedBefore = state.historyBefore || ''
    const q=baseQuery();q.set('instance',binding.instance);q.set('limit','50');q.set('tool_summary','1');if(requestedBefore)q.set('before',requestedBefore)
    set({historyLoading:true,historyError:''});const deadline=setTimeout(()=>controller.abort(),8000)
    try {
      const response=await fetchFn(`/api/pi-chat/history?${q}`,{credentials:'same-origin',signal:controller.signal})
      if(!response.ok)throw new Error(response.status===409?'History changed. Reconnect before loading earlier messages.':'Could not load earlier messages. Try again.')
      const data=await response.json()
      if(destroyed||historyAbort!==controller||!sameBinding(binding,state.binding)||historyGeneration!==generation)return false
      if(data.instance!==binding.instance||data.session_id!==binding.session_id||!Array.isArray(data.messages)||data.history_generation!==state.snapshot?.history_generation)throw new Error('Pi changed. Reconnect before loading history.')
      if(requestedBefore){
        for(const m of data.messages){
          if(m&&m.role==='tool'&&m.text_omitted&&m.id)toolPageCursor.set(m.id,requestedBefore)
        }
      }
      olderMessages=persistedPrefix(mergeHistory(data.messages,olderMessages))
      const messages=mergeHistory(olderMessages,state.snapshot.messages)
      set({messages,historyBefore:data.before||null,historyHasMore:!!data.has_more});seedPrompts(binding.session_id,messages,data.history_generation);return true
    }catch(error){if(!destroyed&&historyAbort===controller)set({historyError:error.message||'Could not load earlier messages.'});return false}
    finally{clearTimeout(deadline);if(historyAbort===controller){historyAbort=null;if(!destroyed)set({historyLoading:false})}}
  }

  async function loadToolOutputs(ids, { force = false } = {}) {
    if (destroyed || !state.binding || !state.snapshot || !Array.isArray(ids) || !ids.length) return
    const unique = [...new Set(ids.filter(id => typeof id === 'string' && id))]
    for (const id of unique) expandedToolIds.add(id)
    const toFetch = unique.filter(id => {
      if (force) return true
      const existing = state.toolOutputs[id]
      return !existing || existing.status === 'error'
    })
    if (!toFetch.length) return
    const binding = { ...state.binding }
    const gen = state.snapshot.history_generation ?? 0
    // Reserve every ID upfront before awaiting the first batch so reactive
    // callers never double-dispatch later chunks.
    const allSeqs = new Map()
    const loadingPatch = { ...state.toolOutputs }
    const ts = now()
    for (const id of toFetch) {
      const seq = (toolOutputSeq.get(id) || 0) + 1
      toolOutputSeq.set(id, seq)
      allSeqs.set(id, seq)
      streamingToolRefreshAt.set(id, ts)
      const prev = state.toolOutputs[id]
      if (prev?.status === 'ready') {
        loadingPatch[id] = { ...prev, refreshing: true }
      } else {
        loadingPatch[id] = { status: 'loading' }
      }
    }
    set({ toolOutputs: loadingPatch })
    const byCursor = new Map()
    for (const id of toFetch) {
      const cursor = toolPageCursor.get(id) || ''
      let group = byCursor.get(cursor)
      if (!group) {
        group = []
        byCursor.set(cursor, group)
      }
      group.push(id)
    }
    for (const [cursor, group] of byCursor.entries()) {
      for (let i = 0; i < group.length; i += 25) {
        const batch = group.slice(i, i + 25)
        if (destroyed || !sameBinding(binding, state.binding) || (state.snapshot?.history_generation ?? 0) !== gen) return
        const controller = new AbortController()
        toolOutputAborts.add(controller)
        const deadline = setTimeout(() => controller.abort(), 8000)
        try {
          const q = baseQuery()
          q.set('instance', binding.instance)
          if (cursor) q.set('before', cursor)
          for (const id of batch) q.append('message_id', id)
          const res = await fetchFn(`/api/pi-chat/tool-output?${q}`, { credentials: 'same-origin', signal: controller.signal })
          if (res.status === 401) { onUnauthorized(); throw new Error('Signed out') }
          if (!res.ok) throw new Error('Could not load output')
          const data = await res.json()
          if (destroyed || !sameBinding(binding, state.binding) || (state.snapshot?.history_generation ?? 0) !== gen) return
          if (data?.instance !== binding.instance || data?.session_id !== binding.session_id || (data?.history_generation ?? 0) !== gen) return
          const next = { ...state.toolOutputs }
          const outputs = data.outputs || {}
          let changed = false
          for (const id of batch) {
            if (toolOutputSeq.get(id) !== allSeqs.get(id)) continue
            changed = true
            const item = outputs[id]
            if (item && typeof item.text === 'string') {
              next[id] = { status: 'ready', text: item.text, truncated: !!item.truncated, streaming: !!item.streaming }
            } else {
              next[id] = { status: 'error', error: 'Output unavailable' }
            }
          }
          if (changed) set({ toolOutputs: next })
        } catch (err) {
          if (destroyed || !sameBinding(binding, state.binding) || (state.snapshot?.history_generation ?? 0) !== gen) return
          const next = { ...state.toolOutputs }
          let changed = false
          for (const id of batch) {
            if (toolOutputSeq.get(id) !== allSeqs.get(id)) continue
            if (next[id]?.status === 'loading') {
              changed = true
              next[id] = {
                status: 'error',
                error: controller.signal.aborted ? 'Output request interrupted' : (err?.message || 'Could not load output'),
              }
            } else if (next[id]?.status === 'ready' && next[id]?.refreshing) {
              changed = true
              next[id] = { ...next[id], refreshing: false }
            }
          }
          if (changed) set({ toolOutputs: next })
        } finally {
          clearTimeout(deadline)
          toolOutputAborts.delete(controller)
          if (!destroyed && sameBinding(binding, state.binding) && (state.snapshot?.history_generation ?? 0) === gen) {
            const followUp = batch.filter(id => pendingStreamingToolIds.has(id) && toolOutputSeq.get(id) === allSeqs.get(id))
            if (followUp.length) {
              for (const id of followUp) pendingStreamingToolIds.delete(id)
              void loadToolOutputs(followUp, { force: true })
            }
          }
        }
      }
    }
  }

  // ---- public API ----------------------------------------------------------
  return {
    subscribe(fn) {
      listeners.add(fn)
      fn(state)
      return () => listeners.delete(fn)
    },

    start() {
      if (started || destroyed) return
      started = true
      const stored = pendingStore.load(sessionName, windowIndex)
      if (stored) set({ pending: { ...stored, status: 'unknown' } })
      const control = pendingStore.load(sessionName, controlKey)
      if (control) set({controlPending:{...control,channel:'control',status:'unknown'}})
      if (initial && typeof initial === 'object' && 'available' in initial) applyDiscovery(initial)
      else discover()
    },

    setDraft(text) {
      const browsing=!!promptNavigation;resetPromptNavigation();if(browsing)refreshPromptHistory()
      const value = typeof text === 'string' ? text : ''
      if (state.binding) drafts.set(state.binding.session_id, value)
      const enabled=promptHistory.enabled();set({draft:value,promptHistory:enabled?state.promptHistory:[],promptHistoryEnabled:enabled,promptHistoryIndex:-1,promptHistoryPersistent:promptHistory.isPersistent()})
    },

    recallPrompt,selectPromptHistory,restorePromptDraft,refreshPromptHistory,
    clearPromptHistory:()=>{const sid=state.binding?.session_id;if(!sid)return false;restorePromptDraft();promptHistory.clear(sid);resetPromptNavigation();set(promptPatch());return true},
    setPromptHistoryEnabled:enabled=>{if(!enabled&&promptNavigation)restorePromptDraft();promptHistory.setEnabled(enabled);resetPromptNavigation();refreshPromptHistory();return state.promptHistoryEnabled},
    send,
    stop,
    loadCatalog, loadOlder, loadToolOutputs,
    loadImage:(messageId,index,retry=false)=>imageCache.load(messageId,index,retry),
    pinImage:key=>imageCache.pin(key),
    imageFailed:(key,url)=>imageCache.fail(key,url),
    answer: (promptId,value) => {
      const prompt=state.snapshot?.waiting
      if (!prompt?.id || prompt.id!==promptId || state.answeredPromptId===promptId || state.controlPending) return Promise.resolve(false)
      return controlCommand({action:'answer',prompt_id:promptId,value})
    },
    setModel: (provider,modelId) => state.snapshot?.state==='idle' ? controlCommand({action:'set_model',provider,model_id:modelId}) : Promise.resolve(false),
    setThinking: level => state.snapshot?.state==='idle' ? controlCommand({action:'set_thinking',level}) : Promise.resolve(false),
    updateQueued: (id,version,text) => controlCommand({action:'queue_update',queue_id:id,expected_version:version,text}),
    removeQueued: (id,version,acknowledgeUnknown=false) => controlCommand({action:'queue_remove',queue_id:id,expected_version:version,...(acknowledgeUnknown?{acknowledge_unknown:true}:{})}),
    resumeQueue: () => controlCommand({action:'queue_resume'}),
    setDelivery: delivery => {if(['steer','followUp'].includes(delivery))set({delivery})},
    editReview: (id,note) => {
      if(state.pending || !state.binding)return
      const files=state.attachments.map(file=>file.id===id && file.review ? {...file,review:{...file.review,note}} : file)
      clearTimeout(reviewTimer)
      reviewTimer = setTimeout(flushReviews, 300)
      set({attachments:files})
    },
    addAttachment: file => {
      if(state.pending){set({error:'Resolve the previous send before changing its attachments.'});return false}
      const files=[...state.attachments,file],error=validateAttachments(files)
      if(error){set({error});return false}
      const saved=attachmentDrafts.set(state.binding?.session_id,files);set({attachments:files,error:saved?'':'Could not save this attachment. Remove files or free browser storage before sending.'});return saved
    },
    removeAttachment: id => {if(state.pending){set({error:'Resolve the previous send before changing its attachments.'});return false};const files=state.attachments.filter(file=>file.id!==id);attachmentDrafts.set(state.binding?.session_id,files);set({attachments:files})},
    showError: error => set({error}),
    clearCommandResult: () => set({commandResult:'',commandHandoff:''}),
    dismissControlPending: () => {if(state.controlPending?.status==='unknown'){resolveCompletion(state.controlPending,false);pendingStore.clear(sessionName,controlKey);set({controlPending:null})}},

    checkPending,
    dismissPending,

    restoreFailed() {
      const failed = state.failedText
      if (!failed) return
      const draft = state.draft ? `${state.draft}\n${failed}` : failed
      if (state.binding) drafts.set(state.binding.session_id, draft)
      set({ draft, failedText: null })
    },

    dismissError() { set({ error: '', failedText: null }) },

    offline() {
      if (destroyed || !started) return
      // Existing SSE connections can appear live after the browser goes
      // offline. Fence their callbacks immediately; keep history and drafts.
      closeStream()
      cancelCatalog();historyAbort?.abort();historyAbort=null
      for (const c of toolOutputAborts) c.abort()
      toolOutputAborts.clear()
      clearStreamingToolState()
      set({catalogLoading:false,historyLoading:false})
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) receiptAbort.abort()
      if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
      if (state.pending?.status === 'sending') set({ pending: { ...state.pending, status: 'unknown' } })
      set({ connected: false, phase: 'offline' })
      drafts.flush()
    },

    // Quietly release the SSE socket on background/unload without flashing an
    // offline state; wake() resumes cheaply via since_revision -> event: ready.
    suspend() {
      if (destroyed || !started) return
      closeStream()
      if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (discovery) { discovery.abort(); discovery = null }
      cancelCatalog();historyAbort?.abort();historyAbort=null
      clearStreamingToolState()
    },

    // Called on visibility/online: reconnect promptly if we're not live.
    wake() {
      if (destroyed || !started) return
      // A suspended mobile browser can retain a live-looking but dead socket.
      // Replace it even without onerror and rediscover with a bounded snapshot
      // (max_messages=40); the replacement stream opens with since_revision so
      // unchanged state responds with a tiny event: ready instead of resending.
      closeStream()
      cancelCatalog();historyAbort?.abort();historyAbort=null
      for (const c of toolOutputAborts) c.abort()
      toolOutputAborts.clear()
      set({catalogLoading:false,historyLoading:false})
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) receiptAbort.abort()
      if (state.pending?.status === 'sending') set({ pending: { ...state.pending, status: 'unknown' } })
      set({ connected: false, phase: 'reconnecting' })
      attempt = 0
      discover()
    },

    flushDrafts() { flushReviews(); drafts.flush() },

    destroy() {
      flushReviews()
      if (destroyed) return
      drafts.flush()
      catalogAbort?.abort(); historyAbort?.abort()
      for(const waiter of completionWaiters.values()){clearTimeout(waiter.timer);waiter.resolve(false)}
      completionWaiters.clear()
      destroyed = true
      clearTimeout(commandNoteTimer)
      imageCache.destroy()
      for (const controller of commandsInFlight) controller.abort()
      commandsInFlight.clear()
      closeStream()
      catalogAbort?.abort();catalogAbort=null;historyAbort?.abort();historyAbort=null
      for (const c of toolOutputAborts) c.abort()
      toolOutputAborts.clear()
      clearStreamingToolState()
      set({catalogLoading:false,historyLoading:false})
      if (discovery) { discovery.abort(); discovery = null }
      if (receiptAbort) { receiptAbort.abort(); receiptAbort = null }
      if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null }
      if (receiptTimer !== null) { clearTimeout(receiptTimer); receiptTimer = null }
      listeners.clear()
    },
  }
}
