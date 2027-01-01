<script>
  import { tick } from 'svelte'
  import { renderMermaid } from './mermaid.js'
  export let source
  export let copied = false
  export let onCopy = () => {}
  /** Called after the block changes height, so the chat can stay at the bottom. */
  export let onLayout = () => {}
  let diagram = null, failed = false, showSource = false, actualSize = false, available = 0, attempt = 0
  const button = 'min-h-[44px] min-w-[44px] px-2 rounded-md text-gray-400 hover:text-gray-100 focus-visible:outline-2 focus-visible:outline-cyan-400'

  $: draw(source)
  // 24px is the padding around the image.
  $: shrunk = !!diagram && available > 0 && diagram.width > available - 24

  async function draw(text) {
    const current = ++attempt
    diagram = null
    failed = false
    try {
      const result = await renderMermaid(text)
      if (current !== attempt) return
      diagram = result
    } catch {
      if (current !== attempt) return
      failed = true
    }
    await tick()
    onLayout()
  }
</script>

<div class="my-4 rounded-xl border border-white/[0.06] bg-[#0d1220] overflow-hidden" data-mermaid>
  <div class="flex items-center px-3 py-1 border-b border-white/[0.06] text-[12px] text-gray-400">
    <span class="mr-auto">mermaid</span>
    {#if diagram}
      {#if !showSource && (shrunk || actualSize)}
        <button type="button" class={button} on:click={() => { actualSize = !actualSize }}>{actualSize ? 'Fit' : 'Full size'}</button>
      {/if}
      <button type="button" class={button} on:click={() => { showSource = !showSource }}>{showSource ? 'Diagram' : 'Source'}</button>
    {/if}
    <button type="button" aria-label="Copy diagram source" class={button} on:click={onCopy}>{copied ? 'Copied' : 'Copy'}</button>
  </div>
  <div bind:clientWidth={available}>
    {#if diagram && !showSource}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <div class="overflow-x-auto p-3 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-cyan-400" role="region" aria-label="Diagram" tabindex={actualSize ? 0 : -1}>
        <img src={diagram.src} width={diagram.width} height={diagram.height} alt="Mermaid diagram. Choose Source to read it as text." class="block mx-auto h-auto {actualSize ? 'max-w-none' : 'max-w-full'}" />
      </div>
    {:else}
      <pre class="font-mono overflow-x-auto p-3 text-[13px] leading-[1.55] text-gray-200"><code>{source}</code></pre>
    {/if}
  </div>
  {#if failed}<p class="px-3 pb-3 text-[13px] text-gray-400" role="status">Couldn’t draw this diagram, so here is its source.</p>{/if}
</div>
