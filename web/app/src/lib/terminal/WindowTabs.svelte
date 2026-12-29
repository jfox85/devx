<script>
  export let windows
  export let chatActive
  export let switchWindow
</script>

<div role="tablist" aria-label="tmux windows" class="flex items-center gap-1 px-2 overflow-x-auto flex-1 min-w-0">
  {#each windows as win}
    <button
      role="tab"
      aria-selected={win.active}
      on:click={() => switchWindow(win.index)}
      class="
        {chatActive ? 'text-[13px] font-sans' : 'text-[11px] font-mono'} py-1 px-2.5 shrink-0 whitespace-nowrap transition-colors
        {win.active
          ? 'text-cyan-300 bg-cyan-950/50 border-b-2 border-cyan-500'
          : 'text-gray-600 hover:text-gray-300 border-b-2 border-transparent'}
      "
    >{win.index}:{win.name}</button>
  {/each}
</div>
