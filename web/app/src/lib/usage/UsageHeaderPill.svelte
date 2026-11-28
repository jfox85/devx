<!-- web/app/src/lib/usage/UsageHeaderPill.svelte -->
<!--
  Compact provider-usage summary for the session header's open middle section
  (SessionTopbar), sitting between the session facts and the Status toggle.

  Tuned for a single 48px-tall row: one short group per provider account
  (name · bar · percent) and no reset times, so it reads at a glance without
  competing with the facts strip. Once there are GAUGE_THRESHOLD or more
  accounts it switches to compact circular gauges (percent inside, account name
  below) so a long subscription list still fits. The strip is width-bounded and
  scrolls horizontally rather than ever pushing the Status toggle out of the
  header. Clicking it opens the detail modal via the shared
  devx:showUsage event, as do the `u` hotkey, the mobile actions menu, and the
  desktop Cmd+U menu item.

  Desktop/tablet only: the session header itself is hidden below lg, where the
  actions menu carries the "Provider usage" entry instead.
-->
<script>
  import {
    tone, percent, toneTextClass, toneBarClass, toneRingClass, stripAriaLabel,
    headerLayout, accountName, shortAccountName, windowLabelWords,
  } from './usageFormat.js'

  export let usage = null       // Usage shape from GET /api/usage, or null while unfetched

  $: state = usage?.state || 'loading'
  // Only providers with a usable primary window get a meter; a provider in the
  // error state would need more room than this row has, so it degrades to the
  // muted summary line below and the detail modal carries the message.
  $: providers = (usage?.providers || []).filter(p => p.state !== 'error' && p.primary)
  $: hasError = (usage?.providers || []).some(p => p.state === 'error')
  $: ariaLabel = stripAriaLabel(usage)
  // Count every account, not just the ones with a meter, so one account
  // flipping into error doesn't toggle the whole strip between layouts.
  $: layout = headerLayout((usage?.providers || []).length)

  // Ring geometry for the 22px gauges: r=9 in a 22x22 viewBox, 2.5px stroke.
  const RING_R = 9
  const RING_C = 2 * Math.PI * RING_R

  // Fade the strip's edge(s) while more accounts are scrolled out of view, so
  // a hidden scrollbar never silently hides accounts.
  let scrollEl
  let fadeRight = false
  let fadeLeft = false
  function updateFade() {
    if (!scrollEl) return
    const { scrollLeft, scrollWidth, clientWidth } = scrollEl
    fadeLeft = scrollLeft > 1
    fadeRight = scrollLeft + clientWidth < scrollWidth - 1
  }
  function observe(node) {
    const ro = new ResizeObserver(updateFade)
    ro.observe(node)
    if (node.firstElementChild) ro.observe(node.firstElementChild)
    updateFade()
    return { destroy: () => ro.disconnect() }
  }
  $: providers, layout, queueMicrotask(updateFade)

  function handleClick() {
    window.dispatchEvent(new CustomEvent('devx:showUsage'))
  }
</script>

{#if state === 'disabled' || state === 'loading'}
  <!-- Nothing while the first payload is in flight: a placeholder here would
       shift the facts strip on every page load. -->
{:else if state === 'unavailable' || providers.length === 0}
  <button
    type="button"
    on:click={handleClick}
    aria-label={ariaLabel}
    title="Redline is not reporting provider usage"
    class="shrink-0 px-2 h-full flex items-center text-[10px] font-mono text-gray-700 hover:text-gray-400 transition-colors"
  >
    usage&nbsp;·&nbsp;{hasError ? 'error' : 'n/a'}
  </button>
{:else}
  <!-- Bounded, horizontally scrollable wrapper: however many accounts Redline
       reports, the strip shrinks/scrolls instead of overflowing the header. -->
  <div
    bind:this={scrollEl}
    use:observe
    on:scroll={updateFade}
    class="usage-scroll min-w-0 max-w-[60%] h-full overflow-x-auto overflow-y-hidden"
    class:fade-right={fadeRight && !fadeLeft}
    class:fade-left={fadeLeft && !fadeRight}
    class:fade-both={fadeLeft && fadeRight}
    data-layout={layout}
    data-overflowing={fadeLeft || fadeRight}
  >
    <button
      type="button"
      on:click={handleClick}
      aria-label={ariaLabel}
      title="Provider usage details"
      class="flex items-center {layout === 'gauges' ? 'gap-1' : 'gap-3'} px-2 h-full w-max text-[10px] font-mono text-gray-500 hover:text-gray-300 hover:bg-[#0d1117] transition-colors rounded-sm
        focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-cyan-500"
    >
      {#each providers as provider (provider.id)}
        {@const isStale = provider.state === 'stale'}
        {@const remaining = provider.primary?.remaining ?? 0}
        {@const t = tone(remaining)}
        {@const pct = percent(remaining)}
        {@const tip = `${accountName(provider)} · ${windowLabelWords(provider.primary?.label)} · ${pct}% left${isStale ? ' (stale)' : ''}`}
        {#if layout === 'gauges'}
          <span class="flex flex-col items-center justify-center w-11 shrink-0 leading-none" title={tip} data-gauge>
            <span class="relative w-[22px] h-[22px]">
              <svg viewBox="0 0 22 22" class="w-full h-full -rotate-90" aria-hidden="true">
                <circle cx="11" cy="11" r={RING_R} fill="none" stroke-width="2.5" class="stroke-gray-800" />
                <circle
                  cx="11" cy="11" r={RING_R} fill="none" stroke-width="2.5" stroke="currentColor" stroke-linecap="round"
                  stroke-dasharray={RING_C} stroke-dashoffset={RING_C * (1 - pct / 100)}
                  class={isStale ? 'text-gray-600' : toneRingClass(t)}
                  opacity={pct === 0 ? 0 : 1}
                />
              </svg>
              <span
                data-tone={isStale ? 'stale' : t}
                class="absolute inset-0 flex items-center justify-center text-[8px] tracking-tighter {isStale ? 'text-gray-600' : toneTextClass(t)}"
              >{pct}</span>
            </span>
            <span class="mt-0.5 max-w-full truncate text-[8px] text-gray-600">{shortAccountName(provider)}</span>
          </span>
        {:else}
          <span class="flex items-center gap-1.5 shrink-0" title={tip}>
            <span class="text-gray-600">{provider.account_label || provider.provider}</span>
            <span class="text-gray-700">{provider.primary?.label || 'wk'}</span>
            <span class="w-10 h-1.5 bg-gray-800 rounded-sm overflow-hidden">
              <span class="block h-full {isStale ? 'bg-gray-600' : toneBarClass(t)}" style="width: {pct}%"></span>
            </span>
            <span data-tone={isStale ? 'stale' : t} class="w-7 text-right {isStale ? 'text-gray-600' : toneTextClass(t)}">{pct}%</span>
          </span>
        {/if}
      {/each}
    </button>
  </div>
{/if}

<style>
  .usage-scroll { scrollbar-width: none; }
  .usage-scroll::-webkit-scrollbar { display: none; }
  .fade-right { mask-image: linear-gradient(to right, black calc(100% - 28px), transparent); }
  .fade-left { mask-image: linear-gradient(to left, black calc(100% - 28px), transparent); }
  .fade-both { mask-image: linear-gradient(to right, transparent, black 28px, black calc(100% - 28px), transparent); }
</style>
