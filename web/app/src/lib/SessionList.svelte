<!-- web/app/src/lib/SessionList.svelte -->
<script>
  import { readDirectory, parseDirectoryPage, linkedSession, boatGroup, managedBoat, locationMatches } from './directory.js'
  import { pilotEventsConnected } from '../pilot/events.js'
  import { onMount, onDestroy, tick } from 'svelte'
  import { allRoutes } from './sessionRoutes.js'
  import { listSessionsWithSummary, getStaleSummary, deleteSession, removeRemoteSessions, renameSession, prewarmTerminal, pruneStaleCleanSessions, markSessionReviewed, pinSession, unpinSession, markSessionDone, reopenSession, keepSession, dismissSession, listArtifacts, getArtifactText, undoSessionAction, setAutoResume, snoozeSession, wakeSession, waitForSessionCreate, getStartStatus } from '../api.js'
  import { markPrewarmed, markSwitchStart, pruneComposerSessions } from './stores/sessionUiState.js'
  import NewSessionModal from './NewSessionModal.svelte'
  import { handoffWaiting, startFromHandoff, waitingHandoff } from './handoff.js'
  import StaleReviewPanel from './StaleReviewPanel.svelte'
  import { buildSidebar, loadPinnedFolded, savePinnedFolded, loadSessionView, saveSessionView, relativeActivity, attentionLabel, staysUntilAnswered, isWorking, hasUnread, isSnoozed, needsOwner } from './sessionOrdering.js'
  import SidebarIcon from './SidebarIcon.svelte'
  import { quotaLabel, snoozeChoices, snoozeLabel, snoozeUntil } from './snooze.js'
  import { undeliveredPrompts as localPrompts, managedPrompts } from './undeliveredPrompt.js'
  import { followFirstPrompt } from './firstPromptWatch.js'
  import ServiceLink from './ServiceLink.svelte'

  export let pilot = false
  export let directoryOnly = false
  export let directoryEnabled = false
  export let workerID = null
  export let bootstrapPending = false
  export let initialLoad = null
  export let initialDirectory = null
  export let onOpenTerminal = null
  export let activeSessionName = null  // set by parent for desktop highlight
  export let onDeleteSession = null    // called when the currently-active session is deleted
  export let refreshTrigger = 0        // bump to force an immediate background reload
  export let flashSession = null       // session name to momentarily highlight
  export let onSessionsLoaded = null   // called with the fresh session list after each load
  export let onPrewarm = null          // optional speculative prewarm callback for pilot rows

  let sessions = []
  let remote = []
  export let managedStart = null
  export let sidebarActions = null
  const editable = row => !row.remote || (sidebarActions && row.online && row.editable)
  // Offline rows of other workers can only be taken off this machine's list.
  // During a directory outage every row looks offline, so none qualify.
  $: canRemove = row => row.remote && !row.online && !pilot && !directoryOnly && !directoryFailed
  $: offlineBoats = searchQuery.trim() ? [] : remote.filter(row => canRemove(row) && (row.worker === 'Boat' || managedBoat(row.worker)) && locationMatches(locationFilter, row.worker))
  // The first click fixes which rows the second one removes, so a poll in
  // between cannot add any. key is a row name, or 'boats' for the whole group.
  let removal = null // { key, rows, busy }
  let removalTimer
  function disarmRemoval() {
    if (removal?.busy) return
    clearTimeout(removalTimer)
    removal = null
  }
  $: disarmRemoval(locationFilter, searchQuery, directoryFailed)
  // Ask again if a chosen row came back or went away between the clicks.
  $: checkRemoval(remote, canRemove)
  function checkRemoval(current, removable) {
    if (removal?.rows.some(row => !current.some(item => item.name === row.name && item.last_seen === row.last_seen && removable(item)))) disarmRemoval()
  }
  onDestroy(() => clearTimeout(removalTimer))
  // Holding Enter clicks again and again, which would skip the confirmation.
  const ignoreRepeat = event => { if (event.key === 'Enter' && event.repeat) event.preventDefault() }
  const removeButton = row => [...document.querySelectorAll('[data-remove-remote]')].find(el => el.dataset.removeRemote === row?.name)
  async function removeRemote(key, rows, event) {
    if (removal?.busy) return
    if (removal?.key === key) rows = removal.rows
    const what = rows.length === 1 ? rows[0].display_name || rows[0].name : rows.length + ' offline Boat sessions'
    if (removal?.key !== key) {
      disarmRemoval()
      removal = { key, rows }
      removalTimer = setTimeout(disarmRemoval, 4000)
      announce('Press again to remove ' + what + ' from this list. Nothing is deleted on the worker.')
      return
    }
    clearTimeout(removalTimer)
    removal = { key, rows, busy: true }
    const button = event.currentTarget
    const index = displayOrdered.findIndex(item => item.name === rows[0].name)
    try {
      await removeRemoteSessions(rows)
      const hadFocus = document.activeElement === button
      const wasSelected = rows.some(row => row.name === selectedSessionName)
      for (const row of rows) applyChange({detail:{key:row.name, deleted:true, seen:row.last_seen}})
      refreshDirectory?.()
      await tick()
      const at = Math.min(Math.max(index, 0), displayOrdered.length - 1)
      if (wasSelected) selectedSessionName = displayOrdered[at]?.name || null
      const near = [...displayOrdered.slice(Math.max(at, 0)), ...displayOrdered.slice(0, Math.max(at, 0)).reverse()]
      if (hadFocus && !button.isConnected) (removeButton(near.find(removeButton)) || document.querySelector('[aria-label="Session view"] button[aria-pressed=true]'))?.focus()
      announce('Removed ' + what + ' from this list')
    } catch (e) { actionError(e.message || 'Failed to remove') }
    finally { removal = null }
  }
  const recentChanges = new Map()
  function applyChange({detail}) {
    const {key, session, deleted, seen} = detail
    const previousFlag = remote.find(row => row.name === key)?.attention_at || recentChanges.get(key)?.previousFlag
    recentChanges.set(key, {session, deleted, seen, previousFlag, until:Date.now()+35000})
    remote = mergeChanges(remote)
  }
  function mergeChanges(rows) {
    for (const [key,patch] of recentChanges) if (patch.until < Date.now()) recentChanges.delete(key)
    return rows.filter(row => {
      const patch = recentChanges.get(row.name)
      // A row taken off the list returns as soon as its worker reports again.
      return !patch?.deleted || (patch.seen && (row.online || row.last_seen !== patch.seen))
    }).map(row => {
      const patch = recentChanges.get(row.name)
      if (!patch) return row
      const merged = {...row,...patch.session}
      // A fresh worker alert takes precedence over an optimistic sidebar edit.
      if (Date.parse(row.attention_at) > (Date.parse(patch.session?.attention_at) || 0) &&
          row.attention_at !== patch.previousFlag) {
        for (const key of ['attention_flag','attention_at','attention_kind','attention_seen']) merged[key] = row[key]
      }
      return merged
    })
  }
  let routeDetails = null
  async function toggleRoutes(row) {
    routeDetails = null
    expandedRoutes = expandedRoutes === row.name ? null : row.name
    if (expandedRoutes && row.remote) {
      try {
        const details = await sidebarActions.sessionDetails(row.name)
        if (expandedRoutes === row.name) routeDetails = details
      } catch(e) { expandedRoutes = null; actionError(e.message) }
    }
  }
  export let locationFilter = ''
  export let directoryRows = []
  let directoryFailed = false
  const undeliveredPrompts = pilot ? managedPrompts : localPrompts
  const starts = new AbortController()
  let refreshDirectory
  let stopDirectory
  let link = window.location.hash
  $: if (!directoryOnly && link.startsWith('#session=') && workerID != null && !loading && !loadFailed) {
    const target = linkedSession(link, workerID, sessions)
    history.replaceState(history.state, '', location.pathname + location.search)
    link = ''
    if (target) selectSession(target)
    else error = 'This session is no longer available on this worker.'
  }

  // Local loading, draft pruning and mutations always use the local array.
  // An unreachable directory must never delay the normal list.
  $: if (directoryEnabled && !stopDirectory) stopDirectory = watchDirectory()
  onDestroy(() => stopDirectory?.())

  function watchDirectory() {
    let request
    let pendingRefresh = false
    let disposed = false
    if (sidebarActions) window.addEventListener('devx:row',applyChange)
    async function refresh() {
      if (disposed || document.hidden) return
      if (request) {
        pendingRefresh = true
        return
      }
      request = new AbortController()
      const timeout = setTimeout(() => request.abort(), 15000)
      try {
        remote = mergeChanges(await readDirectory(workerID, request.signal, pilot))
        activityNow = Date.now()
        directoryFailed = false
      } catch {
        directoryFailed = true
        remote = remote.map(row => ({ ...row, online: false, href: '', working_since: null }))
      } finally {
        if (directoryOnly) loading = false
        clearTimeout(timeout)
        request = null
        if (pendingRefresh && !disposed) {
          pendingRefresh = false
          refresh()
        }
      }
    }
    refreshDirectory = refresh
    if (initialDirectory?.sessions) {
      remote = mergeChanges(parseDirectoryPage(initialDirectory, workerID, pilot))
      activityNow = Date.now()
      directoryFailed = false
      if (directoryOnly) loading = false
      if (initialDirectory.next_cursor) refresh()
    } else {
      refresh()
    }
    let pollTicks = 0
    const timer = setInterval(() => {
      pollTicks++
      if (pilot && pilotEventsConnected.get() && pollTicks % 4 !== 0) return
      refresh()
    }, 15000)
    if (pilot) window.addEventListener('devx:pilot-directory', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      disposed = true
      pendingRefresh = false
      request?.abort()
      clearInterval(timer)
      if (pilot) window.removeEventListener('devx:pilot-directory', refresh)
      window.removeEventListener('devx:row',applyChange)
      document.removeEventListener('visibilitychange', refresh)
    }
  }
  let staleSummary = null
  let staleReviewSummary = null
  let loading = true
  let showNewSession = false
  let error = ''
  let searchQuery = ''
  let selectedSessionName = null
  let searchFocused = false   // true while the filter input has focus
  let searchInputEl
  let expandedRoutes = null  // session.name whose routes are shown
  let pendingDelete = null   // session.name awaiting second-click confirmation
  let deletingSessions = {}  // session.name -> true while backend deletion is running
  let cleanupMessage = ''
  let editingName = null     // session.name being renamed
  let editValue = ''         // current text input value
  let showStaleReview = false
  let staleReviewLoading = false
  let pruningStale = false
  let pendingPruneStale = false
  let showStatusHelp = false
  let sessionView = loadSessionView()
  let pendingPins = {}
  let pendingDone = {}
  // Folding Pinned away brings Recent up. A search always shows matches.
  let pinnedFolded = loadPinnedFolded()
  function togglePinned() {
    pinnedFolded = !pinnedFolded
    savePinnedFolded(localStorage, pinnedFolded)
  }
  let openShelf = null       // 'working' | 'background' | 'done' | null; one shelf open at a time
  let liveMessage = ''
  let activityNow = Date.now()
  // Sessions started from a prompt that are not ready yet, newest first:
  // { name, title, prompt, project, open, error }. A failed one stays until
  // retried or dismissed, so a typed prompt is never lost.
  let startingSessions = []
  let newSessionInitial = {} // what the start box opens with
  let destroyed = false
  // Actions in flight; list reloads wait for them (see mutate).
  let pendingMutations = 0
  // Whether the error on screen came from loading the list, so a later
  // successful load may clear it. An action's error stays until dismissed.
  let loadFailed = false

  // Hover/focus prewarm with a short debounce so list scanning doesn't fire a
  // request per row. Prewarm is read-only with respect to tmux (it only starts
  // ttyd for sessions whose tmux already exists) and the backend enforces a
  // global cap, so over-triggering is bounded and harmless.
  const PREWARM_DEBOUNCE_MS = 150
  let prewarmTimer = null
  let prewarmRequested = new Set()

  function schedulePrewarm(target) {
    clearTimeout(prewarmTimer)
    if (target && typeof target === 'object') {
      if (pilot && target.online && onPrewarm) {
        prewarmTimer = setTimeout(() => onPrewarm(target, false), PREWARM_DEBOUNCE_MS)
      }
      return
    }
    prewarmTimer = setTimeout(() => firePrewarm(target), PREWARM_DEBOUNCE_MS)
  }

  function cancelPrewarm() {
    clearTimeout(prewarmTimer)
    prewarmTimer = null
  }

  function firePrewarm(name) {
    if (prewarmRequested.has(name)) return
    prewarmRequested.add(name)
    prewarmTerminal(name)
      .then(status => markPrewarmed(name, !!status?.ready))
      .catch(() => { prewarmRequested.delete(name) })
    // Allow re-prewarm after the idle timeout would have reaped the instance.
    setTimeout(() => prewarmRequested.delete(name), 60_000)
  }

  const colorMap = {
    red: '#ef4444', blue: '#3b82f6', green: '#22c55e', yellow: '#eab308',
    purple: '#a855f7', orange: '#f97316', pink: '#ec4899', cyan: '#06b6d4', gray: '#64748b',
  }
  function startRename(session) {
    editingName = session.name
    editValue = session.display_name || session.name
  }

  // Focus the rename box with the old name selected. The autofocus attribute
  // does nothing while another control, such as the rename button, has focus.
  function focusAndSelect(node) {
    tick().then(() => { node.focus(); node.select() })
  }

  // The first click of a double-click opens the session, which moves its row to
  // the top, so the second click lands on whatever took its place. Match the
  // two clicks by time and position, not by row, and rename the first one's.
  // Whatever is there now must not get the click: it could be Done or Delete.
  const DOUBLE_CLICK_MS = 500
  const DOUBLE_CLICK_PX = 6
  let lastTitleClick = null // { name, at, x, y }
  function handleTitleClick(event, session) {
    // A click made by the keyboard has detail 0 and no position.
    lastTitleClick = event.detail
      ? { name: session.name, at: event.timeStamp, x: event.clientX, y: event.clientY }
      : null
    selectSession(session)
  }
  // The owner scrolled, so the next click is meant for what is there now. Not
  // the scroll event: the row moving can fire that by itself.
  function forgetTitleClick() { lastTitleClick = null }
  function catchSecondClick(event) {
    const first = lastTitleClick
    lastTitleClick = null
    if (!first || !event.detail || event.timeStamp - first.at > DOUBLE_CLICK_MS) return
    if (Math.abs(event.clientX - first.x) > DOUBLE_CLICK_PX || Math.abs(event.clientY - first.y) > DOUBLE_CLICK_PX) return
    const session = rows.find(item => item.name === first.name && editable(item))
    if (!session) return
    event.preventDefault()
    event.stopPropagation()
    startRename(session)
  }

  async function submitRename(session) {
    const newName = editValue.trim()
    try {
      if (session.remote) await sidebarActions.changeSession(session.name,'rename',newName)
      else if (newName === '' || newName === session.name) {
        await renameSession(session.name, null)  // clear
      } else {
        await renameSession(session.name, newName)
      }
      await load({ background: true })
    } catch (e) {
      actionError(e.message)
    }
    editingName = null
  }

  function cancelRename() {
    editingName = null
  }

  const SESSIONS_CACHE_KEY = 'devx_sessions_cache_v1'
  let mounted = false
  let bootstrapApplied = false
  $: if (mounted && !directoryOnly && !bootstrapPending && !bootstrapApplied) {
    bootstrapApplied = true
    if (initialLoad?.sessions) {
      applySessionData(initialLoad, performance.now())
      loading = false
    } else {
      load()
    }
  }

  function applySessionData(data, requestedAt) {
    if (loadFailed) { error = ''; loadFailed = false }
    sessions = data.sessions || []
    // Safe here specifically because GET /api/sessions returns every session
    // (session.LoadSessions() with no filter/pagination) — never a partial or
    // recent-only view. If that ever changes, this prune call must move to
    // wherever the client next holds a truly complete session list.
    pruneComposerSessions(sessions.map(s => s.name))
    // A prompt waiting for a session that is still being created must survive.
    undeliveredPrompts.prune([...sessions.map(s => s.name), ...startingSessions.map(s => s.name)])
    // Sessions this list is itself creating or deleting may be missing
    // without having been closed elsewhere.
    onSessionsLoaded?.(sessions, [...Object.keys(deletingSessions), ...startingSessions.filter(s => !s.error).map(s => s.name)], requestedAt)
    staleSummary = data.stale_summary || null
    if (!showStaleReview) staleReviewSummary = null
    try {
      sessionStorage.setItem(SESSIONS_CACHE_KEY, JSON.stringify({ sessions, stale_summary: staleSummary }))
    } catch { /* ignore quota errors */ }
  }

  let loadRequestID = 0
  async function load({ background = false } = {}) {
    if (directoryOnly) return refreshDirectory?.()
    const requestID = ++loadRequestID
    const requestedAt = performance.now()
    if (!background) loading = true
    // A background reload follows every action and every poll. It must not
    // wipe the message an action just put up ("Too late to undo"); only a
    // load the owner asked for, or a load error of its own, replaces it.
    if (!background) { error = ''; loadFailed = false }
    try {
      const data = await listSessionsWithSummary()
      if (requestID !== loadRequestID) return
      // While an action is in flight its optimistic change is the truth; a
      // poll that read the server before the write landed would undo it.
      if (pendingMutations > 0) return
      applySessionData(data, requestedAt)
    }
    catch (e) { if (requestID === loadRequestID) { error = e.message; loadFailed = true } }
    finally { if (requestID === loadRequestID) loading = false }
  }

  // announce reads a message to a screen reader. The region is emptied first,
  // so the same message twice in a row is spoken twice.
  async function announce(message) {
    liveMessage = ''
    await tick()
    liveMessage = message
  }

  // actionError shows an action's failure. Unlike a load error it is not
  // cleared by the next good poll, and there is nothing to retry.
  function actionError(message) {
    error = message
    loadFailed = false
    announce(message)
  }

  // mutate runs one optimistic action: polls are held off while it is in
  // flight, and a failure puts back only what this action changed.
  async function mutate(name, optimistic, request, failure) {
    const before = sessions.find(item => item.name === name)
    const changed = optimistic(before || { name })
    loadRequestID++
    pendingMutations++
    sessions = sessions.map(item => item.name === name ? { ...item, ...changed } : item)
    try {
      const result = await request()
      // Another action's error stays until the owner dismisses it.
      return { ok: true, result }
    } catch (e) {
      // Restore only the fields this action touched, on this session.
      const restore = Object.fromEntries(Object.keys(changed).map(key => [key, before?.[key]]))
      sessions = sessions.map(item => item.name === name ? { ...item, ...restore } : item)
      actionError(e.message || failure)
      return { ok: false }
    } finally {
      pendingMutations--
    }
  }

  function openNewSession() { showNewSession = true }

  // Open the start box on a handoff, for the owner to check and start. With no
  // artifact given (the sidebar's review button), the waiting one is looked up.
  export let handoffRequest = null // { session, artifact } from the artifact pane
  $: if (handoffRequest) reviewHandoff(handoffRequest.session, handoffRequest.artifact)
  async function reviewHandoff(sessionName, artifact = null) {
    try {
      if (!artifact) artifact = waitingHandoff(await listArtifacts(sessionName))
      if (!artifact) throw new Error('That handoff was already started or removed')
      const prompt = await getArtifactText(artifact)
      if (destroyed) return
      newSessionInitial = startFromHandoff(sessionName, artifact, prompt)
      showNewSession = true
    } catch (e) {
      actionError(e.message || 'Could not open the handoff')
    }
  }

  // Closing the dialog never throws a prompt away: a failed start being
  // retried stays in the Starting list until a new start replaces it.
  function closeNewSession() {
    showNewSession = false
    newSessionInitial = {}
    retryingStart = null
  }

  // The dialog closes as soon as the server has named the session. This
  // follows the rest: wait for the worktree, open it if asked, then report
  // what happened to the first prompt.
  async function handleStarted(event) {
    const start = { ...event.detail, title: event.detail.display_name || event.detail.name, error: '' }
    // A retry that got this far replaces the failed start it came from.
    // A folder review started from the box leaves the retry in it pending.
    const replaced = start.aside ? null : retryingStart
    if (!start.aside) retryingStart = null
    startingSessions = [start, ...startingSessions.filter(s => s.name !== start.name && s.name !== replaced)]
    liveMessage = `Starting ${start.title}`
    // Held from now, so a reload during the start can still hand it back.
    if (replaced) undeliveredPrompts.clear(replaced)
    if (start.prompt) undeliveredPrompts.hold(start.name, start.prompt, { title: start.title, again: start.again })
    // Where the owner was when they pressed start. If they have moved on by
    // the time the session is ready, it is offered instead of opened.
    const startedFrom = activeSessionName
    let delivery
    if (start.remote) {
      // Creation and layout review already succeeded. Never offer to
      // create another worktree if startup or prompt delivery fails.
      delivery = await start.launch(starts.signal, () => undeliveredPrompts.clear(start.name))
    } else try {
      await waitForSessionCreate(start.name)
    } catch (e) {
      // Only the server saying the create failed is a failure. Otherwise this
      // page lost track of it; if the session is there, it was made, and
      // "edit and retry" would make a second one.
      if (!e?.createFailed) {
        await load({ background: true })
        if (destroyed) return
        if (sessions.some(s => s.name === start.name)) {
          startingSessions = startingSessions.filter(s => s.name !== start.name)
          watchFirstPrompt(start)
          return
        }
      }
      startingSessions = startingSessions.map(s => s.name === start.name ? { ...s, error: e.message || 'could not create the session' } : s)
      undeliveredPrompts.fail(start.name, e.message || 'could not create the session')
      liveMessage = `Could not start ${start.title}`
      // The session may exist half-made; show it if so.
      load({ background: true })
      return
    }
    if (destroyed) return
    startingSessions = startingSessions.filter(s => s.name !== start.name)
    if (!start.remote) await load({ background: true })
    if (destroyed) return
    const sess = start.remote ? { remote: true, name: start.name, href: start.href } :
      sessions.find(s => s.name === start.name) || { name: start.name, display_name: start.title }
    if (start.open && activeSessionName !== start.name) {
      if (activeSessionName === startedFrom && !showNewSession) selectSession(sess)
      else offerReady(sess, start.title)
    }
    watchFirstPrompt(start, delivery)
  }

  // Sessions that became ready after the owner moved on: say so, with a way
  // in. One offer per session, newest first; each goes once the owner opens
  // that session some other way, or dismisses it.
  let readyOffers = []
  function offerReady(sess, title) {
    readyOffers = [{ session: sess, title }, ...readyOffers.filter(offer => offer.session.name !== sess.name)]
    announce(`${title} is ready`)
  }
  function dismissReady(name) {
    readyOffers = readyOffers.filter(offer => offer.session.name !== name)
  }
  function openReady(offer) {
    dismissReady(offer.session.name)
    selectSession(sessions.find(s => s.name === offer.session.name) || offer.session)
  }
  $: if (activeSessionName && readyOffers.some(offer => offer.session.name === activeSessionName)) dismissReady(activeSessionName)

  // If DevX could not hand the prompt to the agent, put it in that session's
  // composer so it is one keypress from sent, and say so. When DevX does not
  // know what happened, keep asking for a while: if the server sends it after
  // all, the composer copy is taken back out.
  async function watchFirstPrompt(start, delivery) {
    if (delivery?.state === 'recorded') {
      showNotice(start.title + ': ' + delivery.message, 12_000)
      refreshDirectory?.()
      return
    }
    let files // where the server saved the prompt's files, once handed back
    const status = await followFirstPrompt({
      getStatus: () => start.remote ? delivery : getStartStatus(start.name),
      // Longer than the server's own wait for the agent (90 s plus settling).
      deadline: 150_000,
      lateFor: 10 * 60_000,
      isCancelled: () => destroyed,
      onHandBack(status, known) {
        files = status.files
        undeliveredPrompts.set(start.name, start.prompt, { unconfirmed: !known, files })
        const lost = start.again?.fileCount && !files?.length ? ' The attached files are not with it: add them again.' : ''
        const why = known
          ? status.message
          : 'DevX could not confirm the prompt was sent. Check the session; the prompt is in the composer.'
        showNotice(`${start.title}: ${why || 'the prompt was not sent. It is in the composer.'}${lost}`, 12_000)
        load({ background: true })
      },
      onLateSent() {
        // The composer takes it back out, unless the owner has edited it.
        undeliveredPrompts.retract(start.name, start.prompt, { files })
        showNotice(`${start.title}: the prompt reached the agent after all.`, 12_000)
        load({ background: true })
      },
    })
    if (!status) return
    if (status.state === 'sent') {
      undeliveredPrompts.clear(start.name)
      load({ background: true })
    } else if (status.state === 'skipped') {
      undeliveredPrompts.clear(start.name)
      showNotice(`${start.title}: ${status.message || 'the session already had this prompt, so it was not sent again.'}`, 12_000)
      load({ background: true })
    }
  }

  // After a reload, a start this tab was following: wait for the session to
  // exist first, as before the reload, then for the prompt.
  async function resumeStart(held) {
    const start = { ...held, title: held.title || held.name }
    try {
      await waitForSessionCreate(held.name)
    } catch (e) {
      if (destroyed) return
      if (e?.createFailed) {
        // The create failed: nothing was sent. Offer the prompt for a retry.
        undeliveredPrompts.fail(held.name, e.message || 'could not create the session')
        startingSessions = [{ ...start, error: e.message || 'could not create the session' }, ...startingSessions]
        return
      }
      // Lost track of it; whatever the server knows is checked below.
    }
    if (destroyed) return
    load({ background: true })
    watchFirstPrompt(start)
  }

  // The failed start stays listed until the retry succeeds, so closing the
  // dialog by accident cannot lose the prompt.
  let retryingStart = null
  function retryStart(start) {
    retryingStart = start.name
    newSessionInitial = start.again || { prompt: start.prompt }
    showNewSession = true
  }

  function dismissStart(start) {
    undeliveredPrompts.clear(start.name)
    startingSessions = startingSessions.filter(s => s.name !== start.name)
  }

  const POLL_INTERVAL = 5000

  onMount(() => {
    if (directoryOnly) {
      if (!managedStart) return
      // The page owned delivery up to the point chat recorded a request.
      // A reload can only offer the held text, never rerun the launch.
      for (const held of undeliveredPrompts.pending()) {
        watchFirstPrompt({ ...held, remote:true }, { state:'unknown' })
      }
      return () => {
        destroyed = true
        starts.abort()
        clearTimeout(noticeTimer)
      }
    }
    try {
      const cached = JSON.parse(sessionStorage.getItem(SESSIONS_CACHE_KEY) || 'null')
      if (Array.isArray(cached?.sessions) && cached.sessions.length) {
        sessions = cached.sessions
        staleSummary = cached.stale_summary || null
        loading = false
      }
    } catch { /* ignore invalid cache */ }
    mounted = true
    if (!bootstrapPending && !bootstrapApplied) {
      bootstrapApplied = true
      if (initialLoad?.sessions) {
        applySessionData(initialLoad, performance.now())
        loading = false
      } else {
        load()
      }
    }
    // Starts that failed before a reload, still waiting for a retry.
    startingSessions = undeliveredPrompts.failures().map(start => ({ ...start, title: start.title || start.name }))
    // Starts this tab was following before a reload: find out how each ended.
    for (const held of undeliveredPrompts.pending()) resumeStart(held)

    // Poll for session changes (e.g. new sessions created in the terminal).
    // Background polls skip the loading spinner to avoid flickering the list.
    // Pauses when the tab is hidden to avoid unnecessary requests.
    let pollTimer = null
    const activityTimer = setInterval(() => { activityNow = Date.now() }, 60_000)
    function startPolling() {
      pollTimer = setInterval(() => { if (!document.hidden) load({ background: true }) }, POLL_INTERVAL)
    }
    function handleVisibilityChange() {
      if (!document.hidden) load({ background: true }) // immediate refresh when tab becomes visible
    }
    startPolling()
    document.addEventListener('visibilitychange', handleVisibilityChange)

    window.addEventListener('devx:focusSessionList', focusSearch)
    window.addEventListener('devx:newSession', openNewSession)
    return () => {
      destroyed = true
      clearTimeout(undoTimer)
      clearTimeout(noticeTimer)
      clearInterval(pollTimer)
      clearInterval(activityTimer)
      clearTimeout(prewarmTimer)
      document.removeEventListener('visibilitychange', handleVisibilityChange)
      window.removeEventListener('devx:focusSessionList', focusSearch)
      window.removeEventListener('devx:newSession', openNewSession)
    }
  })

  function focusSearch() {
    // Start nav cursor at the active session so arrows move from a known position
    if (displayOrdered.some(s => s.name === activeSessionName)) selectedSessionName = activeSessionName
    searchInputEl?.focus()
    searchInputEl?.select()
  }

  $: directoryRows = remote
  $: hasBoat = pilot && remote.some(row=>managedBoat(row.worker))
  $: locations = [...new Set([workerID, ...remote.map(row => row.worker)].filter(Boolean))].sort()
  $: if (locationFilter && !loading && !directoryFailed && !(hasBoat && locationFilter===boatGroup) && !locations.includes(locationFilter)) locationFilter = ''
  $: showLocal = !locationFilter || locationFilter === workerID
  $: launching = new Set(startingSessions.filter(start => start.remote).map(start => start.name))
  $: rows = [
    ...(showLocal ? (workerID ? sessions.map(s => ({ ...s, worker: workerID })) : sessions) : []),
    ...remote.filter(s => !launching.has(s.name) && locationMatches(locationFilter,s.worker)),
  ]
  $: if (pilot && !loading && !directoryFailed && onSessionsLoaded) onSessionsLoaded(rows)
  $: sidebar = buildSidebar(rows, searchQuery, sessionView, { activeSessionName })
  // A start whose session is already in the list is shown once, as that row.
  // A failed start stays in Starting so its prompt can be retried.
  $: listedNames = new Set(sessions.map(item => item.name))
  $: visibleStarting = startingSessions.filter(start => start.remote
    ? locationMatches(locationFilter,start.worker)
    : showLocal && (start.error || !listedNames.has(start.name)))
  $: sections = sidebar.sections
  $: shelves = sidebar.shelves
  $: openShelfSessions = shelves.find(shelf => shelf.kind === openShelf)?.sessions || []
  // Keyboard order follows what is on screen: the list, then the open shelf.
  $: hidePinned = pinnedFolded && searchQuery.trim() === ''
  // Rows folded away are skipped by the arrow keys too.
  $: displayOrdered = [...sections.filter(section => !(hidePinned && section.kind === 'pinned')).flatMap(section => section.sessions), ...openShelfSessions]
  $: selectedIndex = Math.max(0, displayOrdered.findIndex(s => s.name === selectedSessionName))

  // Immediate background reload when parent bumps refreshTrigger (e.g. on SSE flag event)
  let _prevTrigger = refreshTrigger
  $: if (refreshTrigger !== _prevTrigger) { _prevTrigger = refreshTrigger; load({ background: true }) }

  // Keep keyboard selection keyed by session identity as filtering/reordering occurs.
  $: if (displayOrdered.length && !displayOrdered.some(s => s.name === selectedSessionName)) {
    selectedSessionName = displayOrdered[0].name
  }

  // Only show the keyboard cursor highlight while the search box is in use.
  // When idle, only the cyan activeSession highlight shows — no competing states.
  $: showKbCursor = searchFocused || searchQuery.length > 0

  function selectSession(sess) {
    if (sess.remote) {
      if (!sess.href) return
      selectedSessionName = sess.name
      window.location.assign(sess.href)
      return
    }
    markSwitchStart(sess.name)
    // Clear the filter so the full list reappears after switching
    searchQuery = ''
    selectedSessionName = sess.name
    onOpenTerminal(sess)
  }

  function handleKeydown(e) {
    // A mounted but hidden mobile sidebar must not consume chat keystrokes.
    if (pilot && !searchInputEl?.getClientRects().length) return
    if (pilot && e.target?.closest?.('[role="dialog"], [role="region"]')) return
    // True if focused on something other than our own search box
    const inOtherInput = (document.activeElement?.tagName === 'INPUT'
      || document.activeElement?.tagName === 'TEXTAREA'
      || !!document.activeElement?.closest?.('[contenteditable]'))
      && document.activeElement !== searchInputEl
    const inOtherControl = !!e.target?.closest?.('button, a, select, [contenteditable="true"], [data-banner-scroll]')

    // Arrow keys and Enter work even while search is focused (combobox pattern),
    // but never override a focused row/view/action control.
    if (e.key === 'ArrowDown' && !inOtherInput && !inOtherControl) {
      e.preventDefault()
      const next = displayOrdered[Math.min(selectedIndex + 1, displayOrdered.length - 1)]
      if (next) { selectedSessionName = next.name; if (!next.remote) schedulePrewarm(next.name); else if (pilot && next.online && onPrewarm) schedulePrewarm(next) }
    } else if (e.key === 'ArrowUp' && !inOtherInput && !inOtherControl) {
      e.preventDefault()
      const next = displayOrdered[Math.max(selectedIndex - 1, 0)]
      if (next) { selectedSessionName = next.name; if (!next.remote) schedulePrewarm(next.name); else if (pilot && next.online && onPrewarm) schedulePrewarm(next) }
    } else if (e.key === 'Enter' && !inOtherInput && !inOtherControl) {
      // Not on a held key, and not while an input method is composing: a
      // repeat or a candidate-confirming Enter must never open a session.
      if (e.repeat || e.isComposing || e.keyCode === 229) return
      if (displayOrdered[selectedIndex]) selectSession(displayOrdered[selectedIndex])
    } else if (e.shiftKey && (e.key === 'p' || e.key === 'P') && !inOtherInput && !inOtherControl && document.activeElement !== searchInputEl && document.activeElement?.tagName !== 'SELECT') {
      e.preventDefault()
      if (displayOrdered[selectedIndex] && editable(displayOrdered[selectedIndex])) handlePin(displayOrdered[selectedIndex], true)
    } else if ((e.key === 'u' || e.key === 'U') && !e.metaKey && !e.ctrlKey && !e.altKey && !inOtherInput && !inOtherControl && document.activeElement !== searchInputEl) {
      e.preventDefault()
      window.dispatchEvent(new CustomEvent('devx:showUsage'))
    } else if (e.key === 'Escape' && snoozeMenuFor) {
      closeSnoozeMenu()
    } else if (e.key === 'Escape') {
      searchQuery = ''
      searchInputEl?.blur()
    } else if (e.key === '/' && !inOtherInput && document.activeElement !== searchInputEl) {
      e.preventDefault()
      focusSearch()
    } else if (e.ctrlKey && e.shiftKey && (e.key === 's' || e.key === 'S')) {
      e.preventDefault()
      focusSearch()
    } else if (e.ctrlKey && e.shiftKey && (e.key === 'c' || e.key === 'C')) {
      e.preventDefault()
      if ((!directoryOnly || managedStart) && !showNewSession) showNewSession = true
    }
  }

  function setSessionView(value) {
    sessionView = value
    saveSessionView(localStorage, value)
  }

  async function handlePin(session, restorePinFocus = false) {
    if (pendingPins[session.name]) return
    liveMessage = ''
    await tick()
    const nextPinned = !session.pinned
    // Supersede any poll that started before this mutation so stale server data
    // cannot overwrite the optimistic state.
    loadRequestID++
    pendingMutations++
    selectedSessionName = session.name
    pendingPins = { ...pendingPins, [session.name]: true }
    sessions = sessions.map(item => item.name === session.name ? { ...item, pinned: nextPinned } : item)
    let saved = false
    try {
      if (session.remote) await sidebarActions.changeSession(session.name,nextPinned?'pin':'unpin')
      else if (nextPinned) await pinSession(session.name)
      else await unpinSession(session.name)
      saved = true
      liveMessage = `${nextPinned ? 'Pinned' : 'Unpinned'} ${session.display_name || session.name}`
    } catch (e) {
      sessions = sessions.map(item => item.name === session.name ? { ...item, pinned: !nextPinned } : item)
      actionError(e.message || `Couldn't ${nextPinned ? 'pin' : 'unpin'} session`)
    } finally {
      pendingMutations--
      if (saved) await load({ background: true })
      const next = { ...pendingPins }
      delete next[session.name]
      pendingPins = next
      if (restorePinFocus) {
        await tick()
        const escaped = typeof CSS !== 'undefined' && CSS.escape ? CSS.escape(session.name) : session.name
        document.querySelector(`[data-pin-session="${escaped}"]`)?.focus()
      }
    }
  }

  // Done files the session on the Done shelf; its worktree, branch and tmux
  // stay. Reopen brings it back to Recent.
  // Mark done, Dismiss and Snooze are one click, so each can be taken back for
  // a few seconds: { label, message, undo }. undo() resolves to whether the
  // session was put back. Only the latest is offered.
  const UNDO_SECONDS = 5
  // The server keeps an undo for 15 seconds. Holding the bar open with the
  // pointer or focus never goes past this, so Undo never just says "too late".
  const UNDO_MAX_SECONDS = 13
  let undoOffer = null
  let undoTimer = null
  let undoButtonEl = null
  let undoHeld = false   // pointer or focus is on the bar: do not take it away
  // A keyboard action moves focus to Undo while the key is still down. Undo
  // ignores that key, its repeats and a second tap straight after, until the
  // key has been let go and a moment has passed.
  let undoArmedAt = 0
  let undoAwaitingKeyup = false
  // Whether Enter or Space is down right now, anywhere on the page. Read when
  // focus reaches Undo: a quick press is often over before the server answers,
  // and then there is no release to wait for.
  let activationKeyDown = false
  function trackActivationKey(event) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    activationKeyDown = event.type === 'keydown'
    if (event.type === 'keyup' && undoAwaitingKeyup) { undoAwaitingKeyup = false; undoArmedAt = Date.now() }
  }

  function armUndoTimer(seconds = UNDO_SECONDS) {
    clearTimeout(undoTimer)
    undoTimer = setTimeout(() => {
      const expired = !undoOffer || Date.now() - undoOffer.offeredAt >= UNDO_MAX_SECONDS * 1000
      if (undoHeld && !expired) armUndoTimer(1)
      else expireUndo()
    }, seconds * 1000)
  }

  // expireUndo takes the bar away. If focus was on it, it goes back into the
  // list rather than to the page.
  function expireUndo() {
    const hadFocus = !!undoButtonEl && document.activeElement === undoButtonEl
    clearUndoOffer()
    if (hadFocus) tick().then(() => (displayOrdered.length ? focusRow(selectedSessionName || displayOrdered[0].name) : searchInputEl?.focus()))
  }

  // focusRow moves keyboard focus to a session's row, wherever it now is.
  async function focusRow(name) {
    await tick()
    const escaped = typeof CSS !== 'undefined' && CSS.escape ? CSS.escape(name) : name
    const row = document.querySelector(`[data-session-row="${escaped}"]`)
    if (row) { selectedSessionName = name; row.focus() }
    else searchInputEl?.focus()
  }

  // Whether moving focus now would pull it away from something the owner
  // went on to: only when it is on the page itself, or still in this list.
  function focusIsOurs() {
    const active = document.activeElement
    if (showNewSession || snoozeMenuFor) return false
    return !active || active === document.body || (!!active.closest?.('[data-session-sidebar]') && active !== searchInputEl)
  }

  function handleUndoKeydown(event) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    if (event.repeat || undoAwaitingKeyup || Date.now() - undoArmedAt < 400) event.preventDefault()
  }
  function handleUndoKeyup() {
    if (undoAwaitingKeyup) { undoAwaitingKeyup = false; undoArmedAt = Date.now() }
  }
  onMount(() => {
    window.addEventListener('keydown', trackActivationKey, true)
    window.addEventListener('keyup', trackActivationKey, true)
    window.addEventListener('blur', () => { activationKeyDown = false })
    return () => {
      window.removeEventListener('keydown', trackActivationKey, true)
      window.removeEventListener('keyup', trackActivationKey, true)
    }
  })

  // offerUndo shows the Undo bar for an action that just succeeded and tells
  // a screen reader about it. Focus moves to Undo when the action was taken
  // from the keyboard, so it is one keypress away and a held Enter lands on
  // nothing that opens a session.
  async function offerUndo(session, message, undo, keyboard) {
    clearTimeout(undoTimer)
    undoOffer = null
    undoHeld = false
    announce(undo ? `${message}. Undo available.` : message)
    if (!undo) {
      if (keyboard && focusIsOurs()) focusRow(session.name)
      return
    }
    undoOffer = { name: session.name, label: session.display_name || session.name, message, undo, offeredAt: Date.now() }
    armUndoTimer()
    if (keyboard && focusIsOurs()) {
      undoAwaitingKeyup = activationKeyDown
      undoArmedAt = Date.now()
      await tick()
      undoButtonEl?.focus()
    }
  }

  function clearUndoOffer() {
    clearTimeout(undoTimer)
    undoOffer = null
    undoHeld = false
  }

  // serverUndo turns the token an action returned into an undo callback.
  function serverUndo(session, result) {
    if (!result?.undo) return null
    if (session.remote) return async () => (await sidebarActions.changeSession(session.name,'undo',result.undo)).restored
    return async () => (await undoSessionAction(session.name, result.undo)).restored
  }

  async function handleUndo(event) {
    const offer = undoOffer
    if (!offer) return
    // A keyboard click while the key that took the action is still in play.
    if (fromKeyboard(event) && (undoAwaitingKeyup || Date.now() - undoArmedAt < 400)) return
    const keyboard = fromKeyboard(event)
    clearUndoOffer()
    loadRequestID++
    pendingMutations++
    try {
      if (await offer.undo()) announce(`Undone: ${offer.label}`)
      else showNotice(`${offer.label} changed in the meantime, so nothing was undone.`)
    } catch (e) {
      actionError(e.message || "Couldn't undo")
    } finally {
      pendingMutations--
    }
    await load({ background: true })
    if (keyboard && focusIsOurs()) focusRow(offer.name)
  }

  // A keyboard activation reports detail 0; a pointer click reports 1 or more.
  const fromKeyboard = event => !!event && event.detail === 0

  // Snooze: the row's moon button opens the choices for that session.
  let snoozeMenuFor = null
  let snoozeOptions = []
  let snoozeOpener = null

  function toggleSnoozeMenu(session, event) {
    if (snoozeMenuFor === session.name) { closeSnoozeMenu(); return }
    snoozeOpener = event?.currentTarget || null
    snoozeMenuFor = session.name
    snoozeOptions = snoozeChoices(new Date())
  }

  // Closing without choosing returns focus to the button that opened the menu.
  function closeSnoozeMenu() {
    snoozeMenuFor = null
    snoozeOpener?.focus?.()
    snoozeOpener = null
  }

  async function handleSnooze(session, option, event) {
    const label = session.display_name || session.name
    const keyboard = fromKeyboard(event)
    // "1 hour" counts from now; the other choices mean the time the menu showed.
    const until = snoozeUntil(option, new Date())
    snoozeMenuFor = null
    snoozeOpener = null
    if (!until) { showNotice('That time has passed. Pick another.'); return }
    const outcome = await mutate(session.name,
      () => ({ snoozed_until: until.toISOString(), done_at: null }),
      () => session.remote ? sidebarActions.changeSession(session.name,'snooze',until.toISOString()) : snoozeSession(session.name, until), "Couldn't snooze")
    if (!outcome.ok) return
    await load({ background: true })
    await offerUndo(session, `Snoozed ${label} ${snoozeLabel(until.toISOString())}`, serverUndo(session, outcome.result), keyboard)
  }

  async function handleWake(session, event) {
    clearUndoOffer()
    const keyboard = fromKeyboard(event)
    const outcome = await mutate(session.name, () => ({ snoozed_until: null }), () => session.remote ? sidebarActions.changeSession(session.name,'wake') : wakeSession(session.name), "Couldn't wake session")
    if (!outcome.ok) return
    announce(`Woke ${session.display_name || session.name}`)
    await load({ background: true })
    if (keyboard && focusIsOurs()) focusRow(session.name)
  }

  // Whether DevX continues this session when its provider quota is back.
  async function handleAutoResume(session) {
    const on = session.auto_resume === false
    const outcome = await mutate(session.name, () => ({ auto_resume: on }), () => setAutoResume(session.name, on), "Couldn't change auto-resume")
    if (!outcome.ok) return
    const label = session.display_name || session.name
    announce(on ? `${label} will continue when its quota is back` : `${label} will stay stopped`)
    await load({ background: true })
  }

  // bannerScroll lets the keyboard reach and scroll a banner whose text (the
  // argument) does not fit. One that fits is not a Tab stop.
  function bannerScroll(node, _text) {
    const sync = () => {
      if (node.scrollHeight > node.clientHeight) node.setAttribute('tabindex', '0')
      else node.removeAttribute('tabindex')
    }
    const observer = new ResizeObserver(sync)
    observer.observe(node)
    return { update: () => tick().then(sync), destroy: () => observer.disconnect() }
  }

  // showNotice puts up a passing message and reads it to a screen reader.
  let noticeTimer = null
  function showNotice(message, ms = 8000) {
    clearTimeout(noticeTimer)
    cleanupMessage = message
    announce(message)
    noticeTimer = setTimeout(() => { if (cleanupMessage === message) cleanupMessage = '' }, ms)
  }

  async function handleDone(session, event) {
    if (pendingDone[session.name]) return
    const done = !session.done_at
    const label = session.display_name || session.name
    const keyboard = fromKeyboard(event)
    pendingDone = { ...pendingDone, [session.name]: true }
    if (!done) clearUndoOffer()
    const outcome = await mutate(session.name,
      () => done ? { done_at: new Date().toISOString(), pinned: false, attention_flag: false, snoozed_until: null } : { done_at: null },
      () => session.remote ? sidebarActions.changeSession(session.name,done?'done':'reopen') : done ? markSessionDone(session.name) : reopenSession(session.name),
      `Couldn't ${done ? 'mark done' : 'reopen'} session`)
    const next = { ...pendingDone }
    delete next[session.name]
    pendingDone = next
    if (!outcome.ok) return
    await load({ background: true })
    if (done) await offerUndo(session, `Filed ${label} as Done`, serverUndo(session, outcome.result), keyboard)
    else await offerUndo(session, `Reopened ${label}`, null, keyboard)
  }

  // A session DevX filed by itself: "keep" reopens it and keeps it out of
  // automatic filing from now on.
  async function handleKeep(session, event) {
    const label = session.display_name || session.name
    const keyboard = fromKeyboard(event)
    const outcome = await mutate(session.name,
      () => ({ done_at: null, done_reason: '', auto_done: false }),
      () => keepSession(session.name),
      `Couldn't keep ${label}`)
    if (!outcome.ok) return
    await load({ background: true })
    await offerUndo(session, `Kept ${label}. It will not be filed automatically.`, null, keyboard)
  }

  // A question or permission stays until answered; this is the owner saying it no longer matters.
  async function handleDismiss(session, event) {
    const label = session.display_name || session.name
    const keyboard = fromKeyboard(event)
    const outcome = await mutate(session.name, () => ({ attention_flag: false }), () => session.remote ? sidebarActions.changeSession(session.name,'dismiss') : dismissSession(session.name), "Couldn't dismiss")
    if (!outcome.ok) return
    await load({ background: true })
    await offerUndo(session, `Dismissed ${label}`, serverUndo(session, outcome.result), keyboard)
  }

  function toggleShelf(kind) {
    openShelf = openShelf === kind ? null : kind
  }

  const sectionIcons = { open: 'caret', needs: 'bell', pinned: 'pin', recent: 'clock', working: 'bars', background: 'layers', snoozed: 'moon', done: 'ok', project: 'folder' }
  const reasonStyles = {
    turn_finished: { icon: 'ok', color: 'text-emerald-300' },
    question: { icon: 'help', color: 'text-amber-300' },
    permission: { icon: 'shield', color: 'text-amber-300' },
    error: { icon: 'alert', color: 'text-rose-300' },
    artifact: { icon: 'file', color: 'text-cyan-300' },
    review: { icon: 'reset', color: 'text-amber-300' },
    manual: { icon: 'bell', color: 'text-amber-300' },
  }

  async function handleCreated(event) {
    const created = event.detail || {}
    await load({ background: true })
    const sess = sessions.find(s => s.name === created.name) || created
    if (sess?.name) selectSession(sess)
  }

  // openFromRow opens a session from a click on its row's text, unless the
  // click was on a control inside the row or the row is being renamed.
  function openFromRow(event, session) {
    if (editingName === session.name) return
    if (event.target.closest?.('button, a, input, textarea, select, [role=group], [role=menu]')) return
    if (window.getSelection?.()?.toString()) return // selecting text to copy
    selectSession(session)
  }

  async function handleDelete(session) {
    if (deletingSessions[session.name]) return false
    // Two-click confirmation: first click arms the delete, second click fires it.
    // Click outside (blur/hover-leave) resets via the pendingDelete timeout below.
    if (pendingDelete !== session.name) {
      pendingDelete = session.name
      cleanupMessage = `Click again to delete ${session.display_name || session.name}${session.remote ? ' on ' + session.worker : ''}`
      // Auto-reset after 3 s so the UI doesn't stay in armed state indefinitely.
      setTimeout(() => {
        if (pendingDelete === session.name) {
          pendingDelete = null
          cleanupMessage = ''
        }
      }, 3000)
      return false
    }
    pendingDelete = null
    error = ''
    cleanupMessage = `Removing ${session.display_name || session.name}…`
    deletingSessions = { ...deletingSessions, [session.name]: true }
    const deletedIndex = displayOrdered.findIndex(item => item.name === session.name)
    const wasSelected = selectedSessionName === session.name
    try {
      if (session.remote) await sidebarActions.changeSession(session.name,'delete')
      else await deleteSession(session.name)
      cleanupMessage = `Removed ${session.display_name || session.name}; refreshing…`
      if (session.name === activeSessionName) onDeleteSession?.()
      await load()
      await tick()
      if (wasSelected && displayOrdered.length) {
        selectedSessionName = displayOrdered[Math.min(Math.max(deletedIndex, 0), displayOrdered.length - 1)].name
      }
      cleanupMessage = ''
      return true
    } catch (e) {
      actionError(e.message || 'Delete failed')
      cleanupMessage = ''
      return false
    } finally {
      const next = { ...deletingSessions }
      delete next[session.name]
      deletingSessions = next
    }
  }

  $: sessionByName = Object.fromEntries(sessions.map(s => [s.name, s]))
  $: reviewStatuses = staleReviewSummary?.statuses || []
  $: staleCleanStatuses = reviewStatuses.filter(s => s.category === 'stale-clean')
  $: staleNeedsReviewStatuses = reviewStatuses.filter(s => s.category === 'stale-needs-review' || s.category === 'broken')
  $: staleReviewCounts = staleReviewSummary || staleSummary || { clean: 0, needs_review: 0, broken: 0 }
  $: staleDisplayStatuses = [...staleCleanStatuses, ...staleNeedsReviewStatuses]
  $: hasStaleSessions = (staleReviewCounts.clean || 0) > 0 || (staleReviewCounts.needs_review || 0) > 0 || (staleReviewCounts.broken || 0) > 0















  function statusTitle(session) {
    const reasons = session.status?.reasons || session.stale?.reasons || []
    return [session.status?.label, ...reasons].filter(Boolean).join(': ')
  }

  function targetLabel(session) {
    if (session.gatepost?.enabled) return session.gatepost.bypass ? 'gatepost bypass' : 'gatepost'
    if (session.target_type === 'docker') return 'docker'
    if (session.target_type === 'gatepost') return 'gatepost'
    return 'host'
  }

  async function loadStaleReview() {
    staleReviewLoading = true
    error = ''
    try {
      const data = await getStaleSummary(staleSummary?.threshold_days)
      staleReviewSummary = data.stale_summary || null
      pendingPruneStale = false
    } catch (e) {
      actionError(e.message || 'Failed to load stale review')
    } finally {
      staleReviewLoading = false
    }
  }

  async function toggleStaleReview() {
    showStaleReview = !showStaleReview
    if (showStaleReview && !staleReviewSummary) await loadStaleReview()
  }

  async function handleMarkReviewed(status) {
    error = ''
    try {
      await markSessionReviewed(status.session_name)
      await load({ background: true })
      await loadStaleReview()
    } catch (e) {
      actionError(e.message || 'Failed to mark reviewed')
    }
  }

  async function handleDeleteStaleStatus(status) {
    const session = sessionByName[status.session_name] || { name: status.session_name }
    const deleted = await handleDelete(session)
    if (deleted) await loadStaleReview()
  }

  function handleRepairStaleStatus(status) {
    const session = sessionByName[status.session_name] || { name: status.session_name }
    onOpenTerminal(session)
  }

  async function handlePruneStaleClean() {
    if (staleCleanStatuses.length === 0 || pruningStale) return
    if (!pendingPruneStale) {
      pendingPruneStale = true
      setTimeout(() => { if (pendingPruneStale) pendingPruneStale = false }, 6000)
      return
    }
    pruningStale = true
    pendingPruneStale = false
    error = ''
    try {
      await pruneStaleCleanSessions(staleReviewSummary?.threshold_days || staleSummary?.threshold_days)
      if (staleCleanStatuses.some(s => s.session_name === activeSessionName)) onDeleteSession?.()
      await load()
      await loadStaleReview()
      pendingPruneStale = false
      showStaleReview = staleNeedsReviewStatuses.length > 0
    } catch (e) {
      actionError(e.message || 'Stale cleanup failed')
    } finally {
      pruningStale = false
    }
  }
</script>

<svelte:window on:keydown={handleKeydown} />

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div data-session-sidebar class="flex flex-col h-full bg-[#0e1522]" on:click|capture={catchSecondClick} on:wheel|passive={forgetTitleClick} on:touchmove|passive={forgetTitleClick}>

  <!-- Header -->
  <div class="flex items-center justify-between px-3.5 h-12 lg:h-11 border-b border-[#233044] shrink-0">
    <span class="text-cyan-300 font-mono font-bold text-sm tracking-widest">devx</span>
    {#if directoryOnly && !managedStart}
      <span class="text-xs text-[#9daec5]">Session directory</span>
    {:else}
    <button
      on:click={() => showNewSession = true}
      aria-label="New session"
      class="flex items-center gap-1.5 min-h-11 lg:min-h-0 lg:h-7 px-3 lg:px-2.5 rounded-md bg-cyan-400 text-[#06222b] text-xs font-sans font-semibold hover:bg-cyan-300 transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cyan-300"
    >
      <SidebarIcon name="plus" size={14} /><span class="font-sans">New</span>
    </button>
    {/if}
  </div>

  <!-- Search -->
  <div class="flex items-center gap-2 mx-3 mt-3 mb-1.5 px-2.5 h-11 lg:h-9 rounded-md border border-[#233044] bg-[#090e18] text-[#8597b2] focus-within:border-[#3498b7] shrink-0">
    <SidebarIcon name="search" size={15} />
    <input
      bind:this={searchInputEl}
      bind:value={searchQuery}
      aria-label="filter sessions"
      placeholder="Search all sessions"
      on:focus={() => searchFocused = true}
      on:blur={() => searchFocused = false}
      class="flex-1 self-stretch bg-transparent text-[#e9eff9] text-base lg:text-[13px] font-sans outline-none placeholder-[#8597b2] min-w-0"
    />
    {#if searchQuery}
      <button
        on:click={() => { searchQuery = ''; searchInputEl?.focus() }}
        aria-label="Clear search"
        class="grid place-items-center min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 -mr-2 lg:mr-0 text-[#8597b2] hover:text-white text-sm font-mono"
      >×</button>
    {:else}
      <kbd class="hidden lg:inline px-1.5 rounded border border-[#233044] text-[10px] font-mono text-[#8597b2]">/</kbd>
    {/if}
  </div>

  <!-- Session organization -->
  <div role="group" class="flex items-center gap-1 px-3 h-12 lg:h-8 border-b border-[#233044] shrink-0" aria-label="Session view">
    <span class="text-[10px] font-mono text-[#8597b2] mr-1">view</span>
    {#each [['recent', 'Recent'], ['projects', 'Projects']] as [value, label]}
      <button
        type="button"
        on:click={() => setSessionView(value)}
        aria-pressed={sessionView === value}
        disabled={loading}
        class="px-3 lg:px-2 min-h-11 lg:min-h-0 lg:h-6 text-[11px] lg:text-[10px] font-mono rounded-sm border transition-colors
          {sessionView === value ? 'text-cyan-300 border-cyan-800 bg-cyan-950/30' : 'text-[#8597b2] border-transparent hover:text-gray-200 hover:border-[#233044]'}"
      >{label}</button>
    {/each}
    {#if locations.length > 1 || (pilot && locations.length)}
      <select aria-label="Filter by location" bind:value={locationFilter} class="ml-auto min-w-0 max-w-[46%] h-11 lg:h-7 bg-[#0e1522] text-[11px] text-cyan-300">
        <option value="">All locations</option>
        {#if hasBoat}<option value={boatGroup}>Boat (all VMs)</option>{/if}
        {#each locations as host}
          <option value={host}>{pilot && host==='Boat' ? 'Boat (original pilot)' : managedStart?.label?.(host) || host}</option>
        {/each}
      </select>
    {:else}
    <span class="ml-auto text-[10px] font-mono text-[#8597b2]">{sessionView === 'recent' ? 'by who acts next' : 'grouped'}</span>
    {/if}
  </div>
  {#if offlineBoats.length}
    {@const armed = removal?.key === 'boats'}
    <div class="flex items-center gap-2 px-3 min-h-11 lg:min-h-8 border-b border-[#233044] text-[11px] font-mono text-[#8597b2] shrink-0">
      <span class="flex-1 min-w-0 truncate">{offlineBoats.length} offline on Boat</span>
      <button
        type="button"
        on:click={event => removeRemote('boats', offlineBoats, event)}
        on:keydown={ignoreRepeat}
        aria-disabled={!!removal?.busy}
        title="take them off this list (VMs and snapshots are not touched)"
        class="shrink-0 whitespace-nowrap min-h-11 lg:min-h-6 px-2 rounded {armed ? 'text-red-300 bg-red-950/70' : 'text-cyan-300 hover:text-white'} focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
      >{armed ? (removal.busy ? 'Removing…' : 'Confirm remove ' + removal.rows.length) : 'Remove from list'}</button>
    </div>
  {/if}
  {#if directoryFailed}
    <p role="status" class="px-3 py-2 text-xs text-amber-300">Directory unavailable. {remote.length ? 'Showing last known sessions.' : ''}</p>
  {/if}

  <div class="sr-only" aria-live="polite">{liveMessage}</div>

  <!-- Error banner (shown above list, doesn't replace it) -->
  {#if error}
    <div role="alert" class="px-3 py-1.5 bg-red-950/40 border-b border-red-900/50 text-red-400 text-[11px] font-mono flex items-center justify-between shrink-0">
      <span use:bannerScroll={error} data-banner-scroll class="min-w-0 max-h-32 overflow-y-auto [overflow-wrap:anywhere]">{error}</span>
      <span class="flex items-center gap-2 ml-2">
        {#if loadFailed}<button on:click={() => load()} class="text-red-300 hover:text-white underline">Retry</button>{/if}
        <button on:click={() => error = ''} class="text-red-600 hover:text-red-400">×</button>
      </span>
    </div>
  {/if}

  {#if cleanupMessage}
    <div use:bannerScroll={cleanupMessage} data-banner-scroll data-testid="sidebar-notice" class="px-3 py-1.5 bg-cyan-950/20 border-b border-cyan-900/40 text-cyan-400 text-[11px] font-mono shrink-0 max-h-32 overflow-y-auto [overflow-wrap:anywhere]">
      <span class="inline-block animate-pulse mr-1">●</span>{cleanupMessage}
    </div>
  {/if}

  <!-- Stale session summary -->
  {#if showLocal && hasStaleSessions}
    <div class="border-b border-[#1e2d4a] bg-amber-950/15 shrink-0">
      <button
        on:click={toggleStaleReview}
        class="w-full px-3 py-2 text-left text-[11px] font-mono text-amber-300 hover:bg-amber-950/25 flex items-center gap-2"
      >
        <span>🧹</span>
        <span class="flex-1">
          {#if staleReviewSummary}
            {staleReviewCounts.clean || 0} cleanup candidates · {(staleReviewCounts.needs_review || 0) + (staleReviewCounts.broken || 0)} need review
          {:else}
            {(staleSummary?.clean || 0) + (staleSummary?.needs_review || 0) + (staleSummary?.broken || 0)} stale/idle sessions · expand to scan
          {/if}
        </span>
        {#if staleReviewSummary && (staleReviewCounts.clean || 0) > 0}
          <span class="text-amber-500">clean up available</span>
        {/if}
        <span class="text-amber-600">{showStaleReview ? '−' : '+'}</span>
      </button>
      {#if showStaleReview}
        <StaleReviewPanel
          {staleReviewLoading}
          {staleCleanStatuses}
          {staleNeedsReviewStatuses}
          {staleDisplayStatuses}
          {sessionByName}
          {pendingPruneStale}
          {pruningStale}
          {pendingDelete}
          {deletingSessions}
          onPrune={handlePruneStaleClean}
          onOpen={handleRepairStaleStatus}
          onReviewed={handleMarkReviewed}
          onDelete={handleDeleteStaleStatus}
        />
      {/if}
    </div>
  {/if}

  <!-- Session list -->
  <div class="flex-1 overflow-y-auto" aria-busy={loading}>
    {#if loading}
      <div class="px-3 py-8 text-gray-700 text-xs font-mono">loading...</div>

    {:else if rows.length === 0 && visibleStarting.length === 0}
      <div class="px-3 py-8 text-center">
        <!-- error is shown in the banner above; here we only reach this branch  -->
        <!-- when load succeeded but returned zero sessions.                     -->
        {#if error}
          <p class="text-gray-700 text-xs font-mono">could not load sessions</p>
        {:else if directoryOnly || locationFilter}
          <p class="text-[#9daec5] text-xs">No sessions to show</p>
        {:else}
          <p class="text-gray-700 text-xs font-mono mb-4">no active sessions</p>
          <button
            on:click={() => showNewSession = true}
            class="text-cyan-600 hover:text-cyan-400 text-xs font-mono border border-[#1e2d4a] hover:border-cyan-900 px-3 py-1.5 transition-colors"
          >
            create first session
          </button>
        {/if}
      </div>

    {:else if displayOrdered.length === 0 && searchQuery.trim() !== '' && visibleStarting.length === 0}
      <div class="px-3 py-4 text-gray-700 text-xs font-mono">
        <p>No sessions match “{searchQuery}”</p>
        <button on:click={() => searchQuery = ''} class="mt-2 text-cyan-600 hover:text-cyan-300">Clear search</button>
      </div>

    {:else}
      {#if visibleStarting.length}
        <div role="list" aria-label="Starting" class="pt-3 pb-1 px-2">
          {#each visibleStarting as start (start.name)}
            <div role="listitem" class="rounded-md border px-2.5 py-1.5 {start.error ? 'border-rose-900/70 bg-rose-950/20' : 'border-[#1c4658] bg-[#102637]'}">
              <div class="flex items-center gap-2 min-w-0">
                {#if !start.error}<SidebarIcon name="bars" class="text-cyan-300 shrink-0" />{/if}
                <span class="flex-1 min-w-0 truncate text-[13.5px] font-sans font-semibold text-gray-100" title={start.prompt}>{start.title}</span>
              </div>
              <div class="flex items-center gap-1.5 min-w-0 mt-0.5 text-[11px] leading-4 font-mono text-[#8597b2]">
                {#if start.project}<span class="shrink-0 max-w-[40%] truncate">{start.project}</span>{/if}
                <SidebarIcon name="branch" size={13} class="shrink-0" />
                <span class="truncate">{start.remote ? start.worker : start.name}</span>
              </div>
              {#if start.error}
                <p role="alert" class="mt-1 text-[12px] leading-[17px] font-sans text-rose-300 break-words">{start.error}</p>
                <div class="flex gap-2 mt-1.5">
                  <button type="button" on:click={() => retryStart(start)} class="min-h-11 lg:min-h-0 px-2.5 py-1 text-[11px] font-mono text-cyan-300 border border-cyan-900 hover:border-cyan-600 rounded-sm">edit and retry</button>
                  <button type="button" on:click={() => dismissStart(start)} aria-label={`Discard ${start.title}`} class="min-h-11 lg:min-h-0 px-2.5 py-1 text-[11px] font-mono text-[#9daec5] border border-[#233044] hover:text-white rounded-sm">discard</button>
                </div>
              {:else}
                <p class="mt-1 text-[12px] leading-[17px] font-sans text-cyan-200">Starting…</p>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
      {#each sections as section (section.key)}
        {@const folded = section.kind === 'pinned' && hidePinned}
        {#if section.kind === 'pinned'}
          {@const working = section.sessions.filter(isWorking).length}
          {@const unread = section.sessions.filter(hasUnread).length}
          <div class="pt-3 px-2">
            <button
              type="button"
              on:click={togglePinned}
              disabled={searchQuery.trim() !== ''}
              aria-expanded={!folded}
              aria-controls="section-pinned"
              title={folded ? 'show pinned sessions' : 'fold pinned sessions away'}
              class="w-full min-h-11 lg:min-h-0 flex items-center text-left rounded-sm enabled:hover:bg-[#162235] focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            >
              <span class="flex-1 min-w-0">{@render sectionHeading(section)}</span>
              {#if folded}
                {#if working}<span class="shrink-0 pl-2 text-[10px] font-mono text-cyan-300">{working} working</span>{/if}
                {#if unread}<span class="shrink-0 pl-2 text-[10px] font-mono text-cyan-300">{unread} new</span>{/if}
              {/if}
              <SidebarIcon name="caret" size={14} class="ml-2 mr-1 text-[#8597b2] transition-transform {folded ? '' : 'rotate-90'}" />
            </button>
          </div>
        {/if}
        {#if !folded}
          <div id={section.kind === 'pinned' ? 'section-pinned' : undefined} role="list" aria-label={section.label} class="{section.kind === 'pinned' ? '' : 'pt-3'} pb-1 px-2">
            {#if section.kind !== 'pinned'}{@render sectionHeading(section)}{/if}
            {#each section.sessions as session (session.name)}
              {@render sessionRow(session, section)}
            {/each}
          </div>
        {/if}
      {/each}
    {/if}
  </div>

  {#each readyOffers as offer (offer.session.name)}
    <div role="status" class="shrink-0 flex items-center gap-2 mx-2 mb-2 pl-3 pr-1.5 py-1 rounded-md border border-[#2b6f86] bg-[#0f2a36] text-[12.5px] font-sans text-cyan-50">
      <span class="flex-1 min-w-0 truncate" title={offer.title}>{offer.title} is ready</span>
      <button type="button" on:click={() => openReady(offer)} class="shrink-0 min-h-11 lg:min-h-0 px-3 lg:px-2.5 lg:py-1 rounded-sm font-mono text-[11px] font-bold text-cyan-300 hover:text-white border border-cyan-800 hover:border-cyan-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-300">Open</button>
      <button type="button" on:click={() => dismissReady(offer.session.name)} aria-label={`Dismiss ${offer.title} is ready`} class="shrink-0 min-h-11 min-w-11 lg:min-h-0 lg:min-w-0 px-1.5 text-[#8597b2] hover:text-white">×</button>
    </div>
  {/each}

  {#if undoOffer}
    <!-- The bar appears already filled, which screen readers do not announce
         for a status region, so the announcement goes through liveMessage and
         this region is silent. It stays while the pointer or focus is on it. -->
    <div role="status" aria-live="off"
      on:pointerenter={() => undoHeld = true} on:pointerleave={() => undoHeld = false}
      on:focusin={() => undoHeld = true} on:focusout={() => undoHeld = false}
      class="shrink-0 flex items-center gap-2 mx-2 mb-2 pl-3 pr-1.5 py-1 rounded-md border border-[#2b6f86] bg-[#0f2a36] text-[12.5px] font-sans text-cyan-50 shadow-[0_6px_18px_rgba(0,0,0,0.35)]">
      <span class="flex-1 min-w-0 truncate" title={undoOffer.message}>{undoOffer.message}</span>
      <button
        type="button"
        bind:this={undoButtonEl}
        on:click={handleUndo}
        on:keydown={handleUndoKeydown}
        on:keyup={handleUndoKeyup}
        class="shrink-0 min-h-11 lg:min-h-0 px-3 lg:px-2.5 lg:py-1 rounded-sm font-mono text-[11px] font-bold text-cyan-300 hover:text-white border border-cyan-800 hover:border-cyan-500 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-300"
      >Undo</button>
    </div>
  {/if}

  <!-- Shelves: sessions that do not need you right now, one open at a time -->
  {#if shelves.length}
    <div class="shrink-0 border-t border-[#2b3950] bg-[#0d1420] px-2 shadow-[0_-8px_22px_rgba(3,9,22,0.15)]" role="group" aria-label="Shelves">
      {#each shelves as shelf (shelf.key)}
        <button
          type="button"
          on:click={() => toggleShelf(shelf.kind)}
          aria-expanded={openShelf === shelf.kind}
          aria-controls={`shelf-${shelf.kind}`}
          class="w-full flex items-center gap-2.5 min-h-11 px-2 text-left text-[13px] font-sans font-medium text-[#ccdaed] border-b border-[#1b2739] last:border-b-0 hover:bg-[#162235] focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
        >
          <SidebarIcon name={sectionIcons[shelf.kind]} class={shelf.kind === 'working' ? 'text-cyan-300' : shelf.kind === 'background' ? 'text-violet-300' : 'text-[#9daec5]'} still={shelf.sessions.length === 0} />
          <span class="font-sans">{shelf.label}</span>
          {#if shelf.unread > 0}
            <span class="text-[10px] font-mono text-cyan-300" title={`${shelf.unread} with something new`}>{shelf.unread} new</span>
          {/if}
          <span class="ml-auto min-w-7 px-1.5 rounded-[5px] bg-[#213047] text-center text-[11px] leading-[18px] font-mono text-[#c2d0e6]">{shelf.sessions.length}</span>
          <SidebarIcon name="caret" class="text-[#8597b2] transition-transform {openShelf === shelf.kind ? 'rotate-90' : ''}" />
        </button>
        {#if openShelf === shelf.kind}
          <div id={`shelf-${shelf.kind}`} role="list" aria-label={shelf.label} class="max-h-[min(32vh,320px)] overflow-y-auto pb-1">
            {#each shelf.sessions as session (session.name)}
              {@render sessionRow(session, shelf)}
            {:else}
              <p class="px-3 py-3 text-[13px] font-sans text-[#9daec5]">
                {shelf.kind === 'working' ? 'No agents are running.' : shelf.kind === 'background' ? 'No agent-created sessions.' : shelf.kind === 'snoozed' ? 'Nothing is snoozed.' : 'Nothing marked done yet.'}
              </p>
            {/each}
          </div>
        {/if}
      {/each}
    </div>
  {/if}

  <!-- Status legend -->
  {#if showStatusHelp}
    <div class="border-t border-[#1e2d4a] bg-[#080c16] px-3 py-3 text-[10px] font-mono text-gray-500 shrink-0 space-y-2">
      <div class="flex items-center justify-between text-gray-400">
        <span class="uppercase tracking-wider">sections and badges</span>
        <button on:click={() => showStatusHelp = false} class="text-gray-700 hover:text-gray-400">×</button>
      </div>
      <div class="grid grid-cols-1 gap-1.5">
        <div><span class="text-amber-300">Needs you</span> — finished a turn, asked, failed or flagged. A question stays until answered or dismissed.</div>
        <div><span class="text-cyan-300">Working</span> — an agent is running. <span class="text-violet-300">Background</span> — created by an agent. <span class="text-gray-300">Done</span> — filed; work kept.</div>
        <div><span class="text-gray-300">Snoozed</span> — set aside until the timer expires or you wake the session.</div>
        <div><span class="text-cyan-500">new ◆</span> — unseen artifacts</div>
        <div><span class="text-red-500">⚠ repair</span> — missing/inaccessible worktree or unknown git state</div>
        <div><span class="text-yellow-500">± dirty</span> — uncommitted, untracked, or unpushed work</div>
        <div><span class="text-green-500">▶ active</span> — tmux/editor/recent activity</div>
        <div><span class="text-gray-500">🧹 cleanup</span> — full scan verified safe to prune</div>
        <div><span class="text-gray-500">scan</span> — old/stopped in fast list, not git-verified yet</div>
      </div>
      <div class="pt-1 border-t border-[#1e2d4a] text-gray-600">
        Target chips show <span class="text-gray-400">host</span>, <span class="text-gray-400">docker</span>, or <span class="text-gray-400">gatepost</span>. Gatepost sessions with logs expose a <span class="text-emerald-500">logs</span> link.
      </div>
    </div>
  {/if}

  {#if !directoryOnly}
  <!-- Key hint bar (desktop only) -->
  <div class="hidden lg:flex items-center gap-4 px-3 h-7 border-t border-[#1e2d4a] text-[10px] font-mono text-gray-700 shrink-0 select-none">
    <button on:click={() => showStatusHelp = !showStatusHelp} aria-expanded={showStatusHelp} aria-label="what the sections and badges mean" class="text-gray-600 hover:text-cyan-400 border border-[#1e2d4a] px-1 leading-none" title="what the sections and badges mean">?</button>
    <span>↑↓ nav</span>
    <span>⏎ open</span>
    <span>/ search</span>
    <span>⇧P pin</span>
    <span>u usage</span>
    <span class="ml-auto">^⇧C new</span>
    <span>^⇧S focus</span>
  </div>
  {/if}

</div>

{#snippet sectionHeading(section)}
  <div aria-hidden={section.kind === 'pinned' ? undefined : 'true'} class="flex items-center gap-2 px-2 {section.kind === 'pinned' ? 'py-1' : 'pb-1.5'} text-[11px] font-mono font-bold uppercase tracking-[0.14em] select-none
    {section.kind === 'needs' ? 'text-amber-300' : section.kind === 'pinned' || section.kind === 'open' ? 'text-cyan-300' : 'text-[#9daec5]'}">
    <SidebarIcon name={sectionIcons[section.kind] || 'folder'} size={14} still />
    <span>{section.label}</span>
    <span class="px-1.5 rounded-[5px] text-[11px] leading-[18px] font-medium tracking-normal
      {section.kind === 'needs' ? 'bg-[#392b20] text-amber-300' : section.kind === 'pinned' ? 'bg-[#102e3b] text-cyan-300' : 'bg-[#213047] text-[#c2d0e6]'}"
      class:hidden={section.kind === 'open'}>{section.sessions.length}</span>
    <span class="flex-1 h-px bg-[#233044]"></span>
  </div>
{/snippet}

{#snippet sessionRow(session, section)}
  {@const isActive = session.name === activeSessionName}
  {@const isKbSelected = displayOrdered[selectedIndex]?.name === session.name}
  {@const kbHighlight = showKbCursor && isKbSelected}
  {@const host = session.worker || workerID}
  {@const actionLabel = session.remote ? session.display_name + " on " + host : session.name}
  {@const branch = session.remote ? session.branch : session.name}
  {@const state = session.state === 'attention' ? 'Needs you' : session.state}
  {@const availability = session.remote && !session.online ? 'Offline' : ({chat:'Live chat', terminal:'Terminal only', stopped:'Stopped', unknown:'Status unknown'})[session.availability]}
  {@const routes = allRoutes(session.remote && expandedRoutes===session.name ? routeDetails || {} : session)}
  {@const hasRoutes = session.hasRoutes || Object.keys(routes).length > 0}
  {@const snoozed = isSnoozed(session)}
  {@const needsYou = !snoozed && needsOwner(session)}
  {@const reason = needsYou || hasUnread(session) ? attentionLabel(session) : ''}
  {@const reasonStyle = reasonStyles[session.attention_kind] || reasonStyles.manual}
  {@const working = isWorking(session)}
  {@const activity = relativeActivity(session, activityNow)}
  <!-- Recent-view rows stack the title above project, branch and reason. Project-view
       rows carry little metadata, so they stay on one compact line. -->
  {@const stacked = section.showProject || section.showActivity}
  <div
    class="group relative rounded-md border transition-colors
      {isActive ? 'border-[#1c4658] bg-linear-to-r from-[#123242] to-[#102637]'
        : kbHighlight ? 'border-[#2b3950] bg-[#162235]'
        : 'border-transparent hover:bg-[#162235]'}"
    class:flag-flash={session.name === flashSession}
    role="listitem"
    aria-current={isActive ? 'true' : undefined}
  >
    {#if isActive}<span aria-hidden="true" class="absolute -left-px top-2 bottom-2 w-[3px] rounded-sm bg-cyan-400"></span>{/if}
    <div class="flex items-stretch">
      <!-- A click anywhere in the row's text opens it; buttons and links in it
           keep their own job. The title button stays the keyboard target. -->
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <div class="flex-1 min-w-0 pl-2.5 pr-1 py-1.5 cursor-pointer" on:click={event => openFromRow(event, session)}>
        <div class="flex items-center gap-2 min-h-11 lg:min-h-0 min-w-0">
          {#if editingName === session.name}
            <input
              bind:value={editValue}
              on:click|stopPropagation
              on:keydown|stopPropagation={(e) => {
                if (e.key === 'Enter') { e.target.blur(); submitRename(session) }
                else if (e.key === 'Escape') cancelRename()
              }}
              on:blur={() => {
                setTimeout(() => { if (editingName === session.name) cancelRename() }, 0)
              }}
              aria-label={`Rename ${session.display_name || session.name}`}
              class="flex-1 bg-transparent text-gray-100 text-sm font-sans outline-none border-b border-cyan-700 min-w-0"
              data-keeps-focus
              use:focusAndSelect
            />
          {:else}
            <button
              type="button"
              class="self-stretch flex flex-1 items-center min-w-0 text-left cursor-pointer focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
              data-session-row={session.name}
              aria-label={session.remote ? `${session.href ? 'Open ' : ''}${session.display_name} on ${host}, ${session.online ? state : 'offline'}${session.online && availability ? ', '+availability : ''}` : undefined}
              disabled={session.remote && !session.href}
              on:pointerenter={() => session.remote ? (pilot && session.online && onPrewarm && schedulePrewarm(session)) : schedulePrewarm(session.name)}
              on:pointerleave={cancelPrewarm}
              on:pointerdown={() => session.remote ? (pilot && session.online && onPrewarm && onPrewarm(session, true)) : firePrewarm(session.name)}
              on:click={event => editable(session) ? handleTitleClick(event, session) : selectSession(session)}
              title={session.remote ? session.display_name + ' · ' + host : 'click to open, double-click to rename'}
            >
              <span class="truncate font-sans text-sm leading-[19px] font-medium {isActive ? 'text-[#a4f2ff]' : 'text-[#e9eff9]'}">{session.display_name || session.name}</span>
            </button>
          {/if}
          <span class="flex items-center gap-1.5 shrink-0 text-[11px] font-mono text-[#8597b2]">
            {#if host}<span class="max-w-20 truncate text-cyan-300" title={host}>{managedStart?.label?.(host) || host}</span>{/if}
            {#if working}<SidebarIcon name="bars" class="text-cyan-300" /><span class="sr-only">Working</span>{/if}
            <!-- A snoozed row says when it comes back in every view; other rows
                 show how long ago they were active in the Recent view. -->
            {#if snoozed}
              <span class="text-violet-300">{snoozeLabel(session.snoozed_until, new Date(activityNow))}</span>
            {:else if section.showActivity}
              <time datetime={session.activity_at || ''} title={activity.label} aria-label={activity.label}>{activity.short}</time>
            {/if}
            {#if !stacked && session.remote}
              <span class={session.availability==='chat' && session.online?'text-emerald-300':''}>{availability || state} {pilot?'':'↗'}</span>
            {:else if !stacked}
              <span class="hidden lg:inline uppercase tracking-wide text-[9px] px-1 border border-[#233044] rounded-sm" title={`Target: ${targetLabel(session)}`}>{targetLabel(session)}</span>
              {#if session.artifact_count > 0}
                <span class="text-cyan-400" title={`${session.artifact_count} artifact${session.artifact_count === 1 ? '' : 's'}`}>◆ {session.artifact_count}</span>
              {/if}
              {#each session.status?.badges || [] as badge}
                <span style="color: {colorMap[session.status?.color] || colorMap.gray}" title={statusTitle(session)}>{badge}</span>
              {/each}
            {/if}
          </span>
        </div>
        {#if stacked}
        <div class="flex items-center gap-1.5 min-w-0 mt-0.5 text-[11px] leading-4 font-mono text-[#8597b2]">
          {#if session.agent_created}
            <span class="flex items-center gap-1 shrink-0 text-[10px] text-violet-300" title="Created by an agent"><SidebarIcon name="bot" size={13} />agent</span>
          {/if}
          {#if section.showProject && session.project_alias}
            <span class="shrink-0 max-w-[40%] truncate" title={session.project_alias}>{session.project_alias}</span>
          {/if}
          <SidebarIcon name="branch" size={13} class="shrink-0" />
          <span class="truncate" title={branch}>{branch || session.agent}</span>
          {#if session.remote}
            {#if editable(session) && !snoozed && !needsYou}
              <button type="button" class="lg:hidden min-h-11 min-w-11 text-violet-200" aria-label={`Snooze ${session.display_name}`} aria-expanded={snoozeMenuFor===session.name} on:click={event=>toggleSnoozeMenu(session,event)}><SidebarIcon name="moon" size={14}/></button>
            {/if}
            <span class="min-w-0 truncate ml-auto {session.availability==='chat' && session.online?'text-emerald-300':''}">{availability || state} {pilot?'':'↗'}</span>
          {:else}
          <span class="hidden lg:inline shrink-0 uppercase tracking-wide text-[9px] px-1 border border-[#233044] rounded-sm" title={`Target: ${targetLabel(session)}`}>{targetLabel(session)}</span>
          {#if session.artifact_count > 0}
            <span class="shrink-0 text-cyan-400" title={`${session.artifact_count} artifact${session.artifact_count === 1 ? '' : 's'}`}>◆ {session.artifact_count}</span>
          {/if}
          {#if !reason}
            {#each session.status?.badges || [] as badge}
              <span class="shrink-0" style="color: {colorMap[session.status?.color] || colorMap.gray}" title={statusTitle(session)}>{badge}</span>
            {/each}
          {/if}
          {/if}
        </div>
        {/if}
      </div>

      {#if editable(session)}
      <!-- Actions: always visible on mobile. On desktop they appear on hover or focus;
           in stacked rows they float over the metadata line so the title keeps the
           full width, and that line holds no click target for them to cover. -->
      <div class="flex items-center gap-px pr-1 lg:opacity-0 lg:group-hover:opacity-100 lg:group-focus-within:opacity-100 lg:transition-opacity
        {stacked ? 'lg:absolute lg:right-1 lg:top-[23px] lg:pr-0 lg:rounded lg:bg-[#1a283b] lg:shadow-[0_0_0_1px_#2b3950]' : ''}">
        <!-- A snoozed session ignores its pin, and on a phone there is room for
             three 44px actions beside the name, so Wake takes the pin's place. -->
        {#if !snoozed}
        <button
          type="button"
          data-pin-session={session.name}
          on:click={() => handlePin(session, true)}
          disabled={!!pendingPins[session.name]}
          aria-pressed={!!session.pinned}
          aria-label={`${session.pinned ? 'Unpin' : 'Pin'} ${session.display_name || session.name}`}
          class="grid place-items-center min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 rounded focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500 {session.pinned ? 'text-cyan-300' : 'text-[#8597b2] hover:text-cyan-300'}"
          title={session.pinned ? 'unpin session' : 'pin session'}
        >{#if pendingPins[session.name]}<span aria-hidden="true">…</span>{:else}<SidebarIcon name="pin" size={14} />{/if}</button>
        {/if}
        <!-- Desktop only: a phone row has no room for a fourth 44px action. -->
        <button
          type="button"
          on:click={() => startRename(session)}
          aria-label={`Rename ${session.display_name || session.name}`}
          class="hidden lg:grid place-items-center lg:min-w-6 lg:min-h-6 rounded text-[#8597b2] hover:text-cyan-300 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
          title="rename session"
        ><SidebarIcon name="pencil" size={14} /></button>
        <button
          type="button"
          on:click={event => handleDone(session, event)}
          disabled={!!pendingDone[session.name]}
          aria-label={`${session.done_at ? 'Reopen' : 'Mark done'} ${session.display_name || session.name}`}
          class="grid place-items-center min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 rounded text-[#8597b2] hover:text-emerald-300 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
          title={session.done_at ? 'reopen (move back to Recent)' : 'mark done (keeps the worktree and branch)'}
        >{#if pendingDone[session.name]}<span aria-hidden="true">…</span>{:else}<SidebarIcon name={session.done_at ? 'reset' : 'ok'} size={14} />{/if}</button>
        {#if snoozed}
          <button
            type="button"
            on:click={event => handleWake(session, event)}
            aria-label={`Wake ${session.display_name || session.name}`}
            class="grid place-items-center min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 rounded text-violet-300 hover:text-white focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            title="wake now (move back to the list)"
          ><SidebarIcon name="bell" size={14} /></button>
        {:else}
          <button
            type="button"
            on:click={event => toggleSnoozeMenu(session, event)}
            aria-expanded={snoozeMenuFor === session.name}
            aria-label={`Snooze ${session.display_name || session.name}`}
            class="hidden lg:grid place-items-center lg:min-w-6 lg:min-h-6 rounded text-[#8597b2] hover:text-violet-300 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            title="snooze (hide until a time; a question or error wakes it)"
          ><SidebarIcon name="moon" size={14} /></button>
        {/if}
        {#if session.gatepost?.logs_url}
          <a
            href={session.gatepost.logs_url}
            target="_blank"
            rel="noopener noreferrer"
            class="font-mono text-emerald-500 hover:text-emerald-300 text-sm lg:text-[10px] px-3 lg:px-1.5 py-3 lg:py-1 transition-colors"
            title="Open Gatepost log viewer"
          >logs</a>
        {/if}
        {#if hasRoutes}
          <button
            on:click={() => toggleRoutes(session)}
            class="font-mono text-blue-400 hover:text-blue-200 text-sm lg:text-[10px] px-3 lg:px-1.5 py-3 lg:py-1 transition-colors"
            title="services"
          >svc</button>
        {/if}
        {#if !session.remote || session.deletable}
        <button
          type="button"
          on:click={() => handleDelete(session)}
          disabled={!!deletingSessions[session.name]}
          class="grid place-items-center min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 rounded transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500
            {deletingSessions[session.name] ? 'text-cyan-400 cursor-wait'
              : pendingDelete === session.name ? 'text-red-300 bg-red-950/70 ring-1 ring-red-500/60'
              : 'text-[#8597b2] hover:text-red-400'}"
          title={deletingSessions[session.name] ? 'removing session…' : pendingDelete === session.name ? 'click again to delete (removes the worktree)' : 'delete session (asks again first)'}
          aria-label={deletingSessions[session.name] ? `removing ${actionLabel}` : pendingDelete === session.name ? `confirm delete ${actionLabel}` : `delete ${actionLabel}`}
        >{#if deletingSessions[session.name]}<span aria-hidden="true">…</span>{:else}<SidebarIcon name="trash" size={14} />{/if}</button>
        {/if}
      </div>
      {:else if canRemove(session)}
        {@const armed = removal?.key === session.name}
        <!-- Confirms in place: a banner above the list would move this button. -->
        <button
          type="button"
          data-remove-remote={session.name}
          on:click={event => removeRemote(session.name, [session], event)}
          on:keydown={ignoreRepeat}
          aria-disabled={!!removal?.busy}
          class="grid place-items-center self-center shrink-0 min-w-11 min-h-11 lg:min-w-6 lg:min-h-6 mr-1 rounded text-[11px] font-mono focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500
            {armed ? 'px-1.5 text-red-300 bg-red-950/70' : 'text-[#8597b2] hover:text-red-400'}"
          title={armed ? 'click again to remove' : `remove from this list (nothing is deleted on ${host})`}
          aria-label={`${armed ? 'confirm remove' : 'remove'} ${actionLabel}`}
        >{#if armed}{removal.busy ? '…' : 'Confirm'}{:else}<SidebarIcon name="trash" size={14} />{/if}</button>
      {/if}
    </div>
    <!-- These lines take the row's full width. Beside the row's icons, a phone has
         no room for their buttons: they ran under the icons and could not be tapped. -->
    {#if !session.remote && session.done_at && session.done_reason}
      <!-- Filed by DevX, not the owner: say why, and offer to keep it. -->
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <div class="flex items-start gap-1.5 min-w-0 pl-2.5 pr-1 pb-1.5 text-[12.5px] leading-[17px] font-sans cursor-pointer text-[#9daec5]" on:click={event => openFromRow(event, session)}>
        <SidebarIcon name="ok" size={13} class="shrink-0 mt-0.5" />
        <span class="line-clamp-2 min-w-0 wrap-anywhere" title={`Filed automatically: ${session.done_reason}`}>{session.done_reason}</span>
        <span class="shrink-0 ml-auto">
          <button
            type="button"
            on:click={event => handleKeep(session, event)}
            aria-label={`Keep ${session.display_name || session.name}`}
            title="reopen, and never file this session automatically"
            class="min-h-11 lg:min-h-0 px-2 lg:px-1.5 text-[11px] font-mono text-[#9daec5] hover:text-white border border-[#233044] rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
          >keep</button>
        </span>
      </div>
    {/if}
    {#if !session.remote && session.quota_resume_at}
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <div class="flex items-start gap-1.5 min-w-0 pl-2.5 pr-1 pb-1.5 text-[12.5px] leading-[17px] font-sans cursor-pointer text-amber-200" on:click={event => openFromRow(event, session)}>
        <SidebarIcon name="clock" size={13} class="shrink-0 mt-0.5" />
        <span class="line-clamp-2 min-w-0">{quotaLabel(session, new Date(activityNow))}</span>
        <button
          type="button"
          on:click={() => handleAutoResume(session)}
          aria-label={`${session.auto_resume === false ? 'Continue' : "Don't continue"} ${session.display_name || session.name} when its quota is back`}
          title={session.auto_resume === false ? 'ask the agent to continue when its quota is back' : 'leave this session stopped when its quota is back'}
          class="shrink-0 ml-auto min-h-11 lg:min-h-0 px-2 lg:px-1.5 text-[11px] font-mono text-[#9daec5] hover:text-white border border-[#233044] rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
        >{session.auto_resume === false ? 'auto-resume' : "don't resume"}</button>
      </div>
    {/if}
    {#if reason}
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <div class="flex flex-wrap items-start gap-1.5 min-w-0 pl-2.5 pr-1 pb-1.5 text-[12.5px] leading-[17px] font-sans cursor-pointer {reasonStyle.color}" on:click={event => openFromRow(event, session)}>
        <!-- Where there is little room the buttons wrap below the reason. -->
        <span class="flex flex-[1_1_9rem] lg:flex-[1_1_7rem] items-start gap-1.5 min-w-0">
          <SidebarIcon name={reasonStyle.icon} size={13} class="shrink-0 mt-0.5" />
          <span class="line-clamp-2 min-w-0 wrap-anywhere" title={reason}>{reason}</span>
          {#if session.attention_seen}<span class="shrink-0 text-[10px] font-mono text-[#8597b2]" title="You opened this; it stays until answered or dismissed">seen</span>{/if}
        </span>
        {#if editable(session)}
        <!-- A group, so that a tap between two buttons does not open the session. -->
        <span role="group" aria-label={`Actions for ${session.display_name || session.name}`} class="shrink-0 ml-auto flex items-center gap-1.5">
          {#if needsYou}
            <!-- Phones only: the row has no room for a snooze button there. -->
            <button
              type="button"
              on:click={event => toggleSnoozeMenu(session, event)}
              aria-expanded={snoozeMenuFor === session.name}
              aria-label={`Snooze ${session.display_name || session.name}`}
              class="lg:hidden min-h-11 px-2 text-[11px] font-mono text-violet-200 hover:text-white border border-[#233044] rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            >snooze</button>
          {/if}
          {#if !session.remote && handoffWaiting(session)}
            <button
              type="button"
              on:click={() => reviewHandoff(session.name)}
              aria-label={`Review handoff from ${session.display_name || session.name}`}
              title="check the prompt, then start it in a new session"
              class="min-h-11 lg:min-h-0 px-2 lg:px-1.5 text-[11px] font-mono text-cyan-300 hover:text-white border border-cyan-900 rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            >review</button>
          {/if}
          {#if staysUntilAnswered(session)}
            <button
              type="button"
              on:click={event => handleDismiss(session, event)}
              aria-label={`Dismiss ${session.display_name || session.name}`}
              class="min-h-11 lg:min-h-0 px-2 lg:px-1.5 text-[11px] font-mono text-[#9daec5] hover:text-white border border-[#233044] rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            >dismiss</button>
          {/if}
        </span>
        {/if}
      </div>
    {/if}
  </div>

  {#if snoozeMenuFor === session.name}
    <div role="listitem" class="contents"><div role="group" aria-label={`Snooze ${session.display_name || session.name} until`} class="flex flex-wrap items-center gap-1.5 mx-1 mb-1 px-2 py-1.5 rounded-md border border-[#2b3950] bg-[#111b2b]">
      <span class="text-[11px] font-mono text-[#8597b2]" aria-hidden="true">until</span>
      {#each snoozeOptions as option (option.key)}
        <button
          type="button"
          on:click={event => handleSnooze(session, option, event)}
          title={snoozeLabel(option.until.toISOString())}
          class="min-h-11 lg:min-h-0 px-2.5 py-1 rounded-sm border border-[#2b3950] text-[11px] font-mono text-violet-200 hover:text-white hover:border-violet-400 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
        >{option.label}</button>
      {/each}
      <button type="button" on:click={closeSnoozeMenu} class="ml-auto min-h-11 lg:min-h-0 px-2 py-1 text-[11px] font-mono text-[#8597b2] hover:text-white">cancel</button>
    </div></div>
  {/if}

  {#if expandedRoutes === session.name}
    <div role="listitem" aria-label={`Services for ${session.display_name || session.name}`} class="bg-[#0d1117] border-b border-[#1e2d4a] pl-6 pr-3 py-2 space-y-1.5">
      {#if session.remote && !Object.keys(routes).length}<p class="text-xs text-gray-400">{routeDetails ? 'No remote preview registered.' : 'Loading services…'}</p>{/if}
      {#each Object.entries(routes) as [svc, url]}
        <ServiceLink {svc} {url} listening={session.remote ? routeDetails?.listening?.[svc] : undefined} onError={actionError} />
      {/each}
      <button
        on:click={() => expandedRoutes = null}
        class="text-[10px] font-mono text-gray-700 hover:text-gray-500 mt-1 transition-colors"
      >close ×</button>
    </div>
  {/if}
{/snippet}

{#if showNewSession}
  <NewSessionModal {managedStart} preferredWorker={locationFilter===boatGroup ? 'new-boat' : locationFilter || activeSessionName?.slice(1).split("~")[0]} initial={newSessionInitial} on:close={closeNewSession} on:created={handleCreated} on:started={handleStarted} />
{/if}

<style>
  @keyframes flag-flash {
    0%   { background-color: transparent; }
    8%   { background-color: rgba(234, 179, 8, 0.22); } /* amber burst */
    100% { background-color: transparent; }
  }
  .flag-flash {
    animation: flag-flash 3s ease-out forwards;
  }
</style>
