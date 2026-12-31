<script>
  import { onMount, onDestroy } from 'svelte'
  import { listArtifacts, markArtifactsSeen, uploadArtifacts, createTextArtifact, renameArtifact, archiveArtifact, removeArtifact } from '../../api.js'
  import MarkdownPreview from './MarkdownPreview.svelte'
  import PDFPreview from './PDFPreview.svelte'
  import ArtifactViewer from './ArtifactViewer.svelte'
  import ArtifactThumbnail from './ArtifactThumbnail.svelte'
  import { renderKind as artifactRenderKind, isViewable } from './artifactKinds.js'
  import { openArtifactExternally, downloadArtifactFile } from './artifactActions.js'

  export let session
  export let readOnlyList = null
  export let selectedArtifactID = null
  export let pasteArtifactNonce = 0
  export let fullScreen = false
  export let onToggleFullScreen = () => {}
  export let onInsert = () => {}
  export let beginReview = null
  export let onStartHandoff = () => {}
  export let onClose = () => {}
  // The host (Terminal) owns browser history so mobile/browser Back closes the
  // topmost layer. These notify it when the fullscreen viewer opens or is
  // closed from inside the pane; it calls closeViewer() when Back is pressed.
  export let onViewerOpened = () => {}
  export let onViewerClosed = () => {}

  let viewerOpen = false
  let viewerStartID = ''
  let notice = ''
  let noticeTimer

  function openViewer(a = selected) {
    if (!a || !isViewable(a)) return
    viewerStartID = a.id
    if (!viewerOpen) {
      viewerOpen = true
      onViewerOpened()
    }
  }

  // closeViewer is called by the host when history pops; it must not notify
  // back, or the host would pop a second history entry.
  export function closeViewer() {
    viewerOpen = false
  }

  function closeViewerFromUI() {
    if (!viewerOpen) return
    viewerOpen = false
    onViewerClosed()
  }

  async function runAction(action) {
    if (!selected) return
    try {
      const message = await action(session.name, {...selected, url:selectedURL})
      showNotice(message)
    } catch (e) {
      error = e?.message || String(e) || 'Action failed'
    }
  }

  function showNotice(message) {
    notice = message || ''
    clearTimeout(noticeTimer)
    if (notice) noticeTimer = setTimeout(() => { notice = '' }, 4000)
  }

  onDestroy(() => {
    clearTimeout(noticeTimer)
    if (viewerOpen) onViewerClosed()
  })

  let artifacts = []
  let selected = null
  let fileInput
  let loading = false
  let previewLoading = false
  let error = ''
  let textPreview = ''
  let htmlPreview = ''
  let jsxPreviewMode = 'preview'
  let dragOver = false
  let listCollapsed = false
  let listHeight = 220
  let resizingList = false
  let artifactSort = 'newest'
  let thumbnailView = false
  function toggleArtifactView() {
    thumbnailView = !thumbnailView
    try { localStorage.setItem('devx:artifacts:view', thumbnailView ? 'thumbnails' : 'list') } catch {}
  }
  let relativeNow = Date.now()
  let desktopMode = false
  let lastAppliedSelectedArtifactID = null
  let wasFullScreen = false

  let textModalOpen = false
  let textModalTitle = ''
  let textModalText = ''
  let textModalFormat = 'md'
  let textModalTags = ''
  let textModalRetention = 'session'

  let renameModalOpen = false
  let renameTitle = ''
  let renameSummary = ''
  let renameTags = ''
  let renameRetention = 'session'

  // Mobile: the wide tool row doesn't fit, so tools collapse behind one menu.
  let mobileMenuOpen = false

  function handleWindowClick(e) {
    if (mobileMenuOpen && !e.target?.closest?.('[data-artifact-actions]')) mobileMenuOpen = false
  }

  let lastPasteArtifactNonce = pasteArtifactNonce

  $: resource = selected?.resource || null
  $: selectedURL = resource ? $resource?.url : selected?.url
  $: selectedExt = selected?.file?.split('.').pop()?.toLowerCase() || ''
  $: sortedArtifacts = sortArtifacts(artifacts, artifactSort)
  $: artifactGroups = groupArtifactsByFolder(sortedArtifacts, artifactSort)
  $: if (fullScreen && !wasFullScreen) {
    listCollapsed = true
    wasFullScreen = true
  } else if (!fullScreen && wasFullScreen) {
    wasFullScreen = false
  }

  $: if (selectedArtifactID && selectedArtifactID !== lastAppliedSelectedArtifactID && artifacts.length) {
    lastAppliedSelectedArtifactID = selectedArtifactID
    const match = artifacts.find(a => a.id === selectedArtifactID)
    if (match) select(match)
  }

  $: if (pasteArtifactNonce && pasteArtifactNonce !== lastPasteArtifactNonce) {
    lastPasteArtifactNonce = pasteArtifactNonce
    openTextModal()
  }

  async function load() {
    const sessionName = session?.name
    if (!sessionName) return
    loading = true
    try {
      const listed = await (readOnlyList || listArtifacts)(sessionName)
      if (session?.name !== sessionName) return
      artifacts = listed
      if (!readOnlyList && listed.length) markArtifactsSeen(sessionName).catch(() => {})
      if (selectedArtifactID) selected = artifacts.find(a => a.id === selectedArtifactID) || selected
      if (!selected && artifacts.length) selected = artifacts.find(a => a.focus) || artifacts[0]
      if (selected) selected = artifacts.find(a => a.id === selected.id) || artifacts[0] || null
      error = ''
      await loadPreview()
    } catch (e) {
      error = e.message || 'Failed to load artifacts'
    } finally {
      loading = false
    }
  }

  function artifactTime(a) {
    const t = Date.parse(a?.created || '')
    return Number.isFinite(t) ? t : 0
  }

  function sortArtifacts(items, mode) {
    return [...(items || [])].sort((a, b) => {
      if (mode === 'oldest') return artifactTime(a) - artifactTime(b) || (a.title || '').localeCompare(b.title || '')
      if (mode === 'title') return (a.title || '').localeCompare(b.title || '') || artifactTime(b) - artifactTime(a)
      return artifactTime(b) - artifactTime(a) || (a.title || '').localeCompare(b.title || '')
    })
  }

  function groupArtifactsByFolder(items, mode) {
    const groups = new Map()
    for (const a of items || []) {
      const name = a.folder || 'Unfiled'
      if (!groups.has(name)) groups.set(name, [])
      groups.get(name).push(a)
    }
    return Array.from(groups.entries())
      .sort(([aName, aItems], [bName, bItems]) => {
        if (mode === 'newest') return Math.max(...bItems.map(artifactTime)) - Math.max(...aItems.map(artifactTime)) || aName.localeCompare(bName)
        if (mode === 'oldest') return Math.min(...aItems.map(artifactTime)) - Math.min(...bItems.map(artifactTime)) || aName.localeCompare(bName)
        if (aName === 'Unfiled') return -1
        if (bName === 'Unfiled') return 1
        return aName.localeCompare(bName)
      })
      .map(([name, items]) => ({ name, items }))
  }

  function relativeTime(created) {
    const t = Date.parse(created || '')
    if (!Number.isFinite(t)) return ''
    const seconds = Math.max(0, Math.floor((relativeNow - t) / 1000))
    if (seconds < 45) return 'just now'
    const minutes = Math.floor(seconds / 60)
    if (minutes < 60) return `${minutes}m ago`
    const hours = Math.floor(minutes / 60)
    if (hours < 24) return `${hours}h ago`
    const days = Math.floor(hours / 24)
    if (days < 14) return `${days}d ago`
    const weeks = Math.floor(days / 7)
    if (weeks < 8) return `${weeks}w ago`
    const months = Math.floor(days / 30)
    if (months < 12) return `${months}mo ago`
    return `${Math.floor(days / 365)}y ago`
  }

  function absoluteTime(created) {
    const t = Date.parse(created || '')
    if (!Number.isFinite(t)) return ''
    return new Date(t).toLocaleString()
  }

  function renderKind(a = selected) {
    return artifactRenderKind(a)
  }

  function previewKind(a = selected) {
    const kind = renderKind(a)
    if (readOnlyList) return kind
    if ((kind === 'text' || kind === 'iframe') && looksLikeJSX(textPreview)) return 'jsx'
    return kind
  }

  async function loadPreview() {
    textPreview = ''
    htmlPreview = ''
    if (!selected || readOnlyList) return
    previewLoading = true
    const kind = renderKind(selected)
    try {
      if (kind === 'text' || kind === 'jsx') {
        const res = await fetch(selected.url, { credentials: 'same-origin' })
        textPreview = await res.text()
      }
    } catch {
      if (kind === 'text') textPreview = 'Failed to load preview.'
      if (kind === 'html') htmlPreview = '<!doctype html><body style="background:#0f1117;color:#e5e7eb;font-family:sans-serif">Failed to load preview.</body>'
    } finally {
      previewLoading = false
    }
  }

  async function select(a) {
    selected = a
    error = ''
    lastAppliedSelectedArtifactID = selectedArtifactID
    await loadPreview()
  }

  async function handleFiles(files) {
    if (readOnlyList || !files?.length) return
    try {
      const added = await uploadArtifacts(session.name, Array.from(files))
      artifacts = await listArtifacts(session.name)
      selected = artifacts.find(a => a.id === added[0]?.id) || artifacts[0] || null
      listCollapsed = false
      await loadPreview()
      error = ''
    } catch (e) { error = e.message || 'Upload failed' }
  }

  function openTextModal(defaultText = '') {
    if (readOnlyList) return
    textModalTitle = ''
    textModalText = defaultText
    textModalFormat = looksLikeJSX(defaultText) ? 'jsx' : looksLikeHTML(defaultText) ? 'html' : 'md'
    textModalTags = ''
    textModalRetention = 'session'
    textModalOpen = true
  }

  function looksLikeHTML(text) { return /<\s*(html|body|div|p|h1|h2|section|article|span|table|ul|ol|pre|code)[\s>]/i.test(text || '') }
  function looksLikeJSX(text) { return /export\s+default|function\s+\w+\s*\([^)]*\)\s*{[\s\S]*return\s*\(|const\s+[A-Z][A-Za-z0-9_$]*\s*=\s*(\([^)]*\)|[^=]+)\s*=>|className=|<>|<\/[A-Z][A-Za-z0-9]*>|<[A-Z][A-Za-z0-9]*[\s/>]/.test(text || '') }
  function defaultTitle() {
    const d = new Date(); const pad = n => String(n).padStart(2, '0')
    return `Pasted text ${d.getFullYear()}-${pad(d.getMonth()+1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
  }

  async function submitTextModal() {
    const text = textModalText.trim()
    if (!text) { error = 'Text artifact content is required'; return }
    try {
      const title = textModalTitle.trim() || defaultTitle()
      const type = ['html', 'md', 'jsx', 'tsx'].includes(textModalFormat) ? 'document' : 'log'
      const added = await createTextArtifact(session.name, { title, text, format: textModalFormat, tags: textModalTags, retention: textModalRetention, type })
      artifacts = await listArtifacts(session.name)
      selected = artifacts.find(a => a.id === added[0]?.id) || artifacts[0] || null
      textModalOpen = false
      listCollapsed = false
      await loadPreview()
      error = ''
    } catch (e) { error = e.message || 'Create failed' }
  }
  function cancelTextModal() { textModalOpen = false }
  function modalKeydown(e) {
    if (e.key === 'Escape') { e.preventDefault(); cancelTextModal(); renameModalOpen = false }
    else if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); textModalOpen ? submitTextModal() : submitRenameModal() }
  }

  function openRenameModal() {
    if (!selected) return
    renameTitle = selected.title || ''
    renameSummary = selected.summary || ''
    renameTags = (selected.tags || []).join(', ')
    renameRetention = selected.retention || 'session'
    renameModalOpen = true
  }
  async function submitRenameModal() {
    if (!selected) return
    try {
      selected = await renameArtifact(session.name, selected.id, { title: renameTitle.trim() || selected.title, summary: renameSummary, tags: renameTags.split(',').map(t => t.trim()).filter(Boolean), retention: renameRetention })
      artifacts = await listArtifacts(session.name)
      selected = artifacts.find(a => a.id === selected.id) || selected
      renameModalOpen = false
      error = ''
    } catch (e) { error = e.message || 'Rename failed' }
  }

  async function archiveSelected() {
    if (!selected) return
    try { selected = await archiveArtifact(session.name, selected.id); artifacts = await listArtifacts(session.name); error = '' }
    catch (e) { error = e.message || 'Archive failed' }
  }
  async function removeSelected() {
    if (!selected || !confirm(`Remove artifact "${selected.title}"?`)) return
    try { await removeArtifact(session.name, selected.id); artifacts = await listArtifacts(session.name); selected = artifacts[0] || null; await loadPreview(); error = '' }
    catch (e) { error = e.message || 'Remove failed' }
  }

  function jsxPreviewSrcdoc(sourceText) {
    return `<!doctype html>
<html>
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-eval' 'unsafe-inline' https://cdn.tailwindcss.com https://unpkg.com; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; connect-src 'none'; media-src data: blob:; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'; navigate-to 'none'" />
  <style>
    html, body, #root { min-height: 100%; margin: 0; }
    body { background: #f8fafc; color: #0f172a; font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
    #error { white-space: pre-wrap; color: #fecaca; background: #450a0a; padding: 16px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
  </style>
</head>
<body>
  <div id="root"></div><pre id="error" hidden></pre>
  <script src="https://cdn.tailwindcss.com"><\/script>
  <script src="https://unpkg.com/react@18/umd/react.development.js"><\/script>
  <script src="https://unpkg.com/react-dom@18/umd/react-dom.development.js"><\/script>
  <script src="https://unpkg.com/@babel/standalone/babel.min.js"><\/script>
  <script type="application/json" id="source">${JSON.stringify(sourceText || '').replace(/</g, '\\u003c')}<\/script>
  <script>
    const showError = (err) => { const el = document.getElementById('error'); el.hidden = false; el.textContent = String(err && (err.stack || err.message) || err); };
    const hasComponentSyntax = (s) => /export\\s+default|function\\s+[A-Z][A-Za-z0-9_$]*\\s*\\(|(?:const|let|var)\\s+[A-Z][A-Za-z0-9_$]*\\s*=|class\\s+[A-Z][A-Za-z0-9_$]*\\b|className=|<\\/?[A-Z][A-Za-z0-9]*/.test(s || '');
    const extractCandidateSource = (raw) => {
      const fence = String.fromCharCode(96, 96, 96);
      const lines = String(raw || '').split(/\\r?\\n/);
      const blocks = [];
      let inFence = false, lang = '', buf = [];
      for (const line of lines) {
        const trimmed = line.trim();
        if (trimmed.startsWith(fence)) {
          if (inFence) { blocks.push({ lang, code: buf.join('\\n') }); inFence = false; lang = ''; buf = []; }
          else { inFence = true; lang = trimmed.slice(3).trim().toLowerCase(); buf = []; }
        } else if (inFence) buf.push(line);
      }
      const codeLang = (b) => /^(jsx|tsx|javascript|js|typescript|ts)$/.test(b.lang);
      const preferred = blocks.find(b => codeLang(b) && hasComponentSyntax(b.code)) || blocks.find(b => hasComponentSyntax(b.code));
      if (preferred) return preferred.code.trim();
      let fallback = String(raw || '').trim();
      if (fallback.startsWith(fence)) {
        fallback = fallback.slice(fence.length).replace(/^[^\\n]*\\n?/, '');
        const end = fallback.lastIndexOf(fence);
        if (end >= 0) fallback = fallback.slice(0, end);
      }
      return fallback.trim();
    };
    try {
      let source = extractCandidateSource(JSON.parse(document.getElementById('source').textContent));
      source = source.replace(/^\\s*import\\s+React\\s*,\\s*{([^}]+)}\\s+from\\s+['"]react['"];?\\s*$/gm, 'const {$1} = React;');
      source = source.replace(/^\\s*import\\s+{([^}]+)}\\s+from\\s+['"]react['"];?\\s*$/gm, 'const {$1} = React;');
      source = source.replace(/^\\s*import\\s+React\\s+from\\s+['"]react['"];?\\s*$/gm, '');
      source = source.replace(/^\\s*import[^;]+;?\\s*$/gm, '');
      let componentExpr = '';
      const namedDefaultFunction = /export\\s+default\\s+function\\s+([A-Za-z_$][\\w$]*)\\s*\\(/.exec(source);
      if (namedDefaultFunction) {
        source = source.replace(namedDefaultFunction[0], 'function ' + namedDefaultFunction[1] + '(');
        componentExpr = namedDefaultFunction[1];
      } else if (/export\\s+default\\s+function\\s*\\(/.test(source)) {
        source = source.replace(/export\\s+default\\s+function\\s*\\(/, 'const __DevxComponent = function(');
        componentExpr = '__DevxComponent';
      } else {
        const namedDefault = /export\\s+default\\s+([A-Za-z_$][\\w$]*)\\s*;?/.exec(source);
        if (namedDefault) {
          source = source.replace(namedDefault[0], '');
          componentExpr = namedDefault[1];
        } else if (/export\\s+default\\s+/.test(source)) {
          source = source.replace(/export\\s+default\\s+/, 'const __DevxComponent = ');
          componentExpr = '__DevxComponent';
        }
      }
      source = source.replace(/export\\s+(function|const|let|var|class)\\s+/g, '$1 ');
      if (!componentExpr) {
        const names = [];
        const componentPattern = /(?:function|const|let|var|class)\\s+([A-Z][A-Za-z0-9_$]*)\\b/g;
        let match;
        while ((match = componentPattern.exec(source))) {
          if (!['React', 'T'].includes(match[1])) names.push(match[1]);
        }
        componentExpr = names.includes('App') ? 'App' : names[names.length - 1];
      }
      const transformed = Babel.transform(source, { filename: 'artifact.tsx', presets: ['typescript', 'react'] }).code;
      const C = componentExpr ? new Function('React', 'ReactDOM', transformed + '\\n;return (typeof ' + componentExpr + ' !== "undefined" ? ' + componentExpr + ' : undefined);')(React, ReactDOM) : null;
      if (!C) throw new Error('No React component found (detected: ' + (componentExpr || 'none') + '). Export a default component or define App/CapitalizedComponent.');
      ReactDOM.createRoot(document.getElementById('root')).render(React.createElement(C));
    } catch (err) { showError(err); }
  <\/script>
</body>
</html>`
  }

  function insertSelected() { if (selected) onInsert(selected.path || `.artifacts/${selected.file}`) }
  function handleDrop(e) { e.preventDefault(); dragOver = false; handleFiles(e.dataTransfer?.files) }
  function handlePaste(e) {
    const target = e.target instanceof Element ? e.target : e.target?.parentElement
    if (readOnlyList || viewerOpen || textModalOpen || target?.isContentEditable || target?.matches('input, textarea')) return
    const items = Array.from(e.clipboardData?.items || [])
    const files = items.filter(i => i.kind === 'file').map(i => i.getAsFile()).filter(Boolean)
    if (files.length) { e.preventDefault(); handleFiles(files); return }
    const text = e.clipboardData?.getData('text/plain')
    if (text) { e.preventDefault(); openTextModal(text) }
  }

  function startResizeList(e) {
    resizingList = true
    const startY = e.clientY
    const startH = listHeight
    const move = ev => { listHeight = Math.max(120, Math.min(520, startH + ev.clientY - startY)) }
    const up = () => { resizingList = false; window.removeEventListener('mousemove', move); window.removeEventListener('mouseup', up) }
    window.addEventListener('mousemove', move)
    window.addEventListener('mouseup', up)
  }

  onMount(() => {
    try { thumbnailView = localStorage.getItem('devx:artifacts:view') === 'thumbnails' } catch {}
    desktopMode = Boolean(window.__DEVX_DESKTOP)
    load()
    const timer = window.setInterval(() => { relativeNow = Date.now() }, 60_000)
    return () => window.clearInterval(timer)
  })
</script>

<svelte:window on:click={handleWindowClick} />

<div class="h-full min-h-0 flex flex-col bg-[#0b1020] text-gray-200 relative outline-none lg:border-l border-[#1e2d4a]" tabindex="0" role="application" aria-label="artifacts panel" on:paste={handlePaste} on:dragenter={(e) => { if (!readOnlyList && Array.from(e.dataTransfer?.items || []).some(i => i.kind === 'file')) dragOver = true }} on:dragover={(e) => e.preventDefault()} on:dragleave={() => { dragOver = false }} on:drop={handleDrop}>
  <div class="min-h-[44px] shrink-0 flex items-center gap-2 border-b border-[#1e2d4a] px-2 bg-[#0a0e1a]">
    <div class="text-xs font-mono text-cyan-300 flex-1 truncate">artifacts {artifacts.length ? `(${artifacts.length})` : ''}</div>

    <button type="button" class="artifact-view-toggle" aria-label={thumbnailView ? 'Show list view' : 'Show thumbnail view'} aria-pressed={thumbnailView} title={thumbnailView ? 'Show list view' : 'Show thumbnail view'} on:click={toggleArtifactView}>
      <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">{#if thumbnailView}<path d="M9 6h12M9 12h12M9 18h12M3 6h1M3 12h1M3 18h1"/>{:else}<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>{/if}</svg>
    </button>

    <!-- Desktop tool row -->
    <div class="hidden lg:flex items-center gap-2">
      <label class="text-[10px] font-mono text-gray-500 flex items-center gap-1" title="sort artifact list">
        sort
        <select class="bg-black/40 border border-[#1e2d4a] rounded px-1 py-0.5 text-[10px] text-gray-300 outline-none focus:border-cyan-500" bind:value={artifactSort}>
          <option value="newest">newest</option>
          <option value="oldest">oldest</option>
          <option value="title">title</option>
        </select>
      </label>
      <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="show or hide artifact list" on:click={() => { listCollapsed = !listCollapsed }}>{listCollapsed ? '[show list]' : '[hide list]'}</button>
      <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="use full browser window" on:click={onToggleFullScreen}>{fullScreen ? '[exit full]' : '[full screen]'}</button>
      {#if !readOnlyList}
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="upload artifact files" on:click={() => fileInput?.click()}>[upload]</button>
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="create artifact from pasted text" on:click={() => openTextModal()}>[new]</button>
      {/if}
      <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="refresh artifact list" on:click={load}>[refresh]</button>
      <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="close artifacts and clear focus" on:click={onClose}>[close]</button>
    </div>

    <!-- Mobile: single actions menu; the wide tool row cannot fit -->
    <div class="lg:hidden relative" data-artifact-actions>
      <button
        on:click={() => mobileMenuOpen = !mobileMenuOpen}
        aria-expanded={mobileMenuOpen}
        aria-haspopup="menu"
        class="text-[11px] font-mono px-2 py-1 border rounded transition-colors
          {mobileMenuOpen ? 'text-cyan-300 border-cyan-800 bg-cyan-950/30' : 'text-gray-400 border-[#1e2d4a]'}"
      >Artifact actions</button>
      {#if mobileMenuOpen}
        <div class="absolute right-0 top-8 z-30 w-56 bg-[#0b1020] border border-[#1e2d4a] rounded-lg shadow-2xl overflow-hidden" role="menu">
          <button class="w-full text-left px-4 py-2.5 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { mobileMenuOpen = false; artifactSort = artifactSort === 'newest' ? 'oldest' : artifactSort === 'oldest' ? 'title' : 'newest' }}>Sort: {artifactSort}</button>
          <button class="w-full text-left px-4 py-2.5 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { mobileMenuOpen = false; listCollapsed = !listCollapsed }}>{listCollapsed ? 'Show list' : 'Hide list'}</button>
          {#if !readOnlyList}
            <button class="w-full text-left px-4 py-2.5 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { mobileMenuOpen = false; fileInput?.click() }}>Upload files</button>
            <button class="w-full text-left px-4 py-2.5 text-sm font-mono text-gray-200 hover:bg-cyan-950/30 border-b border-[#111a2e]" role="menuitem" on:click={() => { mobileMenuOpen = false; openTextModal() }}>New text artifact</button>
          {/if}
          <button class="w-full text-left px-4 py-2.5 text-sm font-mono text-gray-200 hover:bg-cyan-950/30" role="menuitem" on:click={() => { mobileMenuOpen = false; load() }}>Refresh</button>
        </div>
      {/if}
    </div>
    <button class="lg:hidden text-cyan-300 min-h-11 min-w-11" aria-label="Close artifacts" on:click={onClose}>✕</button>
    {#if !readOnlyList}
      <input bind:this={fileInput} class="hidden" type="file" multiple on:change={(e) => { handleFiles(e.target.files); e.target.value = '' }} />
    {/if}
  </div>

  {#if dragOver}
    <div class="absolute inset-0 z-20 bg-cyan-950/70 border-2 border-cyan-500 border-dashed flex flex-col items-center justify-center pointer-events-none">
      <div class="text-cyan-300 font-mono text-lg">drop files to create artifacts</div>
      <div class="text-cyan-600 font-mono text-[11px]">html · md · jsx · images · video · logs · pdf</div>
    </div>
  {/if}

  {#if error}
    <div class="text-xs text-red-300 bg-red-950/40 border-b border-red-900 px-3 py-2 flex items-center gap-2"><span class="flex-1">{error}</span><button on:click={() => error = ''}>×</button></div>
  {/if}

  {#if !listCollapsed}
    <div class="shrink-0 overflow-auto border-b border-[#1e2d4a]" style="height: {artifacts.length ? listHeight + 'px' : 'auto'}">
      {#if loading}
        <div class="p-3 text-xs font-mono text-gray-500">loading…</div>
      {:else if artifacts.length === 0}
        <div class="p-3 text-xs font-mono text-gray-500">{readOnlyList ? 'No registered artifacts.' : 'No artifacts — drop files, paste text, or click [upload]/[new].'}</div>
      {:else}
        {#each artifactGroups as group}
          <div class="sticky top-0 z-10 bg-[#0a0e1a] border-b border-[#1e2d4a] px-3 py-1 text-[10px] uppercase tracking-wide font-mono text-cyan-500 truncate">{group.name} ({group.items.length})</div>
          <div class:artifact-grid={thumbnailView} class:artifact-list={!thumbnailView}>
          {#each group.items as a}
            {#if thumbnailView}
            <button class="artifact-card" class:selected={selected?.id === a.id} aria-label="{isViewable(a) ? 'View' : 'Select'} {a.title}" on:click={() => { select(a); if(isViewable(a)) openViewer(a) }}>
              <ArtifactThumbnail artifact={a} />
              <div class="artifact-card-title">{a.title}</div>
              <div class="artifact-card-meta"><span>{a.type || 'file'}</span>{#if relativeTime(a.created)}<span title={absoluteTime(a.created)}>{relativeTime(a.created)}</span>{/if}</div>
            </button>
            {:else}
              <button type="button" class="artifact-list-row" class:selected={selected?.id === a.id} aria-label={'Select '+a.title} aria-pressed={selected?.id === a.id} on:click={()=>select(a)}>
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.4"><path d="M14 3H5v18h14V8ZM14 3v5h5M8 13h8M8 17h5"/></svg>
                <span class="min-w-0 flex-1"><span class="block truncate text-[12px] text-gray-200">{a.title}</span><span class="block truncate text-[10px] text-gray-500">{a.type || 'file'}{a.agent ? ' · '+a.agent : ''}</span></span>
                {#if relativeTime(a.created)}<span class="shrink-0 text-[10px] text-gray-500" title={absoluteTime(a.created)}>{relativeTime(a.created)}</span>{/if}
              </button>
            {/if}
          {/each}
          </div>
        {/each}
      {/if}
    </div>
    {#if artifacts.length > 0}
      <button class="h-1.5 shrink-0 bg-[#111a2e] hover:bg-cyan-900 cursor-row-resize" class:bg-cyan-800={resizingList} title="drag to resize artifact list" on:mousedown={startResizeList}></button>
    {/if}
  {/if}

  {#if selected}
    <!-- min-h + flex-wrap: preview actions wrap to a second line on narrow widths instead of clipping -->
    <div class="min-h-9 shrink-0 flex flex-wrap items-center gap-x-2 gap-y-1 py-1 border-b border-[#1e2d4a] px-3 bg-[#0a0e1a]">
      <div class="flex-1 min-w-0"><div class="text-xs truncate">{selected.title}</div><div class="text-[10px] font-mono text-gray-500 truncate">{selected.agent || 'unknown'} · {selected.retention || 'session'}</div></div>
      {#if previewKind(selected) === 'jsx'}
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="toggle JSX preview/code" on:click={() => jsxPreviewMode = jsxPreviewMode === 'preview' ? 'code' : 'preview'}>{jsxPreviewMode === 'preview' ? '[code]' : '[preview]'}</button>
      {/if}
      {#if isViewable(selected)}
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="view fullscreen in this window" on:click={() => openViewer()}>[view]</button>
      {/if}
      <button disabled={!selectedURL} class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="open in a new tab, or the default app in the desktop app" on:click={() => runAction(openArtifactExternally)}>[open]</button>
      <button disabled={!selectedURL} class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" title="download artifact file" on:click={() => runAction(downloadArtifactFile)}>[download]</button>
      {#if !readOnlyList}
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" on:click={insertSelected}>[insert]</button>
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" on:click={openRenameModal}>[edit]</button>
        <button class="text-[11px] font-mono text-gray-500 hover:text-cyan-300" on:click={archiveSelected}>[archive]</button>
        <button class="text-[11px] font-mono text-red-700 hover:text-red-400" on:click={removeSelected}>[remove]</button>
      {/if}
    </div>
    {#if !readOnlyList && selected.handoff}
      <div class="shrink-0 flex flex-wrap items-center gap-x-3 gap-y-1.5 px-3 py-2 border-b border-cyan-900/60 bg-[#0f2a36]" role="group" aria-label="Handoff">
        <div class="flex-1 min-w-[12rem] text-[12px] text-[#c2d0e6]">
          <div>A side task for a new session. Nothing runs until you start it.</div>
          <div class="font-mono text-[10px] text-[#8fb4c4]">{[selected.handoff.project, selected.handoff.agent, selected.handoff.model, selected.handoff.target].filter(Boolean).join(' · ') || 'default settings'}{#if selected.handoff.started_as?.length} · started as {selected.handoff.started_as.join(', ')}{/if}</div>
        </div>
        <button type="button" on:click={() => onStartHandoff(session.name, selected)} class="shrink-0 min-h-11 lg:min-h-0 px-3 lg:py-1 rounded-md bg-cyan-400 hover:bg-cyan-300 text-[#06222b] text-xs font-mono font-bold">{selected.handoff.started_as?.length ? 'start again' : 'review and start'}</button>
      </div>
    {/if}
    {#if notice}
      <div class="shrink-0 text-xs font-mono text-cyan-200 bg-cyan-950/40 border-b border-cyan-900 px-3 py-1.5 flex items-center gap-2" role="status"><span class="flex-1 truncate">{notice}</span><button aria-label="dismiss" on:click={() => notice = ''}>×</button></div>
    {/if}
    <div class="flex-1 min-h-0 overflow-auto bg-[#0f1117] border-t border-[#101827] relative">
      {#if previewLoading}<div class="absolute top-2 right-3 z-10 text-[11px] font-mono text-gray-500">loading preview…</div>{/if}
      {#if resource && !selectedURL}
        <div class="p-4 text-sm text-gray-400" role="status">{$resource?.error || 'Loading preview…'}</div>
      {:else if resource && previewKind(selected) === 'iframe'}
        {#key selectedURL}<PDFPreview url={selectedURL}/>{/key}
      {:else if previewKind(selected) === 'image'}
        <div class="h-full flex items-center justify-center p-4"><button class="max-w-full max-h-full cursor-zoom-in" title="view fullscreen" aria-label="view {selected.title} fullscreen" on:click={() => openViewer()}><img src={selectedURL} alt={selected.title} class="max-w-full max-h-full object-contain" /></button></div>
      {:else if previewKind(selected) === 'video'}
        <div class="p-4"><video src={selectedURL} controls playsinline class="max-w-full rounded border border-[#1e2d4a]"></video></div>
      {:else if resource?.markdown}
        <MarkdownPreview text={$resource.text}/>
      {:else if previewKind(selected) === 'text'}
        <pre class="text-xs font-mono whitespace-pre-wrap p-4 text-gray-200">{resource ? $resource?.text : textPreview}</pre>
      {:else if previewKind(selected) === 'jsx'}
        {#if jsxPreviewMode === 'code'}
          <pre class="text-xs font-mono whitespace-pre-wrap p-4 text-gray-200">{textPreview}</pre>
        {:else if desktopMode}
          <div class="p-4 space-y-3 text-xs font-mono text-gray-400">
            <p>JSX previews are shown as source in the desktop app so native paste shortcuts cannot deliver clipboard contents into scripted artifact previews.</p>
            <pre class="whitespace-pre-wrap text-gray-200">{textPreview}</pre>
          </div>
        {:else if textPreview}
          <iframe title="JSX preview — {selected.title}" srcdoc={jsxPreviewSrcdoc(textPreview)} sandbox="allow-scripts" class="w-full h-full border-0 bg-white"></iframe>
        {:else}
          <div class="p-4 text-xs font-mono text-gray-500">loading JSX preview…</div>
        {/if}
      {:else if previewKind(selected) === 'html'}
        <iframe title={selected.title} src={selectedURL} sandbox="" class="w-full h-full border-0 bg-[#0f1117]"></iframe>
      {:else if previewKind(selected) === 'iframe'}
        <iframe title={selected.title} src={selectedURL} sandbox="" class="w-full h-full border-0 bg-[#0f1117]"></iframe>
      {:else}
        <div class="p-4 text-sm text-gray-400">No inline preview. <button class="text-cyan-300 underline" on:click={() => runAction(openArtifactExternally)}>Open</button> or <button class="text-cyan-300 underline" on:click={() => runAction(downloadArtifactFile)}>download</button> it.</div>
      {/if}
    </div>
  {/if}

  {#if viewerOpen}
    <ArtifactViewer sessionName={session.name} {beginReview} items={sortedArtifacts.filter(isViewable)} startID={viewerStartID} onClose={closeViewerFromUI} />
  {/if}

  {#if textModalOpen || renameModalOpen}
    <div class="absolute inset-0 z-30 bg-black/70 flex items-center justify-center p-6" role="dialog" aria-modal="true" tabindex="-1" on:keydown={modalKeydown}>
      {#if textModalOpen}
        <form class="w-full max-w-xl bg-[#0b1020] border border-[#1e2d4a] rounded-lg shadow-2xl overflow-hidden" on:submit|preventDefault={submitTextModal}>
          <div class="flex items-center justify-between border-b border-[#1e2d4a] px-4 py-3"><div class="text-sm font-mono text-cyan-300">New text artifact</div><button type="button" class="text-xs font-mono text-gray-500 hover:text-cyan-300" on:click={cancelTextModal}>[×]</button></div>
          <div class="p-4 space-y-3">
            <label class="block text-xs font-mono text-gray-400">Title <span class="text-gray-600">optional</span><input class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500" bind:value={textModalTitle} placeholder={defaultTitle()} /></label>
            <label class="block text-xs font-mono text-gray-400">Text<textarea class="mt-1 w-full h-56 bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500 font-mono" bind:value={textModalText} placeholder="Paste text here…" autofocus on:keydown={(e) => { if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); submitTextModal() } }}></textarea></label>
            <div class="grid grid-cols-3 gap-3"><label class="block text-xs font-mono text-gray-400">Format<select class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-2 py-2 text-sm text-gray-100" bind:value={textModalFormat}><option value="md">Markdown</option><option value="jsx">JSX</option><option value="tsx">TSX</option><option value="txt">Plain text</option><option value="html">HTML</option><option value="log">Log</option></select></label><label class="block text-xs font-mono text-gray-400">Retention<select class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-2 py-2 text-sm text-gray-100" bind:value={textModalRetention}><option value="session">session</option><option value="archive">archive</option></select></label><label class="block text-xs font-mono text-gray-400">Tags<input class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500" bind:value={textModalTags} placeholder="design,notes" /></label></div>
            <div class="flex justify-between items-center pt-2"><div class="text-[11px] text-gray-500 font-mono">Esc cancels · ⌘/Ctrl+Enter creates · Shift+Enter inserts newline</div><div class="flex gap-2"><button type="button" class="px-3 py-1.5 text-xs font-mono text-gray-400 hover:text-cyan-300" on:click={cancelTextModal}>Cancel</button><button type="submit" class="px-3 py-1.5 text-xs font-mono text-cyan-200 bg-cyan-950/50 border border-cyan-900 rounded hover:border-cyan-500">Create</button></div></div>
          </div>
        </form>
      {:else}
        <form class="w-full max-w-lg bg-[#0b1020] border border-[#1e2d4a] rounded-lg shadow-2xl overflow-hidden" on:submit|preventDefault={submitRenameModal}>
          <div class="flex items-center justify-between border-b border-[#1e2d4a] px-4 py-3"><div class="text-sm font-mono text-cyan-300">Edit artifact</div><button type="button" class="text-xs font-mono text-gray-500 hover:text-cyan-300" on:click={() => renameModalOpen = false}>[×]</button></div>
          <div class="p-4 space-y-3"><label class="block text-xs font-mono text-gray-400">Title<input class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500" bind:value={renameTitle} autofocus /></label><label class="block text-xs font-mono text-gray-400">Summary<input class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500" bind:value={renameSummary} /></label><div class="grid grid-cols-2 gap-3"><label class="block text-xs font-mono text-gray-400">Tags<input class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-3 py-2 text-sm text-gray-100 outline-none focus:border-cyan-500" bind:value={renameTags} /></label><label class="block text-xs font-mono text-gray-400">Retention<select class="mt-1 w-full bg-black/40 border border-[#1e2d4a] rounded px-2 py-2 text-sm text-gray-100" bind:value={renameRetention}><option value="session">session</option><option value="archive">archive</option></select></label></div><div class="flex justify-end gap-2 pt-2"><button type="button" class="px-3 py-1.5 text-xs font-mono text-gray-400 hover:text-cyan-300" on:click={() => renameModalOpen = false}>Cancel</button><button type="submit" class="px-3 py-1.5 text-xs font-mono text-cyan-200 bg-cyan-950/50 border border-cyan-900 rounded hover:border-cyan-500">Save</button></div></div>
        </form>
      {/if}
    </div>
  {/if}
</div>

<style>
  .artifact-view-toggle { width:44px; height:44px; display:grid; place-items:center; flex-shrink:0; border-radius:8px; color:#9ca3af; }
  .artifact-view-toggle svg { width:18px; height:18px; }
  .artifact-view-toggle:hover { background:#ffffff0a; color:#67e8f9; }
  .artifact-view-toggle:focus-visible,.artifact-list-row:focus-visible { outline:2px solid #67e8f9; outline-offset:-2px; }
  .artifact-list-row { display:flex; align-items:center; gap:9px; width:100%; min-height:44px; padding:5px 12px; text-align:left; border-bottom:1px solid #ffffff06; }
  .artifact-list-row > svg { width:16px; height:16px; flex-shrink:0; color:#64748b; }
  .artifact-list-row:hover { background:#182238; }
  .artifact-list-row.selected { background:#0e2838; box-shadow:inset 2px 0 #67e8f9; }

  .artifact-grid { display:grid; grid-template-columns:repeat(auto-fill,minmax(132px,1fr)); gap:10px; padding:10px; }
  .artifact-card { min-width:0; padding:5px; text-align:left; border:1px solid transparent; border-radius:14px; background:#101726; }
  .artifact-card:hover { background:#182238; border-color:#3b4c65; }
  .artifact-card.selected { border-color:#4b7392; }
  .artifact-card:focus-visible { outline:2px solid #67e8f9; outline-offset:2px; }
  .artifact-card-title { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-size:12px; color:#e5e7eb; padding:7px 3px 2px; }
  .artifact-card-meta { display:flex; justify-content:space-between; gap:4px; overflow:hidden; white-space:nowrap; color:#8693a8; font-size:10px; padding:0 3px 3px; }
</style>
