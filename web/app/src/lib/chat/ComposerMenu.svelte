<script>
  // What the + button of a prompt box opens: a small card of icon rows, with
  // room for settings below them. Put it in a positioned box, after its button.
  import { onMount } from 'svelte'
  import { isCovered } from './dictationHotkey.js'

  export let label
  /** Groups of { label, icon, run, disabled }, with a line between the groups. */
  export let groups = []
  /** The + button, which closes the menu by itself. */
  export let trigger = null
  /** Opens above the box instead of below it. */
  export let above = false
  /** close(refocus): refocus is true when focus should go back to the button. */
  export let close

  const ICONS = {
    photos: ['M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z', 'm3 16 5-5 4 4 3-3 6 6', 'M15.5 8.5h.01'],
    camera: ['M8 6l1.5-2h5L16 6h3a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2z', 'M12 9.5a3.5 3.5 0 1 0 0 7 3.5 3.5 0 0 0 0-7z'],
    file: ['M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z', 'M14 3v5h5'],
    commands: ['M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z', 'm13.5 8-3 8'],
    history: ['M3.5 12a8.5 8.5 0 1 0 2.6-6.1L3.5 8.4', 'M3.5 4v4.4h4.4', 'M12 7.5V12l3 2'],
  }
  $: shown = groups.filter(group => group.length)

  const GAP = 8, LEAST = 160
  let menu, maxHeight = null, lowered = 0
  function scrollerOf(element) {
    while (element && !/auto|scroll/.test(getComputedStyle(element).overflowY)) element = element.parentElement
    return element
  }
  // All of it stays in reach, also when it grows or the window shrinks.
  function fit() {
    const box = menu?.offsetParent
    if (!box) return
    if (above) {
      const pane = (menu.closest('.chat-pane') ?? document.documentElement).getBoundingClientRect()
      const room = box.getBoundingClientRect().top - Math.max(0, pane.top) - 2 * GAP
      // With hardly any room above the box, it lies over the box too.
      maxHeight = Math.max(room, Math.min(LEAST, pane.height - 2 * GAP))
      lowered = maxHeight - room
    } else {
      maxHeight = (scrollerOf(box.parentElement)?.clientHeight || innerHeight) - 2 * GAP
      menu.scrollIntoView?.({ block: 'nearest' })
    }
  }
  onMount(() => {
    // Safari does not focus a clicked button, and Tab goes on from there.
    if (!menu.contains(document.activeElement)) trigger?.focus({ preventScroll: true })
    fit()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(fit)
    // The box's parent too: notes that come below the box move it up.
    const box = menu.offsetParent
    for (const element of [menu, box, box?.parentElement, above ? menu.closest('.chat-pane') : scrollerOf(box?.parentElement)]) if (element) observer.observe(element)
    return () => observer.disconnect()
  })

  function leave(event) {
    const { target } = event
    if (!menu || menu.contains(target) || trigger?.contains(target)) return
    if (target.contains?.(menu)) {
      // Pressing text in the menu focuses the dialog around it.
      if (event.type === 'focusin') return
      // The scrollbar of the dialog, to reach the rest of the menu.
      if (target.clientWidth && event.offsetX >= target.clientWidth) return
    }
    close(false)
  }
  function keydown(event) {
    // While a shortcut is being chosen, Escape is that button's.
    if (event.key !== 'Escape' || event.isComposing || event.target?.closest?.('[data-shortcut-input]') || isCovered(menu)) return
    event.preventDefault()
    event.stopPropagation()
    close(true)
  }
</script>

<svelte:document on:pointerdown|capture={leave} on:focusin|capture={leave} />
<svelte:window on:keydown|capture={keydown} on:resize={fit} />

<div bind:this={menu} role="group" aria-label={label} class="menu" class:above style:max-height={maxHeight ? maxHeight + 'px' : null} style:--lowered={lowered + 'px'}>
  {#each shown as group, index}
    {#if index}<hr />{/if}
    {#each group as item (item.label)}
      <button type="button" disabled={item.disabled} on:click={item.run}>
        <svg aria-hidden="true" viewBox="0 0 24 24">{#each ICONS[item.icon] as d}<path {d} />{/each}</svg>{item.label}
      </button>
    {/each}
  {/each}
  {#if $$slots.default}<slot />{/if}
</div>

<style>
  .menu { position:absolute; left:0; top:calc(100% + 6px); z-index:40; width:272px; max-width:100%; overflow-y:auto; overscroll-behavior:contain; scroll-margin:8px; padding:6px; border:1px solid rgb(255 255 255 / .1); border-radius:16px; background:#1c2638; box-shadow:0 12px 32px rgb(0 0 0 / .5); color:#e5e7eb; font-family:var(--font-sans); font-size:15px; line-height:20px; text-align:left; }
  .menu.above { top:auto; bottom:calc(100% + 8px - var(--lowered)); }
  .menu :global(hr) { margin:6px 10px; border:0; border-top:1px solid rgb(255 255 255 / .08); }
  /* The rows of the settings in the slot look the same. */
  .menu :global(button), .menu :global(label) { display:flex; align-items:center; gap:12px; width:100%; min-height:44px; padding:0 10px; border-radius:10px; text-align:left; cursor:pointer; }
  .menu :global(button:hover), .menu :global(label:hover) { background:rgb(255 255 255 / .06); }
  .menu :global(button:disabled) { opacity:.4; cursor:default; background:none; }
  .menu :global(button:active:enabled) { background:rgb(255 255 255 / .1); }
  .menu :global(button:focus-visible), .menu :global(label:has(:focus-visible)) { outline:2px solid rgb(34 211 238 / .55); outline-offset:-2px; }
  .menu :global(svg) { flex:none; width:20px; height:20px; fill:none; stroke:#9ca3af; stroke-width:1.7; stroke-linecap:round; stroke-linejoin:round; }
  @media (min-width:1024px) and (pointer:fine) {
    .menu { font-size:13px; }
    .menu :global(button), .menu :global(label) { min-height:34px; }
    .menu :global(svg) { width:18px; height:18px; }
  }
</style>
