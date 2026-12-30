<script>
  import {onMount} from 'svelte'
  import {owner} from './worker.js'
  import {pilotEventsConnected} from './events.js'
  import {label,deadline,stage,jobStatus,leasesStore,boatsLoadedStore,boatsErrorStore,refreshBoats,seedBoats,startBoatPolling} from './boat.js'
  export let overview=false
  export let onReady=()=>{}
  let jobs=[]
  export let primary=false
  export let directoryRows=[]
  export let onSelect=null
  function showWorker(worker,rows){
    onSelect(worker)
    if(rows.length===1)location.hash=rows[0].href
    else location.hash='#sessions'
  }
  let action='stop', empty=false
  async function lastRemoved(event){
    if(!primary)return
    const worker=event.detail
    const rows=await owner('boat/state').catch(()=>[])
    const lease=rows.find(l=>l.Worker===worker && l.State==='ready')
    if(lease)confirm(lease,'stop',true)
  }
  export let active=''
  let selected=null, busy=false, dialog, overviewError='', overviewPending=false, lastOverviewAt=0
  $: leases = $leasesStore
  $: loaded = $boatsLoadedStore
  $: error = overviewError || $boatsErrorStore
  async function updateOverview(){
    if(!overview || overviewPending || document.hidden)return
    overviewPending=true
    lastOverviewAt=Date.now()
    try {
      await refreshBoats()
      jobs=await owner('boat/jobs')
      for(const job of jobs)if(['sent','created'].includes(job.Stage))onReady(job)
      overviewError=''
    } catch {
      overviewError='Could not refresh Boat status.'
    } finally {
      overviewPending=false
    }
  }
  function confirm(lease, operation='stop', last=false){
    action=operation
    empty=last
    selected=lease
    overviewError=''
    dialog.showModal()
  }
  async function finish(){
    busy=true
    try{
      seedBoats(await owner('boat/'+action,{Worker:selected.Worker}))
      if(location.hash.startsWith('#session='+selected.Worker+'~')) location.hash='#sessions'
      dialog.close()
    }catch{overviewError='Stop unconfirmed. Check Boat status before retrying.'}
    finally{busy=false}
  }
  onMount(()=>{
    window.addEventListener('devx:empty-boat',lastRemoved)
    const stopPoll=startBoatPolling(overview?3500:10000)
    let timer=null
    if(overview){
      updateOverview()
      timer=setInterval(()=>{
        if (pilotEventsConnected.get() && Date.now() - lastOverviewAt < 10000) return
        updateOverview()
      },3500)
      window.addEventListener('devx:pilot-boats',updateOverview)
      document.addEventListener('visibilitychange',updateOverview)
    } else if (!loaded) {
      refreshBoats()
    }
    return ()=>{
      stopPoll()
      clearInterval(timer)
      window.removeEventListener('devx:empty-boat',lastRemoved)
      if(overview){
        window.removeEventListener('devx:pilot-boats',updateOverview)
        document.removeEventListener('visibilitychange',updateOverview)
      }
    }
  })
</script>
{#if overview}
  {#if !loaded && !error}<p>Checking Boat…</p>
  {:else if loaded && !leases.length}<p class="text-sm text-slate-400">No active or paused DevX VMs.</p>{/if}
  {#each jobs.filter(j=>!leases.some(l=>l.Worker===j.Worker) && (j.Stage==='queued' || (j.Stage==='failed' && Date.now()/1000-j.Created<3600))) as job}
    <p class="text-sm p-3 break-words">{job.Name} · {jobStatus(job)}</p>
  {/each}
{/if}
{#each leases.filter(l=>!active || l.Worker===active) as lease (lease.Worker)}
  {@const matches=directoryRows.filter(row=>row.worker===lease.Worker && row.href)}
  {#if overview}
    <div class="mt-4 border border-slate-700 rounded-t-lg p-4 bg-slate-900">
      <h2 class="font-semibold text-base break-words">{lease.Project} · {label(lease.Worker)}</h2>
      <p class="text-xs text-slate-400 my-2">{lease.State==='paused'?'Paused · snapshot saved':stage(lease)} · {matches.length} {matches.length===1?'session':'sessions'}</p>
      {#if lease.Detail}<p class="text-amber-300 text-sm">{lease.Detail}</p>{/if}
      {#each jobs.filter(j=>j.Worker===lease.Worker && (!['sent','created'].includes(j.Stage) || matches.some(m=>m.href==='#session='+j.Session))) as job (job.Request)}
        <p class="text-sm break-words my-2 {job.Detail?'text-amber-300':'text-slate-300'}">{job.Name} · {jobStatus(job)}</p>
      {/each}
      {#each matches as row (row.name)}
        <a class="block py-3 border-t border-slate-700 text-sm text-cyan-300 break-words" href={row.href}>{row.display_name} →</a>
      {/each}
    </div>
  {/if}
  <div class="flex items-center gap-2 px-3 text-xs border-t border-[#233044] bg-[#0e1522] min-h-11">
    <div class="min-w-0 flex-1">
      <div class="truncate text-gray-200">{label(lease.Worker)} · {lease.Project}</div>
      <div class="text-gray-400">{stage(lease)}{#if lease.State!=='paused'} · stops {deadline(lease)}{/if}</div>
    </div>
    {#if onSelect && matches.length}
      <button class="min-h-11 text-cyan-300" aria-label={'Open sessions on '+label(lease.Worker)} on:click={()=>showWorker(lease.Worker,matches)}>{matches.length===1?'Open':matches.length+' sessions'}</button>
    {/if}
    {#if lease.State==='ready'}
      <button class="min-h-11 px-2 text-cyan-300" disabled={busy} on:click={()=>confirm(lease,'pause')}>Pause</button>
    {/if}
    <button class="min-h-11 px-2 text-amber-300 disabled:opacity-50" disabled={busy || ['creating','resuming','stopping'].includes(lease.State)} on:click={()=>confirm(lease)}>Finish VM</button>
  </div>
{/each}
{#if error && !dialog?.open}<p class="text-xs text-amber-300">{error}</p>{/if}
<dialog bind:this={dialog} class="m-auto max-w-sm w-[92%] bg-[#0e1522] border border-slate-700 rounded-xl text-sm p-5 text-gray-200 backdrop:bg-black/70">
 {#if selected}
   <h2 class="font-semibold">{action==='pause'?'Pause':'Finish'} {label(selected.Worker)}?</h2>
   {#if empty}<p class="my-3">You removed the last DevX session. Cancel to keep this VM running.</p>{/if}
   {#if action==='pause'}<p class="my-3">Stop all processes and save the disk for up to 14 days. Open a session to resume the VM and restart Pi or services.</p>
   {:else if selected.State==='paused'}<p class="my-3">Remove this VM and its sessions from DevX. The existing snapshot stays in Boat until it expires.</p>
   {:else}<p class="my-3">This stops every process on the VM for {selected.Project}, including Pi and the services. Push your changes first. Boat keeps a recovery snapshot for 14 days.</p>{/if}
   {#if error}<p class="text-amber-300">{error}</p>{/if}
   <div class="flex justify-end gap-3"><button disabled={busy} class="min-h-11 px-3" on:click={()=>dialog.close()}>Cancel</button>
   <button disabled={busy} class="min-h-11 rounded-lg px-3 bg-amber-300 text-gray-950" on:click={finish}>{selected.State==='paused'?'Finish VM':'Stop and snapshot'}</button></div>
 {/if}
</dialog>
