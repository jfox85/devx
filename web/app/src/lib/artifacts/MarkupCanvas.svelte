<script>
  // Image markup surface for the fullscreen artifact viewer. Fills its
  // positioned parent. The parent calls renderFile() through bind:this.
  import { clamp, drawStrokes, frameView, moveView, renderMarkedFile } from './markupDrawing.js'

  export let src
  export let title
  export let saving = false

  const TOOLS = [
    { id: 'pen', label: 'Pen', path: 'M4 20l1-5L16 4l4 4L9 19z' },
    { id: 'ellipse', label: 'Ellipse', path: 'M3 12a9 6.5 0 1 0 18 0a9 6.5 0 1 0-18 0' },
    { id: 'arrow', label: 'Arrow', path: 'M5 19L19 5M10 5h9v9' },
    { id: 'move', label: 'Move', path: 'M12 3v18M3 12h18M9 6l3-3 3 3M9 18l3 3 3-3M6 9l-3 3 3 3M18 9l3 3-3 3' },
  ]
  const LINE_WIDTH = 4 // CSS pixels at the zoom level where the stroke is drawn
  const EDGE_SLOP = 24 // CSS pixels outside the image where a stroke may start
  const MIN_SHAPE = 6 // CSS pixels; shorter ellipse/arrow drags are stray taps
  const PAN_STEP = 60

  let stage
  let canvas
  let image
  let stageWidth = 0
  let stageHeight = 0
  let size = null
  let failed = false
  let tool = 'pen'
  let strokes = []
  let history = [] // earlier `strokes` arrays, so Clear can be undone too
  let active = null
  let activePointer = null
  let view = { zoom: 1, x: 0, y: 0 }
  const pointers = new Map()
  let navigating = false

  $: reset(src)
  $: stageSize = { width: stageWidth || 0, height: stageHeight || 0 }
  $: frame = size && stageSize.width && stageSize.height ? frameView(size, stageSize, view) : null
  $: paint(canvas, frame, stageSize, strokes, active)

  // Marks belong to one image, so a new src starts clean.
  function reset() {
    size = null
    failed = false
    strokes = []
    history = []
    view = { zoom: 1, x: 0, y: 0 }
    cancelGesture()
  }

  // Returns null when there are no marks. Throws an Error with a message that
  // can be shown to the user.
  export function hasMarks() { return !!(strokes.length || active) }

  export async function renderFile(maxBytes) {
    if (active) throw new Error('Finish the current stroke before adding to the draft.')
    if (!strokes.length) return null
    if (!size || !image) throw new Error('The image is still loading. Try again in a moment.')
    return renderMarkedFile(image, size, strokes, title, maxBytes)
  }

  function imageLoaded(e) {
    const { naturalWidth: width, naturalHeight: height } = e.currentTarget
    if (!width || !height) { failed = true; return }
    size = { width, height }
  }

  function paint(canvas, frame, stageSize, strokes, active) {
    if (!canvas) return
    const ratio = Math.min(window.devicePixelRatio || 1, 3)
    const width = Math.round(stageSize.width * ratio)
    const height = Math.round(stageSize.height * ratio)
    if (canvas.width !== width) canvas.width = width
    if (canvas.height !== height) canvas.height = height
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    ctx.setTransform(1, 0, 0, 1, 0, 0)
    ctx.clearRect(0, 0, width, height)
    if (!frame || !size) return
    ctx.save()
    ctx.setTransform(ratio * frame.scale, 0, 0, ratio * frame.scale, ratio * frame.left, ratio * frame.top)
    // Match the export, which cuts marks off at the image edge.
    ctx.beginPath()
    ctx.rect(0, 0, size.width, size.height)
    ctx.clip()
    drawStrokes(ctx, active ? [...strokes, active] : strokes)
    ctx.restore()
  }

  function commit(next) {
    history = [...history, strokes]
    strokes = next
  }

  function undo() {
    if (active) { cancelGesture(); return }
    if (!history.length) return
    strokes = history[history.length - 1]
    history = history.slice(0, -1)
    keepFocus()
  }

  function clear() {
    cancelGesture()
    if (strokes.length) commit([])
    keepFocus()
  }

  // A focused button that becomes disabled drops focus to the page, which would
  // take keyboard control away from the viewer.
  function keepFocus() {
    if (!history.length || !strokes.length) stage?.focus({ preventScroll: true })
  }

  function cancelGesture() {
    active = null
    activePointer = null
    navigating = false
    pointers.clear()
  }

  function zoomBy(factor) {
    if (!frame) return
    const center = { x: stageSize.width / 2, y: stageSize.height / 2 }
    view = moveView(size, stageSize, view, center, center, factor)
  }

  function panBy(x, y) {
    if (frame) view = moveView(size, stageSize, view, { x: 0, y: 0 }, { x, y })
  }

  function stagePoint(e) {
    const rect = stage.getBoundingClientRect()
    return { x: e.clientX - rect.left, y: e.clientY - rect.top }
  }

  function imagePoint(point) {
    return {
      x: clamp((point.x - frame.left) / frame.scale, 0, size.width),
      y: clamp((point.y - frame.top) / frame.scale, 0, size.height),
    }
  }

  function nearImage(point) {
    return point.x >= frame.left - EDGE_SLOP && point.x <= frame.left + size.width * frame.scale + EDGE_SLOP
      && point.y >= frame.top - EDGE_SLOP && point.y <= frame.top + size.height * frame.scale + EDGE_SLOP
  }

  // Midpoint and spread of the pointers that are down (spread 0 for one).
  function grip() {
    const [a, b = a] = [...pointers.values()]
    return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, spread: Math.hypot(a.x - b.x, a.y - b.y) }
  }

  function pointerdown(e) {
    if (saving || !frame || e.button !== 0) return
    if (e.pointerType === 'pen') cancelGesture() // a resting palm may have landed first
    else if (active?.fromPen) return
    if (pointers.size >= 2) return
    const point = stagePoint(e)
    stage.setPointerCapture(e.pointerId)
    pointers.set(e.pointerId, point)
    if (tool === 'move' || pointers.size > 1) {
      // A second finger turns a drawing gesture into pinch and pan.
      active = null
      activePointer = null
      navigating = true
    } else if (nearImage(point)) {
      const start = imagePoint(point)
      activePointer = e.pointerId
      active = { tool, width: LINE_WIDTH / frame.scale, points: tool === 'pen' ? [start] : [start, start], fromPen: e.pointerType === 'pen' }
    }
  }

  function pointermove(e) {
    if (!frame || !pointers.has(e.pointerId)) return
    if (navigating) {
      const from = grip()
      pointers.set(e.pointerId, stagePoint(e))
      const to = grip()
      view = moveView(size, stageSize, view, from, to, from.spread && to.spread ? to.spread / from.spread : 1)
      return
    }
    pointers.set(e.pointerId, stagePoint(e))
    if (!active || e.pointerId !== activePointer) return
    if (active.tool === 'pen') {
      const samples = e.getCoalescedEvents?.() || []
      for (const sample of samples.length ? samples : [e]) active.points.push(imagePoint(stagePoint(sample)))
      active = active
    } else {
      active = { ...active, points: [active.points[0], imagePoint(stagePoint(e))] }
    }
  }

  function pointerup(e) {
    if (!pointers.delete(e.pointerId)) return
    if (active && e.pointerId === activePointer) {
      const [start, end] = active.points
      if (active.tool === 'pen' || Math.hypot(end.x - start.x, end.y - start.y) * frame.scale >= MIN_SHAPE) commit([...strokes, active])
      active = null
      activePointer = null
    }
    // After a pinch, the finger still down keeps panning instead of drawing.
    if (!pointers.size) navigating = false
  }

  function pointercancel(e) {
    if (!pointers.delete(e.pointerId)) return
    if (e.pointerId === activePointer) { active = null; activePointer = null }
    if (!pointers.size) navigating = false
  }

  // Trackpad pinch arrives as a wheel event with ctrlKey set.
  function wheel(e) {
    if (!frame || active) return
    const unit = e.deltaMode === 1 ? 16 : 1
    if (e.ctrlKey || e.metaKey) {
      const point = stagePoint(e)
      view = moveView(size, stageSize, view, point, point, Math.exp(-clamp(e.deltaY * unit, -30, 30) * 0.01))
    } else {
      panBy(-e.deltaX * unit, -e.deltaY * unit)
    }
  }

  function keydown(e) {
    if (saving) return
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'z') {
      e.preventDefault()
      e.stopPropagation()
      undo()
    } else if (e.key === 'Escape' && active) {
      e.preventDefault()
      e.stopPropagation()
      cancelGesture()
    } else if (e.key.startsWith('Arrow') && !e.altKey && !e.ctrlKey && !e.metaKey) {
      // The viewer uses arrow keys to change artifact, which would lose marks.
      e.stopPropagation()
      if (e.target !== stage) return
      e.preventDefault()
      if (e.key === 'ArrowLeft') panBy(PAN_STEP, 0)
      else if (e.key === 'ArrowRight') panBy(-PAN_STEP, 0)
      else if (e.key === 'ArrowUp') panBy(0, PAN_STEP)
      else panBy(0, -PAN_STEP)
    }
  }
</script>

<!-- Touch events stop here because the viewer treats swipes as gallery steps. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="markup"
  inert={saving}
  aria-busy={saving}
  on:keydown={keydown}
  on:touchstart|passive|stopPropagation={() => {}}
  on:touchend|stopPropagation={() => {}}
>
  <div class="markup-toolbar" role="toolbar" aria-label="Markup tools">
    <div class="tool-group drawing">
      {#each TOOLS as option (option.id)}
        <button type="button" class="markup-btn" aria-label={option.label} title={option.label} aria-pressed={tool === option.id} on:click={() => tool = option.id}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d={option.path} /></svg>
          {option.label}
        </button>
      {/each}
    </div>
    <div class="tool-group">
      <button type="button" class="markup-btn" aria-label="Undo" title="Undo" disabled={saving || !history.length} on:click={undo}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5L4 9l4 4M4 9h10a5 5 0 0 1 0 10H8" /></svg>
        Undo
      </button>
      <button type="button" class="markup-btn" title="Clear all marks" disabled={saving || !strokes.length} on:click={clear}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m3 14 11-11 7 7-11 11H8l-5-5zM8 9l7 7m-5 5h11"/></svg>
        Clear
      </button>
    </div>
    <div class="tool-group zoom">
      <button type="button" class="markup-btn zoom-step" aria-label="Zoom out" title="Zoom out" on:click={() => zoomBy(1 / 1.5)}>−</button>
      <button type="button" class="markup-btn" aria-label="Fit" title="Fit to screen" on:click={() => view = { ...view, zoom: 1 }}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9V4h5m6 0h5v5m0 6v5h-5m-6 0H4v-5"/></svg>
        {view.zoom === 1 ? 'Fit' : `${Math.round(view.zoom * 100)}%`}
      </button>
      <button type="button" class="markup-btn zoom-step" aria-label="Zoom in" title="Zoom in" on:click={() => zoomBy(1.5)}>+</button>
    </div>
  </div>

  <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
  <div
    bind:this={stage}
    bind:clientWidth={stageWidth}
    bind:clientHeight={stageHeight}
    class="markup-stage"
    class:moving={tool === 'move'}
    role="application"
    aria-label={`Draw on ${title || 'image'}`}
    tabindex="0"
    on:pointerdown={pointerdown}
    on:pointermove={pointermove}
    on:pointerup={pointerup}
    on:pointercancel={pointercancel}
    on:wheel|nonpassive|preventDefault={wheel}
    on:contextmenu|preventDefault={() => {}}
  >
    {#key src}
      <img
        bind:this={image}
        {src}
        alt={title || ''}
        draggable="false"
        class:pending={!frame}
        style={frame ? `left:${frame.left}px;top:${frame.top}px;width:${size.width * frame.scale}px;height:${size.height * frame.scale}px` : ''}
        on:load={imageLoaded}
        on:error={() => failed = true}
      />
    {/key}
    <canvas bind:this={canvas} aria-hidden="true"></canvas>
    {#if failed}
      <p class="markup-status" role="status">Image couldn’t be loaded for markup.</p>
    {:else if !size}
      <p class="markup-status" role="status">Loading image…</p>
    {/if}
  </div>
</div>

<style>
  .markup {
    position:absolute; inset:0; display:flex; flex-direction:column;
    background:radial-gradient(circle, #90b5d51c 1px, transparent 1px) center / 18px 18px,
      radial-gradient(ellipse at top, #182839, #0a101b 82%);
    color:#e5e7eb; font-family:system-ui,sans-serif;
  }
  .markup-toolbar { display:flex; flex-wrap:wrap; justify-content:center; gap:10px; padding:12px 6px 4px; }
  .tool-group { display:flex; gap:2px; padding:4px; border:1px solid #ffffff1c; border-radius:15px; background:#111a29; box-shadow:0 4px 16px #0003; }
  .markup-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 44px;
    min-height: 44px;
    padding: 6px 12px;
    gap: 7px;
    font: 500 13px/1.2 system-ui,sans-serif;
    border-radius: 10px;
    color: #c3d1e3;
    border: 1px solid transparent;
    background: transparent;
    white-space: nowrap;
    touch-action: manipulation;
  }
  .markup-btn:hover:not(:disabled) { background:#233147; }
  .drawing .markup-btn[aria-pressed="true"] { color:#05232c; background:#67e8f9; font-weight:650; }
  .markup-btn:disabled { opacity:.4; }
  .markup-btn:focus-visible { outline:2px solid #67e8f9; outline-offset:2px; }
  .markup-btn svg { width:20px; height:20px; fill:none; stroke:currentColor; stroke-width:2; stroke-linecap:round; stroke-linejoin:round; }
  .zoom-step { font-size:20px; }
  .markup-stage { position:relative; flex:1; min-height:0; overflow:hidden; outline:none; cursor:crosshair; touch-action:none; user-select:none; -webkit-user-select:none; -webkit-touch-callout:none; }
  .markup-stage.moving { cursor:grab; }
  .markup-stage:focus-visible { box-shadow:inset 0 0 0 2px #67e8f9; }
  .markup-stage img { position:absolute; max-width:none; max-height:none; pointer-events:none; box-shadow:0 0 0 1px #ffffff26,0 12px 36px #0007; }
  .markup-stage img.pending { visibility:hidden; }
  .markup-stage canvas { position:absolute; inset:0; width:100%; height:100%; pointer-events:none; }
  .markup-status { position:absolute; inset:0; display:flex; align-items:center; justify-content:center; padding:24px; text-align:center; font-size:14px; color:#9ca3af; pointer-events:none; }
  @media(max-width:780px) {
    .markup-toolbar { gap:5px; padding:7px 3px 2px; }
    .tool-group { gap:0; padding:2px; border-radius:12px; }
    .markup-btn:not(.zoom-step) { flex-direction:column; font-size:11px; gap:3px; padding:4px 2px; min-width:clamp(42px,12vw,54px); }
    .markup-btn svg { width:18px; height:18px; }
  }
  @media(max-width:500px) and (pointer:coarse) { .zoom-step { display:none; } }
  @media(max-width:500px) and (pointer:fine) {
    .zoom .zoom-step { min-width:30px; padding:2px; }
    .markup-btn:not(.zoom-step) { min-width:39px; font-size:10px; }
  }
</style>
