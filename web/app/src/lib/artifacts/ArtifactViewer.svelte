<script>
  // Fullscreen, in-window viewer for artifacts. Covers the whole viewport (not
  // just the artifact pane), works the same in the browser, the desktop app and
  // mobile, and lets the user step through viewable artifacts.
  import { onMount, tick } from 'svelte'
  import { trapTab } from '../focusTrap.js'
  import ArtifactThumbnail from './ArtifactThumbnail.svelte'
  import MarkdownPreview from './MarkdownPreview.svelte'
  import PDFPreview from './PDFPreview.svelte'
  import { renderKind, isViewable, neighborIndex, indexOfID } from './artifactKinds.js'
  import { openArtifactExternally, downloadArtifactFile } from './artifactActions.js'

  export let sessionName = ''
  export let items = []
  export let startID = ''
  export let onClose = () => {}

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
  $: current = resource ? {...item, url:$resource?.url} : item
  $: kind = renderKind(current)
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
    if (e.defaultPrevented) return
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose() }
    else if (trapTab(e, root)) return
    else if (e.altKey || e.ctrlKey || e.metaKey) return
    else if (e.key === 'ArrowLeft' && kind !== 'video') { e.preventDefault(); go(-1) }
    else if (e.key === 'ArrowRight' && kind !== 'video') { e.preventDefault(); go(1) }
  }

  // Horizontal swipe on images steps between artifacts (videos keep their
  // native scrubbing gestures; iframes swallow touches anyway).
  function touchstart(e) {
    if (kind !== 'image' || e.target?.closest?.('[data-filmstrip]') || e.touches.length !== 1 || actualSize) { touchStart = null; return }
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
  <div class="shrink-0 flex items-center gap-1 sm:gap-2 px-2 sm:px-3 py-1.5 border-b border-white/10 bg-black/60">
    <div class="flex-1 min-w-0">
      <div class="text-sm truncate" aria-live="polite" aria-label={(current?.title||'')+' · '+(index+1)+' of '+items.length} data-testid="artifact-viewer-title">{current?.title || ''}</div>
      <div class="text-[11px] text-gray-400 truncate">{current?.file || ''}{hasNeighbors ? ` · ${index + 1}/${items.length}` : ''}</div>
    </div>
    {#if kind === 'image'}
      <button class="viewer-btn" title={actualSize ? 'fit to screen' : 'show actual size'} on:click={() => actualSize = !actualSize}>{actualSize ? 'Fit' : '1:1'}</button>
    {/if}
    <button disabled={!current?.url} class="viewer-btn" title="open in new tab or default app" on:click={() => run(openArtifactExternally)}>Open</button>
    <button disabled={!current?.url} class="viewer-btn" title="download artifact" on:click={() => run(downloadArtifactFile)}>Download</button>
    <button class="viewer-btn" title="close viewer (Esc)" aria-label="close viewer" on:click={onClose}>✕</button>
  </div>

  {#if status}
    <div class="shrink-0 px-3 py-1.5 text-xs font-mono text-cyan-200 bg-cyan-950/60 border-b border-cyan-900 truncate" role="status">{status}</div>
  {/if}

  <div class="relative flex-1 min-h-0">
    {#if resource && !current?.url}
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

    {#if hasNeighbors && kind !== 'video'}
      <button class="nav-btn left-1 sm:left-3" class:document-nav={kind!=='image'} aria-label="previous artifact" on:click={() => go(-1)}>‹</button>
      <button class="nav-btn right-1 sm:right-3" class:document-nav={kind!=='image'} aria-label="next artifact" on:click={() => go(1)}>›</button>
    {/if}
  </div>

  {#if items.length > 1}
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
