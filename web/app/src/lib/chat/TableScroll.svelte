<script>
  import { onMount } from 'svelte'
  export let children
  let viewport, maximum = 0, position = 0, fraction = 1, width = 0
  function measure() {
    if (!viewport) return
    width = viewport.clientWidth
    maximum = Math.max(0, viewport.scrollWidth - width)
    position = Math.min(maximum, Math.max(0, viewport.scrollLeft))
    fraction = viewport.scrollWidth ? width / viewport.scrollWidth : 1
  }
  function move(event) {
    viewport.scrollLeft = Number(event.currentTarget.value)
    measure()
  }
  function keydown(event) {
    if (event.altKey || event.ctrlKey || event.metaKey) return
    const direction = {ArrowLeft:-1, ArrowDown:-1, ArrowRight:1, ArrowUp:1, PageDown:1, PageUp:-1}[event.key]
    if (!direction) return
    event.preventDefault()
    event.stopPropagation()
    viewport.scrollLeft = Math.max(0, Math.min(maximum, position + direction * Math.max(24, width * (event.key.startsWith('Page') ? 0.9 : 0.1))))
    measure()
  }
  function viewportKeydown(event) {
    if (maximum <= 1 || event.altKey || event.ctrlKey || event.metaKey) return
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      // WebKit does not consistently scroll a focused overflow region by
      // default. Use the same bounded movement as the visible scrollbar.
      keydown(event)
    } else if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault()
      event.stopPropagation()
      viewport.scrollLeft = event.key === 'Home' ? 0 : maximum
      measure()
    }
  }
  onMount(() => {
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(viewport)
    if (viewport.firstElementChild) observer.observe(viewport.firstElementChild)
    return () => observer.disconnect()
  })
</script>
<div class="table-shell">
  {#if maximum > 1}<div class="scroll-hint">Scroll sideways to see all columns</div>{/if}
  <div bind:this={viewport} role="region" aria-label="Table" aria-description={maximum > 1 ? "Scroll horizontally to view additional columns" : undefined} tabindex={maximum > 1 ? 0 : -1} class="table-viewport" on:scroll={measure} on:keydown={viewportKeydown}>
    {@render children()}
  </div>
  {#if maximum > 1}
    <div class="scroll-control">
      <input type="range" aria-label="Scroll table horizontally" aria-valuetext={Math.round(position / maximum * 100) + "% scrolled"} min="0" max={maximum} step="1" value={position} on:input={move} on:keydown={keydown} style:--thumb-width={Math.max(24, fraction * (width - 16)) + 'px'} />
    </div>
  {/if}
</div>
<style>
  .table-shell { margin:16px 0; max-width:100%; min-width:0; border:1px solid #ffffff1a; border-radius:12px; background:#ffffff05; overflow:hidden; }
  .scroll-hint { padding:6px 12px; color:#a7b3c4; font-size:12px; line-height:18px; }
  .table-viewport { max-width:100%; overflow-x:auto; scrollbar-width:none; }
  .table-viewport::-webkit-scrollbar { display:none; }
  .table-viewport:focus-visible { outline:2px solid #67e8f9; outline-offset:-2px; }
  .scroll-control { padding:0 8px; border-top:1px solid #ffffff0d; }
  input { --thumb-color:#94a3b8; display:block; appearance:none; -webkit-appearance:none; width:100%; height:28px; margin:0; background:transparent; cursor:ew-resize; }
  input::-webkit-slider-runnable-track { height:8px; border-radius:4px; background:#ffffff18; }
  input::-moz-range-track { height:8px; border-radius:4px; background:#ffffff18; }
  input::-webkit-slider-thumb { appearance:none; -webkit-appearance:none; height:8px; width:var(--thumb-width); max-width:100%; border:0; border-radius:4px; background:var(--thumb-color); }
  input::-moz-range-thumb { height:8px; width:var(--thumb-width); max-width:100%; border:0; border-radius:4px; background:var(--thumb-color); }
  input:hover, input:focus-visible { --thumb-color:#67e8f9; }
  input:focus-visible { outline:2px solid #67e8f9; outline-offset:-2px; border-radius:6px; }
  @media (pointer:coarse) {
    input { height:44px; }
    input::-webkit-slider-thumb { height:44px; margin-top:-18px; background:linear-gradient(transparent 18px,var(--thumb-color) 18px,var(--thumb-color) 26px,transparent 26px); }
    input::-moz-range-thumb { height:44px; background:linear-gradient(transparent 18px,var(--thumb-color) 18px,var(--thumb-color) 26px,transparent 26px); }
  }
  @media (forced-colors:active) { input { appearance:auto; } }
</style>
