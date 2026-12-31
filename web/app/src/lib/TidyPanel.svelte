<!-- web/app/src/lib/TidyPanel.svelte -->
<script>
  // Shows what tidying a project's main folder would do, does it, and offers
  // an agent to sort through what was saved. Lives on top of the start box.
  import { onMount } from 'svelte'
  import { getTidyPlan, tidyProject } from '../api.js'
  import { trapTab } from './focusTrap.js'

  export let project
  export let status              // { needed, plan } from getTidyPlan
  export let review              // async (prompt, branch) => starts a session
  export let onClose = () => {}

  const SHOWN = 100
  let panel
  let busy = false
  let error = ''
  let result = null
  let inUseOK = false
  let ignoreKept = false

  $: plan = status.plan
  $: ignorable = plan.kept.filter(k => k.ignore)
  $: canTidy = !busy && !plan.blocked && (!plan.in_use || inUseOK) && (status.needed || ignoreKept)

  onMount(() => panel?.focus())

  async function run() {
    busy = true
    error = ''
    try {
      result = await tidyProject({ project, token: plan.token, in_use_ok: inUseOK, ignore_kept: ignoreKept })
    } catch (e) {
      error = e.message
      // Show the folder as it is now, so trying again works from that.
      try {
        const now = await getTidyPlan(project)
        if (now.plan) status = now
      } catch { /* keep the old preview */ }
      inUseOK = false
    } finally {
      busy = false
      panel?.focus()
    }
  }

  async function startReview() {
    busy = true
    error = ''
    try {
      await review(result.review_prompt, result.review_name)
      onClose()
    } catch (e) {
      error = e.message
      busy = false
    }
  }

  function keydown(e) {
    // Keys stay here: the start box underneath must not act on them.
    e.stopPropagation()
    if (e.key === 'Escape' && !busy) { e.preventDefault(); onClose(); return }
    trapTab(e, panel)
  }
</script>

<!-- svelte-ignore a11y-no-noninteractive-element-interactions -->
<div data-overlay class="fixed inset-0 z-10 flex items-center justify-center p-3 sm:p-6 bg-black/50">
  <div bind:this={panel} role="dialog" aria-modal="true" aria-label="Tidy project folder" tabindex="-1" on:keydown={keydown}
    class="w-full max-w-lg max-h-full overflow-y-auto bg-[#0d1117] border border-[#1e2d4a] rounded-lg p-4 space-y-3 text-[13px] font-sans text-gray-300 outline-none">
    <h2 class="text-gray-100 text-base font-semibold">{result ? 'Folder tidied' : 'Tidy the main folder'}</h2>

    {#if result}
      <p>It is on the latest {plan.default_branch}.</p>
      {#if result.branches.length}
        <p>Saved on {result.branches.length === 1 ? 'a local branch' : 'local branches'}, not pushed: <span class="font-mono text-cyan-300 break-all">{result.branches.join(', ')}</span></p>
      {/if}
      {#each result.warnings as warning}<p class="text-amber-200">{warning}</p>{/each}
      {#if result.review_prompt}<p class="text-gray-400">An agent can sort out what is worth keeping and suggest .gitignore lines. It asks before it pushes or deletes anything. The review opens as a new session, where you can talk to it.</p>{/if}
    {:else}
      <p class="font-mono text-[11px] text-gray-500 break-all">{plan.path}</p>
      {#if status.needed}
        <p>DevX saves the leftovers on a local branch, then puts the folder on the latest {plan.default_branch}{plan.branch === plan.default_branch ? '' : ` (now on ${plan.branch || 'a detached commit'})`}.</p>
      {/if}
      {#if plan.unpushed}<p>{plan.unpushed} unpushed commit{plan.unpushed === 1 ? '' : 's'} on {plan.default_branch} will be saved on a branch too.</p>{/if}
      {#if plan.save.length}
        <div>
          <h3 class="text-gray-400 text-[12px] mb-1">Moves to the saved branch ({plan.save.length})</h3>
          <ul class="max-h-36 overflow-y-auto border border-[#1e2d4a] px-2 py-1 font-mono text-[11px]">
            {#each plan.save.slice(0, SHOWN) as path}<li class="break-all">{path}</li>{/each}
            {#if plan.save.length > SHOWN}<li class="text-gray-500">and {plan.save.length - SHOWN} more</li>{/if}
          </ul>
        </div>
      {/if}
      {#if plan.kept.length}
        <div>
          <h3 class="text-gray-400 text-[12px] mb-1">Stays in the folder ({plan.kept.length})</h3>
          <ul class="max-h-36 overflow-y-auto border border-[#1e2d4a] px-2 py-1 text-[11px]">
            {#each plan.kept.slice(0, SHOWN) as k}<li class="break-all"><span class="font-mono">{k.path}</span> <span class="text-gray-500">{k.reason}</span></li>{/each}
            {#if plan.kept.length > SHOWN}<li class="text-gray-500">and {plan.kept.length - SHOWN} more</li>{/if}
          </ul>
        </div>
      {/if}
      {#if ignorable.length && !plan.blocked}
        <label class="flex items-start gap-2 min-h-11 lg:min-h-0 cursor-pointer">
          <input type="checkbox" bind:checked={ignoreKept} class="mt-0.5 accent-cyan-600" />
          <span>Hide {ignorable.length === 1 ? 'this local config file' : `these ${ignorable.length} local config files`} from git on this computer <span class="text-gray-500">(.gitignore itself is not changed)</span></span>
        </label>
      {/if}
      {#if plan.blocked}
        <p role="alert" class="text-amber-200">DevX cannot tidy this folder: {plan.blocked}.</p>
      {:else if plan.in_use}
        <p class="text-amber-200">Running in this folder: {plan.in_use}. An agent there may be in the middle of something.</p>
        <label class="flex items-center gap-2 min-h-11 lg:min-h-0 cursor-pointer"><input type="checkbox" bind:checked={inUseOK} class="accent-cyan-600" /><span>Tidy anyway</span></label>
      {/if}
    {/if}

    {#if error}<p role="alert" class="text-red-400 break-words">{error}</p>{/if}

    <div class="flex justify-end gap-2 pt-1">
      <button type="button" disabled={busy} on:click={onClose} class="border border-[#1e2d4a] hover:border-gray-600 text-gray-400 px-4 py-2 min-h-11 lg:min-h-0 text-xs rounded-md disabled:opacity-40">{result ? 'Done' : 'Cancel'}</button>
      {#if !result}
        <button type="button" disabled={!canTidy} on:click={run} class="bg-cyan-400 hover:bg-cyan-300 text-[#06222b] font-bold px-4 py-2 min-h-11 lg:min-h-0 text-xs rounded-md disabled:opacity-40">{busy ? 'Tidying…' : 'Tidy folder'}</button>
      {:else if result.review_prompt}
        <button type="button" disabled={busy} on:click={startReview} class="bg-cyan-400 hover:bg-cyan-300 text-[#06222b] font-bold px-4 py-2 min-h-11 lg:min-h-0 text-xs rounded-md disabled:opacity-40">{busy ? 'Starting…' : 'Review with agent'}</button>
      {/if}
    </div>
  </div>
</div>
