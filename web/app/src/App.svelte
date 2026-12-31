<!-- web/app/src/App.svelte -->
<script>
  import { onMount, onDestroy, tick } from 'svelte'
  import { isLoggedIn, subscribeToEvents, markSessionSeen, getUsage, getSettings, getBootstrap, getServerProtocol, pinSession, unpinSession } from './api.js'
  import { requestNotificationPermission, notifyFlag } from './lib/notifications.js'
  import Login from './lib/Login.svelte'
  import Workspace from './lib/Workspace.svelte'
  import SessionList from './lib/SessionList.svelte'
  import Terminal from './lib/Terminal.svelte'
  import { markSwitchStart } from './lib/stores/sessionUiState.js'
  import { nextWaiting, afterSend, afterClose } from './lib/sessionNavigation.js'
  import ImageToast from './lib/ImageToast.svelte'
  import FlagToast from './lib/FlagToast.svelte'
  import AskApprovalModal from './lib/AskApprovalModal.svelte'
  import QuickSwitcher from './lib/QuickSwitcher.svelte'
  import { DESKTOP_EVENTS, isDesktop, filesClaimed } from './lib/desktopBridge.js'

  let ShareTargetComp = null
  let UsageDetailModalComp = null
  let shareTargetLoad, usageModalLoad
  function ensureShareTarget() {
    if (!ShareTargetComp && !shareTargetLoad) {
      shareTargetLoad = import('./lib/ShareTarget.svelte').then(m => { ShareTargetComp = m.default }).catch(() => { shareTargetLoad = null })
    }
  }
  function ensureUsageDetailModal() {
    if (!UsageDetailModalComp && !usageModalLoad) {
      usageModalLoad = import('./lib/usage/UsageDetailModal.svelte').then(m => { UsageDetailModalComp = m.default }).catch(() => { usageModalLoad = null })
    }
  }
  $: if (shareToken) ensureShareTarget()
  $: if (usageEnabled && usageModalOpen) ensureUsageDetailModal()

  // view is only used on mobile to toggle between sessions and terminal.
  // On desktop, both panels are always visible.
  let view = 'sessions'  // 'sessions' | 'terminal'
  let activeSession = null
  let workerID = null
  let directoryEnabled = false
  let terminalComponent
  let interactionEpoch=0,focusRequest=0
  const claimKeyboardFocus=()=>{interactionEpoch++}

  // Reactive: determined at page load from the localStorage marker set on login.
  // The marker is non-sensitive — the actual auth token lives in an httpOnly
  // cookie. Any API 401 clears the marker and reloads to show the login screen.
  let loggedIn = isLoggedIn()

  // Remote show toast: set when a "show" SSE event arrives from the CLI.
  let remoteShow = null  // { url, name } | null

  // Flag toast: set when a "flag" SSE event arrives and native notifications
  // are unavailable. Cleared on dismiss or after 8s.
  let flagToastEvent = null  // { session, reason } | null

  // Bumped on any flag SSE event to trigger an immediate sidebar reload.
  let sessionRefreshTrigger = 0
  let handoffRequest = null
  // Set to the session name on flag events to trigger a flash animation.
  let flashSession = null
  let artifactEvent = null
  let artifactEventNonce = 0
  let windowEvent = null
  let windowEventNonce = 0
  let pushedPendingAsks = null
  let askEventNonce = 0
  let shareToken = new URLSearchParams(window.location.search).get('share') || ''

  let unsubscribeSSE
  let lastEventsEpoch = ''
  let lastEventsSeq = null
  let eventsConnected = false
  let switcherOpen = false

  // Provider usage widget: App owns the fetched state so the strip
  // (SessionList), the detail modal, and the mobile menu item share one
  // source of truth. usageEnabled is tri-state: `null` while GET /api/settings
  // is still in flight, then `true`/`false` once resolved. The strip/modal
  // only mount once it resolves `true`, so a disabled install never shows the
  // "usage · …" loading flash — it renders nothing at all, per the plan.
  let usage = null
  let usageEnabled = null
  let usageDashboardURL = ''
  let usageModalOpen = false
  let artifactTriggerKey = ''
  let dictationEnabled = false
  let bootstrapPending = loggedIn
  let bootstrapSessions = null
  let bootstrapPendingAsks = null

  async function loadUsage() {
    if (!usageEnabled) return
    try {
      usage = await getUsage()
    } catch { /* keep the last known usage; the strip/modal show it as-is */ }
  }

  function openUsageModal() {
    usageModalOpen = true
  }

  function handleGlobalKeydown(e) {
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && (e.key === 'p' || e.key === 'P')) {
      e.preventDefault()
      switcherOpen = !switcherOpen
    }
  }

  function handleUsageVisibilityChange() {
    if (!document.hidden) {
      loadUsage()
      openEventsSSE()
    }
  }

  async function handleSwitcherSelect(session) {
    switcherOpen = false
    markSwitchStart(session.name)
    openTerminal(session)
  }

  // Named so it can be removed on destroy; dispatched by Terminal's
  // iframeHotkey bridge when Cmd/Ctrl+P is pressed inside the terminal iframe.
  function toggleSwitcher() {
    switcherOpen = !switcherOpen
  }

  function dispatchTerminalCommand(name) {
    if (name === 'focus') {
      terminalComponent?.focusTerminalSurface?.()
      return
    }
    window.dispatchEvent(new CustomEvent(`devx:terminal:${name}`))
  }
  const focusTerminalHandler = () => dispatchTerminalCommand('focus')
  const toggleComposerHandler = () => dispatchTerminalCommand('composer')
  const toggleArtifactsHandler = () => dispatchTerminalCommand('artifacts')
  const cycleSplitHandler = () => dispatchTerminalCommand('split')
  const viewTerminalOutputHandler = () => dispatchTerminalCommand('view-output')
  const insertArtifactHandler = () => dispatchTerminalCommand('insert-artifact')
  const newArtifactHandler = () => dispatchTerminalCommand('new-artifact')
  // Desktop "Paste Image" accelerator (Cmd/Ctrl+Shift+V): pull the clipboard
  // image from the native host even while the cross-origin terminal iframe has
  // focus, where a normal paste event never reaches the SPA.
  const pasteImageHandler = () => !filesClaimed() && terminalComponent?.handleDesktopClipboardPaste?.()

  onMount(() => {
    window.addEventListener('pointerdown',claimKeyboardFocus,true)
    window.addEventListener('keydown',claimKeyboardFocus,true)
    if (loggedIn) {
      requestNotificationPermission()
      getBootstrap().then(boot => {
        if (boot) {
          const settings = boot.settings
          workerID = settings.worker_id || ''
          directoryEnabled = !!settings.directory_enabled
          usageEnabled = !!settings.usage_enabled
          usageDashboardURL = settings.usage_dashboard_url || ''
          artifactTriggerKey = settings.artifact_trigger_key || 'Ctrl+Space'
          dictationEnabled = !!settings.dictation_enabled
          if (usageEnabled && boot.usage) usage = boot.usage
          bootstrapSessions = {
            sessions: boot.sessions,
            stale_summary: boot.stale_summary || null,
            directory: boot.directory || null,
          }
          bootstrapPendingAsks = Array.isArray(boot.pending_asks) ? boot.pending_asks : []
          bootstrapPending = false
          return
        }
        bootstrapPending = false
        return getSettings().then(settings => {
          workerID = settings.worker_id || ''
          directoryEnabled = !!settings.directory_enabled
          usageEnabled = !!settings.usage_enabled
          usageDashboardURL = settings.usage_dashboard_url || ''
          artifactTriggerKey = settings.artifact_trigger_key || 'Ctrl+Space'
          dictationEnabled = !!settings.dictation_enabled
          if (usageEnabled) loadUsage()
        }).catch(() => { usageEnabled = false })
      }).catch(() => {
        bootstrapPending = false
        usageEnabled = false
      })
      document.addEventListener('visibilitychange', handleUsageVisibilityChange)
      window.addEventListener('devx:showUsage', openUsageModal)
      window.addEventListener('devx:quickSwitcher', toggleSwitcher)
      window.addEventListener('devx:focusTerminal', focusTerminalHandler)
      window.addEventListener('devx:toggleComposer', toggleComposerHandler)
      window.addEventListener('devx:toggleArtifacts', toggleArtifactsHandler)
      window.addEventListener('devx:cycleSplit', cycleSplitHandler)
      window.addEventListener('devx:viewTerminalOutput', viewTerminalOutputHandler)
      window.addEventListener('devx:insertArtifact', insertArtifactHandler)
      window.addEventListener('devx:newArtifact', newArtifactHandler)
      window.addEventListener('devx:pasteImage', pasteImageHandler)
      window.addEventListener(DESKTOP_EVENTS.fileDrop, handleDesktopFileDrop)
      window.addEventListener(DESKTOP_EVENTS.fileDropRejected, handleDesktopFileDropRejected)
      window.addEventListener('pagehide', handlePageHide)
      window.addEventListener('beforeunload', handleBeforeUnload)
      window.addEventListener('pageshow', handlePageShow)
      openEventsSSE()
    }
  })

  let unloadEventsTimer = null
  function closeEventsSSE() {
    unsubscribeSSE?.()
    unsubscribeSSE = null
    eventsConnected = false
  }
  function openEventsSSE() {
    clearTimeout(unloadEventsTimer)
    unloadEventsTimer = null
    if (!loggedIn || unsubscribeSSE) return
    unsubscribeSSE = subscribeToEvents({
      show: (event) => {
        remoteShow = event
      },
      flag: (event) => {
        sessionRefreshTrigger++
        if (event.flagged) {
          flashSession = event.session
          setTimeout(() => { flashSession = null }, 3000)
          notifyFlag(event, {
            onNavigate: (name) => openTerminalByName(name),
            showFallback: (ev) => { flagToastEvent = ev },
          })
        }
      },
      artifact: (event) => {
        sessionRefreshTrigger++
        if (event.focus !== false) {
          flashSession = event.session
          setTimeout(() => { flashSession = null }, 3000)
        }
        if (activeSession?.name === event.session) {
          artifactEvent = { ...event, nonce: ++artifactEventNonce }
        }
      },
      usage: (event) => {
        usage = event
      },
      ask: (event) => {
        if (Array.isArray(event?.requests)) {
          pushedPendingAsks = { requests: event.requests, nonce: ++askEventNonce }
        }
      },
      windows: (event) => {
        if (activeSession?.name === event?.session) {
          windowEvent = { ...event, nonce: ++windowEventNonce }
        }
      },
    }, {
      sinceId: lastEventsSeq,
      sinceEpoch: lastEventsEpoch,
      onOpen: () => { eventsConnected = true },
      onError: () => { eventsConnected = false },
      onMeta: ({ epoch, seq }) => {
        const prevEpoch = lastEventsEpoch
        if (epoch) {
          lastEventsEpoch = epoch
          if (prevEpoch && prevEpoch !== epoch) {
            lastEventsSeq = Number.isInteger(seq) && seq >= 0 ? seq : null
            closeEventsSSE()
            openEventsSSE()
            return
          }
        }
        if (Number.isInteger(seq) && seq >= 0) lastEventsSeq = seq
      },
    })
  }
  const handlePageHide = () => {
    clearTimeout(unloadEventsTimer)
    unloadEventsTimer = null
    closeEventsSSE()
  }
  const handleBeforeUnload = () => {
    closeEventsSSE()
    clearTimeout(unloadEventsTimer)
    unloadEventsTimer = setTimeout(() => {
      unloadEventsTimer = null
      if (loggedIn && !document.hidden) openEventsSSE()
    }, 1500)
  }
  const handlePageShow = (event) => {
    if (event.persisted && loggedIn) openEventsSSE()
  }

  onDestroy(() => {
    clearTimeout(closedNoticeTimer)
    clearTimeout(unloadEventsTimer)
    window.removeEventListener('pointerdown',claimKeyboardFocus,true)
    window.removeEventListener('keydown',claimKeyboardFocus,true)
    closeEventsSSE()
    window.removeEventListener('pagehide', handlePageHide)
    window.removeEventListener('beforeunload', handleBeforeUnload)
    window.removeEventListener('pageshow', handlePageShow)
    document.removeEventListener('visibilitychange', handleUsageVisibilityChange)
    window.removeEventListener('devx:showUsage', openUsageModal)
    window.removeEventListener('devx:quickSwitcher', toggleSwitcher)
    window.removeEventListener('devx:focusTerminal', focusTerminalHandler)
    window.removeEventListener('devx:toggleComposer', toggleComposerHandler)
    window.removeEventListener('devx:toggleArtifacts', toggleArtifactsHandler)
    window.removeEventListener('devx:cycleSplit', cycleSplitHandler)
    window.removeEventListener('devx:viewTerminalOutput', viewTerminalOutputHandler)
    window.removeEventListener('devx:insertArtifact', insertArtifactHandler)
    window.removeEventListener('devx:newArtifact', newArtifactHandler)
    window.removeEventListener('devx:pasteImage', pasteImageHandler)
    window.removeEventListener(DESKTOP_EVENTS.fileDrop, handleDesktopFileDrop)
    window.removeEventListener(DESKTOP_EVENTS.fileDropRejected, handleDesktopFileDropRejected)
  })

  function dismissRemoteShow() {
    remoteShow = null
  }

  // Keep the active session object fresh as SessionList polls: status, attention
  // flag, and unseen artifact counts update live instead of freezing at open time.
  // The latest session list, for working out where "send and go to next" leads.
  let allSessions = []
  // Sessions answered with send-and-next, by name, with the flag time that
  // was answered. Their flag stays set until the next poll sees the agent
  // working, so without this "next" could lead straight back to them. A
  // newer flag on the same session brings it back.
  let answered = {}
  $: nextSession = nextWaiting(allSessions, answered, activeSession?.name)

  // Opens the next session that needs you, after a composer in `from` had its
  // prompt accepted. Nothing happens if the owner has meanwhile gone to
  // another session themselves. Announces where it went, or that there is
  // nowhere to go.
  let nextNotice = ''
  function say(message) {
    nextNotice = ''
    tick().then(() => { nextNotice = message })
  }
  function openNextSession(from) {
    const result = afterSend(allSessions, answered, activeSession?.name, from)
    if (!result) return false
    answered = result.answered
    say(result.message)
    if (!result.next) return false
    markSwitchStart(result.next.name)
    openTerminal(result.next)
    return true
  }

  // The open session was removed elsewhere: its agent closed it, or someone
  // ran `devx session rm`. Move on to the top of Needs you, or to the list.
  let closedNotice = ''
  let closedNoticeTimer
  function handleActiveSessionGone() {
    const { name, display_name } = activeSession
    const next = afterClose(allSessions, answered)
    if (next) {
      markSwitchStart(next.name)
      openTerminal(next)
      tick().then(() => terminalComponent?.forgetSession?.(name))
    } else {
      goHome()
    }
    const message = `${display_name || name} was closed.` + (next ? ` Opened ${next.display_name || next.name}.` : '')
    say(message)
    closedNotice = message
    clearTimeout(closedNoticeTimer)
    closedNoticeTimer = setTimeout(() => { closedNotice = '' }, 6000)
  }

  // When the open session was opened. A list asked for before that may be too
  // old to include it, so it says nothing about whether it still exists.
  let openedAt = 0
  function handleSessionsLoaded(list, inProgress, requestedAt) {
    allSessions = list
    if (!activeSession) return
    const name = activeSession.name
    const match = list.find(s => s.name === name)
    if (!match) {
      // The sidebar deals with sessions it is creating or deleting itself.
      // Opening a session marks it seen, so in a hidden tab wait until someone
      // is looking: the list reloads when the tab is shown again.
      if (requestedAt > openedAt && !inProgress.includes(name) && !document.hidden) handleActiveSessionGone()
      return
    }
    // A poll that started before an in-flight pin toggle would carry the old
    // value; keep the optimistic state until the write settles.
    activeSession = pinPendingFor === match.name ? { ...match, pinned: activeSession.pinned } : match
  }

  // Pin/unpin the open session from the terminal chrome (mainly for mobile,
  // where the sidebar and its per-row pin buttons are hidden).
  let pinPendingFor = null
  async function toggleActivePin() {
    if (!activeSession || pinPendingFor) return
    const name = activeSession.name
    const nextPinned = !activeSession.pinned
    pinPendingFor = name
    activeSession = { ...activeSession, pinned: nextPinned }
    try {
      if (nextPinned) await pinSession(name)
      else await unpinSession(name)
    } catch (e) {
      if (activeSession?.name === name) activeSession = { ...activeSession, pinned: !nextPinned }
      terminalComponent?.showUploadError?.(e.message || `Couldn't ${nextPinned ? 'pin' : 'unpin'} session`)
    } finally {
      pinPendingFor = null
      sessionRefreshTrigger++
    }
  }

  // Show a name saved from the session header at once, then reload the list.
  function handleRenamed(name, displayName) {
    if (activeSession?.name === name) activeSession = { ...activeSession, display_name: displayName }
    sessionRefreshTrigger++
  }

  function openTerminal(session) {
    const request=++focusRequest,owner=interactionEpoch
    openedAt = performance.now()
    activeSession = session
    view = 'terminal'
    tick().then(() => {
      // Session-switch retries own focus only until the next user interaction.
      // A late retry must not steal it from a picker, search or another control.
      const focus=()=>{if(request===focusRequest && owner===interactionEpoch && activeSession?.name===session.name)terminalComponent?.focusTerminalSurface?.()}
      setTimeout(focus,0)
      setTimeout(focus,250)
    })
    if (session.attention_flag && !(getServerProtocol() >= 1 && !isDesktop())) acknowledgeSession(session.name)
  }

  // Opening a session marks its flag seen. The server clears a finished turn
  // or a new artifact, and keeps a question or permission request flagged
  // until it is answered or dismissed.
  function acknowledgeSession(name) {
    markSessionSeen(name).then(() => { sessionRefreshTrigger++ }).catch(() => {})
  }

  // Opens a terminal by session name — used by notification click handlers
  // that only have the name, not the full session object. Falls back gracefully
  // if the session is not in the current list (the poll will pick it up soon).
  function openTerminalByName(name) {
    // If already active, just switch to terminal view.
    if (activeSession?.name === name) {
      view = 'terminal'
    } else {
      // We don't have the full session object here, so use a minimal stub.
      // SessionList will have the full data after its next load.
      openedAt = performance.now()
      activeSession = { name }
      view = 'terminal'
    }
    // Always acknowledge — we don't have the full object to check attention_flag.
    acknowledgeSession(name)
  }

  function goHome() {
    view = 'sessions'
    activeSession = null
  }

  function clearShareToken() {
    shareToken = ''
    const url = new URL(window.location.href)
    url.searchParams.delete('share')
    history.replaceState(history.state, '', url.pathname + url.search + url.hash)
  }

  function handleShareCreated(event) {
    clearShareToken()
    sessionRefreshTrigger++
    openTerminalByName(event.session)
    if (event.artifacts?.[0]) {
      artifactEvent = { session: event.session, artifact_id: event.artifacts[0].id, open: true, nonce: ++artifactEventNonce }
    }
  }

  // Global paste handler: routes image pastes to the terminal component when
  // focus is in the parent window (e.g. sidebar). Paste while the terminal
  // iframe has focus is handled by the bridge script injected into the ttyd
  // page, which forwards to Terminal.svelte via postMessage.
  function handleGlobalPaste(e) {
    if(e.defaultPrevented || filesClaimed())return
    if (!activeSession || !terminalComponent) return
    for (const item of (e.clipboardData?.items || [])) {
      if (item.kind === 'file' && item.type.startsWith('image/')) {
        const file = item.getAsFile()
        if (!file) return
        e.preventDefault()
        terminalComponent.handleImagePaste(file)
        return
      }
    }
    // Desktop fallback: WKWebView often omits clipboard images from the DOM
    // paste event, so ask the native host for the clipboard image instead. The
    // terminal owns the call (and dedups concurrent requests internally).
    if (isDesktop()) terminalComponent.handleDesktopClipboardPaste()
  }

  // Desktop file-drop bridge: the Wails host reads dropped images and emits
  // them here as base64 payloads, since the WebView swallows OS file drops
  // before the DOM drop event fires. Decoding lives in the terminal component
  // so there is a single base64→File path shared with clipboard paste.
  function handleDesktopFileDrop(e) {
    if (filesClaimed() || !activeSession || !terminalComponent) return
    const payloads = Array.isArray(e.detail) ? e.detail : []
    // Decode per-payload so one malformed entry can't abort the whole drop.
    const files = []
    for (const p of payloads) {
      try {
        files.push(terminalComponent.fileFromBase64(p))
      } catch { /* skip an undecodable payload */ }
    }
    if (files.length) terminalComponent.handleImageFiles(files)
  }

  // The desktop host rejected one or more dropped files (oversize, unreadable,
  // or unsupported type) — including partial multi-drops where others uploaded.
  // Surface it through the terminal's upload error toast.
  function handleDesktopFileDropRejected(e) {
    if (filesClaimed() || !activeSession || !terminalComponent) return
    const names = Array.isArray(e.detail) ? e.detail : []
    const detail = names.length === 1 ? names[0] : `${names.length} files`
    terminalComponent.showUploadError(`Couldn't add ${detail}: unsupported, too large, or unreadable`)
  }
</script>

<svelte:window on:paste={handleGlobalPaste} on:keydown={handleGlobalKeydown} />
<div class="sr-only" aria-live="polite">{nextNotice}</div>

{#if !loggedIn}
  <Login />
{:else}
  <Workspace detailOpen={view === 'terminal' && !!activeSession}>
    <SessionList slot="sidebar" {workerID} {directoryEnabled} {bootstrapPending} initialLoad={bootstrapSessions} initialDirectory={bootstrapSessions?.directory || null} onOpenTerminal={openTerminal} activeSessionName={activeSession?.name} onDeleteSession={goHome} refreshTrigger={sessionRefreshTrigger} {flashSession} {handoffRequest} onSessionsLoaded={handleSessionsLoaded} />
    <Terminal slot="detail" {workerID} {artifactTriggerKey} {dictationEnabled} {eventsConnected} {windowEvent} bind:this={terminalComponent} session={activeSession} {artifactEvent} onBack={goHome} onTogglePin={toggleActivePin} pinPending={pinPendingFor === activeSession?.name} onRenamed={handleRenamed} {usage} usageEnabled={!!usageEnabled} {nextSession} onSendNext={openNextSession} onAttentionAcknowledged={() => { sessionRefreshTrigger++ }} onStartHandoff={(session, artifact) => { handoffRequest = { session, artifact } }} onSessionRemoved={(name) => { sessionRefreshTrigger++; if (activeSession?.name === name) goHome() }} />

    <!-- Remote show toast: triggered by devx show <path> from the CLI -->
    {#if remoteShow}
      <ImageToast
        upload={{ path: remoteShow.name, objectURL: remoteShow.url, url: remoteShow.url }}
        onDismiss={dismissRemoteShow}
        sticky={true}
      />
    {/if}

    <!-- Says why the view changed by itself. Read out by the live region above. -->
    {#if closedNotice}
      <div data-testid="closed-notice" aria-hidden="true" class="pointer-events-none fixed top-4 left-1/2 -translate-x-1/2 z-50 max-w-[90vw] bg-[#0d1a2a] border border-cyan-700/70 px-4 py-2 shadow-xl font-mono text-sm text-cyan-300">{closedNotice}</div>
    {/if}

    <!-- Flag toast: fallback when native notification permission is denied -->
    <FlagToast
      flagEvent={flagToastEvent}
      onDismiss={() => { flagToastEvent = null }}
      onNavigate={openTerminalByName}
    />

    {#if shareToken && ShareTargetComp}
      <svelte:component this={ShareTargetComp} token={shareToken} onCancel={clearShareToken} onCreated={handleShareCreated} />
    {/if}

    <AskApprovalModal {bootstrapPending} {eventsConnected} initialPending={bootstrapPendingAsks} pushedPending={pushedPendingAsks} />

    {#if usageEnabled && usageModalOpen && UsageDetailModalComp}
      <svelte:component this={UsageDetailModalComp} {usage} {usageDashboardURL} onUsageUpdate={(fresh) => usage = fresh} onClose={() => usageModalOpen = false} />
    {/if}

    <!-- Quick switcher: Cmd/Ctrl+P fuzzy session jump -->
    {#if switcherOpen}
      <QuickSwitcher onSelect={handleSwitcherSelect} onClose={() => switcherOpen = false} />
    {/if}

  </Workspace>
{/if}
