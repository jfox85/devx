<!-- web/app/src/lib/Terminal.svelte -->
<script>
  import { onMount, onDestroy, tick, setContext } from 'svelte'
  import { getActivePane, getPiChat, listWindows, openSession, getServerProtocol, switchWindow as apiSwitchWindow, sendKeys as apiSendKeys, sendLiteral, sendInput, refreshTerminal, uploadImage, listArtifacts, getSettings, clearArtifactFocus, recordSessionActivity, markSessionSeen, getWorktreeRepair } from '../api.js'
  import SoftKeybar from './SoftKeybar.svelte'
  import ImageToast from './ImageToast.svelte'
  import MobileActionsMenu from './terminal/MobileActionsMenu.svelte'
  import WindowTabs from './terminal/WindowTabs.svelte'
  import SessionTopbar from './terminal/SessionTopbar.svelte'
  import MobileSessionHeader from './terminal/MobileSessionHeader.svelte'
  import SessionStatusPanel from './terminal/SessionStatusPanel.svelte'
  import WorktreeRepair from './terminal/WorktreeRepair.svelte'
  import { undeliveredPrompts, UNDELIVERED_PROMPT_EVENT } from './undeliveredPrompt.js'
  import { getSessionChrome, setSessionChrome, markIframeLoad, markTerminalReady } from './stores/sessionUiState.js'
  import { createTerminalAttempt, terminalFramePath } from './terminalActivity.js'
  import { isImageFile } from './imagePolicy.js'
  import { isDesktop, desktopConfig, clipboardImage, fileFromBase64 as decodeFile, filesClaimed, DESKTOP_EVENTS, uploadImage as desktopUploadImage, openExternal } from './desktopBridge.js'
  import { createKeyboardProxyQueue } from './terminal/keyboardProxyQueue.js'
  import { attachFrameInputListeners as attachListeners } from './terminal/frameInputListeners.js'

  let ChatViewComp = null
  let ArtifactPaneComp = null
  let PromptComposerComp = null
  let PaneViewerModalComp = null
  let ArtifactSearchOverlayComp = null
  let chatViewPromise, artifactPanePromise, promptComposerPromise, paneViewerPromise, artifactSearchPromise
  let chatLoadError = false
  let artifactLoadError = false
  function ensureChatView() {
    if (ChatViewComp) return Promise.resolve()
    if (!chatViewPromise) {
      chatLoadError = false
      chatViewPromise = import('./chat/ChatView.svelte')
        .then(m => { ChatViewComp = m.default })
        .catch(() => { chatViewPromise = null; chatLoadError = true })
    }
    return chatViewPromise
  }
  function ensureArtifactPane() {
    if (!ArtifactPaneComp && !artifactPanePromise) {
      artifactLoadError = false
      artifactPanePromise = import('./artifacts/ArtifactPane.svelte').then(m => { ArtifactPaneComp = m.default }).catch(() => { artifactPanePromise = null; artifactLoadError = true })
    }
  }
  function ensurePromptComposer() {
    if (PromptComposerComp) return Promise.resolve()
    if (!promptComposerPromise) {
      promptComposerPromise = import('./composer/PromptComposer.svelte').then(m => { PromptComposerComp = m.default }).catch(() => { promptComposerPromise = null })
    }
    return promptComposerPromise
  }
  function ensurePaneViewerModal() {
    if (!PaneViewerModalComp && !paneViewerPromise) {
      paneViewerPromise = import('./terminal/PaneViewerModal.svelte').then(m => { PaneViewerModalComp = m.default }).catch(() => { paneViewerPromise = null })
    }
  }
  function ensureArtifactSearchOverlay() {
    if (!ArtifactSearchOverlayComp && !artifactSearchPromise) {
      artifactSearchPromise = import('./terminal/ArtifactSearchOverlay.svelte').then(m => { ArtifactSearchOverlayComp = m.default }).catch(() => { artifactSearchPromise = null })
    }
  }

  export let session
  export let workerID = ''
  export let artifactEvent = null
  export let windowEvent = null
  export let eventsConnected = false
  export let artifactTriggerKey = ''
  export let dictationEnabled = false
  export let onAttentionAcknowledged = () => {}
  export let onBack
  export let onTogglePin = () => {}
  export let pinPending = false
  export let onRenamed = () => {}
  // Send and go to next: the session that needs the owner after this one
  // (null when none), and the callback that opens it once a prompt was sent.
  export let nextSession = null
  export let onSendNext = () => {}
  // Called with (session name, artifact) to review and start a handoff.
  export let onStartHandoff = () => {}
  // Called after the repair panel removes this session.
  export let onSessionRemoved = () => {}

  // repair holds what is left of a session whose worktree folder is gone; the
  // repair panel replaces the terminal until it is fixed. null: worktree is
  // there (or not checked yet: repairChecked tells which).
  let repair = null
  let repairChecked = ''
  let repairGeneration = 0
  async function checkWorktree(name) {
    const generation = ++repairGeneration
    repair = null
    repairChecked = ''
    try {
      const found = await getWorktreeRepair(name)
      if (generation !== repairGeneration) return
      repair = found
    } catch {
      // Could not tell: open the terminal as before.
      if (generation !== repairGeneration) return
      repair = null
    }
    repairChecked = name
  }
  // Check once per session opened; checkWorktree's generation drops a late
  // answer for a session already left.
  let repairFor = ''
  $: if (session?.name && session.name !== repairFor) {
    repairFor = session.name
    if (session?.stale?.worktree_exists === true) {
      repair = null
      repairChecked = repairFor
    } else if (getServerProtocol() >= 1 && !isDesktop()) {
      // /api/sessions/open checks worktree repair in the same RTT.
      repair = null
      repairChecked = ''
    } else {
      setTimeout(() => checkWorktree(repairFor), 0)
    }
  }
  function handleRepairRestored() {
    repair = null
    repairChecked = session.name
    reloadActiveFrame()
    loadWindows()
  }
  export let usageEnabled = false  // resolved usage_enabled setting, owned by App.svelte
  export let usage = null          // provider usage state, owned by App.svelte

  let windows = []
  let piChat = null
  let initialChatArtifacts = null
  let chatComponent
  let presentation = 'terminal'
  let piDiscoveryPending = true
  let piDiscoveryController
  let piDiscoveryGeneration = 0
  let piWindow = null
  let restoreWindowOnDiscovery = true
  $: chatActive = presentation === 'chat' && !!piChat
  $: if (chatActive) ensureChatView()
  $: if (artifactPaneOpen || artifactFullScreen) ensureArtifactPane()
  $: if (paneViewerOpen) ensurePaneViewerModal()
  $: if (artifactSearchOpen) ensureArtifactSearchOverlay()
  $: if (composerOpen || (!chatActive && !piDiscoveryPending && terminalIsVisible)) ensurePromptComposer()
  const piViewKey = (name, pane) => 'devx_pi_view_' + name + '_' + pane
  function choosePresentation(value) {
    presentation = value
    if (value === 'chat') {
      composerOpen = false
      clearTimeout(resizeTimer)
      clearTimeout(keyboardProxyFlushTimer)
      keyboardProxyTextBuffer = ''
      keyboardProxyTextSession = ''
      keyboardProxyQueue.invalidateReports()
    }
    if (piChat) {
      try { localStorage.setItem(piViewKey(session.name, piChat.binding.pane_id), value) } catch {}
    }
    if (value === 'terminal') tick().then(scheduleRefresh)
  }
  let windowPollTimer
  let iframeEl
  let fileInputEl
  let keyboardProxyEl
  let keyboardProxyValue = ''
  let keyboardProxyComposing = false
  const keyboardProxyQueue = createKeyboardProxyQueue(reportKeyboardProxyFailure)
  let keyboardProxyTextBuffer = ''
  let keyboardProxyTextSession = ''
  let keyboardProxyFlushTimer

  // Artifact pane/reference state
  let artifactPaneOpen = false
  let artifactFullScreen = false
  // Fullscreen artifact viewer (image/video/etc.) rendered by ArtifactPane. It
  // is tracked here so it joins the modal history stack: Back closes it first.
  let artifactViewerOpen = false
  let artifactPaneComponent
  let paneViewerOpen = false
  let paneViewerURL = ''
  let actionsMenuOpen = false
  let mobileHeader
  let moreMenuOpen = false
  let statusPanelOpen = false
  let modalStack = []
  let splitMode = 'vertical' // vertical | horizontal | artifacts | terminal
  let artifactSearchOpen = false
  let artifactQuery = ''
  let artifactSearchItems = []
  let localArtifactTriggerKey = 'Ctrl+Space'
  $: effectiveArtifactTriggerKey = artifactTriggerKey || localArtifactTriggerKey
  let artifactSearchIndex = 0
  let selectedArtifactID = null
  let lastArtifactEventNonce = null
  let lastWindowEventNonce = null
  $: if (windowEvent?.nonce && windowEvent.nonce !== lastWindowEventNonce && windowEvent.session === session?.name) {
    lastWindowEventNonce = windowEvent.nonce
    loadWindows({ poll: true })
  }
  let artifactOverlayMode = 'insert' // insert | open
  let focusedArtifactDismissed = false
  let pasteArtifactNonce = 0
  let focusedArtifactTimer
  let composerOpen = false
  let composerComponent = null
  let dockedComposerComponent = null
  let softKeysOpen = false
  // Below lg there is no room to split: the artifacts panel lies over the whole
  // view, under the title row. The view keeps its size, so the terminal does
  // not reflow and a draft stays put.
  const wideQuery = window.matchMedia?.('(min-width: 1024px)')
  let phone = wideQuery ? !wideQuery.matches : false
  const handleWideChange = () => { phone = !wideQuery.matches }
  $: terminalIsVisible = !artifactPaneOpen || splitMode !== 'artifacts' || phone
  $: artifactsIsVisible = artifactPaneOpen && splitMode !== 'terminal'
  // Takes the covered view out of reach of focus and taps. Not while Chat's own
  // fullscreen viewer is open: that is part of the covered view.
  let chatViewerOpen = false
  $: viewCovered = phone && artifactsIsVisible && !chatViewerOpen
  // It is a layer of its own there, so Back closes it.
  $: setPanelLayer(phone && artifactsIsVisible)
  $: terminalPaneCSS = !artifactsIsVisible || phone ? 'flex: 1 1 0;' : splitMode === 'vertical' ? 'width: 50%; flex: 0 0 50%;' : splitMode === 'horizontal' ? 'height: 50%; flex: 0 0 50%;' : 'flex: 1 1 0;'
  $: artifactPaneCSS = phone ? '' : splitMode === 'vertical' ? 'width: 50%; flex: 0 0 50%;' : splitMode === 'horizontal' ? 'height: 50%; flex: 0 0 50%;' : 'flex: 1 1 0;'
  $: filteredArtifactSearchItems = artifactSearchItems.filter(a => {
    const q = artifactQuery.trim().toLowerCase()
    if (!q) return true
    return [a.title, a.file, a.folder, a.type, ...(a.tags || [])].join(' ').toLowerCase().includes(q)
  })

  // Drag-and-drop state
  let isDragOver = false
  let dragCounter = 0

  // Toast state
  let toastUpload = null  // { path, objectURL } | null
  let toastError = null   // string | null
  let uploading = false   // guard against concurrent uploads

  // Reconstruct a File from a base64 payload bridged by the desktop host
  // (file drops and clipboard images). Exported so App.svelte shares one decoder.
  export function fileFromBase64(payload) { return decodeFile(payload) }

  // --- Iframe keep-alive pool (plan 0C) ---------------------------------------
  // Recently used session iframes stay mounted (absolutely positioned, hidden
  // via visibility) so switching back skips iframe teardown, ttyd HTML reload,
  // and the WebSocket re-handshake entirely. visibility:hidden (not
  // display:none) keeps the layout box, so xterm's measured dimensions stay
  // valid and FitAddon has real geometry on re-show. pointer-events:none and
  // tabindex=-1 on hidden frames prevent focus/click stealing.
  //
  // Pool entries: { name, key, attempt } — bumping key recreates that session's iframe
  // (used for the long-absence reload path). Active session is always pool[0].
  // Mobile gets no pool (cap 1): keeping multiple xterm WebGL contexts alive
  // on a phone costs memory and background sockets die with the tab anyway.
  const IFRAME_POOL_MAX = (typeof window !== 'undefined' && window.innerWidth >= 1024) ? 3 : 1
  const createFrame = (name, key = 0) => ({ name, key, attempt: createTerminalAttempt() })
  let pool = [createFrame(session.name)]
  let frameEls = {}
  // Frames whose xterm never initialised (e.g. backend returned an error page)
  // must not be served from the pool — promote forces a fresh reload instead.
  let frameHealthy = {}
  let hiddenAt = null

  function frameURL(name, attempt) {
    const path = terminalFramePath(name, attempt)
    const desktop = desktopConfig()
    if (!desktop?.terminalBase || !desktop?.terminalToken) return path
    const url = new URL(path, desktop.terminalBase)
    url.searchParams.set('desktop_token', desktop.terminalToken)
    return url.toString()
  }

  // Drops the kept-alive terminal of a session that no longer exists.
  export function forgetSession(name) {
    if (name === session.name) return
    pool = pool.filter(p => p.name !== name)
    delete frameEls[name]
    delete frameHealthy[name]
  }

  function reloadActiveFrame() {
    pool = pool.map(p => p.name === session.name ? createFrame(p.name, Date.now()) : p)
  }

  // Reset windows and iframe key when session changes (component reused with
  // different session). currentSession stores the previous value of session.name
  // so the reactive block can detect the transition — Svelte reactive statements
  // don't receive the old value, so we track it manually.
  let currentSession = session.name
  // The focused artifact the session was opened with. On a phone only this one
  // may open the panel by itself; later ones would cover what is being done.
  let focusedAtOpen = session.focused_artifact_id || null
  $: if (session.name !== currentSession) {
    // Save outgoing session's layout chrome so switching back restores it.
    setSessionChrome(currentSession, { splitMode, artifactPaneOpen, selectedArtifactID })
    currentSession = session.name
    focusedAtOpen = session.focused_artifact_id || null
    windows = []
    piDiscoveryController?.abort()
    piDiscoveryGeneration++
    piChat = null
    initialChatArtifacts = null
    piWindow = null
    restoreWindowOnDiscovery = true
    presentation = 'terminal'
    piDiscoveryPending = true
    loadWindows({ initial: true })
    promoteInPool(session.name)
    // Pop the viewer's history entry while the modal stack still records it;
    // the keyed ArtifactPane is destroyed after this reset, too late to do so.
    if (artifactViewerOpen) handleArtifactViewerClosed()
    artifactFullScreen = false
    paneViewerOpen = false
    paneViewerURL = ''
    actionsMenuOpen = false
    moreMenuOpen = false
    statusPanelOpen = false
    // setPanelLayer drops the panel if the incoming session has it closed.
    modalStack = modalStack.filter(type => type === 'artifact-panel')
    syncHistory()
    artifactSearchOpen = false
    artifactQuery = ''
    artifactSearchItems = []
    focusedArtifactDismissed = false
    keyboardProxyQueue.switchSession()
    keyboardProxyValue = ''
    keyboardProxyComposing = false
    keyboardProxyTextBuffer = ''
    keyboardProxyTextSession = ''
    clearTimeout(keyboardProxyFlushTimer)
    // Restore incoming session's chrome (or defaults for first visit).
    const chrome = getSessionChrome(session.name)
    artifactPaneOpen = chrome?.artifactPaneOpen ?? false
    splitMode = chrome?.splitMode ?? 'vertical'
    selectedArtifactID = chrome?.selectedArtifactID ?? null
    if (session.focused_artifact_id) {
      scheduleFocusedArtifactOpen(session.focused_artifact_id)
    }
  }

  // Bring a session to the front of the pool. If its iframe is still mounted
  // (warm hit), reuse it: re-fit, refresh, focus — no reload, no re-handshake.
  function promoteInPool(name) {
    const existing = pool.find(p => p.name === name)
    if (existing && frameHealthy[name] === false) {
      // Pooled frame holds an error page — recreate it instead of reusing.
      delete frameHealthy[name]
      pool = [createFrame(existing.name, Date.now()), ...pool.filter(p => p !== existing)]
      return
    }
    if (existing) {
      pool = [existing, ...pool.filter(p => p !== existing)]
      tick().then(async () => {
        if (chatActive || piDiscoveryPending || !frameEls[name]) return
        iframeEl = frameEls[name]
        // Warm reuse skips the iframe `load` event, so ensure input listeners
        // are attached (no-op if they already are).
        attachFrameInputListeners(iframeEl)
        // Pooled switch: terminal is already connected. Record near-zero
        // switch timings (warm path) and resync size/focus.
        markIframeLoad(name)
        let recorded = false
        try {
          recorded = await recordSessionActivity(
            name,
            existing.attempt,
            () => session.name === name && pool[0]?.attempt === existing.attempt
          )
        } catch (error) {
          if (error?.status === 404 || error?.status === 409) {
            delete frameHealthy[name]
            pool = [createFrame(name, Date.now()), ...pool.filter(p => p !== existing)]
            return
          }
          // Activity bookkeeping is non-blocking for a known-live pooled frame.
          console.warn('[devx] could not record pooled session activity', error)
          recorded = true
        }
        if (!recorded) return
        markTerminalReady(name)
        triggerFitAddon()
        await new Promise(r => setTimeout(r, FITADDON_SETTLE_MS))
        try { await refreshTerminal(name) } catch { /* ignore */ }
        focusTerminalSoon()
        setTimeout(restoreStoredWindow, 0)
        resizeObserver?.disconnect()
        if (iframeEl) {
          resizeObserver = new ResizeObserver(scheduleRefresh)
          resizeObserver.observe(iframeEl)
        }
      })
    } else {
      pool = [createFrame(name), ...pool].slice(0, IFRAME_POOL_MAX)
      // Drop element refs for evicted sessions so they can be GC'd.
      const live = new Set(pool.map(p => p.name))
      for (const k of Object.keys(frameEls)) {
        if (!live.has(k)) delete frameEls[k]
      }
    }
  }
  $: if (session?.focused_artifact_id && !artifactPaneOpen && !focusedArtifactDismissed) {
    scheduleFocusedArtifactOpen(session.focused_artifact_id)
  }
  $: if (artifactEvent?.nonce && artifactEvent.nonce !== lastArtifactEventNonce && artifactEvent.session === session.name) {
    lastArtifactEventNonce = artifactEvent.nonce
    if (artifactEvent.focus !== false) {
      selectedArtifactID = artifactEvent.artifact_id
      // Spelled out: using artifactsIsVisible here would be a reactive cycle.
      if (phone && !(artifactPaneOpen && splitMode !== 'terminal') && !artifactEvent.open) {
        // The panel would cover what is being read or typed. The header's
        // artifacts button gets a dot instead, and opens on this artifact.
        focusedArtifactDismissed = true
      } else {
        focusedArtifactDismissed = false
        artifactPaneOpen = true
        if (splitMode === 'terminal') splitMode = 'vertical'
      }
    }
  }

  function scheduleFocusedArtifactOpen(id) {
    clearTimeout(focusedArtifactTimer)
    focusedArtifactTimer = setTimeout(() => {
      if (focusedArtifactDismissed || !session?.focused_artifact_id) return
      selectedArtifactID = id
      if (phone && id !== focusedAtOpen) { focusedArtifactDismissed = true; return }
      artifactPaneOpen = true
    }, 700)
  }

  // Trigger ttyd's FitAddon to re-measure the terminal element and send the
  // correct cols/rows to the PTY via WebSocket. ttyd exposes
  // window.term.fit = () => fitAddon.fit() on the same origin; calling it
  // directly is required because ttyd's FitAddon uses ResizeObserver
  // internally and does not listen to window resize events.
  function triggerFitAddon() {
    if (chatActive || piDiscoveryPending) return
    try {
      iframeEl?.contentWindow?.term?.fit?.()
    } catch { /* ignore cross-origin / not-yet-loaded */ }
  }

  function handleWindowFocus() {
    if (!document.hidden && session?.name) loadWindows({ poll: true })
  }

  function handleVisibilityChange() {
    if (!document.hidden && session?.name) loadWindows({ poll: true })
    if (chatActive || piDiscoveryPending) return
    if (document.hidden) {
      hiddenAt = Date.now()
      return
    }
    if (hiddenAt !== null) {
      const absent = Date.now() - hiddenAt
      hiddenAt = null
      if (absent > 180_000) {
        // Long absence: reload iframe entirely so xterm.js reconnects fresh.
        reloadActiveFrame()
      } else {
        // Short absence: another device may have changed the PTY size while
        // this tab was backgrounded. Re-trigger FitAddon so xterm.js sends
        // the current viewport's correct cols/rows to the PTY via ioctl.
        triggerFitAddon()
        scheduleRefresh()
      }
    }
  }

  // Focus the terminal inside the iframe.
  //
  // iframeEl.focus() routes keyboard events to the iframe's window, but
  // xterm.js captures input through its own textarea (.xterm-helper-textarea).
  // We need to focus that element directly; otherwise typing after a programmatic
  // focus still requires a manual click.
  //
  // This is same-origin (ttyd is served by the same server) so contentDocument
  // access is allowed.
  function focusTerminal() {
    if (chatActive || piDiscoveryPending || viewCovered) return
    // Never yank focus into the frame while the user is somewhere else that
    // owns keyboard input: the docked mobile composer (THE input on touch),
    // or any open modal dialog (usage details, history sheet, session
    // switcher…). focusTerminalSoon retries up to 360ms after iframe
    // readiness, which otherwise races the user's first interactions and
    // silently redirects Escape/typing into xterm.
    if (dockedComposerComponent?.hasFocusWithin?.()) return
    if (document.activeElement?.closest?.('[role="dialog"], [data-keeps-focus]')) return
    try {
      const textarea = iframeEl?.contentDocument?.querySelector('.xterm-helper-textarea')
      if (textarea) {
        textarea.focus()
        return
      }
    } catch { /* ignore any cross-origin / not-yet-loaded errors */ }
    // Fallback: at minimum route events to the iframe window. Desktop Wails
    // terminal frames are intentionally cross-origin (wails:// parent,
    // 127.0.0.1 iframe), so ask the injected terminal helper to focus xterm's
    // textarea from inside the iframe. WKWebView still won't always transfer
    // keyboard focus to a cross-origin iframe programmatically, so keep a tiny
    // parent-side keyboard proxy focused as a desktop fallback and forward keys
    // to tmux until the user manually clicks inside the terminal frame.
    iframeEl?.focus()
    try {
      const targetOrigin = new URL(iframeEl?.src || frameURL(session.name), window.location.href).origin
      iframeEl?.contentWindow?.postMessage({ type: 'devx:focus-terminal' }, targetOrigin)
    } catch { /* ignore */ }
    if (typeof window !== 'undefined' && window.__DEVX_DESKTOP) keyboardProxyEl?.focus()
  }

  function focusTerminalSoon() {
    focusTerminal()
    // WebKit often ignores the first focus while swapping iframe visibility or
    // immediately after navigation. Retry across a few frames so session
    // switches land keyboard focus in the active terminal without a click.
    setTimeout(focusTerminal, 0)
    setTimeout(focusTerminal, 60)
    setTimeout(focusTerminal, 180)
    setTimeout(focusTerminal, 360)
  }

  export function focusTerminalSurface() {
    // Session-switch retries must not steal focus from Chat, terminal dialogs
    // or a session being renamed in the sidebar.
    if (document.activeElement?.closest?.('[role="dialog"], [data-keeps-focus]')) return
    if (chatActive) { (document.querySelector('.chat-pane [role="combobox"][aria-label^="Message "][contenteditable]') || document.querySelector('.chat-pane [role="combobox"][aria-label^="Message "]'))?.focus(); return }
    focusTerminalSoon()
  }

  // Ctrl+Shift+S, registered on the iframe's document in capture phase so
  // xterm never sees it. Dispatches to the parent window (lexical `window`
  // is the parent since this function is defined in the parent scope).
  function toggleComposer() {
    if (chatActive) { focusTerminalSurface(); return }
    composerOpen = !composerOpen
  }

  async function closeComposer() {
    composerOpen = false
    // Remove the dialog before restoring focus, otherwise the focus guard
    // still sees the active textarea inside it and refuses the handoff.
    await tick()
    focusTerminal()
  }

  function windowHotkey(e) {
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && (e.key === 'k' || e.key === 'K')) {
      e.preventDefault()
      toggleComposer()
    }
  }

  function handleTerminalAppShortcut(e) {
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && (e.key === 'k' || e.key === 'K')) {
      e.preventDefault()
      e.stopPropagation()
      toggleComposer()
      return true
    }
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && (e.key === 'p' || e.key === 'P')) {
      e.preventDefault()
      e.stopPropagation()
      window.dispatchEvent(new CustomEvent('devx:quickSwitcher'))
      return true
    }
    if (e.ctrlKey && e.shiftKey && (e.key === 's' || e.key === 'S')) {
      e.preventDefault()
      e.stopPropagation()
      window.dispatchEvent(new CustomEvent('devx:focusSessionList'))
      return true
    }
    if (e.ctrlKey && e.shiftKey && (e.key === 'c' || e.key === 'C')) {
      e.preventDefault()
      e.stopPropagation()
      window.dispatchEvent(new CustomEvent('devx:newSession'))
      return true
    }
    if (e.ctrlKey && e.shiftKey && (e.key === 'a' || e.key === 'A')) {
      e.preventDefault()
      e.stopPropagation()
      toggleArtifacts()
      return true
    }
    if (e.ctrlKey && e.shiftKey && (e.key === 'o' || e.key === 'O')) {
      e.preventDefault()
      e.stopPropagation()
      cycleSplitMode()
      return true
    }
    if ((effectiveArtifactTriggerKey === 'Ctrl+Space' && e.ctrlKey && !e.metaKey && !e.altKey && e.key === ' ') || (!e.ctrlKey && !e.metaKey && !e.altKey && effectiveArtifactTriggerKey.length === 1 && e.key === effectiveArtifactTriggerKey)) {
      e.preventDefault()
      e.stopPropagation()
      openArtifactSearch('insert')
      return true
    }
    return false
  }

  function iframeHotkey(e) {
    handleTerminalAppShortcut(e)
  }

  // Single owner of terminal-iframe image paste, for both browser and desktop.
  // The ttyd page injects terminalPasteBridgeScript, which reads its own paste
  // event (the parent cannot attach a listener across the cross-origin iframe in
  // the desktop app) and forwards it here via postMessage. Two message shapes:
  //   devx:terminal-image-paste     — a clipboard image File, shipped as dataURL
  //   devx:terminal-clipboard-image — no File present; try the native clipboard
  function handleTerminalMessage(e) {
    // Only trust messages from the *active* session's terminal iframe. Compare
    // against the live active frame (not iframeEl, which lags behind the active
    // session by a tick during pool promotion) so a background pooled frame
    // can't route an upload under the newly-active session's name.
    const activeFrame = frameEls[session.name]
    if (!activeFrame || e.source !== activeFrame.contentWindow) return
    const data = e.data
    if (!data || typeof data !== 'object') return
    if (data.type === 'devx:terminal-image-paste' && typeof data.dataURL === 'string') {
      const comma = data.dataURL.indexOf(',')
      const base64 = comma >= 0 ? data.dataURL.slice(comma + 1) : ''
      if (!base64) return
      const image = {
        name: typeof data.name === 'string' ? data.name : 'clipboard.png',
        type: typeof data.mime === 'string' ? data.mime : 'image/png',
        data: base64,
      }
      // The frame can keep focus after a dialog that takes files has opened.
      if (filesClaimed()) window.dispatchEvent(new CustomEvent(DESKTOP_EVENTS.fileDrop, { detail: [image] }))
      else processImageFile(fileFromBase64(image))
    } else if (data.type === 'devx:terminal-clipboard-image' && isDesktop()) {
      if (filesClaimed()) window.dispatchEvent(new CustomEvent('devx:pasteImage'))
      else handleDesktopClipboardPaste()
    } else if (data.type === 'devx:openExternal' && typeof data.url === 'string') {
      // The ttyd page's injected window.open override forwards clicked terminal
      // URLs here so the desktop shell opens them in the user's real browser.
      if (/^https?:\/\//i.test(data.url)) openExternal(data.url)
    }
  }

  function tmuxKeyForEvent(e) {
    const named = {
      Enter: 'Enter', Tab: 'Tab', Escape: 'Escape', Backspace: 'BSpace', Delete: 'Delete',
      ArrowUp: 'Up', ArrowDown: 'Down', ArrowLeft: 'Left', ArrowRight: 'Right',
      Home: 'Home', End: 'End', PageUp: 'PageUp', PageDown: 'PageDown', Insert: 'IC',
    }
    if (named[e.key]) return named[e.key]
    if (e.ctrlKey && !e.metaKey && !e.altKey && e.key?.length === 1 && /[a-zA-Z]/.test(e.key)) {
      return 'C-' + e.key.toLowerCase()
    }
    if (e.altKey && !e.metaKey && !e.ctrlKey && e.key?.length === 1) {
      return 'M-' + e.key
    }
    return ''
  }

  // Surface a failed keystroke relay instead of dropping it silently.
  //
  // The desktop keyboard proxy forwards typing over HTTP, so a rejected request
  // (rate limit, auth, backend error) means characters never reached tmux. With
  // the rejection swallowed this looked exactly like the terminal losing focus:
  // typing simply stopped with nothing shown. Report it so the cause is visible.
  //
  // The dropped batch is NOT retried and is already cleared from the buffer, so
  // the prompt line can be missing characters. Say that plainly: the user has to
  // check the line and retype, and "click the terminal" would be actively wrong
  // (the proxy already has focus; clicking does not un-throttle a limiter).
  //
  // Deliberately warn-only: do NOT try to repair the prompt line. Sending a
  // corrective sequence (kill-line, or a marker) to "fix" the partial input
  // would destroy whatever the user had already typed by hand, including work
  // that arrived through the terminal directly rather than this relay. A
  // truncated line the user can see and correct is much better than a cleared
  // one they cannot recover. The user decides what to do; we only tell them.
  //
  // The count re-arms the toast timer on each new failure. Assigning an
  // identical string would be a no-op under Svelte's value-equality check, so a
  // sustained burst would show one 3s toast and then go quiet while input kept
  // dropping.
  function reportKeyboardProxyFailure(error, keyboardProxyFailureCount) {
    const dropped = keyboardProxyFailureCount === 1
      ? 'some keystrokes were not delivered'
      : `${keyboardProxyFailureCount} batches of keystrokes were not delivered`
    toastError = error?.status === 429
      ? `Terminal input was rate limited — ${dropped}. Check the prompt line and retype.`
      : `Terminal input failed (${error?.message || 'unknown error'}) — ${dropped}. Check the prompt line and retype.`
    // Log for field triage: on desktop the private server is exempt from the
    // limiter, so seeing this at all means something unexpected is happening.
    console.warn('[devx] keyboard proxy write failed', error)
  }

  function flushKeyboardProxyText() {
    clearTimeout(keyboardProxyFlushTimer)
    const text = keyboardProxyTextBuffer
    const sessionName = keyboardProxyTextSession
    keyboardProxyTextBuffer = ''
    keyboardProxyTextSession = ''
    if (!text || !sessionName) return keyboardProxyQueue.pending
    return keyboardProxyQueue.enqueue(sessionName, (name) => sendInput(name, text, { mode: 'literal' }))
  }

  function bufferKeyboardProxyText(sessionName, text) {
    if (!text) return
    if (keyboardProxyTextSession && keyboardProxyTextSession !== sessionName) {
      flushKeyboardProxyText()
    }
    keyboardProxyTextSession = sessionName
    keyboardProxyTextBuffer += text
    clearTimeout(keyboardProxyFlushTimer)
    keyboardProxyFlushTimer = setTimeout(flushKeyboardProxyText, 75)
  }

  function handleKeyboardProxyKeydown(e) {
    if (chatActive || piDiscoveryPending || viewCovered) return
    if (composerOpen || artifactSearchOpen || paneViewerOpen || artifactFullScreen || artifactViewerOpen) return
    if (handleTerminalAppShortcut(e)) return
    if (e.metaKey) return
    const key = tmuxKeyForEvent(e)
    if (!key) return
    e.preventDefault()
    e.stopPropagation()
    const sessionName = session.name
    flushKeyboardProxyText()
    keyboardProxyQueue.enqueue(sessionName, (name) => sendKey(key, name))
  }

  function handleKeyboardProxyInput(e) {
    if (chatActive || piDiscoveryPending) return
    if (keyboardProxyComposing || e?.isComposing) return
    const text = keyboardProxyValue
    const sessionName = session.name
    keyboardProxyValue = ''
    if (!text || viewCovered || composerOpen || artifactSearchOpen || paneViewerOpen || artifactFullScreen || artifactViewerOpen) return
    bufferKeyboardProxyText(sessionName, text)
  }

  function handleKeyboardProxyCompositionStart() {
    keyboardProxyComposing = true
  }

  function handleKeyboardProxyCompositionEnd() {
    keyboardProxyComposing = false
    handleKeyboardProxyInput()
  }

  function handleKeyboardProxyPaste(e) {
    if (filesClaimed()) return // a dialog that takes files gets it on window
    if (chatActive || piDiscoveryPending || viewCovered) return
    if (composerOpen || artifactSearchOpen || paneViewerOpen || artifactFullScreen || artifactViewerOpen) return
    const items = e.clipboardData?.items || []
    for (const item of items) {
      if (item.kind === 'file' && item.type.startsWith('image/')) {
        e.preventDefault()
        processImageFile(item.getAsFile())
        return
      }
    }
    const text = e.clipboardData?.getData('text/plain') || ''
    if (text) {
      e.preventDefault()
      const sessionName = session.name
      flushKeyboardProxyText()
      keyboardProxyQueue.enqueue(sessionName, (name) => sendInput(name, text))
    }
  }

  // Timing constants for xterm.js / FitAddon initialisation.
  const XTERM_POLL_DEADLINE_MS = 5000  // max time to wait for xterm.js init
  const XTERM_POLL_INTERVAL_MS = 100   // polling interval while waiting for xterm DOM
  const ACTIVITY_POLL_INTERVAL_MS = 250 // stays below terminal write rate limits
  const FITADDON_SETTLE_MS     = 200   // time for FitAddon → ioctl to propagate

  // Back closes the top layer: modalStack lists the open ones, bottom first, and
  // applyHistory gives browser history one entry for each. history.go() finishes
  // later (popstate), so changes made meanwhile are applied when it has.
  let historyBase = window.history.state?.devxDepth || 0
  let historyDepth = 0 // our entries above historyBase
  let historyTarget = null // the depth our own history.go() is heading for
  let historyQueued = false
  let destroyed = false

  // After the tick, so that layers closing together are one step back.
  function syncHistory() {
    if (historyQueued) return
    historyQueued = true
    tick().then(() => { historyQueued = false; applyHistory() })
  }

  function applyHistory() {
    if (historyTarget !== null || destroyed) return
    if (modalStack.length < historyDepth) {
      historyTarget = modalStack.length
      history.go(historyTarget - historyDepth)
      return
    }
    const entry = depth => ({ devxModal: modalStack[depth - 1], devxDepth: historyBase + depth })
    try {
      while (historyDepth < modalStack.length) {
        history.pushState(entry(historyDepth + 1), '', window.location.href)
        historyDepth++
      }
      // Removing a lower layer leaves the entries short by one, not in order.
      if (historyDepth && history.state?.devxModal !== modalStack[historyDepth - 1]) history.replaceState(entry(historyDepth), '', window.location.href)
    } catch { /* the browser limits how often history may change */ }
  }

  function pushModalHistory(type) {
    modalStack = [...modalStack, type]
    syncHistory()
  }

  function popModalHistory(type) {
    if (!modalStack.includes(type)) return
    modalStack = modalStack.filter(layer => layer !== type)
    syncHistory()
  }

  // The panel lies under every other layer, whenever it opens.
  function setPanelLayer(open) {
    if (open === modalStack.includes('artifact-panel')) return
    modalStack = open ? ['artifact-panel', ...modalStack] : modalStack.filter(layer => layer !== 'artifact-panel')
    syncHistory()
  }

  function openArtifactFullScreen() {
    if (!artifactFullScreen) pushModalHistory('artifact-fullscreen')
    artifactFullScreen = true
  }

  function handleChatViewerOpened() {
    chatViewerOpen = true
    handleArtifactViewerOpened()
  }

  // All three gallery entry points share this history entry. Let an unfinished
  // review consume Back before closing the viewer beneath it.
  const viewerBack = setContext('artifactViewerBack', { handle: null })

  function handleArtifactViewerOpened() {
    artifactViewerOpen = true
    pushModalHistory('artifact-viewer')
  }

  function handleArtifactViewerClosed() {
    if (!artifactViewerOpen) return
    artifactViewerOpen = false
    chatViewerOpen = false
    popModalHistory('artifact-viewer')
  }

  function closeArtifactFullScreen(goBack = true) {
    artifactFullScreen = false
    if (goBack) popModalHistory('artifact-fullscreen')
  }

  function closePaneViewer(goBack = true) {
    paneViewerOpen = false
    paneViewerURL = ''
    if (goBack) popModalHistory('pane-viewer')
  }

  function openPaneViewerFromMenu() {
    actionsMenuOpen = false
    openPaneViewer()
  }

  // Viewing session status acknowledges the attention flag, mirroring how
  // opening the session from the list clears it in App.svelte.
  function acknowledgeAttention() {
    if (session.attention_flag) markSessionSeen(session.name).catch(() => {})
  }

  function openPasteArtifactFromMenu() {
    actionsMenuOpen = false
    openPasteArtifact()
  }

  function openArtifactSearchFromMenu() {
    actionsMenuOpen = false
    openArtifactSearch('insert')
  }

  function toggleArtifactsFromMenu() {
    actionsMenuOpen = false
    toggleArtifacts()
  }

  function showUsageFromMenu() {
    actionsMenuOpen = false
    window.dispatchEvent(new CustomEvent('devx:showUsage'))
  }

  function openImagePickerFromMenu() {
    actionsMenuOpen = false
    fileInputEl?.click()
  }

  function handleDesktopCommand(e) {
    switch (e.detail || e.type.replace('devx:terminal:', '')) {
      case 'composer': toggleComposer(); break
      case 'artifacts': toggleArtifacts(); break
      case 'split': cycleSplitMode(); break
      case 'view-output': openPaneViewer(); break
      case 'insert-artifact': openArtifactSearch('insert'); break
      case 'new-artifact': openPasteArtifact(); break
      case 'focus': focusTerminalSoon(); break
    }
  }

  async function openPaneViewer() {
    const params = new URLSearchParams({ name: session.name })
    try {
      const pane = await getActivePane(session.name)
      if (pane != null && !Number.isNaN(Number(pane))) params.set('pane', String(pane))
    } catch {
      // Fall back to tmux's current active pane if the lookup fails.
    }
    paneViewerURL = `/api/pane-content/view?${params.toString()}`
    paneViewerOpen = true
    pushModalHistory('pane-viewer')
  }

  function handlePopState() {
    const depth = history.state?.devxDepth || 0
    historyBase = Math.min(historyBase, depth)
    historyDepth = depth - historyBase
    // Our own step has closed its layers already. Landing below its target means
    // the owner pressed Back as well.
    let closing = historyTarget === null ? modalStack.length - historyDepth : historyTarget - historyDepth
    if (historyTarget === null) actionsMenuOpen = false
    historyTarget = null
    for (; closing > 0 && modalStack.length; closing--) {
      const type = modalStack[modalStack.length - 1]
      // Keep this layer and its parents; syncHistory restores their entries.
      if (type === 'artifact-viewer' && viewerBack.handle?.()) break
      modalStack = modalStack.slice(0, -1)
      closeLayer(type)
    }
    syncHistory()
  }

  // Closes what Back has just taken off modalStack.
  function closeLayer(type) {
    if (type === 'artifact-panel') closeArtifacts()
    else if (type === 'pane-viewer') closePaneViewer(false)
    else if (type === 'artifact-fullscreen') closeArtifactFullScreen(false)
    else if (type === 'artifact-search') closeArtifactSearch(false)
    else if (type === 'artifact-viewer') {
      artifactViewerOpen = false
      chatViewerOpen = false
      artifactPaneComponent?.closeViewer?.()
      chatComponent?.closeViewer?.()
    }
  }

  // When the iframe finishes loading, wait for xterm.js to fully initialise
  // (indicated by the helper textarea appearing), then:
  //   1. Call term.fit() → FitAddon re-measures the element and sends the
  //      correct cols/rows to the PTY via WebSocket (ioctl TIOCSWINSZ →
  //      SIGWINCH → shell redraws).
  //   2. Call refreshTerminal which does refresh-client (forces display
  //      redraw) and resize-window to the current client's dimensions,
  //      working around the tmux grouped-session size-constraint bug.
  // Per-frame input listeners must be attached even when a pooled iframe loads
  // in the background, because warm promotion does not fire another load event.
  function attachFrameInputListeners(frameEl) {
    attachListeners(frameEl?.contentDocument, {
      onKeydown: iframeHotkey,
      onDragEnter: (e) => {
        const hasFiles = Array.from(e.dataTransfer?.items || []).some(i => i.kind === 'file')
        if (hasFiles) { dragCounter++; isDragOver = true }
      },
      onDragLeave: () => {
        dragCounter--
        if (dragCounter <= 0) { dragCounter = 0; isDragOver = false }
      },
      onDragOver: (e) => e.preventDefault(),
      onDrop: (e) => {
        e.preventDefault()
        dragCounter = 0; isDragOver = false
        const files = Array.from(e.dataTransfer?.files || [])
        if (files.length) processImageFiles(files)
      },
    })
  }

  async function handleIframeLoad(frame) {
    const name = frame.name
    const attempt = frame.attempt
    const loadedFrame = frameEls[name]
    const isCurrent = () => !!loadedFrame && !chatActive && !piDiscoveryPending
      && session.name === name && frameEls[name] === loadedFrame
      && pool.find(p => p.name === name)?.attempt === attempt
    if (!isCurrent()) return
    // The server refused because the worktree folder is gone (it went away
    // after the first check): show the repair panel instead of its JSON.
    try {
      if (loadedFrame.contentDocument?.body?.textContent?.includes('"worktree_missing"')) {
        checkWorktree(name)
        return
      }
    } catch { /* cross-origin frame: a real terminal */ }
    markIframeLoad(name)
    // Inject Nerd Font into the iframe immediately so the font is available
    // before xterm.js initialises and measures character cell size.
    // The font file is already cached by the parent page's preload hint.
    try {
      const link = loadedFrame.contentDocument.createElement('link')
      link.rel = 'stylesheet'
      link.href = '/nerd-font.css?v=2'
      loadedFrame.contentDocument.head.appendChild(link)

      const touchStyle = loadedFrame.contentDocument.createElement('style')
      touchStyle.textContent = `
        html, body {
          height: 100%;
          margin: 0;
          overflow: hidden;
          overscroll-behavior: none;
        }
        .xterm, .xterm-viewport {
          touch-action: pan-y !important;
        }
        .xterm-viewport {
          -webkit-overflow-scrolling: touch !important;
          overscroll-behavior-y: contain;
        }
      `
      loadedFrame.contentDocument.head.appendChild(touchStyle)
      // Wait for the font to be ready before xterm starts measuring.
      await loadedFrame.contentWindow.document.fonts.load('12px HackNerdFontMono')
    } catch { /* ignore cross-origin / not-yet-loaded */ }

    // Validate the frame's websocket concurrently with DOM readiness. Desktop
    // terminal frames are cross-origin, so they must not wait for inaccessible
    // xterm DOM before recording a successful open.
    const activityPromise = (async () => {
      const activityDeadline = Date.now() + XTERM_POLL_DEADLINE_MS
      let retryDelay = ACTIVITY_POLL_INTERVAL_MS
      while (Date.now() < activityDeadline) {
        const activeFrame = pool.find(p => p.name === name)
        if (!isCurrent()) return false
        try {
          const recorded = await recordSessionActivity(name, attempt, () => {
            const current = pool.find(p => p.name === name)
            return isCurrent()
          })
          if (recorded) return true
          return false
        } catch (error) {
          if (error?.stage === 'activity') {
            console.warn('[devx] terminal opened but activity was not persisted', error)
            return true
          }
          // The websocket/receipt may still be establishing.
        }
        await new Promise(r => setTimeout(r, retryDelay))
        retryDelay = Math.min(retryDelay * 2, 1000)
      }
      return false
    })()

    const desktopFrame = typeof window !== 'undefined' && !!window.__DEVX_DESKTOP?.terminalBase
    // Poll until xterm's helper textarea appears (signals full init).
    const deadline = Date.now() + XTERM_POLL_DEADLINE_MS
    let xtermReady = false
    while (Date.now() < deadline) {
      if (!isCurrent()) return
      try {
        if (loadedFrame?.contentDocument?.querySelector('.xterm-helper-textarea')) { xtermReady = true; break }
      } catch { /* cross-origin / not-yet-loaded */ }
      await new Promise(r => setTimeout(r, XTERM_POLL_INTERVAL_MS))
    }
    let fitTriggered = false
    if (xtermReady && !desktopFrame) {
      triggerFitAddon()
      fitTriggered = true
    }
    const terminalConnected = await activityPromise
    const currentFrame = pool.find(p => p.name === name)
    if (!isCurrent()) return
    // Cross-origin desktop frames cannot expose xterm's helper textarea, so the
    // server-validated websocket attempt is the authoritative readiness proof.
    frameHealthy[name] = terminalConnected && (desktopFrame || xtermReady)
    if (!frameHealthy[name]) return
    // Re-trigger FitAddon so it sends the current browser viewport dimensions
    // to the PTY. Small wait after so ioctl has time to propagate before the
    // subsequent refresh-client call.
    markTerminalReady(name)
    if (!fitTriggered) triggerFitAddon()
    await new Promise(r => setTimeout(r, FITADDON_SETTLE_MS))
    if (!isCurrent()) return
    try { await refreshTerminal(name) } catch { /* ignore */ }
    if (!isCurrent()) return
    focusTerminalSoon()
    // Restore window tabs after the terminal is interactive; don't block the first
    // usable paint/focus on tmux bookkeeping.
    setTimeout(restoreStoredWindow, 0)
    // Register input listeners after focus so xterm is initialised. Idempotent
    // and shared with the warm pool-promotion path.
    attachFrameInputListeners(iframeEl)
    // Watch for iframe size changes (mobile browser chrome, keyboard, orientation)
    resizeObserver?.disconnect()
    resizeObserver = new ResizeObserver(scheduleRefresh)
    resizeObserver.observe(iframeEl)
  }

  // Rethrow so the desktop keyboard-proxy queue can report an undelivered key
  // (keyboardProxyQueue.enqueue catches and toasts). The soft keybar calls this
  // directly and has no handler, so swallow there to preserve current behaviour.
  async function sendKey(key, sessionName = session.name) {
    await apiSendKeys(sessionName, key)
  }

  function sendKeyIgnoringErrors(key, sessionName = session.name) {
    return sendKey(key, sessionName).catch(() => {})
  }

  // Stable sessionStorage key for the active window preference of a session.
  const windowStorageKey = (name) => 'devx_activeWindow_' + name

  // Persist the active window whenever the windows list changes — covers the
  // case where the terminal is already on the right window without the user
  // ever clicking a tab (e.g. tmux state was already set). This ensures
  // restoreStoredWindow always has a value to work with.
  $: {
    const activeWin = windows.find(w => w.active)
    if (activeWin && session?.name) {
      sessionStorage.setItem(windowStorageKey(session.name), String(activeWin.index))
    }
  }

  async function switchWindow(index) {
    // Must focus synchronously while still in the click user-gesture context.
    // After an await, browsers may ignore .focus() calls.
    focusTerminal()
    const name = session.name
    sessionStorage.setItem(windowStorageKey(name), String(index))
    // Optimistic update: highlight the clicked tab immediately so the user
    // gets instant feedback without waiting for the next poll cycle.
    windows = windows.map(w => ({ ...w, active: w.index === index }))
    piDiscoveryController?.abort()
    piDiscoveryGeneration++
    piChat = null
    initialChatArtifacts = null
    piWindow = null
    piDiscoveryPending = true
    presentation = 'terminal'
    try { await apiSwitchWindow(name, index) } catch { /* ignore */ }
    if (session.name === name) await loadWindows()
  }

  // Restore the last-selected window for this session. Called after the iframe
  // loads so that switching sessions and back doesn't reset the active pane.
  async function restoreStoredWindow() {
    // Capture session name before any await so a mid-flight session change
    // doesn't cause us to operate on the wrong session.
    const name = session.name
    const stored = sessionStorage.getItem(windowStorageKey(name))
    if (stored === null) return
    const storedIndex = parseInt(stored, 10)
    if (isNaN(storedIndex)) return
    try {
      const wins = await listWindows(name)
      // Bail if the session changed while we were awaiting.
      if (session.name !== name) return
      const target = wins.find(w => w.index === storedIndex)
      if (target && !target.active) {
        await apiSwitchWindow(name, storedIndex)
        if (session.name !== name) return
        // Update local state optimistically — no second round-trip needed.
        windows = wins.map(w => ({ ...w, active: w.index === storedIndex }))
      } else if (wins.length > 0) {
        windows = wins
      }
    } catch { /* ignore */ }
  }

  let lastWindowPollAt = 0
  let initialLoadInFlight = false
  let pendingPollAfterInitial = false
  async function loadWindows({ poll = false, initial = false } = {}) {
    if (poll && initialLoadInFlight) {
      pendingPollAfterInitial = true
      return
    }
    if (initial) {
      initialLoadInFlight = true
      pendingPollAfterInitial = false
    } else {
      initialLoadInFlight = false
      pendingPollAfterInitial = false
    }
    lastWindowPollAt = Date.now()
    if (initial) ensureChatView()
    const name = session.name
    const generation = ++piDiscoveryGeneration
    piDiscoveryController?.abort()
    const controller = new AbortController()
    piDiscoveryController = controller
    const timer = setTimeout(() => controller.abort(), 1800)
    try {
      if (initial && getServerProtocol() >= 1 && !isDesktop()) {
        let preferredWindow = null
        if (restoreWindowOnDiscovery) {
          restoreWindowOnDiscovery = false
          const stored = sessionStorage.getItem(windowStorageKey(name))
          if (stored !== null && !Number.isNaN(Number(stored))) preferredWindow = Number(stored)
        }
        const opened = await openSession(name, {
          preferredWindow,
          maxMessages: 40,
          ackAttention: !!session.attention_flag,
          includeArtifacts: true,
          includeCapabilities: true,
          signal: controller.signal,
        })
        if (name !== session.name || generation !== piDiscoveryGeneration) return
        if (opened) {
          if (opened.attention_acknowledged) onAttentionAcknowledged()
          if (opened.repair) {
            repair = opened.repair
            repairChecked = name
            windows = []
            piChat = null
            initialChatArtifacts = null
            piWindow = null
            presentation = 'terminal'
            return
          }
          repair = null
          repairChecked = name
          const wins = opened.windows || []
          windows = wins
          initialChatArtifacts = Array.isArray(opened.artifacts) ? opened.artifacts : null
          const active = wins.find(w => w.active)
          if (opened.pi_chat?.available && opened.pi_chat.binding && opened.pi_chat.snapshot && active) {
            piWindow = active.index
            piChat = { ...opened.pi_chat, ...(opened.capabilities ? { capabilities: opened.capabilities } : {}) }
            let preferred
            try { preferred = localStorage.getItem(piViewKey(name, opened.pi_chat.binding.pane_id)) } catch {}
            presentation = preferred === 'terminal' ? 'terminal' : 'chat'
          } else {
            piChat = null
            piWindow = null
            presentation = 'terminal'
          }
          return
        }
        // Fallback if openSession returned null on an older server.
        if (repairChecked !== name && session?.stale?.worktree_exists !== true) checkWorktree(name)
      }
      let wins = await listWindows(name, { signal: controller.signal })
      if (name !== session.name || generation !== piDiscoveryGeneration) return
      if (restoreWindowOnDiscovery) {
        restoreWindowOnDiscovery = false
        const stored = sessionStorage.getItem(windowStorageKey(name))
        const target = stored === null ? null : wins.find(w => w.index === Number(stored))
        if (target && !target.active) {
          await apiSwitchWindow(name, target.index)
          if (name !== session.name || generation !== piDiscoveryGeneration) return
          wins = wins.map(w => ({ ...w, active: w.index === target.index }))
        }
      }
      const active = wins.find(w => w.active)
      // Keep the current chat mounted behind the modal. The next poll after
      // closing it can follow an external tmux switch without losing marks.
      if (poll && artifactViewerOpen && piChat) return
      // An externally selected window must not show the old pane's composer
      // while discovering the new pane, even if discovery fails or is delayed.
      if (piChat && active?.index !== piWindow) {
        piChat = null
        initialChatArtifacts = null
        piWindow = null
        presentation = 'terminal'
        piDiscoveryPending = true
      }
      windows = wins
      if (!active) {
        piChat = null
        initialChatArtifacts = null
        piWindow = null
        presentation = 'terminal'
        return
      }
      // During background window polls, an already-mounted ChatView streams
      // updates via SSE; never re-fetch the full snapshot every 3 seconds.
      if (poll && piChat && active.index === piWindow) {
        return
      }
      let capability
      if (poll && !piChat && getServerProtocol() >= 1 && !isDesktop()) {
        const probe = await getPiChat(name, active.index, { signal: controller.signal, probe: true })
        if (name !== session.name || generation !== piDiscoveryGeneration) return
        if (!probe?.available) return
        capability = await getPiChat(name, active.index, { signal: controller.signal })
      } else {
        capability = await getPiChat(name, active.index, { signal: controller.signal })
      }
      if (name !== session.name || generation !== piDiscoveryGeneration) return
      if (capability.available && capability.binding && capability.snapshot) {
        const changed = piWindow !== active.index || piChat?.binding?.instance !== capability.binding.instance
        piWindow = active.index
        if (changed) {
          piChat = capability
          let preferred
          try { preferred = localStorage.getItem(piViewKey(name, capability.binding.pane_id)) } catch {}
          presentation = preferred === 'terminal' ? 'terminal' : 'chat'
        }
      } else if (!piChat || piWindow !== active.index) {
        piChat = null
        initialChatArtifacts = null
        piWindow = null
        presentation = 'terminal'
      }
      // Keep an existing Chat mounted through a transient unavailable result.
      // Its controller retains output and reconnects; commands remain fenced.
    } catch { /* ordinary TUIs do not need Pi capability to open */ }
    finally {
      clearTimeout(timer)
      if (name === session.name && generation === piDiscoveryGeneration) {
        piDiscoveryPending = false
        if (initial) {
          initialLoadInFlight = false
          if (pendingPollAfterInitial) {
            pendingPollAfterInitial = false
            loadWindows({ poll: true })
          }
        }
      }
    }
  }

  // Debounced resize handler: fires when the iframe changes size (mobile
  // browser chrome, soft keyboard, orientation, window resize).
  // Calls term.fit() so FitAddon re-measures and sends the correct dims to
  // the PTY, then follows up with refreshTerminal (refresh-client +
  // resize-window) for a full tmux sync.
  let resizeTimer
  let resizeObserver
  function scheduleRefresh() {
    if (chatActive || piDiscoveryPending) return
    clearTimeout(resizeTimer)
    const name = session.name
    resizeTimer = setTimeout(async () => {
      if (chatActive || piDiscoveryPending || session.name !== name) return
      triggerFitAddon()
      await new Promise(r => setTimeout(r, FITADDON_SETTLE_MS))
      if (chatActive || piDiscoveryPending || session.name !== name) return
      try { await refreshTerminal(name) } catch { /* ignore */ }
    }, 300)
  }

  // Core image upload and path injection logic. Accepts one or more files,
  // uploads them in parallel, and inserts all paths space-separated via
  // insertPathText (composer when in use, otherwise the active tmux pane).
  async function processImageFiles(files) {
    if (chatActive) {
      const name=session.name
      if(!chatComponent){await ensureChatView();await tick()}
      if(chatActive&&session.name===name&&chatComponent)await chatComponent.addFiles(files)
      else if(chatActive&&session.name===name&&chatLoadError){setToastUpload(null);toastError='Chat view failed to load'}
      return
    }
    if (!files.length || uploading) return

    const valid = files.filter(isImageFile)
    if (valid.length === 0) {
      setToastUpload(null)
      toastError = `Unsupported type: ${files[0].type || files[0].name || 'unknown'}`
      return
    }

    uploading = true
    const objectURLs = valid.map(f => URL.createObjectURL(f))

    try {
      const results = await Promise.all(valid.map(uploadOneImage))
      const paths = results.map(r => r.path)
      const joined = paths.join(' ') + ' '
      // Route the path(s) to whichever input is in use (composer vs tmux pane).
      await insertPathText(joined)
      toastError = null
      setToastUpload({
        path: paths.length === 1 ? paths[0] : `${paths.length} images uploaded`,
        objectURL: objectURLs[0],
      })
      // Revoke extra objectURLs not used by the toast preview.
      objectURLs.slice(1).forEach(u => URL.revokeObjectURL(u))
    } catch (e) {
      objectURLs.forEach(u => URL.revokeObjectURL(u))
      setToastUpload(null)
      toastError = e.message || 'Upload failed'
    } finally {
      uploading = false
    }
  }

  // Replace (or clear) the upload toast, revoking the previous preview object
  // URL first so a superseded preview doesn't leak. dismissToast/onDestroy
  // revoke directly when tearing down; every other mutation goes through here.
  function setToastUpload(next) {
    if (toastUpload?.objectURL && toastUpload.objectURL !== next?.objectURL) {
      URL.revokeObjectURL(toastUpload.objectURL)
    }
    toastUpload = next
  }

  // Upload a single image. In the desktop shell, route through the native host
  // binding (uploadOneImageDesktop) because WKWebView strips the body of POST
  // requests issued from the WebView, so a multipart fetch through the Wails
  // proxy arrives empty. In a browser, use the normal fetch upload.
  async function uploadOneImage(file) {
    if (isDesktop()) return uploadOneImageDesktop(file)
    return uploadImage(file, session.name)
  }

  async function uploadOneImageDesktop(file) {
    const data = await fileToBase64(file)
    const res = await desktopUploadImage({ name: file.name, session: session.name, data })
    if (!res) return uploadImage(file, session.name) // no host binding; fall back
    return res
  }

  function fileToBase64(file) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.onerror = () => reject(reader.error || new Error('read failed'))
      reader.onload = () => {
        // reader.result is a data URL: strip the "data:<mime>;base64," prefix.
        const comma = String(reader.result).indexOf(',')
        resolve(String(reader.result).slice(comma + 1))
      }
      reader.readAsDataURL(file)
    })
  }

  // Single-file convenience wrapper (paste handlers).
  function processImageFile(file) {
    if (file) processImageFiles([file])
  }

  function dismissToast() {
    if (toastUpload?.objectURL) URL.revokeObjectURL(toastUpload.objectURL)
    toastUpload = null
    toastError = null
  }

  async function closeArtifacts({ focus = true } = {}) {
    const wasFullScreen = artifactFullScreen
    const covered = phone && artifactsIsVisible
    focusedArtifactDismissed = true
    artifactPaneOpen = false
    artifactFullScreen = false
    selectedArtifactID = null
    if (wasFullScreen) popModalHistory('artifact-fullscreen')
    if (covered) {
      // Focusing the terminal would bring up the on-screen keyboard.
      clearArtifactFocus(session.name).catch(() => {})
      await tick()
      if (focus) mobileHeader?.focusArtifactsButton()
      return
    }
    try { await clearArtifactFocus(session.name) } catch { /* ignore */ }
    await tick()
    focusTerminal()
  }

  function openViewerPane() {
    focusedArtifactDismissed = false
    artifactPaneOpen = true
    if (splitMode === 'terminal') splitMode = 'vertical'
  }

  function openPasteArtifact() {
    openViewerPane()
    pasteArtifactNonce++
  }

  function toggleArtifacts() {
    if (artifactPaneOpen && splitMode !== 'terminal') {
      closeArtifacts()
      return
    }
    openViewerPane()
  }

  function cycleSplitMode() {
    focusedArtifactDismissed = false
    artifactPaneOpen = true
    const modes = ['vertical', 'horizontal', 'artifacts', 'terminal']
    const idx = modes.indexOf(splitMode)
    splitMode = modes[(idx + 1) % modes.length]
  }

  async function openArtifactSearch(mode = 'insert') {
    if (!artifactSearchOpen) pushModalHistory('artifact-search')
    artifactOverlayMode = mode
    try { artifactSearchItems = await listArtifacts(session.name) } catch { artifactSearchItems = [] }
    artifactQuery = ''
    artifactSearchIndex = 0
    artifactSearchOpen = true
  }

  function openArtifactInPane(artifact) {
    if (!artifact) return
    focusedArtifactDismissed = false
    selectedArtifactID = artifact.id
    artifactPaneOpen = true
    if (splitMode === 'terminal') splitMode = 'vertical'
    // Focusing the terminal under the panel would bring up the keyboard.
    closeArtifactSearch(true, { focus: !phone })
  }

  $: if (artifactSearchIndex >= filteredArtifactSearchItems.length) artifactSearchIndex = Math.max(0, filteredArtifactSearchItems.length - 1)

  function moveArtifactSearch(delta) {
    artifactSearchIndex = Math.max(0, Math.min(filteredArtifactSearchItems.length - 1, artifactSearchIndex + delta))
  }

  async function chooseArtifactFromOverlay(artifact) {
    if (!artifact) return
    if (artifactOverlayMode === 'open') {
      openArtifactInPane(artifact)
      return
    }
    await insertArtifactPath(artifact.path)
  }

  // Insert path text into whichever input is in use: the desktop composer
  // overlay when open, else the docked mobile composer when visible, else the
  // active tmux pane (no Enter — user confirms; sendLiteral preserves spaces).
  // composerComponent can briefly lag composerOpen during mount, so wait a
  // tick for the bind before deciding where the text goes.
  // Returns true when the text went to the tmux pane, so callers can decide
  // whether to focus the terminal (composers focus themselves in insertText).
  async function insertPathText(text) {
    if (chatActive) {
      const name=session.name
      if(!chatComponent){await ensureChatView();await tick()}
      if(chatActive&&session.name===name)chatComponent?.insertText(text)
      return false
    }
    if (composerOpen && !composerComponent) {
      await ensurePromptComposer()
      await tick()
    }
    if (composerOpen) {
      composerComponent?.insertText(text)
      return false
    }
    if (typeof window !== 'undefined' && window.innerWidth < 1024 && !dockedComposerComponent && !chatActive && !piDiscoveryPending && terminalIsVisible) {
      await ensurePromptComposer()
      await tick()
    }
    if (dockedComposerComponent?.isVisible()) {
      dockedComposerComponent.insertText(text)
      return false
    }
    await sendLiteral(session.name, text)
    return true
  }

  // Phone: picking a view in the title row brings it out from under the panel.
  function chooseViewFromHeader(value) {
    if (phone && artifactsIsVisible) closeArtifacts()
    choosePresentation(value)
  }

  async function insertArtifactPath(path) {
    closeArtifactSearch(true, { focus: false })
    if (phone && artifactsIsVisible) {
      // Show the message box the path goes into.
      await closeArtifacts({ focus: false })
    }
    const sentToPane = await insertPathText(path + ' ')
    if (sentToPane) focusTerminal()
  }

  function closeArtifactSearch(goBack = true, { focus = true } = {}) {
    const wasOpen = artifactSearchOpen
    artifactSearchOpen = false
    if (focus) focusTerminal()
    if (goBack && wasOpen) popModalHistory('artifact-search')
  }

  async function handleComposerSent(event) {
    scheduleRefresh()
    // Send and go to next: the prompt is on its way, so move on. Nothing here
    // runs for this session afterwards; the composer overlay closes with it.
    if (event.detail?.next) {
      // Only the session that sent moves on; a send that finishes after the
      // owner went elsewhere leaves them there.
      if (event.detail.target !== session.name) return
      composerOpen = false
      if (onSendNext(event.detail.target)) return
    }
    // Sending from the desktop overlay dismisses it; paste-only keeps it open
    // so the user can continue composing while reviewing the staged text.
    if (composerOpen && event.detail?.submit) {
      composerOpen = false
    }
    if (!composerOpen) {
      await tick()
      focusTerminal()
    }
  }

  function handleComposerImagePaste(event) {
    processImageFiles(event.detail?.files || [])
  }

  // Exported so App.svelte can route parent-window paste events here.
  export function handleImagePaste(file) {
    processImageFile(file)
  }

  // Exported so the desktop shell bridge can route native file drops here.
  export function handleImageFiles(files) {
    processImageFiles(files)
  }

  // Exported so the desktop file-drop bridge can surface host-side rejections
  // (oversize/unreadable/unsupported) through the same toast the web flow uses.
  export function showUploadError(message) {
    setToastUpload(null)
    toastError = message
  }

  // Single owner of desktop clipboard-image paste. Both the iframe paste handler
  // (xterm focused) and App.svelte's window paste handler (parent focused) call
  // this; the guard collapses any double-dispatch for one Cmd/Ctrl+V into a
  // single native ClipboardImage IPC + upload. Exported for App.svelte.
  let desktopClipboardPasteInFlight = false
  export async function handleDesktopClipboardPaste() {
    if (desktopClipboardPasteInFlight) return
    desktopClipboardPasteInFlight = true
    try {
      const data = await clipboardImage()
      if (!data) return
      processImageFile(fileFromBase64({ name: 'clipboard.png', type: 'image/png', data }))
    } catch { /* no clipboard image available */ } finally {
      desktopClipboardPasteInFlight = false
    }
  }

  async function handleFileInput(e) {
    const files = Array.from(e.target.files || [])
    // Reset so the same file(s) can be selected again
    e.target.value = ''
    if (!files.length) return
    // Phone: show the message box the image goes into.
    if (phone && artifactsIsVisible) await closeArtifacts({ focus: false })
    processImageFiles(files)
  }

  // Drag-and-drop handlers on the outer div (not the iframe).
  function handleDragEnter(e) {
    const hasFiles = Array.from(e.dataTransfer?.items || []).some(i => i.kind === 'file')
    if (!hasFiles) return
    dragCounter++
    isDragOver = true
  }

  function handleDragLeave() {
    dragCounter--
    if (dragCounter <= 0) {
      dragCounter = 0
      isDragOver = false
    }
  }

  function handleDragOver(e) {
    e.preventDefault()
  }

  function handleDrop(e) {
    e.preventDefault()
    dragCounter = 0
    isDragOver = false
    const files = Array.from(e.dataTransfer?.files || [])
    if (files.length) processImageFiles(files)
  }

  function handleDocumentClick(e) {
    if (actionsMenuOpen && !e.target?.closest?.('[data-actions-menu]')) actionsMenuOpen = false
    if (moreMenuOpen && !e.target?.closest?.('[data-more-menu]')) moreMenuOpen = false
  }

  // A prompt DevX could not deliver to this session waits for a composer the
  // owner can see. On desktop the terminal composer is an overlay that is
  // normally closed, so open it; a phone shows the docked one already, and
  // Pi chat takes it into its own box.
  function openComposerForUndelivered() {
    if (chatActive || piDiscoveryPending || composerOpen) return
    if (!undeliveredPrompts.get(session.name)) return
    if (!window.matchMedia?.('(min-width: 1024px)').matches) return
    composerOpen = true
  }
  const handleUndeliveredPrompt = event => { if (event.detail?.name === session.name) openComposerForUndelivered() }
  // Also when a session opens, or its chat discovery settles on the terminal.
  // The open runs on a timer, outside this reactive pass: a state change made
  // from inside it does not render the overlay.
  let undeliveredCheckKey = ''
  $: {
    const key = session?.name && !piDiscoveryPending && !chatActive ? session.name : ''
    if (key && key !== undeliveredCheckKey) setTimeout(openComposerForUndelivered, 0)
    undeliveredCheckKey = key
  }

  let sessionOpenedAt = Date.now()
  let lastOpenedSessionName = ''
  $: if (session?.name && session.name !== lastOpenedSessionName) {
    lastOpenedSessionName = session.name
    sessionOpenedAt = Date.now()
  }

  onMount(() => {
    window.addEventListener(UNDELIVERED_PROMPT_EVENT, handleUndeliveredPrompt)
    // Defer non-critical chrome/artifact settings so switching sessions prioritizes
    // the terminal iframe connection first.
    loadWindows({ initial: true })
    if (!artifactTriggerKey) {
      setTimeout(() => getSettings().then(settings => {
        localArtifactTriggerKey = settings.artifact_trigger_key || 'Ctrl+Space'
      }).catch(() => {}), 500)
    }
    windowPollTimer = setInterval(() => {
      if (document.hidden) return
      // While a newly opened session is waiting for its agent chat bridge to
      // register, poll quickly (500ms) instead of waiting 15s for SSE fallback.
      const discoveringChat = !piChat && (Date.now() - sessionOpenedAt) < 12_000
      const minGap = discoveringChat ? 500 : (eventsConnected ? 15_000 : 3_000)
      if (Date.now() - lastWindowPollAt < minGap) return
      loadWindows({ poll: true })
    }, 500)
    // visualViewport fires on mobile when the address bar hides/shows or the
    // soft keyboard appears — more reliable than ResizeObserver alone.
    window.visualViewport?.addEventListener('resize', scheduleRefresh)
    window.addEventListener('focus', handleWindowFocus)
    document.addEventListener('visibilitychange', handleVisibilityChange)
    wideQuery?.addEventListener('change', handleWideChange)
    window.addEventListener('popstate', handlePopState)
    document.addEventListener('click', handleDocumentClick)
    window.addEventListener('keydown', windowHotkey)
    window.addEventListener('devx:terminal:composer', handleDesktopCommand)
    window.addEventListener('devx:terminal:artifacts', handleDesktopCommand)
    window.addEventListener('devx:terminal:split', handleDesktopCommand)
    window.addEventListener('devx:terminal:view-output', handleDesktopCommand)
    window.addEventListener('devx:terminal:insert-artifact', handleDesktopCommand)
    window.addEventListener('devx:terminal:new-artifact', handleDesktopCommand)
    window.addEventListener('devx:terminal:focus', handleDesktopCommand)
    window.addEventListener('message', handleTerminalMessage)
  })
  onDestroy(() => {
    destroyed = true
    // Leaving with layers open: do not leave Back presses that do nothing.
    // A step already under way counts.
    const left = historyTarget ?? historyDepth
    if (left) history.go(-left)
    window.removeEventListener(UNDELIVERED_PROMPT_EVENT, handleUndeliveredPrompt)
    clearInterval(windowPollTimer)
    piDiscoveryController?.abort()
    piDiscoveryGeneration++
    clearTimeout(resizeTimer)
    clearTimeout(focusedArtifactTimer)
    clearTimeout(keyboardProxyFlushTimer)
    resizeObserver?.disconnect()
    window.visualViewport?.removeEventListener('resize', scheduleRefresh)
    window.removeEventListener('focus', handleWindowFocus)
    document.removeEventListener('visibilitychange', handleVisibilityChange)
    wideQuery?.removeEventListener('change', handleWideChange)
    window.removeEventListener('popstate', handlePopState)
    document.removeEventListener('click', handleDocumentClick)
    window.removeEventListener('keydown', windowHotkey)
    window.removeEventListener('devx:terminal:composer', handleDesktopCommand)
    window.removeEventListener('devx:terminal:artifacts', handleDesktopCommand)
    window.removeEventListener('devx:terminal:split', handleDesktopCommand)
    window.removeEventListener('devx:terminal:view-output', handleDesktopCommand)
    window.removeEventListener('devx:terminal:insert-artifact', handleDesktopCommand)
    window.removeEventListener('devx:terminal:new-artifact', handleDesktopCommand)
    window.removeEventListener('devx:terminal:focus', handleDesktopCommand)
    window.removeEventListener('message', handleTerminalMessage)
    if (toastUpload?.objectURL) URL.revokeObjectURL(toastUpload.objectURL)
  })
</script>

<!-- Fill parent container (flex-1 set by App.svelte) -->
<!--
  --wails-drop-target:drop marks this subtree as a valid native drop target in
  the desktop shell. Wails' OnFileDrop callback rejects the drop unless
  document.elementFromPoint(dropX, dropY) carries this CSS property, and on
  macOS the drop lands on the terminal <iframe>, so the property is set here and
  on the iframe below. It is inert in the browser PWA (no Wails runtime).
-->
<div
  class="flex flex-col flex-1 min-h-0 bg-black relative"
  style="--wails-drop-target: drop;"
  role="region"
  aria-label="terminal with image drop target"
  on:dragenter={handleDragEnter}
  on:dragleave={handleDragLeave}
  on:dragover={handleDragOver}
  on:drop={handleDrop}
>

  <textarea
    bind:this={keyboardProxyEl}
    bind:value={keyboardProxyValue}
    aria-hidden="true"
    tabindex="-1"
    autocomplete="off"
    autocapitalize="off"
    spellcheck="false"
    class="fixed w-px h-px opacity-0 pointer-events-none -left-10 top-0"
    on:keydown={handleKeyboardProxyKeydown}
    on:input={handleKeyboardProxyInput}
    on:compositionstart={handleKeyboardProxyCompositionStart}
    on:compositionend={handleKeyboardProxyCompositionEnd}
    on:paste={handleKeyboardProxyPaste}
  ></textarea>

  <!-- Drag-and-drop overlay -->
  {#if isDragOver}
    <div class="absolute inset-0 z-40 bg-cyan-950/60 border-2 border-cyan-500 border-dashed
                flex flex-col items-center justify-center pointer-events-none">
      <div class="text-cyan-400 font-mono text-lg">drop image</div>
      <div class="text-cyan-600 font-mono text-[11px]">png · jpg · gif · webp</div>
    </div>
  {/if}

  <MobileSessionHeader
    bind:this={mobileHeader}
    {workerID}
    {session}
    {onBack}
    {onRenamed}
    view={piChat ? (chatActive ? 'chat' : 'terminal') : null}
    onView={chooseViewFromHeader}
    artifactsOpen={artifactsIsVisible}
    unseenArtifacts={session.unseen_artifact_count || 0}
    onToggleArtifacts={toggleArtifacts}
  >
    <MobileActionsMenu
      slot="actions"
      open={actionsMenuOpen}
      pinned={!!session.pinned}
      {pinPending}
      onTogglePin={() => { actionsMenuOpen = false; onTogglePin() }}
      onRename={() => { actionsMenuOpen = false; mobileHeader?.startRename() }}
      {artifactsIsVisible}
      onToggle={() => actionsMenuOpen = !actionsMenuOpen}
      onView={openPaneViewerFromMenu}
      onAttachImage={openImagePickerFromMenu}
      onNewArtifact={openPasteArtifactFromMenu}
      onInsertArtifact={openArtifactSearchFromMenu}
      onToggleArtifacts={toggleArtifactsFromMenu}
      {usageEnabled}
      onShowUsage={showUsageFromMenu}
      onStatus={() => { actionsMenuOpen = false; statusPanelOpen = true; acknowledgeAttention() }}
      attention={!!session.attention_flag}
      unseenArtifacts={session.unseen_artifact_count || 0}
    />
  </MobileSessionHeader>

  <!-- Session header: crumbs + title + status pill + facts (desktop) + Status toggle -->
  <SessionTopbar
    {workerID}
    {session}
    {usage}
    {usageEnabled}
    {onTogglePin}
    {pinPending}
    statusOpen={statusPanelOpen}
    onToggleStatus={() => { statusPanelOpen = !statusPanelOpen; if (statusPanelOpen) acknowledgeAttention() }}
  />

  {#if piChat}
    <!-- Desktop only: phones have this switch in MobileSessionHeader. -->
    <div class="hidden lg:flex items-center gap-1 px-4 py-1.5 bg-[#0a0e1a] border-b border-white/[0.06] shrink-0 font-sans" role="group" aria-label="Workspace view">
      <span class="text-[14px] text-gray-200 mr-auto font-semibold">{piChat.snapshot?.agent === 'agy' ? 'Antigravity' : 'Pi'}</span>
      <button on:click={() => choosePresentation('chat')} aria-pressed={chatActive} class="text-[13px] font-medium px-4 py-2 rounded-full {chatActive ? 'text-gray-100 bg-white/10' : 'text-gray-400 hover:text-gray-200'}">Chat</button>
      <button on:click={() => choosePresentation('terminal')} aria-pressed={!chatActive} class="text-[13px] font-medium px-4 py-2 rounded-full {!chatActive ? 'text-gray-100 bg-white/10' : 'text-gray-400 hover:text-gray-200'}">Terminal</button>
    </div>
  {/if}

  <!-- Window bar: tmux window tabs + labeled workspace actions. On phones Chat's
       own toolbar takes this row's place. -->
  <div inert={viewCovered} class="{chatActive ? 'hidden lg:flex' : 'flex'} items-stretch bg-[#0a0e1a] border-b border-[#1e2d4a] shrink-0 h-[45px] lg:h-9">
    {#if windows.length > 0}
      <WindowTabs {windows} {chatActive} {switchWindow} />
    {:else}
      <button
        on:click={scheduleRefresh}
        title="tap to re-sync terminal size"
        class="flex-1 flex items-center text-gray-500 font-mono text-xs truncate px-3 min-w-0 text-left"
      >{session.name}</button>
    {/if}

    <div class="hidden lg:flex items-stretch shrink-0">
      <button
        on:click={openPaneViewer}
        title="open current terminal output in fullscreen"
        class="px-3 text-cyan-400 hover:text-cyan-200 text-xs font-mono shrink-0 border-l border-[#1e2d4a] flex items-center justify-center transition-colors"
      >Output</button>
      <button
        on:click={toggleArtifacts}
        title="open/close artifacts panel (Ctrl+Shift+A)"
        class="px-3 text-xs font-mono shrink-0 border-l border-[#1e2d4a] flex items-center transition-colors
          {artifactsIsVisible ? 'text-cyan-300 bg-cyan-950/30' : 'text-gray-500 hover:text-cyan-300'}"
      >Artifacts</button>
      <button
        on:click={cycleSplitMode}
        title="cycle artifact split layout (Ctrl+Shift+O)"
        class="px-3 text-gray-500 hover:text-cyan-300 text-xs font-mono shrink-0 border-l border-[#1e2d4a] flex items-center transition-colors"
      >Split: {splitMode}</button>
      <button
        on:click={toggleComposer}
        title="compose a prompt outside the terminal (⌘/Ctrl+K)"
        class="px-3 text-gray-500 hover:text-cyan-300 text-xs font-mono shrink-0 border-l border-[#1e2d4a] flex items-center transition-colors"
      >Compose</button>

      <!-- More: lower-frequency actions behind one labeled menu -->
      <div class="relative flex items-stretch" data-more-menu>
        <button
          on:click={() => moreMenuOpen = !moreMenuOpen}
          aria-expanded={moreMenuOpen}
          aria-haspopup="menu"
          title="more workspace actions"
          class="px-3 text-xs font-mono shrink-0 border-l border-[#1e2d4a] flex items-center transition-colors
            {moreMenuOpen ? 'text-cyan-300 bg-cyan-950/30' : 'text-gray-500 hover:text-cyan-300'}"
        >More</button>
        {#if moreMenuOpen}
          <div class="absolute right-0 top-9 z-[70] w-60 bg-[#0b1020] border border-[#1e2d4a] rounded-lg shadow-2xl overflow-hidden" role="menu">
            <button class="w-full text-left px-4 py-2.5 text-xs font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { moreMenuOpen = false; openPasteArtifact() }}>New artifact</button>
            <button class="w-full text-left px-4 py-2.5 text-xs font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { moreMenuOpen = false; openArtifactSearch('insert') }}>Insert artifact reference</button>
            <button class="w-full text-left px-4 py-2.5 text-xs font-mono text-gray-200 hover:bg-cyan-950/30" role="menuitem" on:click={() => { moreMenuOpen = false; fileInputEl?.click() }}>Attach image</button>
          </div>
        {/if}
      </div>
    </div>

  </div>
  <input
    bind:this={fileInputEl}
    type="file"
    accept="image/png,image/jpeg,image/gif,image/webp"
    multiple
    class="hidden"
    on:change={handleFileInput}
  />

  <div class="flex-1 min-h-0 flex {splitMode === 'horizontal' ? 'flex-col' : 'flex-row'}">
    {#if terminalIsVisible}
      <!-- isolate: open sheets of a covered view stay under the panel with it. -->
      <div inert={viewCovered} class="min-h-0 min-w-0 flex flex-col relative {viewCovered ? 'isolate' : ''}" style={terminalPaneCSS}>
        <!--
          Keep-alive pool: every pooled session's iframe stays mounted in this
          container; only the active one is visible. Hidden frames keep their
          WebSocket + xterm state alive, making switch-back instant. Keyed per
          (name, key) so evicting/reloading destroys the element rather than
          navigating it (navigation would trigger ttyd's beforeunload dialog).
          Hidden frames use visibility:hidden so they keep real layout geometry
          for xterm, plus pointer-events:none and tabindex=-1 so they can't
          steal clicks or keyboard focus.
        -->
        {#if chatActive}
          {#if ChatViewComp}
            {#key session.name + ':' + piWindow + ':' + piChat.binding.instance}
              <svelte:component this={ChatViewComp} onViewerOpened={handleChatViewerOpened} onViewerClosed={handleArtifactViewerClosed} showTerminal={false} bind:this={chatComponent} {dictationEnabled} {nextSession} {onSendNext} sessionName={session.name} windowIndex={piWindow} initial={piChat} initialArtifacts={initialChatArtifacts} {artifactEvent} {eventsConnected} onTerminal={() => choosePresentation('terminal')} />
            {/key}
          {:else if chatLoadError}
            <div class="m-auto text-center text-sm text-gray-400" role="alert">
              <p>Could not load chat.</p>
              <button class="mt-2 px-3 py-1.5 rounded border border-gray-600 text-cyan-300 hover:bg-gray-800" on:click={ensureChatView}>Retry</button>
            </div>
          {:else}
            <div class="m-auto text-sm text-gray-500" role="status">Loading chat…</div>
          {/if}
        {:else if repair && repairChecked === session.name}
          <WorktreeRepair sessionName={session.name} diagnosis={repair} onRestored={handleRepairRestored} onRemoved={onSessionRemoved} />
        {:else if !piDiscoveryPending}
        {#each pool as frame (frame.name + '::' + frame.key + '::' + frame.attempt)}
          {@const isActiveFrame = frame.name === session.name}
          <iframe
            bind:this={frameEls[frame.name]}
            src={frameURL(frame.name, frame.attempt)}
            title="Terminal — {frame.name}"
            class="absolute inset-0 w-full h-full border-0"
            style="visibility: {isActiveFrame ? 'visible' : 'hidden'}; pointer-events: {isActiveFrame ? 'auto' : 'none'}; z-index: {isActiveFrame ? 1 : 0}; --wails-drop-target: drop;"
            tabindex={isActiveFrame ? 0 : -1}
            allow="clipboard-read; clipboard-write"
            on:load={() => {
              attachFrameInputListeners(frameEls[frame.name])
              if (frame.name === session.name) {
                iframeEl = frameEls[frame.name]
                handleIframeLoad(frame)
              }
            }}
          ></iframe>
        {/each}
        {:else}
          <div class="m-auto text-sm text-gray-500" role="status">Opening workspace…</div>
        {/if}
      </div>
    {/if}

    {#if artifactsIsVisible && !artifactFullScreen}
      <!-- On phones this is placed against the whole component, below the h-11 title row. -->
      <div class={phone ? 'absolute inset-x-0 top-11 bottom-0 z-30 bg-[#0b1020]' : 'min-h-0 min-w-0'} style={artifactPaneCSS}>
        {#if ArtifactPaneComp}
        {#key session.name}
          <svelte:component this={ArtifactPaneComp} bind:this={artifactPaneComponent} beginReview={chatActive ? chatComponent?.beginReview : null} {session} {onStartHandoff} selectedArtifactID={selectedArtifactID} {pasteArtifactNonce} fullScreen={false} onToggleFullScreen={openArtifactFullScreen} onInsert={insertArtifactPath} onClose={() => { closeArtifacts(); splitMode = 'vertical' }} onViewerOpened={handleArtifactViewerOpened} onViewerClosed={handleArtifactViewerClosed} />
        {/key}
        {:else if artifactLoadError}
          <div class="p-6 text-center text-sm text-gray-400" role="alert">
            <p>Could not load artifacts.</p>
            <button class="mt-2 min-h-11 px-3 rounded border border-gray-600 text-cyan-300 hover:bg-gray-800" on:click={ensureArtifactPane}>Retry</button>
          </div>
        {:else}
          <div class="p-6 text-center text-sm text-gray-500" role="status">Loading artifacts…</div>
        {/if}
      </div>
    {/if}
  </div>

  {#if artifactsIsVisible && artifactFullScreen && ArtifactPaneComp}
    <div data-overlay class="fixed inset-0 z-[1000] bg-[#0b1020] border border-[#1e2d4a] shadow-2xl">
      {#key session.name}
        <svelte:component this={ArtifactPaneComp} bind:this={artifactPaneComponent} beginReview={chatActive ? chatComponent?.beginReview : null} {session} {onStartHandoff} selectedArtifactID={selectedArtifactID} {pasteArtifactNonce} fullScreen={true} onToggleFullScreen={() => closeArtifactFullScreen()} onInsert={insertArtifactPath} onClose={() => { closeArtifacts(); splitMode = 'vertical' }} onViewerOpened={handleArtifactViewerOpened} onViewerClosed={handleArtifactViewerClosed} />
      {/key}
    </div>
  {/if}

  {#if paneViewerOpen && PaneViewerModalComp}
    <svelte:component this={PaneViewerModalComp} {session} url={paneViewerURL} onClose={() => closePaneViewer()} />
  {/if}

  {#if statusPanelOpen}
    <SessionStatusPanel {session} onClose={() => statusPanelOpen = false} />
  {/if}

  <!-- Desktop: transient composer overlay (Cmd/Ctrl+K) -->
  {#if composerOpen && !chatActive && !piDiscoveryPending && PromptComposerComp}
    <svelte:component this={PromptComposerComp} bind:this={composerComponent} variant="overlay" sessionName={session.name} {nextSession} on:sent={handleComposerSent} on:close={closeComposer} on:imagepaste={handleComposerImagePaste} on:desktopclipboardimage={handleDesktopClipboardPaste} />
  {/if}

  <!-- Mobile: docked composer is THE input; terminal is mostly a display surface.
       The soft keybar is collapsed behind the ⌨ toggle to save vertical space. -->
  {#if terminalIsVisible && !chatActive && !piDiscoveryPending}
    <div class="lg:hidden" inert={viewCovered}>
      {#if PromptComposerComp}
      <svelte:component
        this={PromptComposerComp}
        bind:this={dockedComposerComponent}
        variant="docked"
        sessionName={session.name}
        {nextSession}
        keysOpen={softKeysOpen}
        on:sent={handleComposerSent}
        on:layoutchange={scheduleRefresh}
        on:imagepaste={handleComposerImagePaste}
        on:desktopclipboardimage={handleDesktopClipboardPaste}
        on:togglekeys={() => { softKeysOpen = !softKeysOpen; scheduleRefresh() }}
      />
      {/if}
      {#if softKeysOpen}
        <SoftKeybar onKey={sendKeyIgnoringErrors} />
      {/if}
    </div>
  {/if}


  {#if artifactSearchOpen && ArtifactSearchOverlayComp}
    <svelte:component
      this={ArtifactSearchOverlayComp}
      mode={artifactOverlayMode}
      query={artifactQuery}
      items={filteredArtifactSearchItems}
      selectedIndex={artifactSearchIndex}
      onQuery={(value) => { artifactQuery = value; artifactSearchIndex = 0 }}
      onClose={() => closeArtifactSearch()}
      onMove={moveArtifactSearch}
      onChoose={chooseArtifactFromOverlay}
      onOpen={openArtifactInPane}
      onInsert={insertArtifactPath}
    />
  {/if}

  <!-- Image upload confirmation / error toast -->
  {#if toastUpload || toastError}
    <ImageToast upload={toastUpload} error={toastError} onDismiss={dismissToast} />
  {/if}

</div>
