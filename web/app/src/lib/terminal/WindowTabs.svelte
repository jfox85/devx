<script>
  export let windows
  export let chatActive
  export let switchWindow
</script>

<div role="tablist" aria-label="tmux windows" class="flex items-center self-stretch gap-1 px-2 overflow-x-auto max-lg:[scrollbar-width:none] flex-1 min-w-0">
  {#each windows as win}
    <button
      role="tab"
      aria-selected={win.active}
      on:click={() => switchWindow(win.index)}
      class="
        {chatActive ? 'text-[13px] font-sans' : 'text-xs lg:text-[11px] font-mono'} h-full lg:h-auto max-lg:min-w-11 py-1 px-2.5 shrink-0 whitespace-nowrap transition-colors
        {win.active
          ? 'text-cyan-300 lg:bg-cyan-950/50 border-b-2 border-cyan-500'
          : 'text-[#8597b2] lg:text-gray-600 hover:text-gray-300 border-b-2 border-transparent'}
      "
    >{win.index}:{win.name}</button>
  {/each}
</div>
