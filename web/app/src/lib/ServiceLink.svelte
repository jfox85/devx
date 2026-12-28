<script>
  import { openExternal } from './desktopBridge.js'
  export let svc
  export let url
  export let listening = undefined
  export let onError = () => {}
  function open(event) {
    if (openExternal(url, err => onError(err?.message || String(err)))) event.preventDefault()
  }
</script>

<a href={url} target="_blank" rel="noopener noreferrer" on:click={open}
  class="flex items-center gap-2 min-h-11 lg:min-h-9 text-[11px] font-mono text-cyan-400 hover:text-cyan-300 min-w-0">
  <span class="shrink-0 text-gray-400">{svc}</span>
  <span class="truncate">{url.replace(/^https?:\/\//i, '').split(/[?#]/)[0]}</span>
  {#if listening !== undefined}
    <span class="shrink-0 {listening ? 'text-emerald-400' : 'text-amber-300'}" title="Worker loopback port at last check">{listening ? 'listening' : 'not listening'}</span>
  {/if}
  <span aria-hidden="true" class="text-gray-500">↗</span>
</a>
