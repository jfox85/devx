<!-- web/app/src/lib/terminal/WorktreeRepair.svelte -->
<script>
  // Shown in place of the terminal when a session's worktree folder is gone.
  // It says what is left and offers the fixes that are safe for that case:
  // removal is one click when nothing is left to lose and asks again when
  // the branch still has work; restore appears only when there is a branch.
  import { repairWorktree } from '../../api.js'

  export let sessionName
  export let diagnosis
  export let onRestored = () => {}
  export let onRemoved = () => {}

  let busy = ''
  let error = ''
  let confirmRemove = false

  $: main = (diagnosis?.main_branch || 'main').replace(/^origin\//, '')
  $: commits = `${diagnosis?.ahead} commit${diagnosis?.ahead === 1 ? '' : 's'}`
  $: agentMade = !!diagnosis?.local_only_agent
  $: canRestore = !agentMade && (diagnosis?.kind === 'unmerged_branch' || diagnosis?.kind === 'remote_branch' || diagnosis?.local_branch)
  $: workLeft = diagnosis?.kind !== 'nothing_left'

  async function act(action) {
    if (busy) return
    if (action === 'remove' && workLeft && !confirmRemove) {
      confirmRemove = true
      return
    }
    busy = action
    error = ''
    const name = sessionName // the view may move on before the answer comes
    try {
      await repairWorktree(name, action, { discard: action === 'remove' && workLeft })
      if (action === 'restore') onRestored()
      else onRemoved(name)
    } catch (e) {
      error = e.message || 'Something went wrong'
    } finally {
      busy = ''
    }
  }
</script>

<section aria-label="Worktree missing" class="m-auto max-w-lg w-full px-5 py-5 rounded-lg border border-[#2b3950] bg-[#111b2b] text-sm text-[#c2d0e6] space-y-3">
  <h2 class="text-base font-semibold text-[#e9eff9]">This session's worktree folder is gone</h2>
  <p class="text-[#9daec5]">
    DevX still has the session, but the worktree folder was deleted, so there is no terminal to open.
  </p>
  {#if agentMade}
    <p class="text-[#9daec5]">An agent made this session (agent {diagnosis.local_only_agent}); removing it also retires that agent.</p>
  {/if}
  {#if diagnosis.kind === 'unknown'}
    <p>DevX can't tell what is left: <span class="text-amber-300">{diagnosis.reason}</span>. Check before removing; the session record is all that goes.</p>
  {:else if diagnosis.kind === 'nothing_left'}
    <p>Nothing is left to lose: {diagnosis.local_branch ? `the branch is fully merged into ${main}` : 'the branch no longer exists'}. Removing the session only removes DevX's record.</p>
  {:else if diagnosis.kind === 'unmerged_branch'}
    <p>Its branch still has <strong class="text-amber-300">{commits} that are not on {main}</strong>. Restore the worktree to keep working, or remove the session and keep the branch in git.</p>
  {:else}
    <p>Its branch exists only on GitHub (origin). Restore the worktree from there, or remove the session and leave the branch on GitHub.</p>
  {/if}

  {#if confirmRemove}
    <div role="alert" class="rounded-md border border-amber-700/60 bg-amber-950/30 px-3 py-2 text-amber-200">
      {#if diagnosis.kind === 'unmerged_branch'}
        The branch and its {commits} stay in git; only the session is removed.
      {:else if diagnosis.kind === 'unknown'}
        Whatever is in git stays there; only the session is removed.
      {:else}
        The branch stays on GitHub; only the session is removed.
      {/if}
      Remove it?
    </div>
  {/if}

  <div class="flex flex-wrap gap-2 pt-1">
    {#if canRestore && !confirmRemove}
      <button type="button" on:click={() => act('restore')} disabled={!!busy}
        class="min-h-11 lg:min-h-0 px-3 py-1.5 rounded-md bg-cyan-600 text-[#06121a] font-medium hover:bg-cyan-500 disabled:opacity-60">
        {busy === 'restore' ? 'Restoring…' : 'Restore worktree'}
      </button>
    {/if}
    <button type="button" on:click={() => act('remove')} disabled={!!busy}
      class="min-h-11 lg:min-h-0 px-3 py-1.5 rounded-md border {confirmRemove || !workLeft ? 'border-red-500/70 text-red-300 hover:bg-red-950/50' : 'border-[#2b3950] text-[#c2d0e6] hover:bg-[#162235]'} disabled:opacity-60">
      {busy === 'remove' ? 'Removing…' : confirmRemove ? 'Yes, remove session' : 'Remove session'}
    </button>
    {#if confirmRemove}
      <button type="button" on:click={() => { confirmRemove = false }} class="min-h-11 lg:min-h-0 px-3 py-1.5 rounded-md border border-[#2b3950] hover:bg-[#162235]">Cancel</button>
    {/if}
  </div>
  {#if error}<p role="alert" class="text-rose-300">{error}</p>{/if}
</section>
