<script>
  export let detailOpen
</script>

<!-- Keep the same list mounted across navigations on both screen sizes. -->
<div class="relative flex h-dvh overflow-hidden bg-[#0a0e1a]">
  <div class="flex-col shrink-0 border-r border-[#1e2d4a] lg:flex lg:w-72 xl:w-80 {detailOpen ? 'hidden' : 'flex w-full'}">
    <slot name="sidebar" />
  </div>
  <div class="flex-1 flex-col min-w-0 min-h-0 lg:flex {detailOpen ? 'flex' : 'hidden'}">
    {#if detailOpen}
      <slot name="detail" />
    {:else}
      <div class="flex-1 flex flex-col items-center justify-center text-gray-700 select-none">
        <div class="text-5xl mb-4 opacity-10">⌨</div>
        <p class="text-xs font-mono tracking-widest uppercase opacity-50">select a session</p>
      </div>
    {/if}
  </div>
  <slot />
</div>
