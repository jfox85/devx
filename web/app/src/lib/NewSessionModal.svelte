<!-- web/app/src/lib/NewSessionModal.svelte -->
<script>
  import { onMount, onDestroy, createEventDispatcher, tick } from 'svelte'
  import { askProject, createSession, startSession, getSettings, getTidyPlan, listModels, listProjects, prefetchProject } from '../api.js'
  import { trapTab } from './focusTrap.js'
  import { portal } from './portal.js'
  import { guessProject } from './guessProject.js'
  import { createProjectAsker } from './projectAsker.js'
  import TidyPanel from './TidyPanel.svelte'
  import { tidySummary } from './tidySummary.js'
  import ModelPicker from './chat/ModelPicker.svelte'
  import EffortSelect from './chat/EffortSelect.svelte'
  import { effortLabel, fitEffort } from './chat/effort.js'
  import DictationBar from './chat/DictationBar.svelte'
  import ComposerMenu from './chat/ComposerMenu.svelte'
  import DictationSettings from './chat/DictationSettings.svelte'
  import { cleanupContext, dictationNotice, dictationSupported, placeDictation, restoreSpoken } from './chat/dictation.js'
  import { createDictationHotkey, dictationShortcut, isCovered, shortcutAria, shortcutText } from './chat/dictationHotkey.js'
  import { modelFromRef } from './chat/modelDisplayName.js'
  import { providerLabel } from './chat/providerNames.js'
  import { providerLogo } from './chat/providerLogos.js'
  import { agentHotkeyIndex, filterProjects } from './projectFilter.js'
  import { attachmentPayload, prepareAttachment, validateAttachments } from './chat/chatAttachments.js'
  import { DESKTOP_EVENTS, claimFiles, clipboardImageFile, fileFromBase64, isDesktop } from './desktopBridge.js'

  const dispatch = createEventDispatcher()

  const LAST_PROJECT_KEY = 'devx_last_project'
  const YOLO_KEY = 'devx_agent_yolo'

  // What the box opens with: a handoff to review, or a failed start being
  // retried. { prompt, project, agent, model, effort, target, name, title, handoff,
  // files, fileCount }
  export let initial = {}
  export let managedStart = null
  export let preferredWorker = ''
  let workers = {}, worker = '', prepared = null, createdID = '', openAfter = true
  let submission = null
  $: boat = workers[worker]?.fresh || workers[worker]?.leased
  function chooseWorker(id) {
    worker = id
    const {projects: aliases, catalog} = workers[id]
    projects = aliases
    modelLists = {pi:catalog.pi, agy:catalog.agy}
    modelChoices = {}
    modelPickerOpen = false
    agentOverride = ''
    yolo = false
    agents = [{name:'pi', label:'Pi', command:'devx pi -c'}]
    if (catalog.agy.models?.length) {
      agents = [...agents, {name:'agy-chat', label:'Antigravity Chat', command:'devx agy chat -c', yolo:catalog.allowYolo}]
    }
    project = projects.includes(project) ? project : projects[0] || ''
    usualProject = project
    projectListOpen = false
  }

  async function submitManaged(text, branch, open, options) {
    if (!prepared) {
      if (!worker || !projects.includes(project)) throw Error('Choose a worker and project.')
      openAfter = open
      managedStart.validateBranch?.(branch)
      if (boat) {
        if (/^[!/]/.test(text)) throw Error('Send commands manually in the session.')
        if (new TextEncoder().encode(text).length>65536) throw Error('Prompt exceeds 64 KiB.')
        if (!submission) submission={Request:crypto.randomUUID().replaceAll('-',''),Worker:worker,
          Project:project,Name:branch || managedStart.branchFor(text),Prompt:text,Model:options.model}
        await managedStart.enqueue(submission, open)
        try {localStorage.setItem(LAST_PROJECT_KEY,project)} catch {}
        dispatch('close')
        return
      }
      prepared = await managedStart.prepare(worker, project, branch, text, msg => progress = [msg], options)
      createdID = prepared.id
      if (text) return
    }
    if (text) {
      dispatch('started', {
        remote: true, name: '~' + prepared.id, href: '#session=' + prepared.id,
        display_name: prepared.name, worker: prepared.worker, project,
        prompt: text, open: openAfter, launch: prepared.launch,
      })
    }
    try { if (project) localStorage.setItem(LAST_PROJECT_KEY, project) } catch { /* optional preference */ }
    if (!text && openAfter) location.hash = '#session=' + createdID
    dispatch('close')
  }

  let prompt = initial.prompt || ''
  let promptEl
  let name = initial.name || ''
  let project = initial.project ?? (localStorage.getItem(LAST_PROJECT_KEY) || '')
  let targetOverride = initial.target || ''
  let defaultTarget = 'host'
  let projects = []
  let projectTargets = {}
  let agents = []
  let defaultAgent = 'pi'
  let projectAgents = {}
  let agentOverride = initial.agent || ''
  let noWorktree = []
  // Pi and Antigravity (agy, agy-chat) each have their own models, so each
  // keeps its own choice while the agent is switched back and forth.
  let modelChoices = initial.model ? { [initial.model.startsWith('agy/') || ['agy', 'agy-chat'].includes(initial.agent) ? 'agy' : 'pi']: initial.model } : {}
  let modelLists = {}          // { pi|agy: { models, names, default, error, loading } }
  let modelPickerOpen = false
  let pickedModel = ''
  // The effort goes with Pi's chosen model; '' is that model's default.
  let effortChoice = initial.effort || ''
  let pickedEffort = ''
  let modelButton
  // A project the owner picked, or a handoff or retry came with, is never
  // changed. Otherwise the box follows a project named in the prompt, and
  // goes back to the last-used one when the prompt stops naming it.
  let projectNames = {}
  let projectSettled = initial.project !== undefined
  let usualProject = project
  let projectGuessed = false
  // When the prompt names no project or several, a model is asked. Its last
  // answer stays while the next one is on its way, so the box does not flicker.
  let askEnabled = false
  let askedProject = ''
  let pickingProject = false
  let closed = false
  const projectAsker = createProjectAsker({ ask: askProject, onAnswer: answer => { askedProject = answer } })
  onDestroy(() => { closed = true; projectAsker.stop() })
  // Going on to the settings means the prompt is written. Cancel, the microphone
  // or another window do not, and a start asks by itself.
  function askOnSettings(e) {
    if (e.target.closest?.('#session-project, #session-agent, #session-model, #session-advanced, #session-advanced-panel')) projectAsker.flush()
  }
  // Settings most sessions never change; the closed row says what is set.
  let advancedOpen = false
  let yolo = localStorage.getItem(YOLO_KEY) === '1'
  let projectsLoading = true
  let projectLoadError = ''
  // Images and text files sent along with the prompt, with the same limits as
  // in an open chat. Their contents do not survive a page reload.
  let files = initial.files || []
  let preparing = 0
  let photoInput, cameraInput, fileInput
  let addOpen = false
  let addButton
  let error = initial.fileCount > files.length ? 'The attached files were lost when the page reloaded. Add them again.' : ''
  let loading = false
  let progress = []
  let nameInputEl
  let modalEl
  // Project combobox: while closed the input shows the chosen project. Opening
  // it starts with an empty filter (the chosen project stays visible as the
  // placeholder) so typing filters straight away.
  let projectQuery = ''
  let projectListOpen = false
  let projectActive = 0
  let projectInputEl
  const DEFAULT_PROJECT_LABEL = 'default / current directory'
  const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || '')
  const hotkeyLabel = (i) => (isMac ? '⌥' : 'Alt+') + (i + 1)

  // Written out here, above everything that depends on project, so the agent
  // and target always belong to the project shown.
  // Nothing changes under an open project list; it follows once that closes.
  $: if (!projectSettled && !projectsLoading && !projectListOpen) {
    const named = guessProject(prompt, projects, projectNames, noWorktree)
    // An answer is not carried over to a prompt begun afresh.
    if (named || !prompt.trim()) askedProject = ''
    const guess = named || (projects.includes(askedProject) ? askedProject : '')
    projectGuessed = !!guess && guess !== usualProject
    project = guess || usualProject
    projectAsker.update(askEnabled && !named && !dictating ? prompt : '')
  } else if (projectSettled) projectAsker.stop()
  $: effectiveDefaultTarget = projectTargets[project] || defaultTarget
  // A project without a worktree runs Pi on this machine and nothing else.
  $: piOnly = noWorktree.includes(project)
  $: selectedTarget = piOnly ? 'host' : targetOverride || effectiveDefaultTarget
  $: effectiveDefaultAgent = projectAgents[project] || defaultAgent
  $: selectedAgent = piOnly ? 'pi' : agentOverride || effectiveDefaultAgent
  $: selectedAgentInfo = agents.find(a => a.name === selectedAgent)
  $: yoloAvailable = !!selectedAgentInfo?.yolo
  $: advancedSummary = [selectedTarget, name.trim() ? `branch ${name.trim()}` : '', yoloAvailable && yolo ? 'no permission prompts' : ''].filter(Boolean).join(' · ')
  // '' (default / current directory) is always the first option.
  $: projectOptions = [...(managedStart ? [] : ['']), ...filterProjects(projects, projectListOpen ? projectQuery : '')]
  $: if (projectActive >= projectOptions.length) projectActive = Math.max(0, projectOptions.length - 1)
  // Only agy's host sessions can start on a chosen model.
  $: modelAgent = selectedAgent === 'pi' ? 'pi' : ['agy', 'agy-chat'].includes(selectedAgent) && selectedTarget === 'host' ? 'agy' : ''
  $: model = modelChoices[modelAgent] || ''
  $: effort = modelAgent === 'pi' && model && !managedStart ? effortChoice : ''
  // Before modelList, which would otherwise miss that the list is loading.
  $: if (!managedStart && modelAgent && !modelLists[modelAgent]) loadModels(modelAgent)
  $: modelList = modelLists[modelAgent] || {}
  $: pickedLevels = (!managedStart && modelList.efforts?.[pickedModel]) || []
  // What the owner picked, as far as the model has it. A retried effort is
  // kept while the levels are still loading; one that cannot be shown is not.
  $: shownEffort = !pickedEffort ? '' : pickedLevels.length > 1 ? fitEffort(pickedEffort, pickedLevels)
    : modelList.loading && pickedModel === model ? effort : ''
  $: pickedDefault = modelList.default_efforts?.[pickedModel]
  $: models = modelList.models || []
  $: defaultModel = modelList.default || ''
  $: shownModel = model || defaultModel ? namedModel(model || defaultModel, modelList.names) : null
  // The picker lists one agent's models, so it goes when the agent changes.
  let pickerAgent = ''
  // The list can still be loading when the picker opens.
  $: if (modelPickerOpen && !pickedModel) pickedModel = model || defaultModel
  $: if (modelPickerOpen && pickerAgent !== modelAgent) modelPickerOpen = false
  // A model that came with a handoff or retry is never dropped without a word.
  $: modelUnused = !modelAgent && modelChoices.agy && ['agy', 'agy-chat'].includes(selectedAgent) ? namedModel(modelChoices.agy, modelLists.agy?.names).name : ''

  function namedModel(ref, names) {
    const found = modelFromRef(ref)
    return names?.[ref] ? { ...found, name: names[ref] } : found
  }
  async function loadModels(agent) {
    if (managedStart) return
    modelLists = { ...modelLists, [agent]: { loading: true } }
    let list
    // The agent's default still works without a list.
    try { list = await listModels(agent) } catch (e) { list = { error: e.message || 'Could not list models' } }
    modelLists = { ...modelLists, [agent]: list }
  }

  // What is lying around in the chosen project's main folder. Only a hint:
  // starting a session never waits for it or depends on it.
  let tidy = null
  let tidyOpen = false
  let tidyAsked = 0
  $: loadTidy(managedStart || projectsLoading || noWorktree.includes(project) ? '' : project)
  async function loadTidy(alias) {
    const asked = ++tidyAsked
    tidy = null
    if (!alias) return
    try {
      const found = await getTidyPlan(alias)
      if (asked === tidyAsked) tidy = found
    } catch { /* the hint is optional */ }
  }
  $: tidyHint = tidySummary(tidy)
  function closeTidy() {
    tidyOpen = false
    loadTidy(project)
    promptEl?.focus()
  }
  // The review opens as soon as it is ready. If something is typed in this box
  // the box stays, says where the review is, and the list offers it instead.
  let reviewStarted = ''
  async function startReview(text, branch) {
    const alias = project
    const started = await startSession(text, alias, { name: branch || undefined })
    dispatch('started', { ...started, prompt: text, project: alias, open: true, aside: true, again: { prompt: text, project: alias, name: branch } })
    if (hasPrompt || files.length || name.trim()) reviewStarted = started.display_name || started.name
    else dismiss()
  }

  // A start on a managed worker sends text only. Say so rather than drop files.
  const NO_MANAGED_FILES = 'Files cannot be sent with a new session on a managed worker yet. Add them in the session once it is open.'
  // Files are not taken while a start is under way or waiting to be confirmed,
  // or behind a dialog opened from this box. An error set then would also take
  // away the button that confirms a managed start.
  const filesPaused = () => loading || !!prepared || !!createdID || !!submission || tidyOpen || modelPickerOpen
  async function addFiles(list) {
    const chosen = Array.from(list || [])
    if (!chosen.length || filesPaused()) return
    if (managedStart) { error = NO_MANAGED_FILES; return }
    error = ''
    preparing += chosen.length
    const failures = new Set()
    for (const file of chosen) {
      try {
        const added = await prepareAttachment(file)
        // Read after the wait: another add or a removal may have changed it.
        const next = [...files, added]
        const problem = validateAttachments(next)
        if (problem) failures.add(problem)
        else files = next
      } catch (e) {
        failures.add(e.message || 'Could not add this file.')
      } finally {
        preparing--
      }
    }
    // Added to what is there: a drop the desktop app refused may be shown.
    if (failures.size) error = [...new Set([error, ...failures])].filter(Boolean).join(' ')
  }
  function removeFile(id) {
    files = files.filter(file => file.id !== id)
    promptEl?.focus()
  }
  // The picker opens over the page; focus waits on the plus button, since the
  // option that was clicked is gone.
  function pickFrom(input) {
    input?.click()
    closeAdd(true)
  }
  function closeAdd(refocus) {
    addOpen = false
    if (refocus) addButton?.focus()
  }
  const addGroups = [[
    { label: 'Photo library', icon: 'photos', run: () => pickFrom(photoInput) },
    { label: 'Take photo', icon: 'camera', run: () => pickFrom(cameraInput) },
    { label: 'Choose file', icon: 'file', run: () => pickFrom(fileInput) },
  ]]
  function chooseFiles(e) {
    const chosen = Array.from(e.currentTarget.files || [])
    e.currentTarget.value = '' // so the same file can be chosen again
    addFiles(chosen)
  }
  // WKWebView leaves images out of the paste event, so ask the host. It counts
  // as a file being read, so a start waits for it.
  async function pasteFromDesktop() {
    if (filesPaused()) return
    if (managedStart) { error = NO_MANAGED_FILES; return }
    preparing++
    try {
      const file = await clipboardImageFile()
      if (file) await addFiles([file])
    } catch {
      error = 'Could not read the image on the clipboard.'
    } finally {
      preparing--
    }
  }
  // On window, because a paste with no text field focused fires at the body.
  // The page's own handler leaves pastes alone while this box is open.
  function handlePaste(e) {
    const pasted = Array.from(e.clipboardData?.files || [])
    if (pasted.length) {
      e.preventDefault()
      addFiles(pasted)
    } else if (isDesktop() && !e.clipboardData?.getData('text/plain')) {
      e.preventDefault()
      pasteFromDesktop()
    }
  }
  const dragsFiles = e => Array.from(e.dataTransfer?.types || []).includes('Files')
  function handleDragOver(e) { if (dragsFiles(e)) e.preventDefault() }
  function handleDrop(e) {
    if (!dragsFiles(e)) return // dragged text goes into the field as usual
    e.preventDefault()
    addFiles(e.dataTransfer.files)
  }
  // The desktop app reports file drops and its Paste Image menu item on
  // window. The claim keeps them from the session behind this box.
  function handleDesktopDrop(e) {
    if (filesPaused()) return
    const dropped = []
    let unreadable = false
    for (const payload of Array.isArray(e.detail) ? e.detail : []) {
      try { dropped.push(fileFromBase64(payload)) } catch { unreadable = true }
    }
    addFiles(dropped)
    if (unreadable) error = 'Could not read a dropped file.'
  }
  function handleDesktopDropRejected() {
    if (filesPaused()) return
    // The desktop app hands over dropped images only.
    error = managedStart ? NO_MANAGED_FILES : "Couldn't add a dropped file. Only images can be dropped in the desktop app; add text files with the plus button."
  }
  function handleDesktopPasteImage() {
    pasteFromDesktop()
  }
  const releaseFiles = claimFiles()
  window.addEventListener('devx:pasteImage', handleDesktopPasteImage)
  window.addEventListener(DESKTOP_EVENTS.fileDrop, handleDesktopDrop)
  window.addEventListener(DESKTOP_EVENTS.fileDropRejected, handleDesktopDropRejected)
  onDestroy(() => {
    dictationHotkey.reset()
    releaseFiles()
    window.removeEventListener('devx:pasteImage', handleDesktopPasteImage)
    window.removeEventListener(DESKTOP_EVENTS.fileDrop, handleDesktopDrop)
    window.removeEventListener(DESKTOP_EVENTS.fileDropRejected, handleDesktopDropRejected)
  })

  function openModelPicker() {
    pickedModel = model || defaultModel
    pickedEffort = effort
    pickerAgent = modelAgent
    if (modelList.error) loadModels(modelAgent)
    modelPickerOpen = true
  }
  function closeModelPicker() {
    modelPickerOpen = false
    tick().then(() => modelButton?.focus())
  }
  function useModel(ref, level = '') {
    // An effort is only sent along with the model it was chosen for.
    modelChoices = { ...modelChoices, [modelAgent]: ref === defaultModel && !level ? '' : ref }
    if (modelAgent === 'pi') effortChoice = level
    closeModelPicker()
  }
  $: projectDisplay = projectListOpen ? projectQuery : (project || '')

  function highlightChosenProject() {
    const i = [...(managedStart ? [] : ['']), ...filterProjects(projects, '')].indexOf(project)
    projectActive = i >= 0 ? i : 0
  }

  function openProjectList() {
    if (projectsLoading || projects.length === 0 || projectListOpen) return
    projectQuery = ''
    projectListOpen = true
    highlightChosenProject()
  }

  function clearProjectQuery() {
    projectQuery = ''
    highlightChosenProject()
    projectInputEl?.focus()
  }

  // chosen: the owner picked p, even if it was already shown. Otherwise this
  // only closes the list.
  function chooseProject(p, chosen = false) {
    if (chosen) {
      projectSettled = true
      projectGuessed = false
      project = p
    }
    projectQuery = ''
    projectListOpen = false
  }

  function onProjectInput(e) {
    projectQuery = e.currentTarget.value
    projectListOpen = true
    // Highlight the best match, skipping the "default" row while filtering.
    // Compute from the new query: the reactive projectOptions is not updated
    // until after this handler returns.
    const matches = filterProjects(projects, projectQuery)
    projectActive = projectQuery.trim() && matches.length > 0 && !managedStart ? 1 : 0
  }

  function onProjectKeydown(e) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (!projectListOpen) { openProjectList(); return }
      const n = projectOptions.length
      if (!n) return
      projectActive = (projectActive + (e.key === 'ArrowDown' ? 1 : -1) + n) % n
      document.getElementById(`session-project-opt-${projectActive}`)?.scrollIntoView({ block: 'nearest' })
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      e.stopPropagation()
      if (projectListOpen) {
        chooseProject(projectOptions[projectActive] ?? project, true)
      } else if (!loading) {
        handleSubmit()
      }
      return
    }
    if (e.key === 'Escape' && projectListOpen) {
      // Close the list (and drop the filter) before closing the dialog.
      e.preventDefault()
      e.stopPropagation()
      chooseProject(project)
    }
  }

  function onProjectBlur() {
    // Option clicks use mousedown+preventDefault, so blur means focus left.
    chooseProject(project)
  }

  // Voice dictation into the prompt. The bar takes the place of the box's
  // buttons, and of an empty prompt, without changing the box's height.
  // A managed start never loads the settings, so it has no microphone.
  let dictationEnabled = false
  let dictating = false
  let dictationHeight = 0
  let dictationBar, dictationHeld = false
  // The last cleaned up words, for going back to those spoken.
  let cleaned = null
  $: spokenPrompt = cleaned && !dictating ? restoreSpoken(prompt, cleaned) : null
  function useSpoken() {
    if (spokenPrompt === null || loading) return
    prompt = spokenPrompt
    cleaned = null
    if (error === cleanupNotice) error = ''
    focusReview()
  }
  let cleanupNotice = ''
  // On a phone, focusing would raise the keyboard over the text to review.
  function focusReview() {
    if (!window.matchMedia?.('(pointer: coarse)').matches && !tidyOpen && !modelPickerOpen && !isCovered(promptBox)) promptEl?.focus()
  }
  // What a discarded recording had heard, until the prompt changes.
  let discarded = null
  $: if (discarded && prompt !== discarded.prompt) discarded = null
  $: canRestore = !!discarded && !dictating
  async function restoreDiscarded() {
    if (!canRestore || loading) return
    const next = placeDictation(prompt, { text: discarded.text }, dictationAt)
    discarded = null
    cleaned = null
    prompt = next.value
    await tick()
    promptEl?.setSelectionRange(next.caret, next.caret)
    focusReview()
  }
  let dictationAt = 0 // after a selection, never over it
  let promptBox
  $: showMic = dictationEnabled && dictationSupported()
  function dictate() {
    error = ''
    cleaned = discarded = null
    addOpen = false
    dictationHeight = promptBox.offsetHeight
    dictationAt = promptEl.selectionEnd
    dictating = true
  }
  const dictationHotkey = createDictationHotkey({
    available: () => (dictating || (showMic && !loading)) && !tidyOpen && !modelPickerOpen && !isCovered(promptBox),
    recording: () => dictating,
    start: dictate,
    end: held => { if (dictationBar) dictationBar.end(held); else dictating = false },
    onHold: held => { dictationHeld = held },
  })
  async function finishDictation(result, start) {
    dictationHotkey.reset()
    dictating = false
    if (!promptEl) return
    cleanupNotice = dictationNotice(result)
    error = cleanupNotice || error
    if (result?.discarded) discarded = { text: result.discarded, prompt }
    if (result?.text) {
      const next = placeDictation(prompt, result, dictationAt)
      prompt = next.value
      cleaned = next.cleaned && { ...next.cleaned, original: result.original }
      // The project can follow from the new words, so let that settle first.
      await tick()
      promptEl?.setSelectionRange(next.caret, next.caret)
      if (start && !loading && !preparing && !tidyOpen && !modelPickerOpen) handleSubmit(true)
    }
    await tick()
    focusReview()
  }

  onMount(async () => {
    // Explicitly focus the prompt — autofocus alone fails when an iframe held focus.
    // Retry after layout because desktop Wails/ttyd can reclaim focus briefly.
    focusPrompt()
    setTimeout(refocusPromptIfLost, 0)
    setTimeout(refocusPromptIfLost, 80)
    if (managedStart) {
      try {
        workers = await managedStart.projects()
        const ids = Object.keys(workers).filter(id => workers[id].projects.length).sort()
        if (!ids.length) throw Error('No online worker has an enabled project.')
        chooseWorker(ids.includes(preferredWorker) ? preferredWorker : ids.find(id=>!workers[id].fresh && !workers[id].leased) || ids[0])
      } catch (e) { projectLoadError = e.message }
      finally { projectsLoading = false }
      return
    }
    try {
      const settings = await getSettings()
      defaultTarget = settings.default_session_target || 'host'
      agents = settings.agents || []
      defaultAgent = settings.default_agent || 'pi'
      dictationEnabled = !!settings.dictation_enabled
      askEnabled = !!settings.project_guess_enabled
    } catch { /* settings are optional; keep fallback */ }
    try {
      const projectData = await listProjects()
      projects = projectData.projects || []
      projectTargets = projectData.targets || {}
      projectAgents = projectData.agents || {}
      noWorktree = projectData.no_worktree || []
      projectNames = projectData.names || {}
      // If the remembered project is no longer in the list, clear it
      if (project && !projects.includes(project)) {
        // A handoff was written for that project: say so, never swap it.
        if (initial.handoff) error = `Project “${project}” is not registered. Pick another one.`
        else project = ''
      }
      // If nothing remembered but there's only one project, pre-select it
      if (!project && projects.length === 1) project = projects[0]
      usualProject = project
    } catch (e) {
      projectLoadError = e.message || 'could not load projects'
    } finally {
      projectsLoading = false
    }
  })

  // Speculatively prefetch origin when the user opens the modal or switches
  // projects, so `git fetch` finishes while they type their prompt.
  const prefetchedProjects = new Set()
  $: if (!managedStart && project && projects.includes(project) && !prefetchedProjects.has(project)) {
    prefetchedProjects.add(project)
    prefetchProject(project)
  }

  $: hasPrompt = prompt.trim() !== ''
  $: emptySession = !hasPrompt && !files.length && name.trim() !== ''

  // With a prompt, the server names the session from it, creates it, starts
  // the agent and sends the prompt; the dialog closes at once and the list
  // shows the session starting. open=false leaves it running in the background.
  // With only a branch name it creates an empty session, as before.
  async function handleSubmit(open = true) {
    if (loading || preparing || dictating || createdID && error) return
    const text = prompt.trim()
    const branch = name.trim()
    if (!text && files.length) {
      error = 'Enter a prompt to go with the attached files.'
      promptEl?.focus()
      return
    }
    if (!text && !branch) {
      error = 'Enter a prompt to start. A branch name alone creates an empty session.'
      promptEl?.focus()
      return
    }
    if (initial.handoff && !projects.includes(project)) {
      error = project ? `Project “${project}” is not registered. Pick another one.` : 'Pick a project for this handoff.'
      projectInputEl?.focus()
      return
    }
    loading = true
    error = ''
    progress = []
    // Started before the project was clear, as when dictation starts it. The
    // agent and target below follow the project.
    if (text && projectAsker.waiting()) {
      pickingProject = true
      await projectAsker.settle()
      await tick()
      pickingProject = false
      if (closed) return
    }
    const options = {
      target: selectedTarget,
      agent: agents.length || model ? selectedAgent : undefined,
      yolo: yoloAvailable && yolo,
      model: model.trim(),
      effort,
    }
    try {
      if (managedStart) return await submitManaged(text, branch, open, options)
      if (text) {
        const started = await startSession(text, project || undefined, { ...options, ...attachmentPayload(files), name: branch || undefined, title: initial.title, handoff: initial.handoff })
        rememberChoices()
        const again = { prompt: text, project, agent: agentOverride, model, ...(effort && { effort }), target: targetOverride, name: branch, title: initial.title, handoff: initial.handoff, ...(files.length && { files, fileCount: files.length }) }
        dispatch('started', { ...started, prompt: text, project, open, again })
      } else {
        const created = await createSession(branch, project || undefined, { ...options, onProgress: (msgs) => { progress = msgs } })
        rememberChoices()
        dispatch('created', created)
      }
      dismiss()
    } catch (e) {
      if (managedStart && e.id) createdID = e.id
      error = e.message
    } finally {
      loading = false
      progress = []
    }
  }

  function rememberChoices() {
    // A handoff's project is its writer's choice, not the owner's habit.
    if (project && !initial.handoff) localStorage.setItem(LAST_PROJECT_KEY, project)
    localStorage.setItem(YOLO_KEY, yolo ? '1' : '0')
  }

  function focusPrompt() {
    promptEl?.focus()
  }

  // Retries must not yank focus back if the user already tabbed onward.
  function refocusPromptIfLost() {
    const active = document.activeElement
    if (active && active !== modalEl && modalEl?.contains(active)) return
    focusPrompt()
  }

  // Enter starts, Shift+Enter adds a line. On touch keyboards Enter always
  // adds a line, because there is no Shift+Enter to reach for.
  // The backdrop closes the dialog only for a press that also began on it. A
  // text selection dragged out of the prompt ends with a click on the backdrop,
  // and that must not throw the prompt away.
  let pressedBackdrop = false
  let addWasOpen = false // that press closes only the + menu

  function onPromptKeydown(e) {
    // keyCode 229: WebKit reports the Enter that confirms an input-method
    // candidate with isComposing already false.
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing || e.keyCode === 229 || e.metaKey || e.ctrlKey) return
    if (window.matchMedia?.('(pointer: coarse)').matches) return
    e.preventDefault()
    e.stopPropagation()
    handleSubmit(true)
  }

  function dismiss() {
    if (managedStart && loading) return
    prepared?.cancel?.()
    dispatch('close')
  }
  function handleModalKeydown(e) {
    if (e.key === 'Escape') {
      // While recording, Escape is the dictation bar's: it discards only that.
      if (dictating) return
      dismiss()
      return
    }
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault()
      e.stopPropagation() // the list behind also opens a session on Enter
      if (!loading) handleSubmit(!hasPrompt)
      return
    }
    const hk = agentHotkeyIndex(e)
    if (hk >= 0) {
      e.preventDefault()
      if (!prepared && !loading && hk < agents.length) agentOverride = agents[hk].name
      return
    }
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && e.target?.tagName !== 'SELECT' && e.target?.tagName !== 'TEXTAREA' && !e.target?.closest?.('button')) {
      e.preventDefault()
      e.stopPropagation()
      if (!loading) handleSubmit()
      return
    }
    trapTab(e, modalEl)
  }
</script>

<svelte:window on:pointerdown|capture={() => { addWasOpen = addOpen }} on:paste={handlePaste} on:keydown|capture={dictationHotkey.keydown} on:keyup|capture={dictationHotkey.keyup} on:blur={dictationHotkey.blur} />
<!-- svelte-ignore a11y-no-noninteractive-element-interactions -->
<div
  bind:this={modalEl}
  use:portal
  class="fixed inset-0 bg-black/70 flex items-end sm:items-center justify-center z-[1100] p-4"
  role="dialog" aria-modal="true" aria-label="New session" tabindex="-1"
  on:pointerdown={event => { pressedBackdrop = event.target === event.currentTarget && !addWasOpen }}
  on:click|self={() => { if (pressedBackdrop) dismiss() }}
  on:keydown={handleModalKeydown}
  on:dragover={handleDragOver}
  on:drop={handleDrop}
>
  <div class="w-full max-w-xl max-h-[90dvh] overflow-y-auto bg-[#0d1117] border border-[#1e2d4a] rounded-lg">
    <!-- Modal title bar -->
    <div class="flex items-center justify-between px-4 py-2 border-b border-[#1e2d4a]">
      <span class="text-cyan-400 text-xs font-mono font-bold tracking-widest">{initial.handoff ? 'start from a handoff' : 'new session'}</span>
      <button
        on:click={() => dismiss()}
        disabled={managedStart && loading}
        aria-label="Close"
        class="text-gray-600 hover:text-gray-400 font-mono text-xs min-h-11 min-w-11 lg:min-h-0 lg:min-w-0 -mr-3 lg:mr-0"
      >×</button>
    </div>

    <form on:submit|preventDefault={() => handleSubmit(true)} on:focusin={askOnSettings} class="p-4 space-y-3">
      <fieldset disabled={!!managedStart && (loading || !!createdID || !!submission)} class="space-y-3 min-w-0 border-0 m-0 p-0">
      <div>
        {#if initial.handoff}
          <p class="mb-2 text-[12px] font-sans text-[#9daec5]">Written in <span class="font-mono text-gray-300">{initial.handoff.session}</span>, which carries on by itself. Nothing runs until you press start.</p>
        {/if}
        <label for="session-prompt" class="block text-gray-200 text-lg font-sans font-semibold mb-2">
          {initial.handoff ? initial.title : 'What do you want to work on?'}
        </label>
        <div bind:this={promptBox} style:min-height={dictating ? dictationHeight + 'px' : null} class="relative flex flex-col bg-[#101a29] border {dictating ? 'border-cyan-600' : 'border-[#34435b]'} focus-within:border-cyan-600 rounded-lg transition-colors">
          <textarea
            id="session-prompt"
            bind:this={promptEl}
            bind:value={prompt}
            on:keydown={onPromptKeydown}
            on:input={() => { if (cleaned && restoreSpoken(promptEl.value, cleaned) === null) cleaned = null; discarded = null }}
            rows={initial.handoff ? 12 : 5}
            readonly={dictating || loading}
            class:hidden={dictating && !hasPrompt}
            aria-describedby="session-prompt-hint"
            placeholder="Describe a task, a bug, or a question…"
            class="
              block w-full bg-transparent
              text-gray-100 text-base lg:text-sm font-sans leading-relaxed px-3.5 pt-3 pb-1
              outline-none placeholder-gray-500 resize-y min-h-28
            "
          ></textarea>
          {#if dictating}
          <div class="flex-1 flex px-1.5 pt-1.5 pb-1 font-sans"><DictationBar bind:this={dictationBar} held={dictationHeld} addingTo={hasPrompt ? 'your prompt' : ''} context={() => cleanupContext([], prompt, dictationAt)} onDone={finishDictation} sendLabel="start" canSend={!preparing && !loading} /></div>
          {:else if !managedStart}
          <div class="flex items-center gap-1 px-1 pb-1">
            <button
              type="button"
              id="session-attach"
              bind:this={addButton}
              aria-label="Add photos or files"
              title="Add photos or files"
              aria-expanded={addOpen}
              on:click={() => { addOpen = !addOpen }}
              class="shrink-0 flex items-center justify-center w-11 h-11 lg:w-8 lg:h-8 rounded-full {addOpen ? 'bg-white/5 text-gray-200' : 'text-gray-400'} hover:text-gray-200 hover:bg-white/5 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
            ><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" class="w-5 h-5 transition-transform {addOpen ? 'rotate-45' : ''}"><path d="M12 4v16M4 12h16" /></svg></button>
            {#if addOpen}
              <ComposerMenu label="Add to prompt" groups={addGroups} trigger={addButton} close={closeAdd}>
                {#if showMic}<DictationSettings />{/if}
              </ComposerMenu>
            {/if}
            <span role="status" class="text-gray-500 text-[11px] font-sans">{preparing ? 'Reading files…' : ''}</span>
            {#if showMic}
              <button
                type="button"
                id="session-dictate"
                aria-label="Dictate prompt"
                aria-keyshortcuts={shortcutAria($dictationShortcut)}
                title={'Dictate prompt' + ($dictationShortcut ? ': tap ' + shortcutText($dictationShortcut) + ', or hold it to talk' : '') + ' (audio is sent to OpenAI)'}
                disabled={loading}
                on:click={dictate}
                class="ml-auto shrink-0 flex items-center justify-center w-11 h-11 lg:w-8 lg:h-8 rounded-full text-gray-400 hover:text-gray-200 hover:bg-white/5 disabled:opacity-40 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
              ><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" class="w-5 h-5"><rect x="9" y="2" width="6" height="13" rx="3" /><path d="M5 11v1a7 7 0 0 0 14 0v-1M12 19v3" /></svg></button>
            {/if}
          </div>
          {/if}
        </div>
        <input id="session-photos" bind:this={photoInput} type="file" multiple class="hidden" aria-label="Choose images" accept="image/png,image/jpeg,image/gif,image/webp" on:change={chooseFiles} />
        <input id="session-camera" bind:this={cameraInput} type="file" capture="environment" class="hidden" aria-label="Take a photo" accept="image/*" on:change={chooseFiles} />
        <input id="session-files" bind:this={fileInput} type="file" multiple class="hidden" aria-label="Choose files" accept="image/png,image/jpeg,image/gif,image/webp,text/*,.md,.json,.csv,.log,.yaml,.yml" on:change={chooseFiles} />
        <!-- Always there, so that screen readers read out what appears in it. -->
        <div role="status" aria-label="Last dictation" class="text-[12px] font-sans text-gray-400">
          {#if canRestore}
            <p class="mt-1">Recording discarded. <button type="button" on:click={restoreDiscarded} title={discarded.text} class="min-h-11 lg:min-h-0 px-1 text-gray-200 underline underline-offset-2 hover:text-white">Restore text</button></p>
          {:else if spokenPrompt !== null}
            <p class="mt-1">Your dictation was cleaned up. <button type="button" on:click={useSpoken} title={cleaned.original} class="min-h-11 lg:min-h-0 px-1 text-gray-200 underline underline-offset-2 hover:text-white">Use my exact words</button></p>
          {/if}
        </div>
        <p id="session-prompt-hint" class="mt-1 text-gray-500 text-[11px] font-sans">
          The agent starts on this.{initial.handoff ? '' : ' The session is named from it.'} <span class="hidden lg:inline">Shift+Enter adds a line.</span>
        </p>
        {#if files.length}
          <ul aria-label="Attached files" class="mt-2 flex flex-wrap gap-2">
            {#each files as file (file.id)}
              <li class="flex items-center gap-2 max-w-full rounded-lg bg-[#141b2b] pl-2 text-[12px] font-sans text-gray-300">
                {#if file.kind === 'image'}<img src={`data:${file.mimeType};base64,${file.data}`} alt="" class="w-9 h-9 my-1 rounded object-cover" />{/if}
                <span class="min-w-0 max-w-[11rem] truncate" title={file.name}>{file.name}</span>
                <button type="button" aria-label={`Remove ${file.name}`} disabled={loading} on:click={() => removeFile(file.id)} class="shrink-0 min-w-11 min-h-11 text-gray-500 hover:text-gray-200">×</button>
              </li>
            {/each}
          </ul>
        {/if}
      </div>

      {#if managedStart}
        <label class="block text-[11px] font-mono text-gray-400">worker
          <select value={worker} on:change={e => chooseWorker(e.currentTarget.value)} class="block mt-1 w-full bg-[#0a0e1a] border border-[#1e2d4a] text-gray-300 text-base lg:text-xs px-3 py-2 min-h-11 lg:min-h-0">
            {#each Object.keys(workers).sort() as id}
              {#if workers[id].projects.length}<option value={id}>{workers[id].fresh ? "New Boat VM" : workers[id].leased ? managedStart.label(id) + " · existing VM" : id}</option>{/if}
            {/each}
          </select>
        </label>
        {#if workers[worker]?.fresh}
          <p class="text-xs text-gray-400">Private default-size VM · up to 4 hours on your Boat plan. Finish VM stops it early and saves a snapshot. Closing the page leaves the VM running.</p>
        {:else if workers[worker]?.leased}
          <p class="text-xs text-gray-400">Uses the remaining VM time. Finish VM stops all sessions on this worker.</p>
        {/if}
      {/if}
      <div>
        <div class="flex items-baseline justify-between gap-2 mb-1">
          <label for="session-project" class="block text-gray-600 text-[11px] font-mono">project</label>
          <!-- Always there, so that screen readers read out what appears in it,
               and beside the label, so that nothing moves when it does. -->
          <span role="status" aria-label="Project guess" class="text-right text-[11px] font-sans text-cyan-300/80">{#if projectGuessed}<span class="sr-only">{project}: </span>Picked from your prompt. Change it if that's wrong.{/if}</span>
        </div>
        <div class="relative">
          <input
            id="session-project"
            bind:this={projectInputEl}
            type="text"
            role="combobox"
            autocomplete="off"
            spellcheck="false"
            aria-autocomplete="list"
            aria-expanded={projectListOpen}
            aria-controls="session-project-list"
            aria-activedescendant={projectListOpen ? `session-project-opt-${projectActive}` : undefined}
            value={projectDisplay}
            placeholder={projectsLoading ? 'loading projects…' : projects.length === 0 ? 'no registered projects found' : (project || DEFAULT_PROJECT_LABEL)}
            disabled={projectsLoading || projects.length === 0}
            on:focus={openProjectList}
            on:click={openProjectList}
            on:input={onProjectInput}
            on:keydown={onProjectKeydown}
            on:blur={onProjectBlur}
            class="
              w-full min-h-11 lg:min-h-0 bg-[#0a0e1a] border border-[#1e2d4a] focus:border-cyan-800
              text-gray-300 text-base lg:text-xs font-mono px-3 py-2 pr-7
              outline-none transition-colors disabled:opacity-50 placeholder-gray-500
            "
          />
          {#if projectListOpen && projectQuery}
            <!-- mousedown preventDefault keeps focus (and the list) in the input;
                 click does the work so assistive tech activation also clears. -->
            <button
              type="button"
              tabindex="-1"
              aria-label="clear project filter"
              title="Clear"
              class="absolute right-1.5 top-1/2 -translate-y-1/2 px-1 text-gray-500 hover:text-cyan-300 text-xs font-mono leading-none"
              on:mousedown|preventDefault
              on:click={clearProjectQuery}
            >×</button>
          {:else}
            <span class="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-gray-600 text-[10px]">▾</span>
          {/if}
          {#if projectListOpen}
            <ul
              id="session-project-list"
              role="listbox"
              aria-label="projects"
              class="absolute z-10 left-0 right-0 mt-1 max-h-48 overflow-y-auto bg-[#0a0e1a] border border-cyan-900 shadow-lg"
            >
              {#each projectOptions as p, i (p)}
                <li
                  id="session-project-opt-{i}"
                  role="option"
                  aria-selected={i === projectActive}
                  class="px-3 py-1.5 text-xs font-mono cursor-pointer {i === projectActive ? 'bg-cyan-950/50 text-cyan-300' : 'text-gray-400'} {p === project ? 'font-bold' : ''}"
                  on:mousedown|preventDefault={() => chooseProject(p, true)}
                  on:mousemove={() => { projectActive = i }}
                >{p || DEFAULT_PROJECT_LABEL}</li>
              {/each}
              {#if projectOptions.length === (managedStart ? 0 : 1) && projectQuery}
                <li class="px-3 py-1.5 text-[10px] font-mono text-gray-600" aria-disabled="true">no projects match “{projectQuery}”</li>
              {/if}
            </ul>
          {/if}
        </div>
        {#if tidyHint}
          <div class="mt-1 flex items-center gap-2 text-[11px] font-sans text-amber-200/80">
            <span class="min-w-0">{tidyHint}</span>
            <button type="button" id="session-tidy" on:click={() => { tidyOpen = true }} aria-haspopup="dialog" class="shrink-0 min-h-11 lg:min-h-0 px-1 underline underline-offset-2 hover:text-amber-100">Tidy…</button>
          </div>
        {/if}
        {#if reviewStarted}<p role="status" class="mt-1 text-[11px] font-sans text-cyan-300/80">Review started as its own session: “{reviewStarted}”. Find it in the session list.</p>{/if}
        {#if projectLoadError}
          <p class="mt-1 text-yellow-600 text-[10px] font-mono leading-relaxed">
            Could not load projects: {projectLoadError}
          </p>
        {/if}
      </div>

      {#if agents.length > 0}
        <div>
          <div class="flex items-center justify-between mb-1">
            <label for="session-agent" class="block text-gray-600 text-[11px] font-mono">agent</label>
            <span class="text-gray-700 text-[10px] font-mono">default: {effectiveDefaultAgent} · {isMac ? '⌥' : 'Alt+'}1–{Math.min(agents.length, 9)} to pick</span>
          </div>
          <div class="flex items-stretch gap-2">
            <div class="relative flex-1 min-w-0">
              <select
                id="session-agent"
                value={selectedAgent}
                disabled={piOnly}
                aria-keyshortcuts={agents.slice(0, 9).map((_, i) => `Alt+${i + 1}`).join(' ')}
                on:change={(e) => { agentOverride = e.currentTarget.value }}
                on:keydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); handleSubmit() } }}
                class="
                  w-full h-full min-h-11 lg:min-h-0 bg-[#0a0e1a] border border-[#1e2d4a] focus:border-cyan-800
                  text-gray-300 text-base lg:text-xs font-mono px-3 py-2 pr-7
                  outline-none transition-colors appearance-none
                "
              >
                {#each agents as a, i}
                  <option value={a.name}>{a.label}{i < 9 ? `  (${hotkeyLabel(i)})` : ''}</option>
                {/each}
              </select>
              <span class="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-gray-600 text-[10px]">▾</span>
            </div>
          </div>
          {#if managedStart && !workers[worker]?.fresh && modelLists.agy?.error}
            <p class="mt-1 text-xs text-gray-400">Antigravity is unavailable on {worker}. Check agy sign-in there.</p>
          {/if}
          {#if piOnly}<p class="mt-1 text-gray-500 text-[11px] font-sans">This project has no worktree: Pi runs in its folder.</p>{/if}
        </div>
      {/if}

      {#if modelAgent}
        <div>
          <div class="flex items-center justify-between mb-1">
            <span id="session-model-label" class="block text-gray-600 text-[11px] font-mono">model</span>
            <span class="text-gray-700 text-[10px] font-mono">optional</span>
          </div>
          <button
            type="button"
            id="session-model"
            bind:this={modelButton}
            on:click={openModelPicker}
            aria-haspopup="dialog"
            aria-expanded={modelPickerOpen}
            aria-labelledby="session-model-label session-model"
            title={model || defaultModel}
            class="w-full flex items-center gap-2 min-h-11 lg:min-h-0 bg-[#0a0e1a] border border-[#1e2d4a] hover:border-[#2d3c51] focus-visible:border-cyan-800 text-gray-300 text-base lg:text-xs font-mono px-3 py-2 text-left outline-none transition-colors"
          >
            {#if shownModel}
              <img src={providerLogo(shownModel.provider)} alt="" aria-hidden="true" class="shrink-0 w-4 h-4 brightness-0 invert opacity-70" />
              <span class="min-w-0 truncate">{shownModel.name}</span>
              <span class="min-w-0 truncate text-[10px] text-gray-500">{[providerLabel(shownModel.provider), model ? '' : 'default', effort && `${effortLabel(effort)} effort`].filter(Boolean).join(' · ')}</span>
            {:else}<span>{modelAgent === 'agy' ? 'Antigravity' : 'Pi'}'s default</span>{/if}
            <span aria-hidden="true" class="ml-auto shrink-0 text-gray-600 text-[10px]">▾</span>
          </button>
        </div>
      {:else if modelUnused}
        <p role="status" class="text-amber-300/80 text-[11px] font-sans">{modelUnused} will not be used: Antigravity models can be chosen for host sessions only.</p>
      {/if}

      <div class="border-t border-[#1e2d4a] pt-2">
        <button
          type="button"
          id="session-advanced"
          aria-expanded={advancedOpen}
          aria-controls="session-advanced-panel"
          on:click={() => { advancedOpen = !advancedOpen }}
          class="w-full flex items-center gap-2 min-h-11 lg:min-h-0 py-1 text-left text-[11px] font-mono text-gray-500 hover:text-gray-300 focus-visible:outline focus-visible:outline-2 focus-visible:outline-cyan-500"
        >
          <span aria-hidden="true">{advancedOpen ? '▾' : '▸'}</span>
          <span>advanced</span>
          {#if !advancedOpen}<span class="min-w-0 truncate text-[10px] {yoloAvailable && yolo ? 'text-amber-300' : 'text-gray-600'}">{advancedSummary}</span>{/if}
        </button>
        {#if advancedOpen}
          <div id="session-advanced-panel" class="mt-2 space-y-3">
          <div>
            <div class="flex items-center justify-between mb-1">
              <span class="block text-gray-600 text-[11px] font-mono">session type</span>
              <span class="text-gray-700 text-[10px] font-mono">default: {effectiveDefaultTarget}</span>
            </div>
            <div class="grid grid-cols-3 gap-2" role="radiogroup" aria-label="session type">
              {#each [
                ['host', 'host'],
                ['gatepost', 'gatepost'],
                ['docker', 'docker'],
              ] as [value, label]}
                <label class="flex items-center gap-2 min-h-11 lg:min-h-0 border border-[#1e2d4a] px-2 py-2 text-[11px] font-mono cursor-pointer transition-colors {selectedTarget === value ? 'text-cyan-300 border-cyan-800 bg-cyan-950/20' : 'text-gray-500 hover:text-gray-300 hover:border-gray-700'}">
                  <input
                    type="radio"
                    name="session-target"
                    value={value}
                    checked={selectedTarget === value}
                    disabled={(piOnly || !!managedStart) && value !== 'host'}
                    on:change={() => { targetOverride = value }}
                    class="accent-cyan-600"
                  />
                  <span>{label}</span>
                </label>
              {/each}
            </div>
          </div>

          {#if managedStart}<p class="text-xs text-gray-400">Managed sessions run on the worker host.</p>{/if}
          <div>
            <div class="flex items-center justify-between mb-1">
              <label for="session-name" class="block text-gray-600 text-[11px] font-mono">branch</label>
              <span class="text-gray-700 text-[10px] font-mono">optional</span>
            </div>
            <input
              id="session-name"
              bind:this={nameInputEl}
              bind:value={name}
              autocapitalize="none"
              autocomplete="off"
              spellcheck="false"
              placeholder={hasPrompt ? 'auto from prompt' : managedStart ? 'my-branch' : 'feature/my-branch'}
              class="
                w-full min-h-11 lg:min-h-0 bg-transparent border border-[#1e2d4a] focus:border-cyan-800
                text-gray-300 text-base lg:text-xs font-mono px-3 py-2
                outline-none transition-colors placeholder-gray-700
              "
            />
          </div>

            {#if agents.length > 0}
            <label
              class="shrink-0 flex items-center gap-2 min-h-11 lg:min-h-0 border border-[#1e2d4a] px-2 text-[11px] font-mono whitespace-nowrap {yoloAvailable ? (yolo ? 'text-cyan-300 border-cyan-800 cursor-pointer' : 'text-gray-500 hover:text-gray-300 cursor-pointer') : 'text-gray-700 cursor-not-allowed'}"
              title={yoloAvailable ? 'Start the agent with its permission prompts disabled' : 'This agent has no mode without permission prompts'}
            >
              <input id="session-agent-yolo" type="checkbox" bind:checked={yolo} disabled={!yoloAvailable} class="accent-cyan-600" />
              <span>run without permission prompts</span>
            </label>
              {#if selectedAgentInfo}
                <p class="text-gray-700 text-[10px] font-mono break-all">runs: {selectedAgentInfo.command}{yoloAvailable && yolo ? ' (no prompts)' : ''}</p>
              {/if}
            {/if}
          </div>
        {/if}
      </div>

      </fieldset>
      {#if boat && hasPrompt && !prepared && !error}
        <p class="text-sm text-gray-300" role="status">DevX will start Pi and a shell{project==='devx' ? ' plus the DevX preview service' : ''}, then send your prompt. Once Hermes accepts the launch, you can lock your phone or close the tab.</p>
      {/if}
      {#if prepared?.full && !error}
        <div class="text-sm text-gray-300 space-y-1 break-words" role="status">
          <p>{prepared.name} · {prepared.worker} · {prepared.full.windows.join(' · ')}</p>
          <p class="text-amber-300">Your prompt hasn’t been sent. Closing saves it as a draft in this tab.</p>
          <p>Start {selectedAgentInfo?.label} and run the project’s saved tmux commands and services?</p>
          <p>Keep this tab open while DevX delivers the first prompt. You can work in other sessions.</p>
          {#if prepared.full.autoApprove}<p class="text-amber-300">The layout includes automatic approval.</p>{/if}
        </div>
      {/if}
      {#if progress.length > 0}
        <div class="border border-[#1e2d4a] bg-[#080c14] p-2 max-h-24 overflow-y-auto">
          {#each progress as msg}
            <p class="text-gray-400 text-[10px] font-mono leading-relaxed">{msg}</p>
          {/each}
        </div>
      {/if}

      {#if error}
        <p role="alert" class="text-red-500 text-xs font-mono">{error}</p>
      {/if}

      <div class="flex gap-2 pt-1">
        <button
          type="button"
          on:click={() => dismiss()}
          class="border border-[#1e2d4a] hover:border-gray-600 text-gray-600 hover:text-gray-400 px-4 py-2 min-h-11 lg:min-h-0 text-xs font-mono transition-colors rounded-md"
          disabled={managedStart && loading}
        >{createdID ? 'close' : 'cancel'}</button>
        {#if createdID && error}
          <a class="text-cyan-300 text-sm py-2" href={'#session=' + createdID} on:click={dismiss}>Check session before retrying</a>
        {:else}
        {#if !prepared}
        <button
          type="button"
          disabled={loading || preparing > 0 || dictating || !hasPrompt}
          title="Start it and stay where you are (Cmd/Ctrl+Enter)"
          on:click={() => handleSubmit(false)}
          class="flex-1 border border-[#2d3c51] hover:border-[#405572] text-gray-300 hover:text-white py-2 min-h-11 lg:min-h-0 text-xs font-mono transition-colors disabled:opacity-40 rounded-md"
        >start in background</button>
        {/if}
        <button
          type="submit"
          disabled={loading || preparing > 0 || dictating}
          class="flex-1 bg-cyan-400 hover:bg-cyan-300 text-[#06222b] py-2 min-h-11 lg:min-h-0 text-xs font-mono font-bold transition-colors disabled:opacity-40 rounded-md"
        >{pickingProject ? 'picking project...' : loading ? 'starting...' : prepared ? 'confirm start' : boat && hasPrompt ? (workers[worker]?.fresh ? 'start Boat VM and send' : 'start on Boat and send') : workers[worker]?.fresh ? 'create Boat VM' : emptySession ? 'create empty session' : managedStart ? 'review startup' : 'start'}</button>
        {/if}
      </div>
    </form>
  </div>

  {#if tidyOpen && tidy?.plan}
    <TidyPanel {project} status={tidy} review={startReview} onClose={closeTidy} />
  {/if}

  {#if modelPickerOpen}
    <!-- Its keys stay its own: Escape closes the picker, not the start box. -->
    <!-- svelte-ignore a11y-no-static-element-interactions -->
    <div data-overlay class="fixed inset-0 z-10 flex items-center justify-center p-3 sm:p-6 bg-black/50" on:keydown|stopPropagation>
      <button type="button" tabindex="-1" class="absolute inset-0 cursor-default" aria-label="Dismiss model picker" on:click={closeModelPicker}></button>
      <ModelPicker bind:chosen={pickedModel} models={models.map(ref => namedModel(ref, modelList.names))} current={defaultModel} currentLabel="Default" label="Choose a model" detail="For this session's first launch" isPi={modelAgent === 'pi'} busy={!!(modelList.loading || modelList.error)} onClose={closeModelPicker}>
        <svelte:fragment slot="status">{#if modelList.loading}<p role="status" class="px-3 py-4 text-[13px] text-gray-400">Loading models…</p>{:else if modelList.error}<p role="alert" class="px-3 py-2 text-[13px] text-amber-200">{modelList.error}</p><button type="button" class="min-h-[44px] px-3 underline text-[13px]" on:click={() => loadModels(modelAgent)}>Try again</button>{/if}</svelte:fragment>
        <svelte:fragment slot="footer">
          {#if pickedLevels.length}<div class="flex"><EffortSelect levels={pickedLevels} value={shownEffort} defaultLabel={pickedDefault ? `Default (${effortLabel(pickedDefault)})` : 'Default'} onChange={level => pickedEffort = level} /></div>{/if}
          <div class="flex items-center justify-between gap-2">
            <button type="button" class="min-h-[44px] px-3 rounded-lg text-[13px] text-gray-400 hover:text-gray-200" on:click={() => useModel('')}>Use default</button>
            <button type="button" class="min-h-[44px] px-4 rounded-lg bg-gray-100 text-gray-900 text-[13px] font-medium disabled:opacity-40" disabled={!pickedModel} on:click={() => useModel(pickedModel, shownEffort)}>Use model</button>
          </div>
        </svelte:fragment>
      </ModelPicker>
    </div>
  {/if}
</div>
