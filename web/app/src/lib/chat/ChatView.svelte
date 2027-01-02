<script>
  // Pi chat view for one DevX session window. The parent mounts it keyed by
  // session+window and owns discovery for the Chat/Terminal toggle; this
  // component owns its own SSE stream, rediscovery, commands and drafts via
  // chatController.js. All message content is rendered through Svelte text
  // interpolation (never {@html}), so HTML in messages displays literally.
  import { onMount, onDestroy, tick } from 'svelte'
  import { listArtifacts, markArtifactsSeen } from '../../api.js'
  import ArtifactThumbnail from '../artifacts/ArtifactThumbnail.svelte'
  import LibraryGallery from '../artifacts/LibraryGallery.svelte'
  let ArtifactViewerComp = null
  let artifactViewerPromise
  function ensureArtifactViewer() {
    if (!ArtifactViewerComp && !artifactViewerPromise) {
      artifactViewerPromise = import('../artifacts/ArtifactViewer.svelte').then(m => { ArtifactViewerComp = m.default }).catch(() => {
        artifactViewerPromise = null
        if (artifactViewerID || localViewer) {
          artifactViewerID = null
          localViewer = null
          onViewerClosed()
        }
      })
    }
  }
  $: if (artifactViewerID || localViewer) ensureArtifactViewer()
  import TableScroll from './TableScroll.svelte'
  import MermaidDiagram from './MermaidDiagram.svelte'
  import { isMermaid } from './mermaid.js'
  import { undeliveredPrompts, managedPrompts, UNDELIVERED_PROMPT_EVENT } from '../undeliveredPrompt.js'
  import { artifactForHref, artifactReferences } from '../artifacts/artifactLinks.js'
  import { browserStorage, createPiChatController } from './chatController.js'
  import { createDraftStore } from './chatStorage.js'
  import { parseMarkdown, groupMessages, safeHref } from './chatMarkdown.js'
  import { ATTACHMENT_LIMITS, prepareAttachment, validateAttachments } from './chatAttachments.js'
  import { commandMatches, slashName, isCommandPrefix, commandDocumentation } from './chatCommands.js'
  import { formatMessageTime } from './chatTime.js'
  import { isDesktop } from '../desktopBridge.js'
  import { createInlineComposer } from './inlineComposer.js'
  import DictationBar from './DictationBar.svelte'
  import ComposerMenu from './ComposerMenu.svelte'
  import DictationSettings from './DictationSettings.svelte'
  import { cleanupContext, dictatedElsewhere, dictationNotice, dictationSupported, placeDictation, restoreSpoken, startDictation } from './dictation.js'
  import { createDictationHotkey, dictationShortcut, hasKeyboard, isCovered, shortcutAria, shortcutText } from './dictationHotkey.js'
  import { linkPresentation } from './chatLinks.js'
  import { trapTab } from '../focusTrap.js'
  import ModelPicker from './ModelPicker.svelte'
  import EffortSelect from './EffortSelect.svelte'
  import { fitEffort } from './effort.js'
  import { modelDisplayName } from './modelDisplayName.js'
  import { imageKey } from './chatImages.js'
  import { localFileLinks, localFileItem, localFilePath, isPreviewableFile } from './localFileLinks.js'
  import { noticeSummary, noticeMetrics, noticeBadge, resultBadge, resultRuns, noticeDuration, continuationSummary } from './subagentNotices.js'

  export let sessionName
  export let windowIndex
  /** Discovery result from GET /api/pi-chat ({available, binding?, snapshot?}) or null. */
  export let initial = null
  export let initialArtifacts = null
  export let artifactEvent = null
  export let eventsConnected = false
  export let onTerminal = () => {}
  export let showTerminal = true
  export let onBindingChange = null
  /** Test seam: injected fetch/EventSource/storage/uuid. */
  export let deps = {}
  export let onViewerOpened = () => {}
  export let onViewerClosed = () => {}
  // Send and go to next: the session that needs the owner after this one
  // (null when none), and the callback that opens it.
  export let nextSession = null
  export let onSendNext = () => {}
  /** The server has a key for voice dictation. */
  export let dictationEnabled = false
  // A slash command runs at once, even while Pi works.
  $: nextVerb = !queueInsteadOfStop || slashName(s.draft) !== null ? 'Send' : s.delivery === 'steer' ? 'Redirect' : 'Queue'
  $: nextLabel = nextSession ? `${nextVerb}, then open ${nextSession.display_name || nextSession.name}` : ''
  let artifacts = Array.isArray(initialArtifacts) ? initialArtifacts : [], artifactViewerID = null, artifactsLoading = false
  let lastChatArtifactNonce = null
  let lastSnapState = null
  let pendingArtifactRefresh = false
  let artifactsMounted = false
  let wasEventsConnected = false
  $: if (artifactsMounted) {
    if (!deps.managed && eventsConnected && !wasEventsConnected && document.visibilityState !== 'hidden') {
      pendingArtifactRefresh = true
      refreshArtifacts()
    }
    wasEventsConnected = eventsConnected
  }
  $: if (artifactEvent?.nonce && artifactEvent.nonce !== lastChatArtifactNonce && artifactEvent.session === sessionName) {
    lastChatArtifactNonce = artifactEvent.nonce
    refreshArtifacts()
  }
  $: if (deps.managed && snap?.state) {
    if ((lastSnapState === 'running' || lastSnapState === 'waiting') && snap.state === 'idle') {
      pendingArtifactRefresh = true
      refreshArtifacts()
    }
    lastSnapState = snap.state
  }
  // Local files linked from a reply (file:///…), previewed through the chat
  // file endpoint. Library viewers subscribe to their own gallery instead.
  let localViewer = null
  $: libraryGallery = localViewer?.gallery
  $: localFileQuery = !deps.managed && s.binding ? { name: sessionName, window: String(windowIndex), instance: s.binding.instance } : null
  function replyFiles(text){return localFileQuery?localFileLinks(parseMarkdown(text)).map(link=>localFileItem(link.path,link.title,localFileQuery)):[]}
  function openFileViewer(viewer) {
    const wasOpen = !!(artifactViewerID || localViewer)
    localViewer = viewer
    if (!wasOpen) onViewerOpened()
  }
  function openLocalFile(items,id){if(items.length)openFileViewer({items,id})}
  function openLibraryFile(gallery,id){openFileViewer({gallery,id})}
  // An inline chip opens the reply's whole file set, so prev/next work as in
  // the card strip. The reply is found from the clicked chip's message.
  function openLinkedFile(node,path,label){
    const id=node.closest('[data-message-id]')?.getAttribute('data-message-id')
    const message=id&&(snap?.messages||[]).find(m=>m.id===id)
    const files=message?replyFiles(message.text):[]
    openLocalFile(files.some(f=>f.localFile===path)?files:[localFileItem(path,label,localFileQuery)],'local:'+path)
  }
  function closeLocalFile(){if(!localViewer)return;localViewer=null;if(!artifactViewerID)onViewerClosed()}
  const artifactOrigin = typeof window !== 'undefined' ? window.location.origin : ''
  function artifactHref(raw) {
    try { return new URL(raw, artifactOrigin).href } catch { return raw || '' }
  }
  async function refreshArtifacts() {
    if ((deps.managed && (!deps.listArtifacts || artifactViewerID)) || artifactsLoading || disposed || document.visibilityState === 'hidden') return
    artifactsLoading = true
    const wasPending = pendingArtifactRefresh
    pendingArtifactRefresh = false
    try {
      const listed = await (deps.listArtifacts || listArtifacts)(sessionName)
      if (!disposed) {
        if (deps.managed && artifactViewerID) {
          if (wasPending) pendingArtifactRefresh = true
        } else {
          artifacts = listed
        }
      }
    } catch { /* Keep the last gallery available during reconnect. */ }
    finally {
      artifactsLoading = false
      if (pendingArtifactRefresh && !disposed && !(deps.managed && artifactViewerID) && document.visibilityState !== 'hidden') {
        refreshArtifacts()
      }
    }
  }
  function messageArtifacts(text, user, registered, origin) {
    const found = new Map()
    function visit(value) {
      if (Array.isArray(value)) { value.forEach(visit); return }
      if (!value || typeof value !== 'object') return
      if (value.type === 'code' && 'lang' in value) return
      if (value.type === 'link') {
        const artifact = artifactForHref(value.href, registered, origin)
        if (artifact) found.set(artifact.id, artifact)
      } else {
        if (!user && typeof value.text === 'string') for (const artifact of artifactReferences(value.text, registered)) found.set(artifact.id, artifact)
        Object.values(value).forEach(visit)
      }
    }
    visit(parseMarkdown(text))
    return [...found.values()]
  }
  function compactTableColumn(header) { return header.length===1 && header[0].type==='text' && /^(#|id|no\.?)$/i.test(header[0].text.trim()) }
  function wideUserMessage(blocks) { return blocks.some(block => ['table','preformatted','code'].includes(block.type)) }
  function wakeArtifacts() { refreshArtifacts() }
  function openChatArtifact(artifact) {
    const wasOpen = !!(artifactViewerID || localViewer)
    artifactViewerID = artifact.id
    if (!wasOpen) onViewerOpened()
    if (!deps.managed) markArtifactsSeen(sessionName).catch(() => {})
  }
  export function closeViewer() {
    artifactViewerID = null
    localViewer = null
    if (pendingArtifactRefresh && !disposed && document.visibilityState !== 'hidden') refreshArtifacts()
  }
  function closeChatArtifact() {
    if (!artifactViewerID) return
    artifactViewerID = null
    if (!localViewer) onViewerClosed()
    if (pendingArtifactRefresh && !disposed && document.visibilityState !== 'hidden') refreshArtifacts()
  }


  const chat = createPiChatController({
    sessionName,
    windowIndex,
    initial,
    initialCatalog: initial?.capabilities || null,
    onBindingChange: binding => onBindingChange?.(binding),
    deps,
  })

  let listEl
  let inputEl
  let stickToBottom = true
  let lastResponseAbove = false
  let lastResponseEl = null
  let lastResponseButton
  let copiedKey = ''
  let copyErrorKey = ''
  let copyNotice = ''
  let copyTimer
  let copyAttempt = 0
  let disposed = false
  let preparing = 0, attachmentInput, photoInput, cameraInput

  // Capture the Pi destination before drawing, not after asynchronous encoding.
  export function beginReview() {
    const id = $chat.binding?.session_id
    if (!id || !$chat.snapshot || $chat.snapshot.read_only || disposed) return null
    const images = $chat.attachments.filter(f => f.kind === 'image')
    const remaining = ATTACHMENT_LIMITS.imageTotal - images.reduce((sum, f) => sum + f.size, 0)
    const reason = !$chat.snapshot.capabilities?.images ? 'This chat supports notes only.'
      : images.length >= ATTACHMENT_LIMITS.count || remaining < 32768 ? 'Image limit reached. Remove a draft image to draw, or add a note only.' : ''
    return {
      images: !reason,
      reason,
      imageBudget: Math.min(remaining, ATTACHMENT_LIMITS.image),
      async save(item, note, file) {
        const attachment = file ? await prepareAttachment(file) : {id: crypto.randomUUID(), kind: 'note'}
        if (disposed || $chat.binding?.session_id !== id || !$chat.snapshot || $chat.snapshot.read_only)
          throw new Error('Chat changed. Reopen the artifact in the intended chat.')
        if ($chat.pending) throw new Error('Wait for the previous send to finish.')
        if (file && !$chat.snapshot.capabilities?.images) throw new Error('This chat no longer accepts images.')
        const source = item.externalLibrary
          ? `${item.id} (revision ${item.revision})`
          : `.artifacts/${item.file} (ID ${item.id})`
        attachment.name = item.title || item.file
        attachment.review = { source, note }
        const error = validateAttachments([...$chat.attachments, attachment])
        if (error) throw new Error(error)
        return chat.addAttachment(attachment)
      },
    }
  }
  $: reviewAction = !deps.managed && s.binding && snap && !snap.read_only ? beginReview : null
  $: ordinaryFiles = s.attachments.filter(file => !file.review)
  $: reviews = s.attachments.filter(file => file.review)
  let composerComposing=false
  function startComposerComposition(){composerComposing=true;tick().then(autoGrow)}
  function endComposerComposition(){composerComposing=false;tick().then(autoGrow)}
  let composerHistoryRevision=0
  let composerApi,composerBox,composerLink=null,composerLinkElement,loadedLinkIcons=new Set(),failedLinkIcons=new Set()
  $: composerOptions={value:s.draft,historyRevision:composerHistoryRevision,historyKey:JSON.stringify([sessionName,windowIndex,s.binding?.session_id]),readOnly:!!snap?.read_only||dictating,placeholder:snap?.read_only?'Read-only agent conversation':s.connected?'Message '+agentLabel+'…':agentLabel+' chat is not connected',attributes:{'aria-label':'Message '+agentLabel,'aria-autocomplete':'list','aria-expanded':String(paletteVisible),'aria-controls':paletteVisible?commandListId:undefined,'aria-activedescendant':activeCommandId,'aria-describedby':selectedHelp&&!paletteVisible?commandListId+'-docs pichat-hint':'pichat-hint',enterkeyhint:'enter',class:'inline-composer'},onChange:handleEditorInput,onKeydown:handleKeydown,onPaste:handlePaste,onSelectLink:selectComposerLink}
  function inlineEditor(node,options){
    const api=createInlineComposer(node,options);composerApi=api
    return {update:next=>api.update(next),destroy(){if(composerApi===api)composerApi=null;api.destroy()}}
  }
  function selectComposerLink(link){composerLink=link}
  function closeComposerLink(){composerApi?.clearSelectedLink();composerApi?.focus();composerLink=null}
  function editComposerLink(){composerApi?.editSelectedLink();composerApi?.focus();composerLink=null}
  function removeComposerLink(){composerApi?.removeSelectedLink();composerApi?.focus();composerLink=null}
  function composerLinkKeydown(event){if(event.key==='Escape'){event.preventDefault();event.stopPropagation();closeComposerLink();return}trapTab(event,composerLinkElement)}
  function handleEditorInput(value){chat.setDraft(value);if(cleaned&&restoreSpoken(value,cleaned)===null)cleaned=null;discarded=null;paletteHidden=false;selectedCommand=0;autoGrow()}
  function markLinkIcon(url,failed=false){
    if(!url)return
    const next=new Set(failed ? failedLinkIcons : loadedLinkIcons);next.add(url)
    if(next.size>256)next.delete(next.values().next().value)
    if(failed)failedLinkIcons=next;else loadedLinkIcons=next
  }
  function presentedLink(token) {
    const link = linkPresentation(token) || {href:safeHref(token.href),label:token.text}
    if (!deps.managed) return link
    // Keep the pilot on its own asset prefix and avoid third-party icon requests.
    return {...link, iconURL:link.iconURL?.startsWith('/service-icons/') ? '/pilot'+link.iconURL : null}
  }
  let historyNotice=''
  let promptHistoryOpen=false, promptHistoryElement, promptHistoryFilter='', promptHistoryClearArmed=false, historyCaret=null
  $: promptHistoryEntries=(s.promptHistory || []).map((entry,index)=>({...entry,index,time:promptTime(entry.at)})).filter(entry=>entry.text.toLowerCase().includes(promptHistoryFilter.toLowerCase()))
  let actionsOpen = false, commandsOpen = false, paletteHidden = false, selectedCommand = 0
  let actionsButton
  function toggleActions() {
    // Both open above the box.
    if (composerLink) { composerApi?.clearSelectedLink(); composerLink = null }
    actionsOpen = !actionsOpen
  }
  function openCommands() {
    actionsOpen = false; commandsOpen = true; paletteHidden = false
    // Its keys are the editor's. On a phone that would open the keyboard over it.
    const touch = window.matchMedia?.('(pointer: coarse)').matches && !$hasKeyboard
    tick().then(() => (touch ? actionsButton : inputEl)?.focus())
  }
  function closeActions(refocus) { actionsOpen = false; if (refocus) actionsButton?.focus() }
  // The picker opens over the page; focus waits on the plus button.
  function pickFrom(input) { input?.click(); closeActions(true) }
  $: actionGroups = [
    [
      ...(flags.images ? [{ label: 'Photo library', icon: 'photos', disabled: !!s.pending, run: () => pickFrom(photoInput) }, { label: 'Take photo', icon: 'camera', disabled: !!s.pending, run: () => pickFrom(cameraInput) }] : []),
      ...(flags.text_attachments ? [{ label: 'Choose file', icon: 'file', disabled: !!s.pending, run: () => pickFrom(attachmentInput) }] : []),
    ],
    [
      ...(flags.commands ? [{ label: 'Commands', icon: 'commands', run: openCommands }] : []),
      { label: 'Prompt history', icon: 'history', run: openPromptHistory },
    ],
  ]
  const commandListId = "pi-commands-" + Math.random().toString(36).slice(2)
  let settingsGeneration = 0
  // pickedThinking is null until the owner picks an effort.
  let settingsOpen = false, chosenModel = '', pickedThinking = null, settingsTrigger
  // An older bridge reports levels for the current model only. If that one has
  // none to choose from, nothing is known about the others.
  function levelsOf(ref, catalog, current) {
    const own=catalog?.models?.find(model=>model.provider+'/'+model.id===ref)?.thinking_levels
    const general=catalog?.thinking_levels || []
    return own || (ref===current || general.length>1 ? general : [])
  }
  $: effortLevels = levelsOf(chosenModel, s.catalog, snap?.model)
  // A model without levels reports "off", which nobody chose: moving on from
  // it leaves the effort to Pi's default for the new model.
  $: currentLevels = levelsOf(snap?.model, s.catalog, snap?.model)
  // The model gained levels since this Pi loaded it: choosing it again applies them.
  $: effortStale = currentLevels.length>1 && !!snap?.thinking_level && !currentLevels.includes(snap.thinking_level)
  $: effortUnset = currentLevels.length===1 || effortStale
  $: wantedThinking = pickedThinking ?? (effortUnset ? '' : snap?.thinking_level || '')
  $: chosenThinking = wantedThinking && fitEffort(wantedThinking, effortLevels)
  let imageViewer=null, imageViewerElement
  $: imageOwnerStamp=JSON.stringify([s.binding?.instance,s.binding?.session_id,snap?.history_generation])
  $: if(imageViewer && imageViewer.owner!==imageOwnerStamp)closeImageViewer(false)
  let searchOpen = false, searchQuery = '', searchInput, searchButton
  function openSearch(){searchOpen=true;tick().then(()=>searchInput?.focus())}
  function closeSearch(){searchOpen=false;tick().then(()=>searchButton?.focus())}
  let subagentsOpen = false, subagentsElement, subagentsTrigger, subagentsButton
  $: subagentFeed = snap?.subagents
  $: subagentItems = subagentFeed?.items || []
  $: subagentDelayed = !s.connected || subagentFeed?.state==='stale'
  $: subagentFailures = subagentItems.filter(agent=>['failed','rejected'].includes(agent.status)).length
  $: subagentPaused = subagentItems.filter(agent=>agent.status==='paused').length
  $: subagentFinished = subagentItems.filter(agent=>['completed','failed','stopped','cancelled','rejected'].includes(agent.status)).length
  $: subagentSummary = subagentDelayed ? 'Status delayed' : subagentFeed?.active_count ? subagentFeed.active_count+' active'+(subagentFailures ? ' · '+subagentFailures+' failed' : '') : subagentFailures ? subagentFailures+' failed' : subagentPaused ? subagentPaused+' paused' : subagentItems.length ? (subagentFinished===subagentItems.length ? subagentFinished+' finished' : 'Recent activity') : subagentFeed?.available ? 'None running' : 'Not available'
  const agentStates={queued:'Queued',pending:'Queued',running:'Running',completed:'Completed',failed:'Failed',paused:'Paused',stopped:'Stopped',cancelled:'Cancelled',rejected:'Rejected',partial:'Partial',unknown:'Unknown'}
  const agentStateLabel = state => agentStates[state] || 'Unknown'
  let focusedPrompt = '', answerText = '', answerChoice = null, questionElement
  let queueEdit = null, queueEditor, queueOpen = false, queueAcknowledgements = {}
  $: followups = snap?.queued_followups || []
  $: editedItem = queueEdit ? followups.find(item=>item.id===queueEdit.id) : null
  $: editCurrent = !!editedItem && editedItem.status==='queued' && editedItem.version===queueEdit?.version && s.binding?.instance===queueEdit?.instance
  $: editTooLong = queueEdit && new TextEncoder().encode(queueEdit.text).length>65536
  $: flags = snap?.capabilities || {}
  // The chat bridge reports which agent it serves; Pi when absent.
  $: agentLabel = snap?.agent === 'agy' ? 'Antigravity' : 'Pi'
  $: isPi = agentLabel === 'Pi'
  $: inlineQuestion = flags.questions && snap?.waiting?.id ? snap.waiting : null
  $: suggestions = commandMatches(commandsOpen && slashName(s.draft)===null ? '' : s.draft, s.catalog?.commands || [])
  $: paletteVisible = !!flags.commands && s.connected && (commandsOpen || (isCommandPrefix(s.draft) && !paletteHidden))
  $: selectedHelp = paletteVisible ? suggestions[selectedCommand] : commandDocumentation(s.draft, s.catalog?.commands || [])
  $: activeCommandId = paletteVisible && suggestions[selectedCommand] ? commandListId+'-'+selectedCommand : undefined
  $: queueInsteadOfStop = running && flags.queue && (!!s.draft.trim() || s.attachments.length > 0)
  function resolvedMessageText(message) {
    if (!message) return ''
    if (message.role === 'tool' && message.text_omitted) {
      const loaded = s.toolOutputs?.[message.id]
      if (loaded?.status === 'ready') return loaded.text
    }
    return message.text || ''
  }
  $: hasUnloadedToolOutput = s.messages.some(m => m?.role === 'tool' && m.text_omitted && s.toolOutputs?.[m.id]?.status !== 'ready')
  $: searchResults = searchQuery.trim() ? s.messages.filter(message => resolvedMessageText(message).toLowerCase().includes(searchQuery.toLowerCase())).slice(0,100) : []

  $: currentModel = s.catalog?.models?.find(model=>model.provider+'/'+model.id===snap?.model)
  $: headerModel = currentModel ? modelDisplayName(currentModel) : snap?.model?.split('/').slice(1).join('/') || snap?.model
  $: currentPiProvider = currentModel?.provider || snap?.model?.split('/')[0] || ''
  $: compactModel = (headerModel || agentLabel).replace(/\s+via\s+.+$/i,'')
  $: modelVersion = /^(.*?)\s+(\d+(?:\.\d+)*(?:-[\w.-]+)?)$/.exec(compactModel)
  $: connectionLabel = waiting ? 'Needs you' : status.label
  $: connectionAttention = waiting || s.phase!=='live'
  $: if (inlineQuestion?.id && inlineQuestion.id !== focusedPrompt) {
    focusedPrompt = inlineQuestion.id; answerText = ''; answerChoice = null
    tick().then(() => { const element=questionElement; element?.focus() })
  }


  const STATUS = {
    live: { label: 'Live', dot: 'bg-emerald-400' },
    connecting: { label: 'Connecting…', dot: 'bg-amber-400 animate-pulse' },
    reconnecting: { label: 'Reconnecting…', dot: 'bg-amber-400 animate-pulse' },
    offline: { label: 'Offline', dot: 'bg-red-500' },
    unavailable: { label: 'No Pi chat here', dot: 'bg-gray-500' },
    error: { label: 'Connection error', dot: 'bg-red-500' },
  }

  $: s = $chat
  $: snap = s.snapshot
  $: items = groupMessages(s.messages)
  $: status = STATUS[s.phase] || STATUS.connecting
  $: running = !!snap && snap.state === 'running'
  $: waiting = s.connected && snap?.state === 'waiting'
  $: activeTools = [...new Set(s.messages.filter(m => m.role === 'tool' && m.streaming).map(m => m.name || 'tool'))]
  $: activity = s.connected && running
    ? activeTools.length ? 'working' : ['thinking', 'writing'].includes(snap.activity) ? snap.activity : 'working'
    : null
  $: activityLabel = activity === 'thinking' ? 'Thinking…' : activity === 'writing' ? 'Writing…' : 'Working…'
  $: toolLabel = activeTools.slice(0, 2).join(', ') + (activeTools.length > 2 ? ` +${activeTools.length - 2}` : '')
  $: showStop = !!snap && snap.state !== 'idle' && !snap.read_only
  $: sendHint = !s.connected
    ? 'Waiting for a live connection'
    : waiting ? (inlineQuestion ? 'Answer the question above to continue' : 'Answer '+agentLabel+' in the terminal first')
    : preparing ? 'Preparing attachments…'
    : s.pending?.status==='unknown' ? 'Resolve the previous message first'
    : s.tooLong ? 'Message is over 64 KiB'
    : s.busyReason==='command' ? 'Commands are available when '+agentLabel+' is idle'
    : s.busyReason==='stopping' ? agentLabel+' is stopping. Queue the message, or wait a moment.'
    : s.busyReason==='switching' ? agentLabel+' is applying a change…'
    : running && !isPi && queueInsteadOfStop && s.delivery==='steer' ? agentLabel+' sees this after its current tool call'
    : running ? (flags.queue ? 'Queue a follow-up or redirect '+agentLabel+' now.' : agentLabel+' is working')
    : s.pending ? 'Resolve the previous message first'
    : s.promptHistoryIndex>=0 ? 'History '+(s.promptHistoryIndex+1)+' of '+(s.promptHistory?.length || 0)+' · Esc restores your draft' : s.commandNote

  // Keep the view pinned to the newest message unless the reader scrolled up.
  $: if (listEl && (items || s.echo)) scrollIfPinned()

  async function scrollIfPinned() {
    if (!stickToBottom) return
    await tick()
    // Mutate a local alias: invalidating the bound listEl in legacy Svelte
    // would retrigger this reactive scroll effect indefinitely.
    const element = listEl
    if (element) element.scrollTop = element.scrollHeight
  }

  function handleScroll() {
    if (!listEl) return
    stickToBottom = listEl.scrollHeight - listEl.scrollTop - listEl.clientHeight < 48
    updateLastResponse()
  }

  // Offer a way back to the start of the newest response once it scrolls off
  // the top. Content changes can move it without a scroll event.
  $: if (listEl && items) tick().then(trackLastResponse)

  function trackLastResponse() {
    lastResponseEl = Array.from(listEl?.querySelectorAll('[data-agent-response]') || []).at(-1) || null
    updateLastResponse()
  }

  function updateLastResponse() {
    const list = listEl, element = lastResponseEl
    // With the 16px jump margin, 40px hidden means every jump clears the 48px
    // zone in handleScroll that would pin a streaming chat to the bottom again,
    // with room for zoom rounding.
    const above = !!list && !!element && element.getBoundingClientRect().top <= list.getBoundingClientRect().top - 40
    if (!above && lastResponseButton && document.activeElement === lastResponseButton) list?.focus({ preventScroll: true })
    lastResponseAbove = above
  }

  // Resizes, expanded details and late images move messages without scrolling.
  function watchLayout(node) {
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => updateLastResponse())
    observer.observe(node)
    return { destroy() { observer.disconnect() } }
  }

  function jumpToLastResponse() {
    const list = listEl, element = lastResponseEl
    if (!list || !element) return
    stickToBottom = false
    list.scrollTop += element.getBoundingClientRect().top - list.getBoundingClientRect().top - 16
    element.focus({ preventScroll: true })
  }

  function jumpToLatest() {
    const list = listEl
    stickToBottom = true
    scrollIfPinned()
    // The button hides itself, so keep keyboard focus in the conversation.
    list?.focus({ preventScroll: true })
  }

  // The connecting placeholder can wrap before the first live snapshot.
  // Re-measure when it clears so an empty composer does not retain that height.
  $: if (inputEl && s.connected) tick().then(autoGrow)
  function autoGrow() {
    const element = inputEl
    if (!element) return
    element.style.height = 'auto'
    element.style.height = Math.min(element.scrollHeight, 200) + 'px'
  }

  function promptTime(at){if(!at)return null;const date=new Date(at);return Number.isFinite(date.getTime()) ? formatMessageTime(date.toISOString()) : null}
  function openPromptHistory(){actionsOpen=false;promptHistoryOpen=true;promptHistoryFilter='';promptHistoryClearArmed=false;tick().then(()=>promptHistoryElement?.querySelector('input,button')?.focus())}
  function closePromptHistory(){promptHistoryOpen=false;tick().then(()=>inputEl?.focus())}
  async function clearHistoryFromDialog(){
    const restoreCaret=s.promptHistoryIndex>=0 ? historyCaret : null
    chat.clearPromptHistory();promptHistoryClearArmed=false;composerHistoryRevision++
    await tick()
    if(restoreCaret){inputEl?.setSelectionRange(restoreCaret.start,restoreCaret.end);historyCaret=null}
    promptHistoryElement?.querySelector('[aria-label="Close prompt history"]')?.focus()
  }
  function promptHistoryKeydown(event){if(event.key==='Escape'){event.preventDefault();event.stopPropagation();closePromptHistory();return}trapTab(event,promptHistoryElement)}
  async function recallPrompt(direction,index){
    if(snap?.read_only||dictating)return false
    const element=inputEl
    if(s.promptHistoryIndex<0)historyCaret={start:element?.selectionStart||0,end:element?.selectionEnd||0}
    let changed
    if(index!==undefined)changed=chat.selectPromptHistory(index)
    else if(direction==='restore')changed=chat.restorePromptDraft()
    else changed=chat.recallPrompt(direction)
    if(!changed)return false
    cleaned=null
    composerHistoryRevision++
    paletteHidden=true;commandsOpen=false
    if(index!==undefined)promptHistoryOpen=false
    await tick();autoGrow();element?.focus()
    historyNotice=s.promptHistoryIndex<0 ? 'Draft restored' : 'Recalled prompt '+(s.promptHistoryIndex+1)+' of '+s.promptHistory.length
    if(s.promptHistoryIndex<0 && historyCaret){element?.setSelectionRange(historyCaret.start,historyCaret.end);historyCaret=null}
    else element?.setSelectionRange(s.draft.length,s.draft.length)
    return true
  }

  async function submit(next = false) {
    if (!$chat.canSend || preparing || dictating) return
    cleaned = discarded = null
    voiceNotice = null
    stickToBottom = true
    const sending = $chat.draft
    const from = sessionName
    const key = promptKey()
    const store = promptStore()
    const accepted = next === true ? await chat.send({waitForAcceptance:true}) : await chat.send()
    if (accepted && key) store.sent(key, sending)
    // Move on only once Pi has taken the message; if it did not, stay here so
    // the owner sees why. Stay too if they began another message or
    // are adding a file to it.
    // With nowhere to go, onSendNext says so and this chat stays open.
    if (next === true && accepted && !disposed && !dictating && !preparing && !$chat.draft.trim() && onSendNext(from)) return
    await tick()
    autoGrow()
  }

  // ---- voice dictation ----
  const canDictate = !!deps.startDictation || dictationSupported()
  let dictating = false, dictationSession = '', composerVisited = false
  let dictationBar, dictationHeld = false
  // What the owner should know about the last dictation. Not the chat's error,
  // which a reconnect clears.
  let voiceNotice = null
  function note(text) { voiceNotice = text ? { text, sessionId: $chat.binding?.session_id } : null }
  $: shownNotice = voiceNotice && (!voiceNotice.sessionId || !s.binding || voiceNotice.sessionId === s.binding.session_id) ? voiceNotice.text : ''
  // The last cleaned up words, for going back to those spoken.
  let cleaned = null
  $: spokenDraft = cleaned && !dictating && s.binding?.session_id === cleaned.sessionId ? restoreSpoken(s.draft, cleaned) : null
  function useSpoken() {
    if (spokenDraft === null) return
    chat.setDraft(spokenDraft)
    cleaned = null
    voiceNotice = null
    tick().then(() => { autoGrow(); focusReview() })
  }
  // On a phone, focusing would raise the keyboard over the text to review.
  function focusReview() {
    const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
    if (!coarse && !isCovered(composerBox)) inputEl?.focus()
  }
  // What a discarded recording had heard, until the draft changes.
  let discarded = null
  $: if (discarded && (s.binding?.session_id !== discarded.sessionId || s.draft !== discarded.draft)) discarded = null
  $: canRestore = !!discarded && !dictating
  async function restoreDiscarded() {
    if (!canRestore) return
    const result = { text: discarded.text }, next = place($chat.draft, result)
    discarded = null
    addDictation(result, next)
    await tick()
    autoGrow()
    inputEl?.setSelectionRange(next.caret, next.caret)
    focusReview()
  }
  $: showMic = dictationEnabled && canDictate && !!snap && !snap.read_only && !!s.binding?.session_id
  // What the controller's canSend asks, except for a draft: that is coming.
  $: dictationCanSend = s.connected && !waiting && !!snap && !snap.read_only && (snap.state === 'idle' || !!flags.queue) && !s.busyReason && !s.tooLong && !s.pending && !s.controlPending && !preparing
  function dictate() {
    actionsOpen = false; commandsOpen = false; paletteHidden = true
    if (composerLink) { composerApi?.clearSelectedLink(); composerLink = null; composerVisited = true }
    if (s.error) chat.dismissError()
    voiceNotice = null
    cleaned = discarded = null
    dictationSession = s.binding.session_id
    dictationPlace = { messages: s.messages, draft: s.draft, at: composerVisited && inputEl ? inputEl.selectionEnd : s.draft.length }
    dictating = true
    // The draft stays in view; show the end of it, where the words will go.
    tick().then(() => { const element = inputEl; if (element && (!composerVisited || element.selectionEnd === s.draft.length)) element.scrollTop = element.scrollHeight })
  }
  const dictationHotkey = createDictationHotkey({
    available: event => {
      if (disposed || !(dictating || showMic) || isCovered(composerBox)) return false
      // Another text field, such as the search, is not this draft.
      const field = event.target?.closest?.('input, textarea, [contenteditable="true"]')
      return dictating || !field || composerBox.contains(field)
    },
    recording: () => dictating,
    start: dictate,
    end: held => { if (dictationBar) dictationBar.end(held); else dictating = false },
    onHold: held => { dictationHeld = held },
  })
  // The owner opened another session before the transcript came. Never send it
  // unseen: put it in its own conversation's draft, through the chat that has
  // that conversation open by now, if any.
  // Where the words go, which clean up also fits them to: after a selection,
  // never over it, since dictating only ever adds. An editor nobody has opened
  // has its caret at the start: append. So too when the draft has changed.
  let dictationPlace = { messages: [], draft: '', at: 0 }
  const place = (draft, result, from = dictationPlace) => placeDictation(draft, result, draft === from.draft ? from.at : draft.length)
  const DICTATED_EVENT = 'devx:dictated'
  function keepDictation(result) {
    const detail = { sessionId: dictationSession, result, place: dictationPlace }
    if (!window.dispatchEvent(new CustomEvent(DICTATED_EVENT, { detail, cancelable: true }))) return
    const drafts = createDraftStore({ storage: deps.localStorage ?? browserStorage('localStorage') })
    const next = place(drafts.get(dictationSession), result)
    drafts.set(dictationSession, next.value)
    drafts.flush()
    dictatedElsewhere.set(dictationSession, { result, next })
  }
  // Back in a conversation that got words while it was not open.
  $: if (s.connected && dictatedElsewhere.has(s.binding?.session_id)) takeDictatedElsewhere(s.binding.session_id)
  function takeDictatedElsewhere(id) {
    const { result, next } = dictatedElsewhere.get(id)
    dictatedElsewhere.delete(id)
    tick().then(() => { if (!disposed && $chat.draft === next.value) noteDictation(result, next) })
  }
  function handleDictated(event) {
    if (disposed || event.defaultPrevented || $chat.binding?.session_id !== event.detail?.sessionId) return
    event.preventDefault()
    addDictation(event.detail.result, place($chat.draft, event.detail.result, event.detail.place))
    tick().then(autoGrow)
  }
  function addDictation(result, next) {
    chat.setDraft(next.value)
    noteDictation(result, next)
  }
  function noteDictation(result, next) {
    cleaned = next.cleaned && { ...next.cleaned, original: result.original, sessionId: $chat.binding?.session_id }
    note(dictationNotice(result))
  }
  async function finishDictation(result, send) {
    dictationHotkey.reset()
    if (disposed) { if (result?.text) keepDictation(result); return }
    dictating = false
    if (result?.error && !result.text) note(result.error)
    if (result?.discarded && $chat.binding?.session_id === dictationSession) discarded = { text: result.discarded, draft: $chat.draft, sessionId: dictationSession }
    if (result?.text && $chat.binding?.session_id !== dictationSession) {
      // Never put it in, or send it to, another conversation; never lose it.
      // Its draft has it when it comes back, also after a lost connection.
      keepDictation(result)
      note('This conversation went away while you were dictating. Your words are in its draft: ' + result.text)
    } else if (result?.text) {
      const next = place($chat.draft, result)
      addDictation(result, next)
      await tick()
      autoGrow()
      inputEl?.setSelectionRange(next.caret, next.caret)
      // Anything that blocks sending leaves the text in the box.
      if (send && $chat.canSend && !preparing) submit()
    }
    await tick()
    focusReview()
  }

  function atPromptHistoryEdge(element,older){return !!element.isAtVisualEdge?.(older?'older':'newer')}

  function handleKeydown(e) {
    if(dictating)return // the draft is only shown
    if(e.isComposing || e.keyCode===229)return
    if(e.key==='Escape'){if(paletteVisible){e.preventDefault();e.stopPropagation()}else if(s.promptHistoryIndex>=0){e.preventDefault();recallPrompt('restore')}commandsOpen=false;paletteHidden=true;return}
    if(paletteVisible && suggestions.length && !e.metaKey && !e.ctrlKey && !e.altKey){
      if(e.key==='ArrowDown'||e.key==='ArrowUp'){
        e.preventDefault();selectedCommand=(selectedCommand+(e.key==='ArrowDown'?1:-1)+suggestions.length)%suggestions.length
        tick().then(()=>document.getElementById(commandListId+'-'+selectedCommand)?.scrollIntoView?.({block:'nearest'}));return
      }
      if((e.key==='Tab'&&!e.shiftKey)||(e.key==='Enter'&&!e.shiftKey)){
        e.preventDefault();chooseCommand(suggestions[selectedCommand]);return
      }
    }
    if(!paletteVisible && !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && !snap?.read_only && s.promptHistoryEnabled && e.currentTarget.selectionStart===e.currentTarget.selectionEnd){
      const older=e.key==='ArrowUp' && atPromptHistoryEdge(e.currentTarget,true)
      const newer=e.key==='ArrowDown' && s.promptHistoryIndex>=0 && atPromptHistoryEdge(e.currentTarget,false)
      if((older || newer) && s.promptHistory?.length){e.preventDefault();recallPrompt(older?'older':'newer');return}
    }
    if (e.key !== 'Enter' || e.isComposing) return
    // Alt+Enter = send, then open the next session that needs you.
    // While Pi works the message queues or redirects it, as chosen above the
    // composer. With nothing else waiting it just sends.
    if (e.altKey && !e.metaKey && !e.ctrlKey && !e.shiftKey) {
      e.preventDefault()
      submit(true)
      return
    }
    const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
    // Touch keyboards: Enter is a newline; send with the button. Desktop:
    // Enter sends, Shift+Enter is a newline. Cmd/Ctrl+Enter always sends.
    if (e.metaKey || e.ctrlKey || (!coarse && !e.shiftKey)) {
      e.preventDefault()
      submit()
    }
  }

  function restoreFailed() {
    chat.restoreFailed()
    tick().then(autoGrow)
  }

  function dismissPending() {
    chat.dismissPending()
    tick().then(() => { autoGrow(); inputEl?.focus() })
  }

  async function copyCode(key, text) {
    const attempt = ++copyAttempt
    clearTimeout(copyTimer)
    copiedKey = ''
    copyErrorKey = ''
    copyNotice = ''
    try {
      await navigator.clipboard.writeText(text)
      if (disposed || attempt !== copyAttempt) return
      copiedKey = key
      copyNotice = 'Copied to clipboard'
      copyTimer = setTimeout(() => { copiedKey = ''; copyNotice = '' }, 1500)
    } catch {
      if (disposed || attempt !== copyAttempt) return
      copyErrorKey = key
    }
  }

  export async function addFiles(files) {
    const list=Array.from(files || [])
    const binding={...$chat.binding}
    preparing += list.length
    const failures=[]
    for(const file of list) {
      try { const prepared=await prepareAttachment(file); if(!disposed){if(binding.instance!==$chat.binding?.instance||binding.session_id!==$chat.binding?.session_id)failures.push('Pi changed while preparing this file. Choose it again in the right conversation.');else if(!chat.addAttachment(prepared))failures.push($chat.error)} }
      catch(error){failures.push(error.message || 'Could not add this attachment.')}
      finally {preparing--}
    }
    if(!disposed&&failures.length)chat.showError([...new Set(failures)].join(' '))
  }
  export function insertText(text) {chat.setDraft($chat.draft+text);tick().then(()=>inputEl?.focus())}

  // A first prompt DevX could not deliver to this session waits in
  // undeliveredPrompts; show it once the chat can take a draft, and only in an
  // empty box.
  // A handed-back prompt DevX could not confirm may already be in Pi's queue
  // or conversation: say so before the owner sends it again.
  let undeliveredWarning = false
  const promptKey = () => deps.managed ? deps.promptKey : sessionName
  const promptStore = () => deps.managed ? managedPrompts : undeliveredPrompts
  function takeUndelivered() {
    const key = promptKey()
    const store = promptStore()
    if (!key) return
    if ($chat.binding && store.takeBack(key, $chat.draft)) {
      chat.setDraft('')
      undeliveredWarning = false
      tick().then(autoGrow)
      return
    }
    const waiting = store.get(key)
    if (!waiting || !$chat.binding || $chat.pending) return
    if ($chat.draft && $chat.draft !== waiting) return
    undeliveredWarning = store.unconfirmed(key)
    if (!$chat.draft) chat.setDraft(waiting)
    store.clear(key)
    tick().then(autoGrow)
  }
  const handleUndelivered = event => { if (event.detail?.name === promptKey()) takeUndelivered() }
  // Once when the chat is first ready, then only on the event: re-running on
  // every change would refill the box the moment the owner sends or clears it.
  let tookOnBinding = false
  $: if ($chat.binding && !tookOnBinding) {
    tookOnBinding = true
    // Wait for the editor to mount before writing to its controller.
    tick().then(() => { if (!disposed) takeUndelivered() })
  }
  function chooseFiles(event){const files=Array.from(event.currentTarget.files || []);event.currentTarget.value='';actionsOpen=false;addFiles(files)}
  function handlePaste(event){
    const files=Array.from(event.clipboardData?.files || [])
    if(files.length){event.preventDefault();addFiles(files);return}
    // WKWebView can omit image files from DOM clipboard data. The rich editor
    // owns paste prevention, so preserve the native fallback explicitly.
    if(isDesktop() && !event.clipboardData?.getData('text/plain'))window.dispatchEvent(new CustomEvent('devx:pasteImage'))
  }
  function chooseCommand(command){
    chat.setDraft('/'+command.name+' ');commandsOpen=false;paletteHidden=true
    tick().then(()=>inputEl?.focus())
    if(!command.native)chat.showError('This command needs Terminal. Keep it in the composer and choose Terminal to run it.')
  }
  function editQueued(item){
    queueOpen=true;queueEdit={...item,instance:s.binding.instance};tick().then(()=>queueEditor?.focus())
  }
  async function saveQueued(){
    if(!queueEdit||!editCurrent||editTooLong)return
    const edit={...queueEdit}
    if(await chat.updateQueued(edit.id,edit.version,edit.text) && queueEdit?.id===edit.id && queueEdit.version===edit.version && queueEdit.text===edit.text){queueEdit=null;tick().then(()=>inputEl?.focus())}
  }
  function preserveQueueEdit(){
    if(!queueEdit)return
    chat.setDraft(s.draft ? s.draft+'\n\n'+queueEdit.text : queueEdit.text);queueEdit=null;tick().then(()=>inputEl?.focus())
  }
  const noticeBorder=tone=>tone==='error'?'border-red-400/20 bg-red-400/[0.035]':tone==='success'?'border-emerald-400/20 bg-emerald-400/[0.035]':tone==='warning'?'border-amber-400/20 bg-amber-400/[0.035]':'border-white/10 bg-white/[0.025]'
  const noticePill=tone=>tone==='error'?'bg-red-400/10 text-red-200':tone==='success'?'bg-emerald-400/10 text-emerald-200':tone==='warning'?'bg-amber-400/10 text-amber-200':'bg-white/5 text-gray-300'
  const sentImages=message=>Array.isArray(message?.images)?message.images.slice(0,8).filter(image=>Number.isInteger(image?.index)&&image.index>=0&&image.index<8):[]
  function observeMessageImages(node,value){
    let current=value,visible=typeof IntersectionObserver==='undefined'
    const load=()=>{if(visible&&current.owner===imageOwnerStamp)for(const image of sentImages(current.message))chat.loadImage(current.message.id,image.index)}
    const observer=typeof IntersectionObserver==='undefined'?null:new IntersectionObserver(entries=>{visible=entries.some(entry=>entry.isIntersecting);load()},{root:listEl,rootMargin:'200px'})
    observer?.observe(node);load()
    return{update(next){current=next;load()},destroy(){observer?.disconnect()}}
  }
  function openImageViewer(message,index,trigger=document.activeElement){
    settingsOpen=false;subagentsOpen=false
    imageViewer={messageId:message.id,index,images:sentImages(message),owner:imageOwnerStamp,trigger}
    chat.pinImage(imageKey(message.id,index))
    tick().then(()=>imageViewerElement?.querySelector('button')?.focus())
  }
  function closeImageViewer(restore=true){
    const trigger=imageViewer?.trigger;imageViewer=null;chat.pinImage(null)
    if(restore)tick().then(()=>trigger?.isConnected?trigger.focus():inputEl?.focus())
  }
  function stepImageViewer(delta,source=document.activeElement){
    if(!imageViewer)return
    const position=imageViewer.images.findIndex(image=>image.index===imageViewer.index),next=imageViewer.images[position+delta]
    if(!next)return
    imageViewer={...imageViewer,index:next.index};chat.pinImage(imageKey(imageViewer.messageId,next.index));chat.loadImage(imageViewer.messageId,next.index)
    tick().then(()=>{if(source?.disabled&&imageViewerElement?.contains(source))imageViewerElement.querySelector('button')?.focus()})
  }
  function imageViewerKeydown(event){
    if(event.key==='Escape'){event.preventDefault();event.stopPropagation();closeImageViewer();return}
    if(event.key==='ArrowLeft'||event.key==='ArrowRight'){event.preventDefault();stepImageViewer(event.key==='ArrowLeft'?-1:1);return}
    if(event.key!=='Tab')return
    const buttons=Array.from(imageViewerElement?.querySelectorAll('button:not([disabled])') || []),first=buttons[0],last=buttons.at(-1)
    if(event.shiftKey&&document.activeElement===first){event.preventDefault();last?.focus()}
    else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first?.focus()}
  }
  function openSubagents(trigger=subagentsButton || document.activeElement){
    subagentsTrigger=trigger;subagentsOpen=true;settingsOpen=false;commandsOpen=false;paletteHidden=true;actionsOpen=false
    tick().then(()=>subagentsElement?.querySelector('button')?.focus())
  }
  function closeSubagents(){subagentsOpen=false;tick().then(()=>subagentsTrigger?.focus())}
  function subagentsKeydown(event){
    if(event.key==='Escape'){event.preventDefault();event.stopPropagation();closeSubagents();return}
    if(event.key!=='Tab')return
    const targets=Array.from(subagentsElement?.querySelectorAll('button,summary,[tabindex="0"]') || []).filter(el=>!el.disabled)
    const first=targets[0],last=targets.at(-1)
    if(event.shiftKey && document.activeElement===first){event.preventDefault();last?.focus()}
    else if(!event.shiftKey && document.activeElement===last){event.preventDefault();first?.focus()}
  }
  function openSettings(event){settingsGeneration++;settingsTrigger=event?.currentTarget || document.activeElement;chosenModel=snap?.model || '';pickedThinking=null;settingsOpen=true;chat.loadCatalog()}
  function closeSettings(){settingsGeneration++;settingsOpen=false;tick().then(()=>settingsTrigger?.focus())}
  async function applySettings(){
    const binding={...$chat.binding}, generation=settingsGeneration
    const requested={model:chosenModel,thinking:chosenThinking,adjustable:effortLevels.length>1}
    const model=s.catalog?.models?.find(model=>`${model.provider}/${model.id}`===requested.model)
    let accepted=true
    // Pi may move to another effort along with the model, so set it again then.
    const switching=!!model&&(requested.model!==snap.model||effortStale)
    if(switching)accepted=await chat.setModel(model.provider,model.id)
    if(binding.instance!==$chat.binding?.instance||binding.session_id!==$chat.binding?.session_id)return
    if(accepted&&requested.adjustable&&requested.thinking&&(switching||requested.thinking!==snap.thinking_level)&&flags.thinking)accepted=await chat.setThinking(requested.thinking)
    if(accepted&&generation===settingsGeneration)closeSettings()
  }
  async function loadEarlier(){
    const element=listEl,oldHeight=element?.scrollHeight||0,oldTop=element?.scrollTop||0
    stickToBottom=false
    await chat.loadOlder();await tick()
    if(element)element.scrollTop=oldTop+element.scrollHeight-oldHeight
  }
  let openToolGroupIds = new Set()
  function syncOpenToolOutputs() {
    if (!openToolGroupIds.size) return
    const ids = []
    for (const item of items) {
      if (item.kind === 'tools' && openToolGroupIds.has(item.id)) {
        for (const t of item.tools) {
          if (t.text_omitted && !s.toolOutputs?.[t.id]) ids.push(t.id)
        }
      }
    }
    if (ids.length) chat.loadToolOutputs(ids)
  }
  $: if (openToolGroupIds.size && items) syncOpenToolOutputs()

  function findMessage(id){
    const element=Array.from(listEl?.querySelectorAll('[data-message-id]')||[]).find(element=>element.dataset.messageId===id)
    const details=element?.closest('details')
    if(details)details.open=true
    const group = items.find(item => item.kind === 'tools' && item.tools.some(t => t.id === id))
    if (group) {
      openToolGroupIds.add(group.id)
      openToolGroupIds = openToolGroupIds
    }
    const msg = s.messages.find(m => m && m.id === id)
    if (msg?.role === 'tool' && msg.text_omitted) chat.loadToolOutputs([id])
    stickToBottom=false;searchOpen=false;element?.scrollIntoView({block:'center',behavior:'auto'});element?.focus()
  }

  function formatBytes(bytes) {
    if (!Number.isFinite(bytes) || bytes <= 0) return ''
    if (bytes >= 1024) return `${(bytes / 1024).toFixed(bytes >= 10240 ? 0 : 1)} KB`
    return `${bytes} B`
  }

  function handleToolGroupToggle(group, event) {
    if (event?.currentTarget?.open) {
      openToolGroupIds.add(group.id)
      const ids = group.tools.filter(t => t.text_omitted).map(t => t.id)
      if (ids.length) chat.loadToolOutputs(ids)
    } else {
      openToolGroupIds.delete(group.id)
    }
    openToolGroupIds = openToolGroupIds
  }

  function toolSummary(group) {
    const names = [...new Set(group.tools.map(t => t.name || 'tool'))]
    const shown = names.slice(0, 3).join(', ') + (names.length > 3 ? ` +${names.length - 3}` : '')
    return `${group.tools.length} ${group.tools.length === 1 ? 'tool' : 'tools'} · ${shown}`
  }

  let hiddenSuspendTimer = null
  let unloadResumeTimer = null
  const handleHistoryStorage = event => { if(!event.key || event.key==='devx_composer_prefs_v1' || event.key==='devx_pi_prompt_history_v1')chat.refreshPromptHistory?.() }
  function handleVisibility() {
    clearTimeout(hiddenSuspendTimer)
    hiddenSuspendTimer = null
    if (document.hidden) {
      chat.flushDrafts()
      hiddenSuspendTimer = setTimeout(() => {
        hiddenSuspendTimer = null
        if (document.hidden && !disposed) chat.suspend()
      }, 10000)
      return
    }
    chat.refreshPromptHistory?.()
    if (navigator.onLine === false) chat.offline()
    else chat.wake()
  }
  const handlePageHide = () => {
    clearTimeout(hiddenSuspendTimer); hiddenSuspendTimer = null
    clearTimeout(unloadResumeTimer); unloadResumeTimer = null
    chat.flushDrafts()
    chat.suspend()
  }
  const handleBeforeUnload = () => {
    clearTimeout(hiddenSuspendTimer); hiddenSuspendTimer = null
    chat.flushDrafts()
    chat.suspend()
    clearTimeout(unloadResumeTimer)
    unloadResumeTimer = setTimeout(() => {
      unloadResumeTimer = null
      if (!disposed && !document.hidden) chat.wake()
    }, 1500)
  }
  const handlePageShow = event => {
    if (event.persisted && !disposed && !document.hidden) chat.wake()
  }
  const handleOnline = () => { if (!document.hidden) chat.wake() }
  const handleOffline = () => chat.offline()

  onMount(() => {
    chat.start()
    if (!Array.isArray(initialArtifacts)) refreshArtifacts()
    wasEventsConnected = eventsConnected
    artifactsMounted = true
    window.addEventListener('focus', wakeArtifacts)
    document.addEventListener('visibilitychange', wakeArtifacts)
    document.addEventListener('visibilitychange', handleVisibility)
    window.addEventListener('storage', handleHistoryStorage)
    window.addEventListener('pagehide', handlePageHide)
    window.addEventListener('beforeunload', handleBeforeUnload)
    window.addEventListener('pageshow', handlePageShow)
    window.addEventListener(UNDELIVERED_PROMPT_EVENT, handleUndelivered)
    window.addEventListener('online', handleOnline)
    window.addEventListener('offline', handleOffline)
    if (navigator.onLine === false) chat.offline()
    if (document.hidden) {
      hiddenSuspendTimer = setTimeout(() => {
        hiddenSuspendTimer = null
        if (document.hidden && !disposed) chat.suspend()
      }, 10000)
    }
    tick().then(() => { autoGrow(); scrollIfPinned() })
  })

  onDestroy(() => {
    disposed = true
    dictationHotkey.reset()
    clearTimeout(hiddenSuspendTimer)
    clearTimeout(unloadResumeTimer)
    if (artifactViewerID || localViewer) onViewerClosed()
    if (typeof window !== 'undefined') window.removeEventListener('focus', wakeArtifacts)
    if (typeof window !== 'undefined') window.removeEventListener(UNDELIVERED_PROMPT_EVENT, handleUndelivered)
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', wakeArtifacts)
    clearTimeout(copyTimer)
    chat.destroy()
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', handleVisibility)
    if (typeof window !== 'undefined') {
      window.removeEventListener('storage', handleHistoryStorage)
      window.removeEventListener('pagehide', handlePageHide)
      window.removeEventListener('beforeunload', handleBeforeUnload)
      window.removeEventListener('pageshow', handlePageShow)
      window.removeEventListener('online', handleOnline)
      window.removeEventListener('offline', handleOffline)
    }
  })
</script>

<svelte:window on:devx:dictated={handleDictated} on:keydown|capture={dictationHotkey.keydown} on:keyup|capture={dictationHotkey.keyup} on:blur={dictationHotkey.blur} on:keydown={event=>{if(searchOpen && !event.defaultPrevented && event.key==='Escape'){event.preventDefault();closeSearch()}}} />

{#snippet artifactCard(artifact)}
  <button type="button" class="chat-artifact-card" title={artifactHref(artifact.linkURL || artifact.url)} aria-label={'View artifact: '+artifact.title} on:click={()=>openChatArtifact(artifact)}>
    <ArtifactThumbnail {artifact} compact />
    <span class="chat-artifact-caption"><span class="truncate font-medium">{artifact.title}</span><span class="text-[11px] text-gray-400 truncate">{artifact.file?.split('/').pop() || artifact.type}</span></span>
  </button>
{/snippet}

{#snippet messageArtifactCards(text,user=false,streaming=false)}
  {#if !deps.managed && !user && !streaming}<LibraryGallery {text} onOpen={openLibraryFile}/>{/if}
  {@const linked=messageArtifacts(text,user,artifacts,artifactOrigin)}
  {#if linked.length}<div class="flex gap-3 overflow-x-auto max-w-full mt-3 pb-1" aria-label="Message artifacts">{#each linked as artifact (artifact.id)}{@render artifactCard(artifact)}{/each}</div>{/if}
  {@const files=!user && !streaming ? replyFiles(text) : []}
  {#if files.length}<div class="flex gap-3 overflow-x-auto max-w-full mt-3 pb-1" aria-label="Linked files">{#each files as file (file.id)}
    <button type="button" class="chat-artifact-card" title={file.localFile} aria-label={'View file: '+file.title} on:click={()=>openLocalFile(files,file.id)}>
      <ArtifactThumbnail artifact={file} compact />
      <span class="chat-artifact-caption"><span class="truncate font-medium">{file.title}</span><span class="text-[11px] text-gray-400 truncate">{file.file}</span></span>
    </button>
  {/each}</div>{/if}
{/snippet}

{#snippet compactLink(token)}
  {@const localPath=localFilePath(token.href)}
  {#if localPath}
    {@const name=localPath.split('/').pop()}
    {#if localFileQuery && isPreviewableFile(localPath)}
      <button type="button" class="chat-link" title={localPath} aria-label={'Open file: '+name} on:click={event=>openLinkedFile(event.currentTarget,localPath,token.text)}><svg aria-hidden="true" class="w-3.5 h-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M14 3H5v18h14V8ZM14 3v5h5M8 13h8M8 17h5"/></svg><span class="chat-link-label">{token.text && !/^file:\/\//i.test(token.text) ? token.text : name}</span></button>
    {:else}<code class="font-mono px-1.5 py-0.5 rounded-md bg-white/[0.06] text-gray-100 text-[0.875em] break-words" title={localPath}>{token.text && !/^file:\/\//i.test(token.text) ? token.text : name}</code>{/if}
  {:else}
  {@const link=presentedLink(token)}
  {@const artifact=artifactForHref(token.href,artifacts,artifactOrigin)}
  {#if artifact}
    <button type="button" class="chat-link" aria-label={'Open artifact link: '+artifact.title} title={artifactHref(token.href)} on:click={()=>openChatArtifact(artifact)}><svg aria-hidden="true" class="w-3.5 h-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M14 3H5v18h14V8ZM14 3v5h5M8 13h8M8 17h5"/></svg><span class="chat-link-label">{artifact.title}</span></button>
  {:else if deps.managed && link.href?.startsWith('/sessions/')}
    <button type="button" class="chat-link" on:click={deps.openFiles}>{link.label} · Files</button>
  {:else if link.href}
    <a href={link.href} title={link.href} target="_blank" rel="noopener noreferrer nofollow" class="chat-link">
      <span class="chat-link-icon" aria-hidden="true">
        {#if link.iconURL && !failedLinkIcons.has(link.iconURL)}{#key link.iconURL}<img src={link.iconURL} alt="" loading="lazy" decoding="async" crossorigin="anonymous" referrerpolicy="no-referrer" class:icon-ready={loadedLinkIcons.has(link.iconURL)} on:load={event=>markLinkIcon(event.currentTarget.getAttribute('src'))} on:error={event=>markLinkIcon(event.currentTarget.getAttribute('src'),true)} />{/key}{/if}
        {#if !link.iconURL || failedLinkIcons.has(link.iconURL) || !loadedLinkIcons.has(link.iconURL)}<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="12" cy="12" r="9" /><path d="M3 12h18M12 3c5 5 5 13 0 18-5-5-5-13 0-18Z" /></svg>{/if}
      </span><span class="chat-link-label">{link.label}</span>
    </a>
  {:else}{token.text}{/if}
  {/if}
{/snippet}

{#snippet inline(tokens)}
  {#each tokens as t}
    {#if t.type === 'text'}{t.text}{:else if t.type === 'br'}<br />{:else if t.type === 'code'}<code class="font-mono px-1.5 py-0.5 rounded-md bg-white/[0.06] text-gray-100 text-[0.875em] break-words">{t.text}</code>{:else if t.type === 'strong'}<strong class="font-semibold text-gray-100">{@render inline(t.inline || [{type: 'text', text: t.text}])}</strong>{:else if t.type === 'em'}<em>{@render inline(t.inline || [{type: 'text', text: t.text}])}</em>{:else if t.type === 'link'}{@render compactLink(t)}{/if}
  {/each}
{/snippet}

{#snippet markdown(text, key, user = false, blocks = parseMarkdown(text))}
  {#each blocks as block, bi}
    {#if block.type === 'table'}
      <TableScroll>
        <table class="w-max min-w-full border-collapse text-[14px] leading-6">
          <thead class="bg-white/[0.035]"><tr>{#each block.headers as header,column}<th scope="col" style:text-align={block.align[column] || 'left'} class="{compactTableColumn(header) ? 'min-w-[2.5rem]' : 'min-w-[7rem]'} max-w-[28rem] whitespace-normal break-words px-3 py-2.5 border-b border-white/10 align-top font-medium text-gray-200">{@render inline(header)}</th>{/each}</tr></thead>
          <tbody>{#each block.rows as row}<tr class="border-b border-white/[0.06] last:border-b-0 even:bg-white/[0.015]">{#each row as cell,column}<td style:text-align={block.align[column] || 'left'} class="{compactTableColumn(block.headers[column]) ? 'min-w-[2.5rem]' : 'min-w-[7rem]'} max-w-[28rem] whitespace-normal break-words px-3 py-2.5 align-top text-gray-300">{@render inline(cell)}</td>{/each}</tr>{/each}</tbody>
        </table>
      </TableScroll>
    {:else if block.type === 'preformatted'}
      <pre aria-label="Plain text table" tabindex="0" style="tab-size:8" class="my-4 max-w-full overflow-x-auto rounded-xl border border-white/10 bg-white/[0.025] p-3 font-mono text-[13px] leading-6 whitespace-pre">{block.text}</pre>
    {:else if isMermaid(block)}
      <MermaidDiagram source={block.text} copied={copiedKey === `${key}:${bi}`} copyError={copyErrorKey === `${key}:${bi}`} onCopy={() => copyCode(`${key}:${bi}`, block.text)} onLayout={scrollIfPinned} />
    {:else if block.type === 'code'}
      <div class="relative group my-4 rounded-xl border border-white/[0.06] bg-[#0d1220] overflow-hidden">
        <div class="flex items-center justify-between px-3 py-1 border-b border-white/[0.06] text-[12px] text-gray-400">
          <span>{block.lang || 'text'}</span>
          <button type="button" class="min-h-[44px] min-w-[44px] px-2 rounded-md text-gray-400 hover:text-gray-100 focus-visible:outline-2 focus-visible:outline-cyan-400" on:click={() => copyCode(`${key}:${bi}`, block.text)}>
            {copiedKey === `${key}:${bi}` ? 'Copied' : 'Copy'}
          </button>
        </div>
        <pre class="font-mono overflow-x-auto p-3 text-[13px] leading-[1.55] text-gray-200"><code>{block.text}</code></pre>
        {#if copyErrorKey === `${key}:${bi}`}<p class="px-3 pb-3 text-[13px] text-amber-200" role="alert">Couldn’t copy. Select the code text to copy manually.</p>{/if}
      </div>
    {:else if block.type === 'heading'}
      <p class="mt-6 mb-2 font-semibold text-gray-50 {!user && block.level <= 2 ? 'text-[18px]' : 'text-[16px]'}">{@render inline(block.inline)}</p>
    {:else if block.type === 'list'}
      {#if block.ordered}
        <ol start={block.start} class="my-3 pl-6 list-decimal space-y-1.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ol>
      {:else}
        <ul class="my-3 pl-6 list-disc space-y-1.5 marker:text-gray-500">
          {#each block.items as item}<li>{@render inline(item)}</li>{/each}
        </ul>
      {/if}
    {:else if block.type === 'quote'}
      <blockquote class="my-3 pl-4 border-l-2 border-white/15 text-gray-400">{@render inline(block.inline)}</blockquote>
    {:else if block.type === 'hr'}
      <hr class="my-5 border-white/[0.06]" />
    {:else}
      <p class="my-3 first:mt-0 last:mb-0" class:whitespace-pre-wrap={user}>{@render inline(block.inline)}</p>
    {/if}
  {/each}
{/snippet}

{#snippet messageFooter(message, key, isUser)}
  {@const stamp = formatMessageTime(message.timestamp)}
  <div class="flex items-center gap-2 min-h-[44px] text-[12px] text-gray-400 {isUser ? 'justify-end' : ''}">
    {#if message.streaming}
      <span aria-label={s.connected ? 'Streaming response' : 'Response paused'} role="status" aria-live="polite" class="flex items-center gap-2">
        {#if s.connected}<span class="inline-block w-1.5 h-3 rounded-sm bg-gray-400" aria-hidden="true"></span>{/if}
        {s.connected ? 'Streaming response…' : 'Response paused'}
      </span>
    {:else}
      {#if stamp}<time datetime={stamp.iso} title={stamp.title} aria-label={stamp.title}>{stamp.label}</time>{/if}
      {#if message.text}
      <button type="button" aria-label={message.truncated ? 'Copy visible text' : isUser ? 'Copy message' : 'Copy response'}
        on:click={() => copyCode(`message:${key}`, message.text)}
        class="inline-flex items-center justify-center gap-1.5 min-w-[44px] min-h-[44px] px-2 rounded-lg text-gray-400 hover:text-gray-100 hover:bg-white/[0.04] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cyan-400">
        {#if copiedKey === `message:${key}`}<span aria-hidden="true">✓</span> Copied{:else}<svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><rect x="8" y="8" width="12" height="13" rx="2"/><path d="M16 8V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h3"/></svg>Copy{/if}
      </button>
      {/if}
    {/if}
  </div>
  {#if message.truncated}<p class="text-[12px] text-gray-400 mb-2">Long message shortened. Full text is available in Terminal.</p>{/if}
  {#if copyErrorKey === `message:${key}`}<p class="text-[13px] text-amber-200 mb-2" role="alert">Couldn’t copy. Select the message text to copy manually.</p>{/if}
{/snippet}

<section class="chat-pane relative flex flex-col h-full min-h-0 bg-[#0a0e1a] text-gray-200 font-sans font-normal" aria-label="{agentLabel} chat for {sessionName}">
  <span class="sr-only" role="status" aria-live="polite">{copyNotice}</span>
  <span class="sr-only" role="status" aria-live="polite">{historyNotice}</span>
  <span class="sr-only" role="status" aria-live="polite" data-command-note>{s.commandNote}</span>
  <!-- A single toolbar responds to the pane width, including split views. -->
  <header aria-label="Chat toolbar" class="chat-toolbar" class:searching={searchOpen} data-attention={connectionAttention || undefined}>
    <div class="chat-connection" class:attention={connectionAttention} role="status" aria-live="polite" title={connectionLabel}>
      <span class="w-1.5 h-1.5 rounded-full shrink-0 {waiting ? 'bg-amber-400' : status.dot}" aria-hidden="true"></span>
      <span class="connection-label">{connectionLabel}</span>
    </div>
    {#if searchOpen}
      <button type="button" aria-label="Close message search" class="toolbar-icon" on:click={closeSearch}>
        <svg aria-hidden="true" viewBox="0 0 24 24"><path d="m12 19-7-7 7-7M5 12h14" /></svg>
      </button>
      <div class="toolbar-search-field"><input bind:this={searchInput} bind:value={searchQuery} aria-label="Search loaded messages" placeholder="Search loaded messages" /><span class="text-[12px] text-gray-500 shrink-0">{searchResults.length}</span></div>
    {:else}
      {#if snap?.model}
        {#if flags.models || flags.thinking}
          <button type="button" aria-label="Session settings" aria-haspopup="dialog" aria-expanded={settingsOpen} title={headerModel+(isPi ? ' · Pi provider: '+currentPiProvider : '')+(snap.thinking_level ? ' · '+snap.thinking_level : '')} class="toolbar-model" on:click={openSettings}>
            <span class="model-family">{modelVersion ? modelVersion[1] : compactModel}</span>{#if modelVersion}<span class="model-version">{' '+modelVersion[2]}</span>{/if}
            {#if snap.thinking_level && snap.thinking_level!=='off'}<span class="model-effort">{snap.thinking_level}</span>{/if}
            <svg class="model-chevron" aria-hidden="true" viewBox="0 0 24 24"><path d="m8 10 4 4 4-4" /></svg>
          </button>
        {:else}<div class="toolbar-model" title={headerModel}><span class="model-family">{modelVersion ? modelVersion[1] : compactModel}</span>{#if modelVersion}<span class="model-version">{' '+modelVersion[2]}</span>{/if}</div>{/if}
      {:else}<span class="toolbar-model text-gray-400">{agentLabel}</span>{/if}
      <span class="toolbar-spacer"></span>
      {#if subagentFeed}
        <button bind:this={subagentsButton} type="button" aria-label="Subagents" aria-description={subagentSummary} title={'Subagents · '+subagentSummary} aria-expanded={subagentsOpen} aria-haspopup="dialog" class="toolbar-agents" class:has-failures={subagentFailures>0} on:click={event=>openSubagents(event.currentTarget)}>
          <span class="sr-only">{subagentSummary}</span>
          <svg aria-hidden="true" viewBox="0 0 24 24"><rect x="4" y="7" width="16" height="13" rx="4" /><path d="M12 3v4M8 12h.01M16 12h.01M9 16h6" /></svg>
          <span class="agents-wide" aria-hidden="true">{subagentSummary}</span>
          <span class="agents-narrow" aria-hidden="true">
            {#if subagentDelayed}<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8" /><path d="M12 7v5l3 2" /></svg>
            {:else}
              {#if subagentFeed.active_count}<span class="agent-count text-emerald-300"><span class="w-1.5 h-1.5 rounded-full bg-emerald-400"></span>{subagentFeed.active_count}</span>{/if}
              {#if subagentFailures}<span class="agent-count text-red-300"><svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8" /><path d="m9 9 6 6m0-6-6 6" /></svg>{subagentFailures}</span>{/if}
              {#if !subagentFeed.active_count && !subagentFailures && subagentPaused}<span class="agent-count text-amber-300"><svg viewBox="0 0 24 24"><path d="M9 5v14M15 5v14" /></svg>{subagentPaused}</span>{/if}
            {/if}
          </span>
        </button>
      {/if}
      {#if artifacts.length}
        <button type="button" class="toolbar-icon toolbar-artifacts" aria-label={'Browse '+artifacts.length+' artifacts'} title="Browse session artifacts" on:click={()=>openChatArtifact(artifacts[0])}><svg aria-hidden="true" viewBox="0 0 24 24"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg></button>
      {/if}
      <button bind:this={searchButton} type="button" aria-label="Search messages" aria-expanded={searchOpen} class="toolbar-icon" title="Search messages" on:click={openSearch}>
        <svg aria-hidden="true" viewBox="0 0 24 24"><circle cx="10.5" cy="10.5" r="6.5" /><path d="m16 16 4 4" /></svg>
      </button>
      {#if showTerminal}<button type="button" on:click={() => onTerminal?.()} class="toolbar-icon" title="Terminal"><svg aria-hidden="true" viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="16" rx="3" /><path d="m7 9 3 3-3 3m6 0h4" /></svg><span class="sr-only">Terminal</span></button>{/if}
    {/if}
    {#if searchOpen}
      <section class="toolbar-search-results" aria-label="Search loaded history">
        <p class="text-[12px] text-gray-500 p-2">Searches loaded messages, showing up to 100 matches. Load earlier messages to search more.{#if hasUnloadedToolOutput} Expand summarized tool outputs to search their full text.{/if}</p>
        {#each searchResults as message (message.id)}<button type="button" class="block w-full min-h-[44px] py-2 px-2 text-left text-[14px] border-t border-white/5 break-words" on:click={()=>findMessage(message.id)}>{message.role==='user'?'You':message.role==='tool'?'Tool':agentLabel} · {resolvedMessageText(message).slice(0,160)}</button>{/each}
        {#if searchQuery.trim() && !searchResults.length}<p class="text-[14px] text-gray-400 p-2">No matches in loaded messages.</p>{/if}
      </section>
    {/if}
  </header>

  {#if snap?.read_only}<div class="shrink-0 px-4 py-2 text-[13px] text-gray-400 border-b border-white/10" role="status">Agent conversation · Read only. Use Terminal or the agent controls to send messages.</div>{/if}

  {#if s.connected && snap && isPi && (!snap.capabilities || !flags.runtime_updates) && !snap.read_only}
    <div role="status" aria-label="Pi connection update" class="shrink-0 px-4 py-3 text-[13px] text-amber-200 bg-amber-950/20 border-y border-amber-900/30">
      {#if snap.bridge_update?.state==='manual'}{snap.bridge_update.reason}
      {:else}This Pi connection needs an update for {!flags.commands ? 'slash commands, editable queues and automatic bridge updates' : !flags.queue_edit ? 'editable queues and automatic bridge updates' : 'automatic bridge updates'}. When its current turn finishes, exit Pi normally and resume with <code>devx pi --continue</code>, then refresh. This loads the updater for future bridge changes.{/if}
    </div>
  {/if}
  {#if flags.runtime_updates && snap?.bridge_update && snap.bridge_update.state!=='current'}
    <div aria-label="Chat connection update" role="status" class="shrink-0 px-4 py-3 text-[13px] border-y border-white/10 text-gray-300 bg-white/[0.03]">
      {#if snap.bridge_update.state==='updating'}Updating the chat connection… Your conversation will reconnect.
      {:else if snap.bridge_update.state==='error'}Chat connection update needs attention. {snap.bridge_update.reason}
      {:else}Chat update ready. {snap.bridge_update.reason || 'Waiting for Pi to be idle.'}{/if}
    </div>
  {/if}
  {#if s.error}
    <div class="flex items-start gap-2 px-4 py-2.5 text-[14px] leading-[1.45] border-b shrink-0 {s.phase === 'offline' || s.phase === 'error' ? 'bg-red-950/30 border-red-900/50 text-red-300' : 'bg-amber-950/20 border-amber-900/40 text-amber-200'}" role="alert">
      <span class="flex-1 min-w-0 break-words">{s.error}</span>
      {#if s.failedText}
        <button type="button" class="shrink-0 underline underline-offset-2" on:click={restoreFailed}>Restore text</button>
      {/if}
      {#if s.phase === 'live'}
        <button type="button" class="shrink-0 min-w-[36px] min-h-[36px] text-current opacity-70 hover:opacity-100" aria-label="Dismiss error" on:click={() => chat.dismissError()}>×</button>
      {/if}
    </div>
  {/if}

  {#if shownNotice}
    <div class="flex items-start gap-2 px-4 py-2.5 text-[14px] leading-[1.45] border-b shrink-0 bg-amber-950/20 border-amber-900/40 text-amber-200" role="alert">
      <span class="flex-1 min-w-0 break-words max-h-40 overflow-y-auto">{shownNotice}</span>
      <button type="button" class="shrink-0 min-w-[36px] min-h-[36px] text-current opacity-70 hover:opacity-100" aria-label="Dismiss dictation notice" on:click={() => { voiceNotice = null }}>×</button>
    </div>
  {/if}

  <!-- Transcript -->
  <div class="relative flex-1 min-h-0">
    <div
      bind:this={listEl}
      use:watchLayout
      on:scroll={handleScroll}
      tabindex="-1"
      class="h-full overflow-y-auto overscroll-contain px-4 pt-6 pb-14 text-[16px] leading-[1.6]"
      role="log"
      aria-label="{agentLabel} conversation"
      aria-live="off"
    >
      <div use:watchLayout class="max-w-[44rem] mx-auto space-y-6 {items.length === 0 && !s.echo ? 'h-full' : ''}">
        {#if artifacts.length}
          <details class="chat-artifact-shelf" aria-label="Session artifacts">
            <summary class="min-h-[44px] flex items-center gap-2 cursor-pointer text-[13px] text-gray-400">Artifacts · {artifacts.length}<span aria-hidden="true">▾</span></summary>
            <div class="flex gap-3 overflow-x-auto pb-3" aria-label="Artifact thumbnails">{#each artifacts as artifact (artifact.id)}{@render artifactCard(artifact)}{/each}</div>
          </details>
        {/if}
        {#if flags.history && (s.historyHasMore || s.historyLoading || s.historyError)}
          <div class="text-center text-[14px]">
            <button type="button" class="min-h-[44px] px-4 rounded-lg border border-white/10 disabled:opacity-40" disabled={!s.connected || s.historyLoading} on:click={loadEarlier}>{s.historyLoading?'Loading earlier messages…':'Load earlier messages'}</button>
            {#if s.historyError}<p class="text-amber-200" role="alert">{s.historyError}</p>{/if}
          </div>
        {/if}
        {#if snap?.truncated}
          <p class="text-center text-[13px] text-gray-400">Some history or long output is shortened. Open Terminal for the full conversation.</p>
        {/if}

        {#if items.length === 0 && !s.echo}
          <div class="h-full flex flex-col items-center justify-center text-center gap-2 text-gray-500 px-6">
            {#if s.phase === 'unavailable'}
              <p class="text-[16px] text-gray-300">No chat-enabled agent in this window.</p>
              <p class="text-[14px]">Start one with <code class="text-cyan-300">devx pi</code>, or use the terminal.</p>
            {:else if s.phase === 'connecting' && !snap}
              <p class="text-[16px]">Connecting to {agentLabel}…</p>
            {:else}
              <p class="text-[16px] text-gray-300">Ask {agentLabel} anything.</p>
            {/if}
          </div>
        {/if}

        {#each items as item (item.id)}
          {#if item.kind === 'tools'}
            <details class="group rounded-xl border border-white/[0.05] bg-white/[0.02] text-[13px]" on:toggle={(e) => handleToolGroupToggle(item, e)}>
              <summary class="flex items-center gap-2 px-3 py-2 min-h-[40px] cursor-pointer select-none text-gray-500 list-none [&::-webkit-details-marker]:hidden">
                <span class="text-gray-600 transition-transform group-open:rotate-90" aria-hidden="true">▸</span>
                <span class="truncate flex-1 min-w-0">{toolSummary(item)}</span>
                {#if item.errors}<span class="shrink-0 text-[12px] text-red-400">{item.errors} failed</span>{/if}
                {#if item.running}<span class="shrink-0 text-[12px] text-gray-400 animate-pulse">running…</span>{/if}
              </summary>
              <div class="border-t border-white/[0.05] divide-y divide-white/[0.05]">
                {#each item.tools as tool, ti (ti)}
                  {@const loadedTool = tool.text_omitted ? s.toolOutputs?.[tool.id] : null}
                  {@const toolBody = loadedTool?.status === 'ready' ? loadedTool.text : tool.text}
                  <div class="px-3 py-2.5" data-message-id={tool.id} tabindex="-1">
                    <div class="flex items-center gap-2 text-[12px] mb-1.5">
                      <span class="{tool.error ? 'text-red-400' : 'text-gray-400'}">{tool.name || 'tool'}</span>
                      {#if tool.error}<span class="text-red-400/80">error</span>{/if}
                      {#if tool.streaming}<span class="text-cyan-300/80 animate-pulse">running</span>{/if}
                      {#if tool.text_omitted && tool.text_bytes}<span class="text-gray-500">{formatBytes(tool.text_bytes)}</span>{/if}
                    </div>
                    {#if toolBody}
                      <pre style="tab-size:8" class="font-mono max-h-48 overflow-auto whitespace-pre text-[12px] leading-[1.55] {tool.error ? 'text-red-300/90' : 'text-gray-400'}">{toolBody}</pre>
                    {/if}
                    {#if tool.text_omitted && loadedTool?.status === 'loading'}
                      <p class="mt-1 text-[12px] text-gray-500" role="status">Loading full output…</p>
                    {:else if tool.text_omitted && loadedTool?.status === 'error'}
                      <p class="mt-1 flex items-center gap-2 text-[12px] text-amber-300">
                        <span>{loadedTool.error || 'Could not load full output.'}</span>
                        <button type="button" class="underline text-cyan-300" on:click={() => chat.loadToolOutputs([tool.id], { force: true })}>Retry</button>
                      </p>
                    {/if}
                  </div>
                {/each}
              </div>
            </details>
          {:else if item.message.role === 'user'}
            {@const userBlocks = parseMarkdown(item.message.text)}
            <article class="flex flex-col items-end" aria-label="Your message" data-message-id={item.message.id} tabindex="-1">
              <div class="{wideUserMessage(userBlocks) ? 'w-full max-w-full' : 'max-w-[85%]'} min-w-0 rounded-[20px] rounded-br-md px-4 py-2.5 bg-[#1c2638] text-gray-50 text-[16px] leading-[1.5] break-words space-y-2">
                {#if sentImages(item.message).length}
                  <div use:observeMessageImages={{message:item.message,owner:imageOwnerStamp}} role="group" aria-label="Attached images" class={'grid gap-2 max-w-full '+(sentImages(item.message).length>1?'grid-cols-2 w-72':'grid-cols-1 w-56')}>
                    {#each sentImages(item.message) as image (image.index)}
                      {@const key=imageKey(item.message.id,image.index)}
                      {@const preview=s.imagePreviews[key]}
                      {#if preview?.status==='ready'}
                        <button type="button" aria-label={'Open attached image '+(image.index+1)} class="block w-full aspect-[4/3] overflow-hidden rounded-xl border border-white/10 bg-black/20 hover:bg-black/30 focus-visible:outline-2 focus-visible:outline-white" on:click={event=>openImageViewer(item.message,image.index,event.currentTarget)}>{#key preview.url}<img src={preview.url} alt={'Attached image '+(image.index+1)} class="block w-full h-full object-contain" decoding="async" on:error={event=>chat.imageFailed(key,event.currentTarget.src)} />{/key}</button>
                      {:else if preview?.status==='error'}
                        <div class="aspect-[4/3] rounded-xl border border-white/10 bg-black/20 flex flex-col items-center justify-center p-2 text-center text-[12px] text-gray-400"><span>Image unavailable</span><button type="button" aria-label={'Retry attached image '+(image.index+1)} class="min-h-[44px] min-w-[44px] underline text-gray-200" on:click={()=>chat.loadImage(item.message.id,image.index,true)}>Retry</button></div>
                      {:else}
                        <button type="button" aria-label={'Load attached image '+(image.index+1)} disabled={preview?.status==='loading'} class="aspect-[4/3] rounded-xl border border-white/10 bg-black/20 min-h-[80px] text-[12px] text-gray-400" on:click={()=>chat.loadImage(item.message.id,image.index)}>{preview?.status==='loading'?'Loading image…':'Load image'}</button>
                      {/if}
                    {/each}
                  </div>
                {/if}
                {#if item.message.text}<div data-message-text>{@render markdown(item.message.text,item.id,true,userBlocks)}</div>{@render messageArtifactCards(item.message.text,true)}{/if}
              </div>
              {@render messageFooter(item.message, item.id, true)}
            </article>
          {:else if item.message.subagent_notice && ['attention','activity','results'].includes(item.message.subagent_notice.kind)}
            {@const notice=item.message.subagent_notice}
            {@const metrics=noticeMetrics(notice)}
            {@const badge=noticeBadge(notice)}
            {@const runs=resultRuns(notice)}
            {@const runCount=runs.length+(notice.omitted || 0)}
            <article aria-label="Subagent notice" data-message-id={item.message.id} tabindex="-1" class="min-w-0 max-w-full">
              <div class={'rounded-2xl border px-4 pt-3 pb-1 space-y-2 '+noticeBorder(badge.tone)}>
                <p class="text-[11px] text-gray-400">{notice.kind==='results'?'Subagent result'+(runCount>1?'s':''):'Subagent notice'}</p>
                <div class="flex items-start justify-between gap-3"><h3 class="min-w-0 text-[16px] leading-6 font-medium text-gray-100 break-words">{notice.kind==='results'&&runCount>1?runCount+' agents':notice.agent}</h3><span class={'shrink-0 rounded-full px-2 py-1 text-[11px] '+noticePill(badge.tone)}><span class="sr-only">Status when reported: </span>{badge.label}</span></div>
                {#if notice.kind==='results'}
                  <ul aria-label="Subagent outcomes" class="divide-y divide-white/5">
                    {#each runs as run,index (index)}
                      {@const outcome=resultBadge(run)}
                      <li aria-label={'Result for '+run.agent} class="py-3 first:pt-0 last:pb-0 min-w-0 space-y-2">
                        {#if runCount>1}<div class="flex items-start justify-between gap-3"><h4 class="min-w-0 break-words text-[14px] font-medium text-gray-200">{run.agent}</h4><span class={'shrink-0 rounded-full px-2 py-1 text-[11px] '+noticePill(outcome.tone)}>{outcome.label}</span></div>{/if}
                        {#if Number.isFinite(run.duration_ms)&&run.duration_ms>=0}<p class="text-[12px] text-gray-400">{noticeDuration(run.duration_ms)} elapsed</p>{/if}
                        {#if run.summary}<div class="min-w-0 text-[14px] leading-relaxed text-gray-300 break-words">{@render markdown(run.summary,item.id+'-result-'+index)}</div>
                        {:else if runCount===1}<p class="text-[14px] text-gray-400">{outcome.label==='Needs review'?'Execution completed with items to review.':'See Details for the original report.'}</p>{/if}
                        {#if run.blockers?.length}<ul aria-label={'Findings for '+run.agent} class="space-y-2">{#each run.blockers as blocker}<li class={'rounded-lg border p-3 text-[13px] leading-relaxed break-words '+(blocker.addressed===true&&!blocker.stalemate?'border-white/10 text-gray-400':'border-amber-400/20 bg-amber-400/5 text-amber-100')}><p class="mb-1 text-[11px]">{blocker.addressed===true&&!blocker.stalemate?'Addressed finding':blocker.stalemate?'Unresolved finding · stalemate':'Unresolved finding'}{blocker.agent&&blocker.agent!==run.agent?' · '+blocker.agent:''}</p>{blocker.summary}</li>{/each}</ul>{/if}
                        {#if run.blockers_omitted>0}<p class="text-[12px] text-amber-200">Additional findings are in Details.</p>{/if}
                        {#if run.diagnostics_omitted>0}<p class="text-[12px] text-amber-200">Additional diagnostics are in Details.</p>{/if}
                        {#if run.has_issues&&!run.blockers?.length&&!run.blockers_omitted&&!run.diagnostics_omitted&&!run.resume_notice&&run.status==='completed'}<p class="text-[12px] text-amber-200">Additional diagnostics need review. See Details.</p>{/if}
                        {#if run.resume_notice}<p class="text-[12px] text-gray-400">{continuationSummary(run.resume_notice)}</p>{/if}
                      </li>
                    {/each}
                  </ul>
                  {#if notice.omitted>0}<p class="text-[12px] text-amber-200">{notice.omitted} additional results are in Details.</p>{/if}
                {:else}
                  <p class="text-[14px] leading-relaxed text-gray-300 whitespace-pre-wrap break-words">{noticeSummary(notice)}</p>
                  {#if notice.signal==='tool_open_threshold'}<p class="text-[12px] text-gray-400">Long-running tools may be intentional.</p>{/if}
                  {#if metrics.length}<p class="flex flex-wrap gap-x-3 gap-y-1 text-[12px] text-gray-400">{#each metrics as metric}<span>{metric}</span>{/each}</p>{/if}
                {/if}
                <div class="relative">
                  <details class="min-w-0"><summary aria-label="Subagent notice details" class="min-h-[44px] w-fit max-w-[50%] flex items-center gap-2 cursor-pointer text-[13px] text-gray-400">Details <span aria-hidden="true">▾</span></summary><pre class="max-w-full min-w-0 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-xl bg-black/15 p-3 mb-3 text-[12px] leading-relaxed text-gray-400" data-message-text>{item.message.text}</pre></details>
                  {#if subagentFeed}<button type="button" aria-label="View subagents" class="absolute top-0 right-0 min-h-[44px] px-2 rounded-lg text-[13px] text-gray-300 hover:bg-white/5" on:click={event=>openSubagents(event.currentTarget)}>View subagents <span aria-hidden="true">›</span></button>{/if}
                </div>
              </div>
              {@render messageFooter(item.message,item.id,false)}
            </article>
          {:else if item.message.text}
            <article class="max-w-full min-w-0 break-words {item.message.error ? 'text-red-300' : 'text-gray-200'}" aria-label="{agentLabel} response" data-agent-response data-message-id={item.message.id} tabindex="-1" aria-busy={!!item.message.streaming && s.connected}>
              <div data-message-text>{@render markdown(item.message.text, item.id)}</div>{@render messageArtifactCards(item.message.text,false,item.message.streaming)}
              {@render messageFooter(item.message, item.id, false)}
            </article>
          {/if}
        {/each}

        {#if inlineQuestion}
          <section bind:this={questionElement} tabindex="-1" aria-label="{agentLabel} question" class="rounded-2xl border border-amber-800/50 bg-amber-950/15 p-4 space-y-3">
            <h3 class="text-[16px] font-medium" role="status">{inlineQuestion.title}</h3>
            {#if inlineQuestion.message}<p class="text-[14px] whitespace-pre-wrap break-words text-gray-300">{inlineQuestion.message}</p>{/if}
            {#if s.answeredPromptId===inlineQuestion.id}<p role="status" class="text-[14px] text-gray-400">Answer sent. Waiting for {agentLabel}…</p>
            {:else if inlineQuestion.kind==='confirm'}
              <div class="flex flex-wrap gap-2"><button type="button" class="min-h-[44px] px-5 rounded-xl bg-gray-100 text-gray-900 disabled:opacity-40" disabled={!s.connected || !!s.controlPending} on:click={()=>chat.answer(inlineQuestion.id,true)}>Confirm</button><button type="button" class="min-h-[44px] px-4 rounded-xl border border-white/15 disabled:opacity-40" disabled={!s.connected || !!s.controlPending} on:click={()=>chat.answer(inlineQuestion.id,false)}>Cancel</button></div>
            {:else if inlineQuestion.kind==='select'}
              <form on:submit|preventDefault={()=>chat.answer(inlineQuestion.id,answerChoice)}>
                {#each inlineQuestion.options || [] as option, index}<label class="flex gap-3 items-center min-h-[44px] text-[15px] break-words"><input type="radio" name={'question-'+inlineQuestion.id} value={option} bind:group={answerChoice} disabled={!s.connected || !!s.controlPending} />{option}</label>{/each}
                <button type="submit" class="min-h-[44px] px-4 rounded-xl bg-gray-100 text-gray-900 mt-2 disabled:opacity-40" disabled={!s.connected || !!s.controlPending || answerChoice===null}>Choose</button>
              </form>
            {:else if inlineQuestion.kind==='input'}
              <form on:submit|preventDefault={()=>chat.answer(inlineQuestion.id,answerText)} class="space-y-2"><input aria-label={inlineQuestion.title} placeholder={inlineQuestion.placeholder || 'Your answer'} bind:value={answerText} maxlength="65536" class="w-full min-w-0 min-h-[44px] rounded-lg px-3 bg-[#141b2b] text-[16px]" disabled={!s.connected || !!s.controlPending} /><button type="submit" class="min-h-[44px] px-4 rounded-xl bg-gray-100 text-gray-900 disabled:opacity-40" disabled={!s.connected || !!s.controlPending || new TextEncoder().encode(answerText).length>65536}>Submit answer</button></form>
            {/if}
            {#if inlineQuestion.kind!=='confirm' && s.answeredPromptId!==inlineQuestion.id}<button type="button" class="min-h-[44px] px-2 text-[14px] underline" disabled={!s.connected || !!s.controlPending} on:click={()=>chat.answer(inlineQuestion.id,null)}>Skip</button>{/if}
            {#if !s.connected}<p class="text-[13px] text-gray-400">Reconnect to answer, or use Terminal.</p>{/if}
          </section>
        {/if}

        {#if s.echo}
          {@const echoBlocks = parseMarkdown(s.echo.text)}
          <!-- Optimistic echo until the snapshot shows the message. -->
          <div class="flex justify-end">
            <div class="{wideUserMessage(echoBlocks) ? 'w-full max-w-full' : 'max-w-[85%]'} rounded-[20px] rounded-br-md px-4 py-2.5 bg-[#1c2638] opacity-70 text-gray-100 text-[16px] leading-[1.5] break-words min-w-0">
              {#if s.echo.images?.length}<div class="flex flex-wrap gap-2 mb-2">{#each s.echo.images as image,index}<img src={'data:'+image.mimeType+';base64,'+image.data} alt={'Sending image '+(index+1)} class="w-28 h-24 max-w-full object-contain rounded-lg bg-black/20" />{/each}</div>{/if}
              {@render markdown(s.echo.text,'sending',true,echoBlocks)}
              <div class="mt-1 text-[12px] text-gray-400 text-right">
                {s.pending?.status === 'unknown' ? 'delivery unknown' : s.pending ? 'sending…' : 'delivered'}
              </div>
            </div>
          </div>
        {/if}
      </div>
    </div>

    <div class="absolute bottom-3 right-4 flex gap-2 pointer-events-none">
      {#if lastResponseAbove}
        <button
          bind:this={lastResponseButton}
          type="button"
          on:click={jumpToLastResponse}
          class="relative before:absolute before:inset-x-0 before:-inset-y-1.5 before:content-[''] pointer-events-auto px-3 py-1.5 rounded-full text-[13px] font-medium bg-[#1c2638]/90 backdrop-blur text-gray-100 border border-white/10 shadow"
        >Last response <span aria-hidden="true">↑</span></button>
      {/if}
      <!-- Keep this slot while the other button shows, so they never trade places under a finger. -->
      {#if !stickToBottom || lastResponseAbove}
        <button
          type="button"
          on:click={jumpToLatest}
          class="{stickToBottom ? 'invisible' : ''} relative before:absolute before:inset-x-0 before:-inset-y-1.5 before:content-[''] pointer-events-auto px-3 py-1.5 rounded-full text-[13px] font-medium bg-[#1c2638]/90 backdrop-blur text-gray-100 border border-white/10 shadow"
        >Jump to latest <span aria-hidden="true">↓</span></button>
      {/if}
    </div>
  </div>

  {#if activity}
    <div class="shrink-0 px-4 pb-2 pt-2" aria-label="{agentLabel} activity">
      <div class="max-w-[44rem] mx-auto flex items-center gap-2 text-[14px] leading-6 text-gray-400 min-w-0">
        <span class="w-1.5 h-1.5 rounded-full bg-gray-400 motion-safe:animate-pulse shrink-0" aria-hidden="true"></span>
        <span role="status" aria-live="polite">{activityLabel}</span>
        {#if toolLabel}<span class="truncate font-mono text-[12px]" title={toolLabel}>· {toolLabel}</span>{/if}
      </div>
    </div>
  {/if}

  {#if waiting && !inlineQuestion}
    <div class="flex items-center gap-2 px-4 py-2.5 text-[14px] leading-[1.45] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="status">
      <span class="flex-1 min-w-0 break-words">{agentLabel} is waiting: {snap.waiting?.title || 'input needed'}</span>
      <button type="button" class="shrink-0 underline underline-offset-2" on:click={() => onTerminal?.()}>Answer in terminal</button>
    </div>
  {/if}

  {#if s.pending?.status === 'unknown'}
    <div class="px-4 py-2.5 text-[14px] leading-[1.45] bg-amber-950/25 border-t border-amber-900/40 text-amber-200 shrink-0" role="alert">
      <p class="break-words">
        {#if s.pending.instanceChanged}
          Not sure {agentLabel} got your last message — that {agentLabel} has restarted, so it can't be checked. Check Terminal before sending it again.
        {:else}
          Not sure {agentLabel} got your last message yet. Check Terminal before sending it again; it won't be retried automatically.
        {/if}
      </p>
      <div class="mt-1.5 flex flex-wrap gap-x-3 gap-y-1">
        {#if !s.pending.instanceChanged}
          <button type="button" class="underline underline-offset-2 disabled:opacity-40" disabled={!s.connected} on:click={() => chat.checkPending()}>Check again</button>
        {/if}
        <button type="button" class="underline underline-offset-2" on:click={dismissPending}>Checked Terminal — edit</button>
      </div>
    </div>
  {/if}

  {#if s.commandResult}<div role="status" class="shrink-0 px-4 py-3 text-[14px] border-t border-white/10 max-h-40 overflow-auto"><pre class="whitespace-pre-wrap break-words font-sans">{s.commandResult}</pre><button type="button" aria-label="Dismiss command result" class="min-h-[44px] underline" on:click={()=>chat.clearCommandResult()}>Dismiss result</button></div>{/if}
  {#if s.commandHandoff}<div class="shrink-0 px-4 py-3 text-[14px] border-t border-white/10"><p>This command needs Terminal: <code class="break-all">{s.commandHandoff}</code></p><button type="button" class="min-h-[44px] px-2 underline" on:click={()=>onTerminal?.()}>Open in Terminal</button><button type="button" class="min-h-[44px] px-2 underline" on:click={()=>chat.clearCommandResult()}>Cancel</button></div>{/if}
  {#if s.controlPending?.status==='unknown'}<div class="shrink-0 px-4 py-3 text-[14px] bg-amber-950/20" role="alert"><p>Not sure {agentLabel} finished that request. Check its status or use Terminal before trying again.</p><button type="button" disabled={!s.connected} class="min-h-[44px] px-2 underline" on:click={()=>chat.checkPending()}>Check status</button><button type="button" class="min-h-[44px] px-2 underline" on:click={()=>chat.dismissControlPending()}>Checked Terminal — dismiss</button></div>{/if}
  {#if flags.queue_edit && (followups.length || queueEdit)}
    <section aria-label="Queued messages" class="shrink-0 px-4 py-2 border-t border-white/10 text-[13px] max-h-[45vh] overflow-auto">
      {#if snap.queue_paused}<div class="flex items-center gap-3"><span role="status" class="text-amber-200">Queue paused</span><button type="button" class="min-h-[44px] px-3 rounded-lg border border-white/15 disabled:opacity-40" disabled={!s.connected || !!s.controlPending || (!isPi && running)} on:click={()=>chat.resumeQueue()}>Resume queue</button></div>{/if}
      <details bind:open={queueOpen}>
        <summary class="min-h-[44px] flex items-center justify-between cursor-pointer"><span>Queued messages ({followups.length})</span><span class={snap.queue_paused?'text-amber-200':'text-gray-400'}>{snap.queue_paused?'Paused':'After this turn'} ▾</span></summary>
        <p class="text-gray-400 pb-2">Follow-ups wait here until {agentLabel} is ready. You can edit them before they start. Stopping {agentLabel} also pauses this queue.</p>
        {#each followups as queued,index (queued.id)}
          <article aria-label={'Queued message '+(index+1)} class="py-3 border-t border-white/10">
            <p class="text-gray-400">{index+1} · {queued.status==='queued'?'Queued':queued.status==='dispatching'?'Starting · cannot edit':'Delivery uncertain · check Terminal'}</p>
            <p class="whitespace-pre-wrap break-words mt-1 max-h-28 overflow-auto">{queued.text}</p>
            {#if queued.error}<p class="text-amber-200 mt-1">{queued.error}</p>{/if}
            {#if queued.image_count || queued.text_attachment_count}<p class="text-gray-400 mt-1">{queued.image_count || 0} images · {queued.text_attachment_count || 0} files · attachments preserved when editing</p>{/if}
            {#if queued.status==='queued'}<div class="flex gap-2"><button type="button" aria-label={'Edit queued message '+(index+1)} class="min-h-[44px] px-3 underline" disabled={!s.connected || !!s.controlPending} on:click={()=>editQueued(queued)}>Edit</button><button type="button" aria-label={'Remove queued message '+(index+1)} class="min-h-[44px] px-3 text-gray-400 underline" disabled={!s.connected || !!s.controlPending} on:click={()=>chat.removeQueued(queued.id,queued.version)}>Remove</button></div>
            {:else if queued.status==='unknown'}
              <button type="button" class="min-h-[44px] px-3 underline" on:click={()=>copyCode('queue:'+queued.id,queued.text)}>{copiedKey === 'queue:'+queued.id ? 'Copied' : 'Copy queued text'}</button>{#if copyErrorKey === 'queue:'+queued.id}<p role="alert">Couldn’t copy. Select the queued text to copy manually.</p>{/if}
              <label class="flex items-center gap-2 min-h-[44px]"><input type="checkbox" bind:checked={queueAcknowledgements[queued.id]} />I've checked Terminal</label>
              <p class="text-gray-400">Dismissing does not cancel input Pi may already have received.</p>
              <button type="button" aria-label={'Dismiss uncertain queued message '+(index+1)} class="min-h-[44px] underline" disabled={!queueAcknowledgements[queued.id] || !s.connected || !!s.controlPending} on:click={()=>chat.removeQueued(queued.id,queued.version,true)}>Dismiss uncertain item</button>
            {/if}
          </article>
        {/each}
      </details>
      {#if queueEdit}
        <div class="py-3 border-t border-white/10 space-y-2">
          <label class="block">Edit queued message<textarea bind:this={queueEditor} aria-label="Edit queued message" bind:value={queueEdit.text} rows="3" class="block w-full min-w-0 mt-2 p-3 rounded-xl bg-[#141b2b] text-[16px] leading-relaxed" /></label>
          {#if !editCurrent}<p role="status" class="text-amber-200">This message changed or may have started. Your edit has not been sent.</p>{/if}
          {#if editTooLong}<p role="alert">Message is over 64 KiB.</p>{/if}
          <div class="flex flex-wrap gap-2"><button type="button" class="min-h-[44px] px-3 rounded-lg bg-gray-100 text-gray-900 disabled:opacity-40" disabled={!editCurrent || editTooLong || !s.connected || !!s.controlPending} on:click={saveQueued}>Save queued message</button><button type="button" class="min-h-[44px] px-3 underline" on:click={()=>{queueEdit=null;inputEl?.focus()}}>Cancel queue edit</button>{#if !editCurrent}<button type="button" class="min-h-[44px] px-3 underline" on:click={preserveQueueEdit}>Copy edit to composer</button>{/if}</div>
        </div>
      {/if}
    </section>
  {/if}
  {#if snap?.queue_error}<p role="alert" class="shrink-0 px-4 py-2 text-[13px] text-amber-200">{snap.queue_error}{isPi ? ' Check Terminal before repeating an uncertain message.' : ''}</p>{/if}
  {#if snap?.native_pending}<p class="shrink-0 px-4 py-2 text-[13px] text-gray-400">Pi also has pending input. Manage messages queued in Terminal there.</p>{/if}
  {#if flags.queue && snap?.queue?.length}<details class="shrink-0 px-4 py-2 text-[13px] border-t border-white/10 max-h-36 overflow-auto"><summary class="min-h-[44px] flex items-center cursor-pointer">Redirect delivery ({snap.queue.length})</summary>{#each snap.queue as queued (queued.request_id)}<p class="py-2 break-words"><span class="text-gray-400">{queued.status==='queued'?'Queued':queued.status==='accepted'?'Accepted by Pi':'Delivery uncertain'}</span><br />{queued.text}</p>{/each}</details>{/if}
  {#if reviews.length}
    <div aria-label="Artifact notes" class="shrink-0 flex gap-2 px-3 py-2 overflow-x-auto border-t border-white/5">
      {#each reviews as file (file.id)}
        <div class="flex items-center gap-2 shrink-0 rounded-xl bg-[#141b2b] pl-2 text-[13px] w-72 max-w-full">
          {#if file.kind==='image'}<img src={'data:'+file.mimeType+';base64,'+file.data} alt="Marked copy" class="w-14 h-16 object-contain" />{/if}
          <label class="flex-1 min-w-0 py-1">
            <span class="block truncate text-cyan-200" title={file.review.source}>{file.name}</span>
            <textarea rows="2" class="block w-full bg-transparent" aria-label={'Note for '+file.name} placeholder="Add a note…" disabled={!!s.pending || !s.binding} value={file.review.note} on:input={e=>chat.editReview(file.id,e.currentTarget.value)} on:blur={()=>chat.flushDrafts()}></textarea>
          </label>
          <button type="button" aria-label={'Remove note for '+file.name} disabled={!!s.pending || !s.binding} class="min-w-[44px] min-h-[44px]" on:click={()=>chat.removeAttachment(file.id)}>×</button>
        </div>
      {/each}
    </div>
  {/if}
  {#if ordinaryFiles.length || preparing}<div aria-label="Attachments" class="shrink-0 flex gap-2 px-3 py-2 overflow-x-auto border-t border-white/5">{#each ordinaryFiles as file (file.id)}<div class="flex items-center gap-2 shrink-0 rounded-xl bg-[#141b2b] pl-2 text-[13px] max-w-[250px]">{#if file.kind==='image'}<img src={'data:'+file.mimeType+';base64,'+file.data} alt="" class="w-10 h-10 rounded-lg object-cover" />{/if}<span class="truncate">{file.name}<span class="block text-[11px] text-gray-500">{Math.max(1,Math.ceil(file.size/1024))} KiB · {s.pending?'Sent request pending':s.connected?'Ready':'Waiting for connection'}</span></span><button type="button" aria-label={'Remove '+file.name} disabled={!!s.pending} class="min-w-[44px] min-h-[44px]" on:click={()=>chat.removeAttachment(file.id)}>×</button></div>{/each}{#if preparing}<span role="status" class="text-[13px] min-h-[44px] flex items-center">Preparing attachments…</span>{/if}</div>{/if}
  {#if paletteVisible}
    <div aria-label="{agentLabel} commands" class="shrink-0 px-3 py-2 border-t border-white/10 max-h-64 overflow-auto">
      <div class="flex items-center justify-between"><span class="text-[13px] text-gray-400">Commands · ↑↓ to browse · Tab to complete</span><button type="button" class="min-w-[44px] min-h-[44px]" aria-label="Close commands" on:click={()=>{commandsOpen=false;paletteHidden=true}}>×</button></div>
      {#if s.catalogLoading}<p class="text-[14px]">Loading commands…</p>
      {:else if s.catalogError}<p class="text-[14px] text-amber-200">{s.catalogError}</p><button type="button" class="min-h-[44px] underline" on:click={()=>chat.loadCatalog()}>Try again</button>
      {:else}
        <div id={commandListId} role="listbox" aria-label="Slash command suggestions">
          {#each suggestions as command, index (command.name)}
            <button id={commandListId+'-'+index} role="option" aria-selected={selectedCommand===index} tabindex="-1" type="button" class={"block text-left w-full min-h-[44px] px-2 py-2 rounded-lg border border-transparent "+(selectedCommand===index ? "bg-white/10 !border-white/20" : "")} on:pointerdown|preventDefault on:click={()=>chooseCommand(command)}>
              <span class="text-[15px]">/{command.name}</span>{#if command.argument_hint}<span class="text-[13px] text-gray-400 ml-2">{command.argument_hint}</span>{/if}
              {#if !command.native}<span class="text-[11px] text-gray-500 ml-2">Opens in Terminal</span>{/if}
              <span class="block text-[12px] text-gray-400 whitespace-pre-wrap break-words">{command.description}</span>
            </button>
          {/each}
        </div>
        {#if !suggestions.length}<p class="text-[14px] text-gray-400">No matching command. Use Terminal to run commands not listed here.</p>{/if}
        {#if s.catalog?.commands_truncated}<p class="text-[12px] text-gray-500">More commands are available in Terminal.</p>{/if}
      {/if}
    </div>
  {/if}
  {#if selectedHelp && !paletteVisible}
    <div id={commandListId+'-docs'} aria-label="Command documentation" class="shrink-0 px-4 py-3 border-t border-white/10 text-[13px] max-h-40 overflow-auto">
      <code class="text-gray-200 break-words">{selectedHelp.usage || '/'+selectedHelp.name}</code>
      <p class="text-gray-400 mt-1 whitespace-pre-wrap break-words">{selectedHelp.description || 'Run this command in '+agentLabel+'.'}</p>
      {#if !selectedHelp.native}<p class="text-amber-200 mt-1">This command opens in Terminal.</p>{/if}
    </div>
  {/if}
  <input bind:this={photoInput} type="file" accept="image/png,image/jpeg,image/gif,image/webp" multiple class="hidden" aria-label="Choose images" disabled={!!s.pending} on:change={chooseFiles} />
  <input bind:this={cameraInput} type="file" accept="image/*" capture="environment" class="hidden" aria-label="Take a photo" disabled={!!s.pending} on:change={chooseFiles} />
  <input bind:this={attachmentInput} type="file" accept="text/*,.md,.json,.csv,.log,.yaml,.yml" multiple class="hidden" aria-label="Choose text files" disabled={!!s.pending} on:change={chooseFiles} />
  {#if queueInsteadOfStop || (dictating && running && flags.queue)}<div class="shrink-0 flex items-center gap-2 px-4 text-[13px]"><label for="pi-delivery" class="text-gray-400 shrink-0">While working</label><select id="pi-delivery" aria-label="Message delivery" value={s.delivery} on:change={event=>chat.setDelivery(event.currentTarget.value)} class="min-h-[44px] min-w-0 bg-transparent flex-1"><option value="followUp">Queue follow-up</option><option value="steer">Redirect now</option></select><button type="button" class="min-h-[44px] px-2 text-red-300 disabled:opacity-40" disabled={!s.canStop} on:click={()=>chat.stop()}>{s.stopping?'Stopping…':'Stop'}</button></div>{/if}

  <!-- Composer -->
  <form
    class="shrink-0 bg-[#0a0e1a] px-3 pt-2 pb-[max(0.75rem,env(safe-area-inset-bottom))]"
    on:submit|preventDefault={() => submit()}
  >
    <div bind:this={composerBox} class="composer-shell relative max-w-[44rem] mx-auto rounded-[24px] bg-[#141b2b] border border-white/[0.08] focus-within:border-white/20" class:composer-filled={!!s.draft || composerComposing} class:composer-voice={showMic} class:composer-dictating={dictating}>
      {#if dictating}<DictationBar bind:this={dictationBar} keepOnClose held={dictationHeld} addingTo={s.draft.trim() ? 'your draft' : ''} context={() => cleanupContext(dictationPlace.messages, dictationPlace.draft, dictationPlace.at)} start={deps.startDictation ?? startDictation} onDone={finishDictation} canSend={dictationCanSend} sendLabel={running && flags.queue ? (s.delivery==='steer' ? 'redirect' : 'queue') : 'send'} />{/if}
      <button bind:this={actionsButton} type="button" aria-label="Add attachment or command" title="Add attachment or command" aria-expanded={actionsOpen} class="composer-add composer-control" on:click={toggleActions}><span class="composer-control-face"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><path d="M12 4v16M4 12h16" /></svg></span></button>
      {#if actionsOpen}
        <ComposerMenu above label="Add to message" groups={actionGroups} trigger={actionsButton} close={closeActions}>
          {#if showMic}<DictationSettings />{/if}
        </ComposerMenu>
      {/if}
      <div bind:this={inputEl} use:inlineEditor={composerOptions} on:compositionstart={startComposerComposition} on:compositionend={endComposerComposition} on:focusin={()=>composerVisited=true} tabindex="0" role="combobox" aria-label="Message {agentLabel}" aria-expanded={paletteVisible} aria-multiline="true" class="inline-composer flex-1 min-w-0"></div>
      {#if composerLink}
        <section bind:this={composerLinkElement} role="dialog" aria-modal="false" aria-label="Link options" tabindex="-1" on:keydown={composerLinkKeydown} class="absolute left-0 right-0 bottom-full z-40 mb-2 p-2 rounded-xl border border-white/10 bg-[#1c2638] shadow-xl">
          <p class="px-2 py-1 text-[12px] text-gray-400 break-all max-h-20 overflow-auto">{composerLink.raw}</p>
          <div class="grid grid-cols-2 gap-1"><a href={composerLink.href} target="_blank" rel="noopener noreferrer" class="min-h-[44px] flex items-center justify-center rounded-lg text-[13px] hover:bg-white/5">Open link</a><button type="button" class="min-h-[44px] rounded-lg text-[13px] hover:bg-white/5" disabled={!!snap?.read_only} on:click={editComposerLink}>Edit URL</button><button type="button" class="min-h-[44px] rounded-lg text-[13px] hover:bg-white/5" on:click={()=>copyCode('composer-link',composerLink.raw)}>{copiedKey==='composer-link'?'Copied':'Copy URL'}</button><button type="button" class="min-h-[44px] rounded-lg text-[13px] text-red-300 hover:bg-white/5" disabled={!!snap?.read_only} on:click={removeComposerLink}>Remove link</button></div>
        </section>
      {/if}
      {#if showMic}
        <button type="button" aria-label="Dictate message" aria-keyshortcuts={shortcutAria($dictationShortcut)} title={'Dictate message' + ($dictationShortcut ? ': tap ' + shortcutText($dictationShortcut) + ', or hold it to talk' : '') + ' (audio is sent to OpenAI)'} class="composer-mic composer-control" on:click={dictate}><span class="composer-control-face"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="2" width="6" height="13" rx="3" /><path d="M5 11v1a7 7 0 0 0 14 0v-1M12 19v3" /></svg></span></button>
      {/if}
      {#if showStop && !queueInsteadOfStop}
        <button type="button" on:click={() => chat.stop()} disabled={!s.canStop} aria-label={s.stopping?'Stopping…':'Stop'} title={s.stopping?'Stopping…':'Stop'} class="composer-action composer-control composer-stop">
          <span class="composer-control-face"><svg aria-hidden="true" viewBox="0 0 24 24"><rect x="6" y="6" width="12" height="12" rx="2" fill="currentColor" /></svg></span><span class="sr-only">{s.stopping?'Stopping…':'Stop'}</span>
        </button>
      {:else}
        <button type="submit" disabled={!s.canSend || preparing>0} aria-label={queueInsteadOfStop?(s.delivery==='steer'?'Redirect':'Queue'):'Send'} title={queueInsteadOfStop?(s.delivery==='steer'?'Redirect now':'Queue follow-up'):'Send message'} class="composer-action composer-control composer-send">
          <span class="composer-control-face"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">{#if queueInsteadOfStop && s.delivery==='steer'}<path d="M5 18v-7a4 4 0 0 1 4-4h10m-4-4 4 4-4 4" />{:else if queueInsteadOfStop}<path d="M12 3v11m-4-7 4-4 4 4M5 16v4h14v-4" />{:else}<path d="M12 19V5m-6 6 6-6 6 6" />{/if}</svg></span><span class="sr-only">{queueInsteadOfStop?(s.delivery==='steer'?'Redirect':'Queue'):'Send'}</span>
        </button>
      {/if}
    </div>
    <!-- Always there, so that screen readers read out what appears in it. -->
    <div role="status" aria-label="Last dictation" class="max-w-[44rem] mx-auto flex items-center gap-1 px-1 text-[12px] text-gray-400">
      {#if canRestore}
        <span class="mt-1.5">Recording discarded.</span><button type="button" on:click={restoreDiscarded} title={discarded.text} class="mt-1.5 min-h-[44px] sm:min-h-[28px] px-1.5 text-gray-200 underline underline-offset-2 hover:text-white">Restore text</button>
      {:else if spokenDraft !== null}
        <span class="mt-1.5">Your dictation was cleaned up.</span><button type="button" on:click={useSpoken} title={cleaned.original} class="mt-1.5 min-h-[44px] sm:min-h-[28px] px-1.5 text-gray-200 underline underline-offset-2 hover:text-white">Use my exact words</button>
      {/if}
    </div>
    {#if undeliveredWarning && s.draft}
      <div class="max-w-[44rem] mx-auto flex items-center justify-between gap-2 pt-1.5 text-[12px] text-amber-300/90">
        <span>This may already have been sent. Check the conversation before sending it again.</span>
        <button type="button" on:click={() => undeliveredWarning = false} aria-label="dismiss may-already-have-been-sent warning" class="shrink-0 min-h-[44px] sm:min-h-0 px-2 text-amber-500 hover:text-amber-200">×</button>
      </div>
    {/if}
    {#if nextSession && s.canSend && !preparing && !dictating}
      <div class="max-w-[44rem] mx-auto flex justify-end pt-2.5">
        <button type="button" on:click={() => submit(true)} aria-label={nextLabel} title={`${nextLabel} (Alt+Enter)`}
          class="min-h-[44px] sm:min-h-0 max-w-full truncate px-3 sm:py-1 rounded-full border border-amber-400/60 bg-amber-400/10 text-[12px] text-amber-200 hover:text-amber-50 hover:border-amber-300 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-400">{nextLabel}</button>
      </div>
    {/if}
    <p id="pichat-hint" class="px-1 pt-1.5 text-[12px] text-gray-500 text-center min-h-[20px] {s.tooLong ? 'text-red-400' : ''}">{sendHint}</p>
  </form>
  {#if promptHistoryOpen}
    <div data-overlay class="absolute inset-0 z-50 bg-black/40 flex items-end sm:items-center justify-center p-2 sm:p-4">
      <button type="button" tabindex="-1" class="absolute inset-0" aria-label="Dismiss prompt history" on:click={closePromptHistory}></button>
      <section bind:this={promptHistoryElement} role="dialog" aria-modal="true" aria-label="Prompt history" tabindex="-1" on:keydown={promptHistoryKeydown} class="relative w-full max-w-[480px] max-h-[85%] min-h-0 flex flex-col rounded-2xl border border-white/10 bg-[#141b2b] shadow-2xl overflow-hidden">
        <header class="flex items-center gap-2 pl-4 pr-2 py-2 border-b border-white/10 shrink-0"><div class="flex-1 min-w-0"><h2 class="text-[16px] font-medium">Prompt history</h2><p class="text-[12px] text-gray-400">This conversation · Text only</p></div><button type="button" aria-label="Close prompt history" class="w-11 h-11 shrink-0 rounded-lg hover:bg-white/5" on:click={closePromptHistory}>×</button></header>
        {#if (s.promptHistory?.length || 0)>10}<div class="px-3 pt-3"><input type="search" aria-label="Filter prompt history" bind:value={promptHistoryFilter} placeholder="Find a prompt" class="w-full min-h-[44px] min-w-0 px-3 rounded-lg bg-white/5 text-[16px]" /></div>{/if}
        <div class="flex-1 min-h-0 overflow-auto overscroll-contain p-2">
          {#if !s.promptHistoryEnabled}<p class="px-2 py-5 text-[14px] text-gray-400">Prompt history is off. Turn it on to recall prompts here and with ↑ / ↓.</p>
          {:else if !promptHistoryEntries.length}<p class="px-2 py-5 text-[14px] text-gray-400">{promptHistoryFilter ? 'No matching prompts.' : 'No prompts yet. Prompts from this conversation appear here.'}</p>
          {:else}{#each promptHistoryEntries as entry}<button type="button" aria-label={'Use prompt '+(entry.index+1)} disabled={!!snap?.read_only} title="Load text into the composer without sending" class="w-full min-h-[44px] text-left px-3 py-3 rounded-xl hover:bg-white/5 disabled:opacity-50 border-b border-white/5" on:click={()=>recallPrompt(null,entry.index)}><span class="block text-[14px] leading-6 whitespace-pre-wrap break-words line-clamp-3">{entry.text}</span>{#if entry.time}<time class="block pt-1 text-[11px] text-gray-500" datetime={entry.time.iso} title={entry.time.title}>{entry.time.label}</time>{/if}</button>{/each}{/if}
        </div>
        <footer class="shrink-0 p-3 border-t border-white/10 text-[12px] text-gray-400">
          <p class="mb-2">↑ / ↓ recalls text. Esc restores your draft. Nothing is sent or reattached.</p>
          {#if snap?.read_only}<p class="mb-2">Read-only conversation. Prompt recall is unavailable.</p>{/if}
          <label class="flex items-center gap-2 min-h-[44px]"><input type="checkbox" aria-label="Remember prompt history" checked={s.promptHistoryEnabled} on:change={event=>{chat.setPromptHistoryEnabled(event.currentTarget.checked);promptHistoryClearArmed=false}} />Remember prompt history</label>
          <p>Stored only in this browser. Attachments are not saved.</p>{#if s.promptHistoryPersistent===false}<p role="alert" class="mt-2 text-amber-200">Browser storage is unavailable. History and setting changes apply only to this page; reload may restore the previous history or setting.</p>{:else}<p>Turning off deletes saved history.</p>{/if}
          {#if promptHistoryClearArmed}<div class="flex items-center gap-2 mt-2"><button type="button" class="min-h-[44px] px-2 text-red-300" on:click={clearHistoryFromDialog}>Clear history now</button><button type="button" class="min-h-[44px] px-2" on:click={()=>promptHistoryClearArmed=false}>Cancel</button></div>{:else}<button type="button" class="min-h-[44px] px-2 text-gray-300 disabled:opacity-40" disabled={!s.promptHistory?.length} on:click={()=>promptHistoryClearArmed=true}>Clear history</button>{/if}
        </footer>
      </section>
    </div>
  {/if}
  {#if imageViewer}
    {@const key=imageKey(imageViewer.messageId,imageViewer.index)}
    {@const preview=s.imagePreviews[key]}
    {@const position=imageViewer.images.findIndex(image=>image.index===imageViewer.index)}
    <div bind:this={imageViewerElement} role="dialog" aria-modal="true" aria-label="Attached image" tabindex="-1" on:keydown={imageViewerKeydown} class="absolute inset-0 z-[60] bg-[#080b12] flex flex-col min-h-0">
      <header class="shrink-0 px-4 py-2 flex items-center justify-between gap-2 border-b border-white/10"><p class="text-[14px] text-gray-300">Image {position+1}{imageViewer.images.length>1?' of '+imageViewer.images.length:''}</p><button type="button" aria-label="Close image preview" class="min-w-[44px] min-h-[44px] rounded-lg text-[22px] hover:bg-white/5" on:click={()=>closeImageViewer()}>×</button></header>
      <div class="flex-1 min-h-0 p-3 flex items-center justify-center overflow-auto">
        {#if preview?.status==='ready'}{#key preview.url}<img src={preview.url} alt={'Attached image '+(imageViewer.index+1)+' enlarged'} class="max-w-full max-h-full object-contain" on:error={event=>chat.imageFailed(key,event.currentTarget.src)} />{/key}
        {:else if preview?.status==='error'}<div class="text-center text-[14px] text-gray-400"><p>Image unavailable</p><button type="button" aria-label="Retry image preview" class="min-h-[44px] underline text-gray-200" on:click={()=>chat.loadImage(imageViewer.messageId,imageViewer.index,true)}>Retry</button></div>
        {:else}<p role="status" class="text-[14px] text-gray-400">Loading image…</p>{/if}
      </div>
      {#if imageViewer.images.length>1}<footer class="shrink-0 flex items-center justify-between px-4 py-2 border-t border-white/10"><button type="button" aria-label="Previous image" class="min-h-[44px] px-3 rounded-lg disabled:opacity-30" disabled={position<=0} on:click={event=>stepImageViewer(-1,event.currentTarget)}>← Previous</button><button type="button" aria-label="Next image" class="min-h-[44px] px-3 rounded-lg disabled:opacity-30" disabled={position>=imageViewer.images.length-1} on:click={event=>stepImageViewer(1,event.currentTarget)}>Next →</button></footer>{/if}
    </div>
  {/if}
  {#if subagentsOpen}
    <div bind:this={subagentsElement} on:keydown={subagentsKeydown} tabindex="-1" class="absolute inset-0 z-50 bg-[#0a0e1a] flex flex-col min-h-0" role="dialog" aria-modal="true" aria-label="Subagent activity">
      <header class="shrink-0 px-4 py-3 border-b border-white/10 flex items-center justify-between gap-3"><div><h2 class="text-[18px] font-medium">Subagents</h2><p class="text-[13px] text-gray-400">{subagentSummary}{snap?.state==='idle' && subagentFeed?.active_count ? ' · Parent is idle' : ''}</p></div><button type="button" class="min-w-[44px] min-h-[44px] rounded-lg" aria-label="Close subagent activity" on:click={closeSubagents}>×</button></header>
      <div class="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
        {#if subagentDelayed}<p role="status" class="text-[13px] text-amber-200">Subagent status is delayed. Showing last known activity.</p>{/if}
        {#if subagentFeed?.error}<p role="status" class="text-[13px] text-gray-400 break-words">{subagentFeed.error}</p>{/if}
        {#if !subagentItems.length}<p class="text-[15px] text-gray-400 py-6">{subagentFeed?.available ? 'No subagent activity yet in this conversation.' : 'Subagent status is not available for this connection.'}</p>{/if}
        {#each subagentItems as agent (agent.id)}
          <article aria-label={'Subagent '+agent.agent} class="rounded-2xl border border-white/10 bg-white/[0.025] px-4 py-3 space-y-2">
            <div class="flex items-start justify-between gap-3"><h3 class="font-medium text-[16px] break-words min-w-0">{agent.agent}</h3><span class={'shrink-0 text-[12px] px-2 py-1 rounded-full border '+(['failed','rejected'].includes(agent.status) ? 'text-red-200 border-red-400/20' : ['paused','partial','unknown'].includes(agent.status) ? 'text-amber-200 border-amber-400/20' : agent.status==='running' ? 'text-emerald-200 border-emerald-400/20' : 'text-gray-400 border-white/10')}>{agentStateLabel(agent.status)}</span></div>
            {#if agent.task}<p class="text-[14px] leading-relaxed text-gray-300 whitespace-pre-wrap break-words line-clamp-2">{agent.task}</p>{/if}
            {#if agent.activity==='needs_attention'}<p class="text-[13px] text-amber-200">Needs attention</p>{/if}
            {#if agent.current_tool}<p class="text-[13px] text-gray-400 break-words">Using {agent.current_tool}</p>{/if}
            {#if agent.progress}<p class="text-[13px] text-gray-300 whitespace-pre-wrap break-words">{agent.progress}</p>{/if}
            <details class="text-[13px]"><summary aria-label={'Details for '+agent.agent} class="min-h-[44px] flex items-center cursor-pointer text-gray-400">Details <span aria-hidden="true" class="ml-2">▾</span></summary><div class="pb-2 space-y-2">
              {#if agent.task}<div><span class="text-gray-500">Task</span><p class="whitespace-pre-wrap break-words text-gray-300">{agent.task}</p></div>{/if}
              {#if agent.summary}<div><span class="text-gray-500">Summary</span><p class="whitespace-pre-wrap break-words text-gray-300">{agent.summary}</p></div>{/if}
              {#if agent.model}<p class="text-gray-400 break-words">Model · {agent.model}</p>{/if}
              {#if formatMessageTime(agent.started_at)}<p class="text-gray-500">Started <time datetime={agent.started_at} title={formatMessageTime(agent.started_at).title}>{formatMessageTime(agent.started_at).label}</time></p>{/if}
              {#if formatMessageTime(agent.updated_at)}<p class="text-gray-500">Last activity <time datetime={agent.updated_at} title={formatMessageTime(agent.updated_at).title}>{formatMessageTime(agent.updated_at).label}</time></p>{/if}
              {#if !agent.task && !agent.summary && !agent.model}<p class="text-gray-500">No additional details reported.</p>{/if}
            </div></details>
          </article>
        {/each}
        {#if subagentFeed?.omitted}<p class="text-[13px] text-gray-400">{subagentFeed.omitted} more items are not shown. Open Terminal for the full activity view.</p>{/if}
        <p class="text-[12px] text-gray-500">Status and details only. Use Terminal for the subagent controls.</p>
      </div>
      <footer class="shrink-0 p-3 border-t border-white/10"><button type="button" class="min-h-[44px] px-4 rounded-lg border border-white/15 text-[14px]" on:click={()=>{closeSubagents();onTerminal?.()}}>Open Terminal</button></footer>
    </div>
  {/if}
  {#if settingsOpen}
    <div data-overlay class="absolute inset-0 z-50 flex items-start justify-start p-3 pt-16 sm:p-4 sm:pt-16 bg-black/30">
      <button type="button" tabindex="-1" class="absolute inset-0 cursor-default" aria-label="Dismiss model picker" on:click={closeSettings}></button>
      <ModelPicker
        bind:chosen={chosenModel}
        models={s.catalog?.models || []}
        current={snap?.model || ''}
        showModels={flags.models}
        {isPi}
        detailLabel="{agentLabel} version"
        detail={s.catalog?.agent_version ? (isPi ? 'Pi '+s.catalog.agent_version : s.catalog.agent_version) : s.catalogLoading ? 'Reading '+agentLabel+' version…' : agentLabel+' · Version unavailable'}
        busy={!!(s.catalogLoading || s.catalogError)}
        onClose={closeSettings}
      >
        <svelte:fragment slot="status">
            {#if s.catalogLoading}<p role="status" class="px-3 py-4 text-[13px] text-gray-400">Loading models…</p>{/if}
            {#if s.catalogError}<p role="alert" class="px-3 py-2 text-[13px] text-amber-200">{s.catalogError}</p><button type="button" class="min-h-[44px] px-3 underline text-[13px]" on:click={()=>chat.loadCatalog()}>Try again</button>{/if}
        </svelte:fragment>
        <svelte:fragment slot="footer">
            <div aria-label="Model controls" class="flex items-center justify-between gap-2">
              {#if flags.thinking && s.catalog?.thinking_levels?.length}
                <EffortSelect levels={effortLevels} value={chosenThinking} defaultLabel={effortUnset || !chosenThinking ? 'Default' : ''} onChange={level=>pickedThinking=level||null} />
              {:else}<span class="text-[12px] text-gray-500">Model</span>{/if}
              <button type="button" aria-label="Apply settings" class="shrink-0 min-h-[44px] px-3 rounded-lg bg-gray-100 text-gray-900 text-[13px] font-medium disabled:opacity-40" disabled={!s.connected || snap?.state!=='idle' || !!s.controlPending || !s.catalog || (flags.models && !s.catalog.models?.some(model=>model.provider+'/'+model.id===chosenModel))} on:click={applySettings}>Apply</button>
            </div>
            {#if snap?.state!=='idle'}<p class="text-[11px] text-gray-500">Available when {agentLabel} is idle</p>{/if}
            {#if s.controlPending}<p role="status" class="text-[12px] text-gray-400">Applying settings…</p>{/if}
            {#if s.error}<p role="alert" class="text-[13px] text-amber-200 break-words">{s.error}</p>{/if}
        </svelte:fragment>
      </ModelPicker>
    </div>
  {/if}
</section>

{#if artifactViewerID && ArtifactViewerComp}
  <svelte:component this={ArtifactViewerComp} {sessionName} beginReview={reviewAction} items={artifacts} startID={artifactViewerID} onClose={closeChatArtifact} />
{/if}
{#if localViewer && ArtifactViewerComp}
  <svelte:component this={ArtifactViewerComp} {sessionName} beginReview={libraryGallery ? reviewAction : null} items={$libraryGallery ?? localViewer.items} startID={localViewer.id} onClose={closeLocalFile} />
{/if}

<style>
  .chat-artifact-card { display:inline-flex; flex-direction:column; width:192px; max-width:100%; flex-shrink:0; overflow:hidden; vertical-align:middle; margin:4px 4px 4px 0; border:1px solid rgb(255 255 255 / .12); border-radius:14px; background:#141b2b; text-align:left; line-height:1.4; white-space:normal; }
  .chat-artifact-card:hover { border-color:rgb(255 255 255 / .3); }
  .chat-artifact-card:focus-visible { outline:2px solid #67e8f9; outline-offset:2px; }
  .chat-artifact-caption { display:flex; flex-direction:column; width:100%; padding:9px 11px; gap:3px; font-size:13px; }

  .chat-link { display:inline-flex; align-items:baseline; gap:4px; max-width:100%; vertical-align:baseline; border-radius:3px; color:#a5dcf0; text-decoration:underline; text-decoration-color:rgb(103 180 211 / .45); text-underline-offset:3px; overflow-wrap:anywhere; }
  .chat-link:hover { text-decoration-color:currentColor; }
  .chat-link:focus-visible { outline:2px solid rgb(34 211 238 / .65); outline-offset:2px; }
  .chat-link-label { min-width:0; overflow-wrap:anywhere; }
  .chat-link-icon { position:relative; width:14px; height:14px; display:inline-block; flex-shrink:0; align-self:center; }
  .chat-link-icon img, .chat-link-icon svg { position:absolute; inset:0; width:14px; height:14px; object-fit:contain; }
  .chat-link-icon img { opacity:0; }
  .chat-link-icon img.icon-ready { opacity:1; }
  .composer-shell { display:grid; grid-template-columns:44px minmax(0,1fr) 44px; grid-template-areas:"add editor action"; align-items:end; column-gap:4px; padding:4px 6px; }
  .composer-shell :global(.inline-composer) { grid-area:editor; width:100%; }
  .composer-shell.composer-filled { grid-template-areas:"editor editor editor" "add . action"; }
  .composer-shell.composer-voice { grid-template-columns:44px minmax(0,1fr) 44px 44px; grid-template-areas:"add editor mic action"; }
  .composer-shell.composer-voice.composer-filled { grid-template-areas:"editor editor editor editor" "add . mic action"; }
  .composer-shell.composer-dictating { display:flex; flex-direction:column; align-items:stretch; }
  /* The editor stays mounted, so its caret survives, and in view when it
     holds a draft: dictating adds to that. */
  .composer-dictating > .composer-control, .composer-dictating:not(.composer-filled) > :global(.inline-composer) { display:none; }
  .composer-dictating > :global(.dictation) { order:1; flex:none; }
  .composer-mic { grid-area:mic; color:#d1d5db; }
  .composer-mic:hover .composer-control-face { background:rgb(255 255 255 / .06); }
  .composer-filled :global(.inline-composer) { min-height:32px; padding:6px 8px 2px; max-height:min(200px,32dvh); }
  .composer-filled :global(.inline-composer:has(> p:only-child > br:only-child)::before) { inset-inline:8px; top:6px; }
  .composer-control { width:44px; height:44px; display:flex; align-items:center; justify-content:center; border-radius:50%; }
  .composer-add { grid-area:add; color:#d1d5db; }
  .composer-action { grid-area:action; }
  .composer-control-face { display:flex; align-items:center; justify-content:center; width:36px; height:36px; border-radius:50%; transition:background-color .12s; }
  .composer-control-face svg { width:20px; height:20px; }
  .composer-add:hover .composer-control-face, .composer-add[aria-expanded="true"] .composer-control-face { background:rgb(255 255 255 / .06); }
  .composer-add svg { transition:transform .15s; }
  .composer-add[aria-expanded="true"] svg { transform:rotate(45deg); }
  .composer-send .composer-control-face { color:#0a0e1a; background:#f3f4f6; }
  .composer-send:active .composer-control-face { background:#d1d5db; }
  .composer-send:disabled .composer-control-face { background:rgb(255 255 255 / .1); color:#6b7280; }
  .composer-stop .composer-control-face { color:#fecaca; background:rgb(127 29 29 / .35); border:1px solid rgb(127 29 29 / .7); }
  .composer-stop:disabled { opacity:.4; }
  .composer-control:focus-visible { outline:2px solid rgb(34 211 238 / .55); outline-offset:1px; }
  :global(.inline-composer) { position:relative; min-height:40px; max-height:200px; overflow-y:auto; padding:8px 0; color:#f3f4f6; background:transparent; border:0; outline:none; font-size:16px; line-height:24px; white-space:pre-wrap; overflow-wrap:break-word; }
  :global(.inline-composer p) { margin:0; min-height:24px; }
  :global(.inline-composer:has(> p:only-child > br:only-child)::before) { content:attr(data-placeholder); position:absolute; inset-inline:0; top:8px; pointer-events:none; color:#6b7280; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
  :global(.inline-composer-link) { display:inline-flex; align-items:center; vertical-align:-4px; height:22px; max-width:min(240px,100%); padding:0 6px 0 4px; margin:0 1px; gap:4px; border:1px solid rgb(255 255 255 / .1); border-radius:6px; background:#1e2638; color:#a5dcf0; font-size:13px; line-height:20px; cursor:pointer; user-select:all; white-space:nowrap; }
  :global(.inline-composer-link > span:last-child) { min-width:0; overflow:hidden; text-overflow:ellipsis; }
  :global(.inline-composer-link:hover) { background:#253047; }
  :global(.inline-composer-link.ProseMirror-selectednode) { outline:2px solid rgb(34 211 238 / .7); outline-offset:1px; }
  :global(.inline-composer-link-icon), :global(.inline-composer-link svg) { width:14px; height:14px; flex-shrink:0; object-fit:contain; }
  :global(.inline-composer .ProseMirror-gapcursor) { display:none; }
  :global(.inline-composer.ProseMirror-focused .ProseMirror-gapcursor) { display:block; }
  .chat-pane { container: pi-chat / inline-size; }
  .chat-toolbar { position:relative; display:flex; flex-wrap:nowrap; align-items:center; gap:0 4px; flex-shrink:0; padding:4px 6px 3px 12px; border-bottom:1px solid rgb(255 255 255 / .06); background:#0a0e1a; }
  .chat-toolbar svg { width:18px; height:18px; fill:none; stroke:currentColor; stroke-width:1.8; stroke-linecap:round; stroke-linejoin:round; flex-shrink:0; }
  .chat-connection { display:flex; align-items:center; gap:6px; min-width:0; max-width:40%; height:28px; padding:0 6px; border-radius:6px; color:#9ca3af; font-size:12px; white-space:nowrap; }
  .connection-label { overflow:hidden; text-overflow:ellipsis; }
  .chat-connection.attention { color:#fcd34d; background:rgb(251 191 36 / .08); }
  .toolbar-model { display:flex; align-items:center; gap:5px; min-width:64px; flex:0 1 auto; max-width:440px; min-height:44px; padding:0 6px; border-radius:9px; color:#f3f4f6; font-size:14px; font-weight:500; letter-spacing:-.01em; }
  button.toolbar-model:hover, .toolbar-icon:hover, .toolbar-agents:hover { background:rgb(255 255 255 / .05); }
  .model-family { min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
  .model-version { flex-shrink:0; font-variant-numeric:tabular-nums; }
  .model-effort { display:none; flex-shrink:0; padding:2px 6px; border-radius:5px; color:#9ca3af; background:rgb(255 255 255 / .06); font-size:11px; font-weight:400; }
  .chat-toolbar .model-chevron { width:14px; height:14px; color:#6b7280; }
  .toolbar-spacer { flex:1; }
  .toolbar-icon { display:flex; align-items:center; justify-content:center; width:44px; height:44px; flex-shrink:0; border-radius:9px; color:#9ca3af; }
  .toolbar-agents { display:flex; align-items:center; justify-content:center; gap:7px; flex-shrink:0; min-width:44px; min-height:44px; padding:0 8px; border-radius:9px; color:#9ca3af; font-size:12px; }
  .toolbar-agents.has-failures { box-shadow:inset 0 0 0 1px rgb(248 113 113 / .25); }
  .agents-wide { display:none; }
  .agents-narrow, .agent-count { display:inline-flex; align-items:center; gap:5px; }
  .agents-narrow { gap:7px; font-variant-numeric:tabular-nums; }
  .agents-narrow:empty { display:none; }
  .chat-toolbar .agent-count svg { width:14px; height:14px; }
  .toolbar-search-field { display:flex; align-items:center; gap:8px; flex:1; min-width:0; height:44px; padding:0 10px; border-radius:8px; background:#141b2b; }
  .toolbar-search-field input { width:100%; min-width:0; background:none; outline:none; font-size:16px; }
  .toolbar-search-field:focus-within { box-shadow:inset 0 0 0 1px rgb(34 211 238 / .5); }
  .toolbar-search-results { position:absolute; z-index:30; top:calc(100% + 4px); left:8px; right:8px; max-height:min(48cqh,300px); overflow:auto; background:#141b2b; border:1px solid rgb(255 255 255 / .12); border-radius:10px; padding:4px; box-shadow:0 12px 32px rgb(0 0 0 / .4); }
  @container pi-chat (min-width:640px) {
    .chat-toolbar { padding-left:16px; padding-right:12px; gap:0 8px; }
    .model-effort, .agents-wide { display:inline; }
    .agents-narrow { display:none; }
  }
  /* Phones have an artifacts button above the chat: in the title row
     (MobileSessionHeader), or Files in a managed session. */
  @media not all and (min-width:1024px) { .toolbar-artifacts { display:none; } }
  /* Narrow panes: one 44px row, and a healthy connection is just its dot. */
  @container pi-chat (max-width:639px) {
    .chat-toolbar { padding-top:0; padding-bottom:0; }
    .chat-toolbar:not([data-attention]) .chat-connection { width:16px; max-width:16px; padding:0; justify-content:center; }
    .chat-toolbar:not([data-attention]) .connection-label { position:absolute; width:1px; height:1px; clip-path:inset(50%); }
  }
  @container pi-chat (max-width:359px) {
    .chat-toolbar { padding-left:8px; gap:0 2px; }
    .chat-toolbar[data-attention] { padding-bottom:36px; }
    .chat-toolbar[data-attention] .chat-connection { position:absolute; bottom:0; left:0; right:0; width:auto; max-width:none; height:36px; padding:0 14px; justify-content:flex-start; border-top:1px solid rgb(255 255 255 / .06); border-radius:0; }
    .toolbar-model { padding:0 4px; }
    .toolbar-agents { gap:5px; padding:0 6px; }
  }

  button:focus-visible, summary:focus-visible {
    outline: 2px solid rgb(34 211 238 / 0.55);
    outline-offset: 3px;
  }
</style>
