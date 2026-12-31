<script>
  // Fullscreen, in-window viewer for artifacts. Covers the whole viewport (not
  // just the artifact pane), works the same in the browser, the desktop app and
  // mobile, and lets the user step through viewable artifacts.
  import { getContext, onMount, tick } from 'svelte'
  import { trapTab } from '../focusTrap.js'
  import ArtifactThumbnail from './ArtifactThumbnail.svelte'
  import MarkupCanvas from './MarkupCanvas.svelte'
  import MarkdownPreview from './MarkdownPreview.svelte'
  import PDFPreview from './PDFPreview.svelte'
  import { renderKind, isViewable, neighborIndex, indexOfID } from './artifactKinds.js'
  import { openArtifactExternally, downloadArtifactFile } from './artifactActions.js'

  export let sessionName = ''
  export let items = []
  export let startID = ''
  export let onClose = () => {}
  export let beginReview = null
  let review = null, canvas, note = '', saving = false, noteInput
  const viewerBack = getContext('artifactViewerBack')
  function back() {
    if (!review) return false
    cancelReview()
    return true
  }
  onMount(() => {
    if (viewerBack) viewerBack.handle = back
    return () => { if (viewerBack?.handle === back) viewerBack.handle = null }
  })

  function startReview() {
    const target = beginReview()
    if (!target) return flash('Open a writable Chat to add notes.')
    review = { ...target, item: current }
    touchStart = null
    flash(kind === 'image' && !target.images ? target.reason : '')
    root.focus()
    if (!target.images || kind !== 'image') tick().then(() => noteInput?.focus())
  }

  function cancelReview() {
    if (saving) return
    if ((note.trim() || canvas?.hasMarks()) && !confirm('Discard this note and any marks?')) return
    review = null
    note = ''
    flash('')
    root.focus()
  }

  async function collect() {
    if (saving) return
    saving = true
    try {
      const file = await canvas?.renderFile(review.imageBudget)
      if (!file && !note.trim()) throw new Error('Write a note or draw a mark first.')
      const saved = await review.save(review.item, note.trim(), file)
      review = null
      note = ''
      flash(saved ? 'Added to chat draft. Close the viewer to review and send.' : 'Only in memory. Free browser storage before sending or reloading.')
      root?.focus()
    } catch (error) {
      flash(error.message || 'Could not add to draft.')
      tick().then(() => noteInput?.focus())
    }
    finally { saving = false }
  }

  // Follow the artifact by ID, not position (see indexOfID): the pane reloads
  // `items` while the viewer is open.
  let currentID = startID
  let index = 0
  $: follow(items)

  // Runs only when `items` changes. If the followed artifact was removed,
  // adopt the one now shown so later reloads track what is on screen.
  function follow(list) {
    index = indexOfID(list, currentID, index)
    if (list[index]) currentID = list[index].id
  }
  let actualSize = false
  let text = ''
  let textFor = ''
  let textRequest=0
  let textError = ''
  let status = ''
  let statusTimer
  let root
  let touchStart = null
  let failedURL = ''
  $: failed = current?.url === failedURL

  $: item = items[index] || null
  $: resource = item?.resource || null
  $: current = review?.item ?? (resource ? {...item, url:$resource?.url} : item)
  $: kind = renderKind(current)
  $: marking = review?.images && kind === 'image' && !failed
  $: prevIndex = neighborIndex(items, index, -1)
  $: nextIndex = neighborIndex(items, index, 1)
  $: hasNeighbors = prevIndex !== -1 && prevIndex !== index
  $: if (!resource && current?.url && kind === 'text' && textFor !== current.id+'|'+current.url) loadText(current)

  async function loadText(a) {
    const request=++textRequest
    textFor = a.id+'|'+a.url
    text = 'loading…';textError=''
    try {
      const res = await fetch(a.url, { credentials: 'same-origin' })
      if(!res.ok)throw new Error('Failed to load preview')
      const body = await res.text()
      if (request===textRequest && textFor===a.id+'|'+a.url) {text = body;textError=''}
    } catch {
      if (request===textRequest && textFor===a.id+'|'+a.url) {text='';textError='Preview couldn’t be loaded.'}
    }
  }

  function go(step) {
    const next = neighborIndex(items, index, step)
    if (next === -1) return
    pick(items[next])
  }

  function pick(item) {
    index = items.findIndex(a => a.id === item.id)
    currentID = item.id
    actualSize = false
    failedURL = ''
    tick().then(() => { root?.querySelector('[aria-current="true"]')?.scrollIntoView({block:'nearest',inline:'nearest'}); if(!root?.contains(document.activeElement)||!document.activeElement?.getClientRects().length)root?.focus({preventScroll:true}) })
  }

  function flash(message) {
    status = message
    clearTimeout(statusTimer)
    if (message) statusTimer = setTimeout(() => { status = '' }, 4000)
  }

  async function run(action) {
    try { flash(await action(sessionName, current)) }
    catch (e) { flash(e?.message || String(e) || 'Action failed') }
  }

  function handleKeydown(e) {
    if (e.defaultPrevented || e.isComposing) return
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); review ? cancelReview() : onClose() }
    else if (trapTab(e, root) || review) return
    else if (e.altKey || e.ctrlKey || e.metaKey) return
    else if (e.key === 'ArrowLeft' && kind !== 'video') { e.preventDefault(); go(-1) }
    else if (e.key === 'ArrowRight' && kind !== 'video') { e.preventDefault(); go(1) }
  }

  // Horizontal swipe on images steps between artifacts (videos keep their
  // native scrubbing gestures; iframes swallow touches anyway).
  function touchstart(e) {
    if (review || kind !== 'image' || e.target?.closest?.('[data-filmstrip]') || e.touches.length !== 1 || actualSize) { touchStart = null; return }
    touchStart = { x: e.touches[0].clientX, y: e.touches[0].clientY }
  }
  function touchend(e) {
    if (!touchStart) return
    const t = e.changedTouches[0]
    const dx = t.clientX - touchStart.x
    const dy = t.clientY - touchStart.y
    touchStart = null
    if (Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy) * 1.5) go(dx < 0 ? 1 : -1)
  }

  onMount(() => {
    const previousFocus = document.activeElement
    tick().then(() => { root?.focus(); root?.querySelector('[aria-current="true"]')?.scrollIntoView({block:'nearest',inline:'nearest'}) })
    return () => { clearTimeout(statusTimer); if(previousFocus?.isConnected) previousFocus.focus({preventScroll:true}) }
  })
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  bind:this={root}
  class="fixed inset-0 z-[1100] bg-black flex flex-col text-gray-200 outline-none"
  style="padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left);"
  role="dialog"
  aria-modal="true"
  aria-label="artifact viewer"
  tabindex="-1"
  on:keydown={handleKeydown}
  on:touchstart|passive={touchstart}
  on:touchend={touchend}
>
  <div class:markup-header={marking} class="shrink-0 flex items-center gap-1 sm:gap-2 px-2 sm:px-3 py-1.5 border-b border-white/10 bg-black/60">
    {#if marking}
      <span class="markup-label">
        <svg aria-hidden="true" viewBox="0 0 24 24"><path d="M4 16 16 4a2.8 2.8 0 0 1 4 4L8 20l-5 1zM14 6l4 4M13 20h8"/></svg>
        Markup
      </span>
    {/if}
    <div class="flex-1 min-w-0">
      <div class="text-sm truncate" aria-live="polite" aria-label={(current?.title||'')+' · '+(index+1)+' of '+items.length} data-testid="artifact-viewer-title">{current?.title || ''}</div>
      <div class="text-[11px] text-gray-400 truncate">{current?.file || ''}{hasNeighbors ? ` · ${index + 1}/${items.length}` : ''}</div>
    </div>
    {#if review}
      <button class="viewer-btn" disabled={saving} on:click={cancelReview}>Cancel</button>
    {:else}
    {#if kind === 'image'}
      <button class="viewer-btn" title={actualSize ? 'fit to screen' : 'show actual size'} on:click={() => actualSize = !actualSize}>{actualSize ? 'Fit' : '1:1'}</button>
    {/if}
    <button disabled={!current?.url} class="viewer-btn" title="open in new tab or default app" on:click={() => run(openArtifactExternally)}>Open</button>
    <button disabled={!current?.url} class="viewer-btn" title="download artifact" on:click={() => run(downloadArtifactFile)}>Download</button>
    <button class="viewer-btn" title="close viewer (Esc)" aria-label="close viewer" on:click={onClose}>✕</button>
    {/if}
  </div>

  {#if status}
    <div class="shrink-0 px-3 py-1.5 text-xs font-mono text-cyan-200 bg-cyan-950/60 border-b border-cyan-900 break-words" role="status">{status}</div>
  {/if}

  <div class="relative flex-1 min-h-0">
    {#if marking}
      <MarkupCanvas bind:this={canvas} src={current.url} title={current.title} {saving}/>
    {:else if resource && !current?.url}
      <div class="p-6 text-sm text-gray-400" role="status">{$resource?.error || 'Loading preview…'}</div>
    {:else if !current || !isViewable(current)}
      <div class="h-full flex items-center justify-center p-6 text-sm text-gray-400">No fullscreen preview for this artifact. Use Open or Download.</div>
    {:else if failed && (kind === 'image' || kind === 'video')}
      <div class="h-full flex flex-col items-center justify-center gap-3 p-8 text-center text-gray-400" role="status"><p>Preview couldn’t be loaded.</p><button class="viewer-btn" on:click={() => run(openArtifactExternally)}>Open original file</button></div>
    {:else if kind === 'image'}
      {#key current.id}
        <div class="absolute inset-0 {actualSize ? 'overflow-auto' : 'flex items-center justify-center overflow-hidden'}">
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
          <img
            on:error={() => failedURL=current.url}
            src={current.url}
            alt={current.title}
            class={actualSize ? 'max-w-none cursor-zoom-out' : 'max-w-full max-h-full object-contain cursor-zoom-in'}
            on:click={() => actualSize = !actualSize}
          />
        </div>
      {/key}
    {:else if kind === 'video'}
      {#key current.id}
        <div class="absolute inset-0 flex items-center justify-center">
          <!-- svelte-ignore a11y_media_has_caption -->
          <video on:error={() => failedURL=current.url} src={current.url} controls playsinline class="max-w-full max-h-full"></video>
        </div>
      {/key}
    {:else if (resource || current.externalLibrary) && current.file?.toLowerCase().endsWith('.pdf')}
      {#key current.id}<PDFPreview url={current.url}/>{/key}
    {:else if kind === 'html' || kind === 'iframe'}
      {#key current.id}<iframe title={current.title} src={current.url} sandbox="" class="absolute inset-0 w-full h-full border-0 bg-white"></iframe>{/key}
    {:else if resource && kind === 'text'}
      {#if resource.markdown}<div class="absolute inset-0 overflow-auto"><MarkdownPreview text={$resource.text}/></div>{:else}<pre class="absolute inset-0 overflow-auto text-xs sm:text-sm font-mono whitespace-pre-wrap p-4 text-gray-200">{$resource.text}</pre>{/if}
    {:else if kind === 'text' && textError}
      <div class="h-full flex flex-col items-center justify-center gap-3 p-6" role="status"><p>{textError}</p><button class="viewer-btn" on:click={()=>loadText(current)}>Retry preview</button><button class="viewer-btn" on:click={()=>run(openArtifactExternally)}>Open original file</button></div>
    {:else if kind === 'text'}
      {#if current.type === 'markdown'}<div class="absolute inset-0 overflow-auto"><MarkdownPreview {text}/></div>{:else}<pre class="absolute inset-0 overflow-auto text-xs sm:text-sm font-mono whitespace-pre-wrap p-4 text-gray-200">{text}</pre>{/if}
    {/if}

    {#if !review && hasNeighbors && kind !== 'video'}
      <button class="nav-btn left-1 sm:left-3" class:document-nav={kind!=='image'} aria-label="previous artifact" on:click={() => go(-1)}>‹</button>
      <button class="nav-btn right-1 sm:right-3" class:document-nav={kind!=='image'} aria-label="next artifact" on:click={() => go(1)}>›</button>
    {/if}
  </div>

  {#if review}
    <div class="review-footer">
      <div class="review-entry">
        <label>
          <span class="note-label">
            <svg aria-hidden="true" viewBox="0 0 24 24"><path d="M6 4h12a3 3 0 0 1 3 3v9a3 3 0 0 1-3 3H9l-6 3V7a3 3 0 0 1 3-3ZM8 9h8m-8 5h5"/></svg>
            {marking ? 'Image note' : 'File note'}
          </span>
          <textarea bind:this={noteInput} bind:value={note} disabled={saving} rows="2" aria-label="Artifact note" placeholder={marking ? 'What should change here?' : 'Note about this file…'}></textarea>
        </label>
        <span class="draft-hint">Review in chat before sending.</span>
        <button class="add-note" disabled={saving} on:click={collect}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12h14M12 5v14"/></svg>
          {saving ? 'Adding…' : 'Add to draft'}
        </button>
      </div>
    </div>
  {:else if beginReview && current?.url}
    <button class="viewer-btn self-center text-cyan-200" on:click={startReview}>{kind === 'image' ? 'Mark up & reply' : 'Reply about this'}</button>
  {/if}
  {#if !review && items.length > 1}
    <div class="gallery-footer">
      <button class="viewer-btn gallery-step" aria-label={kind === 'video' ? 'previous artifact' : 'previous gallery item'} disabled={!hasNeighbors} on:click={() => go(-1)}>‹</button>
      <div class="filmstrip" data-filmstrip aria-label="Artifact thumbnails">
        {#each items as item (item.id)}
          <button class="filmstrip-item" aria-label="View {item.title}" aria-current={current?.id === item.id ? 'true' : undefined} title={item.title} on:click={() => pick(item)}><ArtifactThumbnail artifact={item} compact /></button>
        {/each}
      </div>
      <button class="viewer-btn gallery-step" aria-label={kind === 'video' ? 'next artifact' : 'next gallery item'} disabled={!hasNeighbors} on:click={() => go(1)}>›</button>
    </div>
  {/if}
</div>

<style>
  .markup-header, .review-footer { background:#0e1522; font-family:system-ui,sans-serif; }
  .markup-header { gap:14px; padding:8px 16px; }
  .markup-label, .note-label, .add-note { display:inline-flex; align-items:center; gap:7px; font-size:13px; font-weight:600; }
  .markup-label { color:#67e8f9; padding-right:16px; border-right:1px solid #ffffff24; height:30px; }
  .markup-label svg, .review-footer svg { width:18px; height:18px; stroke:currentColor; stroke-width:1.8; fill:none; stroke-linecap:round; stroke-linejoin:round; }
  .review-footer { flex:none; border-top:1px solid #ffffff1a; padding:14px 18px; }
  .review-entry { max-width:920px; margin:auto; display:grid; grid-template-columns:1fr auto; align-items:center; gap:6px 18px; }
  .review-entry label { display:flex; flex-direction:column; min-width:0; gap:5px; grid-row:1/3; }
  .note-label { color:#dbe8f6; }
  .note-label svg { color:#67e8f9; }
  .review-entry textarea { background:#161f30; color:#f1f5f9; border:1px solid #354258; border-radius:12px; padding:9px 12px; font:400 15px/1.4 system-ui,sans-serif; resize:none; }
  .review-entry textarea:focus { outline:none; border-color:#42c4db; box-shadow:0 0 0 3px #22d3ee18; }
  .review-entry textarea::placeholder, .draft-hint { color:#9dacbf; }
  .draft-hint { font-size:12px; text-align:center; grid-column:2; grid-row:2; align-self:start; }
  .add-note { grid-column:2; grid-row:1; align-self:end; justify-content:center; background:#67e8f9; color:#05232c; border-radius:12px; padding:0 16px; min-height:44px; font-size:14px; }
  .add-note:hover { background:#a5f3fc; }
  .add-note:disabled { opacity:.65; }
  @media(max-width:620px) {
    .markup-header { gap:9px; padding:4px 9px; }
    .markup-label { padding-right:9px; gap:4px; font-size:12px; }
    .review-footer { padding:9px 12px; }
    .review-entry { gap:8px; }
    .review-entry label { grid-column:1/-1; grid-row:1; }
    .review-entry textarea { font-size:16px; padding:6px 10px; }
    .draft-hint { grid-column:1; text-align:left; align-self:center; }
    .add-note { grid-row:2; padding:0 12px; }
  }
  @media(max-height:540px) {
    .review-footer { padding:5px 10px; }
    .review-entry { display:flex; }
    .review-entry label { flex:1; }
    .review-entry textarea { height:44px; }
    .draft-hint, .note-label { display:none; }
  }
  .viewer-btn {
    font-family: inherit;
    font-size: 12px;
    padding: 6px 10px;
    min-height: 44px;
    min-width:44px;
    border-radius: 10px;
    color: #d1d5db;
    border: 1px solid rgba(255, 255, 255, 0.12);
    background: rgba(255, 255, 255, 0.04);
    white-space: nowrap;
  }
  .viewer-btn:hover { color: #67e8f9; border-color: #0e7490; }
  .nav-btn {
    position: absolute;
    top: 50%;
    transform: translateY(-50%);
    width: 44px;
    height: 56px;
    font-size: 28px;
    line-height: 1;
    border-radius: 6px;
    color: #e5e7eb;
    background: rgba(0, 0, 0, 0.45);
    border: 1px solid rgba(255, 255, 255, 0.1);
  }
  .nav-btn:hover { color: #67e8f9; }
  button:focus-visible { outline:2px solid #67e8f9; outline-offset:2px; }
  .gallery-footer { flex-shrink:0; display:flex; align-items:center; gap:8px; padding:8px; border-top:1px solid #ffffff16; background:#0b0e14; }
  .gallery-step { flex-shrink:0; font-size:24px; padding:0; }
  .filmstrip { display:flex; flex:1; min-width:0; gap:8px; overflow-x:auto; padding:3px; scrollbar-width:thin; }
  .filmstrip-item { width:76px; padding:2px; border:2px solid transparent; border-radius:10px; flex-shrink:0; }
  .filmstrip-item[aria-current="true"] { border-color:#67e8f9; background:#67e8f91a; }
  .filmstrip-item:hover { border-color:#64748b; }
  @media(max-width:639px) { .document-nav{display:none} }
  @media(max-width:480px) { .gallery-footer { gap:4px; padding:5px; } .filmstrip-item { width:64px; } }

</style>
