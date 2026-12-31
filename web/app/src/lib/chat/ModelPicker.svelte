<!-- web/app/src/lib/chat/ModelPicker.svelte -->
<script>
  // The model picker of the chat header and the start box: providers down the
  // side, search across all of them, one radio per model. It only reports a
  // choice (chosen, bound); the caller's footer decides when it takes effect.
  import { onMount } from 'svelte'
  import { modelDisplayName } from './modelDisplayName.js'
  import { providerLabel } from './providerNames.js'
  import { providerLogo } from './providerLogos.js'

  export let models = []        // [{ provider, id, name? }]
  export let chosen = ''        // "provider/id"
  export let current = ''       // marked with currentLabel in the list
  export let currentLabel = 'Current'
  export let label = 'Session settings'
  export let showModels = true
  export let isPi = true
  export let detail = ''        // small line under the title
  export let detailLabel = undefined
  export let busy = false       // list still loading, or failed
  export let onClose = () => {}
  export let element = undefined

  const groupName = 'model-' + Math.random().toString(36).slice(2)
  let query = ''
  let provider = (chosen || current).split('/')[0]

  // The list, and with it the choice, can arrive after the picker opened.
  $: if (!provider) provider = (chosen || current).split('/')[0]
  $: providers = [...new Set(models.map(model => model.provider))]
  $: active = providers.includes(provider) ? provider : providers[0] || ''
  $: visible = models.filter(model => `${modelDisplayName(model)} ${model.provider} ${model.id}`.toLowerCase().includes(query.trim().toLowerCase()) && (query.trim() || model.provider === active))

  onMount(() => (element?.querySelector('input[type=search]') || element?.querySelector('select,button'))?.focus())

  function keydown(event) {
    if (event.key === 'Escape') { event.preventDefault(); onClose(); return }
    if (event.key !== 'Tab') return
    const buttons = Array.from(element?.querySelectorAll('button:not([disabled]),input:not([disabled]),select:not([disabled])') || [])
    const first = buttons[0], last = buttons.at(-1)
    if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last?.focus() }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first?.focus() }
  }
</script>

<section bind:this={element} on:keydown={keydown} tabindex="-1" class="relative flex w-full max-w-[420px] max-h-full min-h-0 overflow-hidden rounded-2xl border border-white/10 bg-[#1c1c1f] shadow-2xl" role="dialog" aria-modal="true" aria-label={label}>
  {#if showModels && providers.length}
    <nav aria-label="Model providers" class="shrink-0 w-[52px] flex flex-col items-center gap-1 overflow-y-auto bg-black/25 py-3 border-r border-white/5">
      {#each providers as p}
        <button type="button" aria-label={'Provider '+providerLabel(p)} aria-pressed={active===p && !query.trim()} aria-description={isPi ? 'Pi provider '+p : undefined} title={providerLabel(p)+' · '+p} class={'relative shrink-0 w-10 h-11 rounded-xl text-[14px] font-semibold transition-colors '+(active===p && !query.trim() ? 'bg-white/10 text-white ring-1 ring-inset ring-white/10' : 'text-gray-500 hover:text-gray-200 hover:bg-white/5')} on:click={()=>{provider=p;query=''}}><img src={providerLogo(p)} alt="" aria-hidden="true" class={'w-5 h-5 mx-auto brightness-0 invert '+(active===p && !query.trim() ? 'opacity-100' : 'opacity-60')} />{#if p==='anthropic-cli'}<span aria-hidden="true" class="absolute right-0 bottom-0 text-[8px] leading-3 px-0.5 rounded bg-[#303035] text-gray-300">CLI</span>{/if}</button>
      {/each}
    </nav>
  {/if}
  <div class="flex flex-col flex-1 min-w-0 min-h-0">
    <header class="shrink-0 flex items-start gap-2 pl-4 pr-2 pt-3 pb-2">
      <div class="flex-1 min-w-0"><h2 class="text-[15px] font-medium truncate">{query.trim() ? 'Search models' : showModels ? providerLabel(active) || 'Models' : 'Model settings'}</h2>{#if isPi}<p aria-label="Pi provider" class="text-[11px] text-gray-400 break-all">{#if query.trim()}All Pi providers{:else}Pi provider: <code>{active || current.split('/')[0]}</code>{/if}</p>{/if}{#if detail}<p aria-label={detailLabel} class="text-[12px] text-gray-500 truncate">{detail}</p>{/if}</div>
      <button type="button" class="shrink-0 w-11 h-11 -mt-1 rounded-lg text-gray-400 hover:bg-white/5" aria-label={'Close '+label.toLowerCase()} on:click={onClose}>×</button>
    </header>
    {#if showModels}<div class="shrink-0 px-2 pb-2"><input type="search" aria-label="Search models" placeholder="Search models" bind:value={query} class="block w-full min-w-0 h-11 rounded-xl px-3 bg-white/[0.06] placeholder:text-gray-500 text-[16px] sm:text-[14px] outline-none focus:ring-1 focus:ring-white/25" /></div>{/if}
    <div class="flex-1 min-h-0 overflow-y-auto overscroll-contain px-2 pb-2">
      <slot name="status" />
      {#if showModels}
        {#if query.trim()}<p class="px-2 pb-2 text-[12px] text-gray-400">Across all providers</p>{/if}
        <fieldset class="min-w-0 border-0 p-0 m-0"><legend class="sr-only">Model</legend>
          {#each visible as model (model.provider+'/'+model.id)}
            <label class={'flex items-center gap-2.5 px-2 py-2 min-h-[44px] rounded-lg cursor-pointer hover:bg-white/5 '+(chosen===model.provider+'/'+model.id ? 'text-white' : 'text-gray-300')}>
              <input type="radio" aria-description={isPi ? 'Pi provider '+model.provider : undefined} name={groupName} aria-label={modelDisplayName(model)+' · '+providerLabel(model.provider)} value={model.provider+'/'+model.id} bind:group={chosen} class="shrink-0 w-4 h-4 accent-white" />
              <span class="min-w-0 flex-1"><span class="block text-[14px] leading-5 break-words">{modelDisplayName(model)}</span>{#if query.trim()}<span class="block text-[11px] text-gray-500 break-words">{providerLabel(model.provider)} · <code>{model.provider}</code></span>{/if}</span>
              {#if model.provider+'/'+model.id===current}<span class="shrink-0 text-[10px] text-gray-500">{currentLabel}</span>{/if}
            </label>
          {/each}
        </fieldset>
        {#if !visible.length && !busy}<p role="status" class="px-3 py-6 text-[13px] text-gray-400">{query.trim() ? 'No models found' : 'No models available'}</p>{/if}
      {/if}
    </div>
    <footer class="shrink-0 border-t border-white/10 p-3 space-y-2"><slot name="footer" /></footer>
  </div>
</section>
