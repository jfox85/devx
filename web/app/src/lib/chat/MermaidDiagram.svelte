<script>
  import { onDestroy, tick } from 'svelte'
  import { cachedMermaid, isSourceError, renderMermaid } from './mermaid.js'
  export let source
  export let copied = false
  export let copyError = false
  export let onCopy = () => {}
  /** Called after the block changes height, so the chat can stay at the bottom. */
  export let onLayout = () => {}
  let diagram = null, failure = '', showSource = false, actualSize = false, available = 0, attempt = 0
  const button = 'shrink-0 whitespace-nowrap min-h-[44px] min-w-[44px] px-2 rounded-md text-gray-400 hover:text-gray-100 focus-visible:outline-2 focus-visible:outline-cyan-400'
  const focusRing = 'focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-cyan-400'

  $: draw(source)
  // 24px is the padding around the image.
  $: wide = !!diagram && available > 0 && diagram.width > available - 24
  $: scrolls = wide && actualSize

  async function draw(text) {
    const current = ++attempt
    failure = ''
    showSource = false
    actualSize = false
    diagram = cachedMermaid(text)
    if (diagram) return
    try {
      const result = await renderMermaid(text, () => current !== attempt)
      if (current !== attempt) return
      diagram = result
    } catch (error) {
      if (current !== attempt) return
      failure = isSourceError(error) ? 'source' : 'load'
    }
    await tick()
    if (current === attempt) onLayout()
  }

  async function imageFailed() {
    diagram = null
    failure = 'source'
    await tick()
    onLayout()
  }

  onDestroy(() => { attempt++ })
</script>

<div class="my-4 rounded-xl border border-white/[0.06] bg-[#0d1220] overflow-hidden" data-mermaid aria-busy={!diagram && !failure}>
  <div class="flex flex-wrap items-center px-3 py-1 border-b border-white/[0.06] text-[12px] text-gray-400">
    <span class="mr-auto">{!diagram && !failure ? 'mermaid · drawing…' : 'mermaid'}</span>
    {#if diagram}
      {#if !showSource && wide}
        <button type="button" class={button} on:click={() => { actualSize = !actualSize }}>{actualSize ? 'Fit' : 'Full size'}</button>
      {/if}
      <button type="button" class={button} on:click={() => { showSource = !showSource }}>{showSource ? 'Diagram' : 'Source'}</button>
    {/if}
    <button type="button" aria-label={copied ? 'Copied diagram source' : 'Copy diagram source'} class={button} on:click={onCopy}>{copied ? 'Copied' : 'Copy'}</button>
  </div>
  <div bind:clientWidth={available}>
    {#if diagram && !showSource}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <div class="overflow-x-auto {focusRing}" role={scrolls ? 'region' : undefined} aria-label={scrolls ? 'Diagram, scrolls sideways' : undefined} tabindex={scrolls ? 0 : undefined}>
        <div class="p-3 {scrolls ? 'w-max' : ''}">
          <img src={diagram.src} width={diagram.width} height={diagram.height} on:error={imageFailed} alt="Mermaid diagram. Choose Source to read it as text." class="block mx-auto h-auto {scrolls ? 'max-w-none' : 'max-w-full'}" />
        </div>
      </div>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <pre tabindex="0" aria-label="Diagram source" class="font-mono overflow-x-auto p-3 text-[13px] leading-[1.55] text-gray-200 {focusRing}"><code>{source}</code></pre>
    {/if}
  </div>
  {#if failure === 'source'}
    <p class="px-3 pb-3 text-[13px] text-gray-400" role="status">Couldn’t draw this diagram, so here is its source.</p>
  {:else if failure === 'load'}
    <div class="px-3 pb-2 flex flex-wrap items-center gap-x-2 text-[13px] text-gray-400">
      <p role="status">Couldn’t load the diagram viewer. Try again, or reload the page if DevX was just updated.</p>
      <button type="button" class="{button} underline" on:click={() => draw(source)}>Try again</button>
    </div>
  {/if}
  {#if copyError}<p class="px-3 pb-3 text-[13px] text-amber-200" role="alert">Couldn’t copy. {diagram && !showSource ? 'Choose Source and select' : 'Select'} the text to copy manually.</p>{/if}
</div>
