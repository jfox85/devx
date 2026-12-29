<!-- web/app/src/lib/chat/EffortSelect.svelte -->
<script>
  // The effort levels of the model chosen in a ModelPicker. It only reports
  // what the owner picks, so that looking at other models changes nothing.
  import { effortLabel } from './effort.js'

  export let levels = []
  export let value = ''
  export let defaultLabel = ''  // offers '' under this label
  export let onChange = () => {}
</script>

{#if levels.length > 1}
  <label class="flex items-center flex-1 min-w-0 gap-2 text-[12px] text-gray-400">Effort
    <span class="relative flex-1 min-w-0 max-w-[150px]">
      {#key levels.join() + defaultLabel}
        <select aria-label="Thinking level" {value} on:change={event => onChange(event.currentTarget.value)} class="appearance-none w-full min-w-0 min-h-[44px] rounded-lg pl-3 pr-7 border border-white/[0.06] bg-white/[0.05] text-[13px] text-gray-200 outline-none focus:ring-1 focus:ring-white/30">
          {#if defaultLabel}<option value="">{defaultLabel}</option>{/if}
          {#each levels as level (level)}<option value={level}>{effortLabel(level)}</option>{/each}
        </select>
      {/key}
      <svg aria-hidden="true" class="absolute right-2 top-1/2 -translate-y-1/2 pointer-events-none w-3 h-3 text-gray-500" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5"><path d="m4 6 4 4 4-4" /></svg>
    </span>
  </label>
{:else}<span class="flex-1 min-w-0 text-[12px] text-gray-500">{levels.length ? 'Effort can’t be changed for this model' : ''}</span>{/if}
