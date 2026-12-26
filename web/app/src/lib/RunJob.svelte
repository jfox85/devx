<script>
  import { onMount } from 'svelte'
  export let sessions = []
  let dialog
  let options = []
  let jobs = []
  let worker = ''
  let choice = 0
  let prompt = ''
  let pending
  let saving = false
  let error = ''
  let offline = false
  let generation = 0

  $: workers = [...new Set(options.map(x => x.worker))]
  $: launches = options.filter(x => x.worker === worker)
  $: online = sessions.some(s => s.worker === worker && s.online)
  $: statuses = new Map(sessions.map(s => [s.worker + '/' + s.display_name, s]))
  const labels = {
    queued: 'Queued', claimed: 'Claimed', starting: 'Starting', accepted: 'Waiting for delivery',
    sent: 'Prompt delivered', manual: 'Manual delivery required', failed: 'Failed',
    uncertain: 'Delivery uncertain · check before resending', expired: 'Expired', cancelled: 'Cancelled',
  }

  async function api(path, body) {
    const res = await fetch('/api/jobs' + path, {
      method: body ? 'POST' : 'GET',
      headers: { 'X-DevX-Dispatch': '1', 'Content-Type': 'application/json' },
      body: body && JSON.stringify(body), cache: 'no-store', signal: AbortSignal.timeout(12000),
    })
    if (!res.ok) throw Object.assign(new Error('Request failed'), { code: res.status })
    return res.json()
  }

  async function refresh() {
    const id = ++generation
    try {
      const data = await api('')
      if (id !== generation) return
      jobs = data.jobs
      offline = false
      if (pending && jobs.some(job => job.id === pending.id)) finish()
    } catch { offline = true }
  }
  async function open() {
    dialog.showModal()
    try {
      options = await api('/options')
      if (!workers.includes(worker)) { worker = options[0]?.worker || ''; choice = 0 }
      await refresh()
    } catch { offline = true }
  }
  onMount(() => {
    const timer = setInterval(() => { if (dialog.open && !document.hidden) refresh() }, 5000)
    return () => clearInterval(timer)
  })

  function finish() {
    pending = null
    prompt = ''
    error = ''
  }
  async function submit() {
    if (saving || !launches[choice] || !prompt.trim()) return
    saving = true
    error = ''
    // Keep exactly the same request after an ambiguous response.
    pending ??= { ...launches[choice], prompt: prompt.trim(), id: crypto.randomUUID(),
      deadline: new Date(Date.now() + 3600000).toISOString(), services: 'project', budget_cents: 0 }
    try {
      await api('', pending)
      finish()
      await refresh()
    } catch (e) {
      if (e.code === 400 || e.code === 403) {
        error = 'Job refused. Check the selected configuration and prompt.'
        pending = null
      } else if (pending) error = 'Submission unconfirmed. Retry uses the same request ID.'
    } finally { saving = false }
  }
  async function cancel(job) {
    try { await api('/' + job.id + '/cancel', {}) }
    catch { error = 'Could not cancel. Check whether the worker has already started.' }
    await refresh()
  }
  function status(job) {
    if (job.state === 'queued' && job.reason === 'worker_busy') return 'Queued · worker busy'
    if (job.state === 'sent') {
      const row = statuses.get(job.worker + '/' + job.session)
      if (row && row.online && ['attention','working','done'].includes(row.state)) {
        return { attention: 'Needs you', working: 'Working', done: 'Completed' }[row.state]
      }
    }
    return labels[job.state] || job.state
  }
</script>

<button type="button" class="rounded-md px-3 min-h-10 bg-cyan-300 text-slate-950 text-sm font-semibold" on:click={open}>Run on…</button>
<dialog bind:this={dialog} aria-label="Managed sessions" class="m-auto w-full max-w-md max-h-[94dvh] bg-[#0e1522] text-slate-200 border border-slate-700 rounded-lg p-4 backdrop:bg-black/60">
  <div class="flex items-center justify-between">
    <h2 class="font-sans font-semibold text-lg">Start a session</h2>
    <button class="text-sm p-3" on:click={() => dialog.close()}>Close</button>
  </div>
  {#if offline}<p role="status" class="text-sm text-amber-300">Manager unavailable. Job status may be out of date.</p>{/if}
  <form class="grid gap-3" on:submit|preventDefault={submit}>
    <label>Run on
      <select bind:value={worker} disabled={!!pending} on:change={() => choice = 0}>
        {#each workers as host}<option value={host}>{host}</option>{/each}
      </select>
    </label>
    {#if worker && !online}<p class="text-xs text-amber-300">No recent session reports. This job can wait up to one hour for {worker}.</p>{/if}
    <label>Project and agent
      <select bind:value={choice} disabled={!!pending}>
        {#each launches as option, i}<option value={i}>{option.project} · {option.agent} · {option.revision.slice(0, 9)} · {option.profile_digest.slice(0, 7)}</option>{/each}
      </select>
    </label>
    <label>First prompt
      <textarea bind:value={prompt} disabled={!!pending} rows="4" placeholder="What should the agent do?"></textarea>
    </label>
    <p class="text-xs text-slate-400">Uses project services on this worker. No new VM. Normal model usage applies.</p>
    {#if error}<p role="alert" class="text-sm text-amber-300">{error}</p>{/if}
    <button class="rounded-md bg-cyan-300 text-slate-950 min-h-11 font-semibold disabled:opacity-50" disabled={saving || !prompt.trim() || !launches[choice]}>{saving ? 'Submitting…' : pending ? 'Retry submission' : 'Queue session'}</button>
  </form>
  <h3 class="mt-5 mb-2 text-sm text-slate-400">Recent jobs</h3>
  {#each jobs as job (job.id)}
    {@const row = statuses.get(job.worker + '/' + job.session)}
    <div class="border-t border-slate-700 py-3 text-xs">
      <div class="text-cyan-300">{job.worker} · {job.project} · {job.agent} · {job.id.slice(0, 8)}</div>
      <div class="flex items-center justify-between">
        <span>{status(job)}</span>
        {#if ['queued','claimed'].includes(job.state)}
          <button class="p-3 text-amber-300" on:click={() => cancel(job)}>Cancel</button>
        {:else if row?.href}
          <a class="p-3 text-cyan-300" href={row.href}>Open ↗</a>
        {/if}
      </div>
    </div>
  {:else}
    <p class="text-xs text-slate-400">No jobs yet.</p>
  {/each}
</dialog>
<style>
  label { font-size: 13px; color: #a5b4c9; }
  select, textarea { display: block; margin-top: 4px; width: 100%; min-width: 0; border: 1px solid #334155; color: #f1f5f9; padding: 10px; border-radius: 6px; background: #090e18; font-size: 16px; }
</style>
