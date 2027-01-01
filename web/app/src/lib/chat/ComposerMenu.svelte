<script>
  // What the + button of a prompt box opens: a small card of icon rows, with
  // room for settings below them. Put it in a positioned box, after its button.
  import { onMount } from 'svelte'

  export let label
  /** Groups of { label, icon, run }, with a line between the groups. */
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

  let menu, maxHeight = null
  onMount(() => {
    // Never taller than the pane above the box: the top would be out of reach.
    const pane = above && menu.closest('.chat-pane')
    if (pane) maxHeight = Math.max(120, (menu.offsetParent ?? menu).getBoundingClientRect().top - pane.getBoundingClientRect().top - 16)
    else menu.scrollIntoView?.({ block: 'nearest' })
  })

  function leave(event) {
    if (!menu || menu.contains(event.target) || trigger?.contains(event.target)) return
    close(false)
  }
  function keydown(event) {
    // While a shortcut is being chosen, Escape is that button's.
    if (event.key !== 'Escape' || event.target?.closest?.('[data-shortcut-input]')) return
    event.preventDefault()
    event.stopPropagation()
    close(true)
  }
</script>

<svelte:document on:pointerdown|capture={leave} on:focusin|capture={leave} />
<svelte:window on:keydown|capture={keydown} />

<div bind:this={menu} role="group" aria-label={label} class="menu" class:above style:max-height={maxHeight ? maxHeight + 'px' : null}>
  {#each shown as group, index}
    {#if index}<hr />{/if}
    {#each group as item (item.label)}
      <button type="button" on:click={item.run}>
        <svg aria-hidden="true" viewBox="0 0 24 24">{#each ICONS[item.icon] as d}<path {d} />{/each}</svg>{item.label}
      </button>
    {/each}
  {/each}
  {#if $$slots.default}<slot />{/if}
</div>

<style>
  .menu { position:absolute; left:0; top:calc(100% + 6px); z-index:40; width:272px; max-width:100%; overflow-y:auto; overscroll-behavior:contain; padding:6px; border:1px solid rgb(255 255 255 / .1); border-radius:16px; background:#1c2638; box-shadow:0 12px 32px rgb(0 0 0 / .5); color:#e5e7eb; font-family:var(--font-sans); font-size:15px; line-height:20px; text-align:left; }
  .menu.above { top:auto; bottom:calc(100% + 8px); }
  .menu :global(hr) { margin:6px 10px; border:0; border-top:1px solid rgb(255 255 255 / .08); }
  /* The rows of the settings in the slot look the same. */
  .menu :global(button), .menu :global(label) { display:flex; align-items:center; gap:12px; width:100%; min-height:44px; padding:0 10px; border-radius:10px; text-align:left; cursor:pointer; }
  .menu :global(button:hover), .menu :global(label:hover) { background:rgb(255 255 255 / .06); }
  .menu :global(button:active) { background:rgb(255 255 255 / .1); }
  .menu :global(button:focus-visible), .menu :global(label:has(:focus-visible)) { outline:2px solid rgb(34 211 238 / .55); outline-offset:-2px; }
  .menu :global(svg) { flex:none; width:20px; height:20px; fill:none; stroke:#9ca3af; stroke-width:1.7; stroke-linecap:round; stroke-linejoin:round; }
  @media (min-width:1024px) and (pointer:fine) {
    .menu { font-size:13px; }
    .menu :global(button), .menu :global(label) { min-height:34px; }
    .menu :global(svg) { width:18px; height:18px; }
  }
</style>
