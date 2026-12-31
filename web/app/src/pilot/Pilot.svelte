<script>
  import {onMount, tick} from 'svelte'
  import {managedQueue, nextWaiting, afterSend} from '../lib/sessionNavigation.js'
  import BoatLeases from './BoatLeases.svelte'
  import {seedBoats} from './boat.js'
  import Workspace from '../lib/Workspace.svelte'
  import SessionList from '../lib/SessionList.svelte'
  import {sidebarActions} from './sidebar.js'
  import {managedStart} from './start.js'
  import {owner} from './worker.js'
  import {pilotEvents} from './events.js'
  import {prefetchGrant, prefetchSessionOpen, clearGrantCache} from './grantCache.js'
  let ProbeComp = null, SessionComp = null
  let probePromise, sessionPromise
  let probeLoadError = false, sessionLoadError = false
  function ensureProbe() {
    if (!ProbeComp && !probePromise) {
      probeLoadError = false
      probePromise = import('./Probe.svelte').then(m => { ProbeComp = m.default }).catch(() => { probePromise = null; probeLoadError = true })
    }
  }
  function ensureSession() {
    if (!SessionComp && !sessionPromise) {
      sessionLoadError = false
      sessionPromise = import('./Session.svelte').then(m => { SessionComp = m.default }).catch(() => { sessionPromise = null; sessionLoadError = true })
    }
  }
  $: if (hash === '#check') ensureProbe()
  $: if (id) ensureSession()
  let loggedIn=false, pending=true, error='', hash=location.hash, initialDirectory=null, bootstrapEventsSeq=null
  let accepted=null, follow=''
  function queued({detail:{job,open}}){
    accepted=job
    setTimeout(()=>{if(accepted===job)accepted=null},12000)
    follow=open?job.Request:''
    if(open)location.hash='#boats'
  }
  function onReady(job){
    if(hash==='#boats' && job.Request===follow && job.Session){
      follow=''
      accepted=null
      location.hash='#session='+job.Session
    }
  }
  let directoryRows=[], locationFilter='', idlePrefetched=false
  let queue=[], answered={}, notice=''
  function loaded(rows){
    queue=managedQueue(rows)
    if (loggedIn && !idlePrefetched && rows?.length) {
      idlePrefetched = true
      const runIdle = () => {
        if (!loggedIn || document.hidden) return
        ensureSession()
        import('../lib/chat/ChatView.svelte').catch(() => {})
        if (navigator.connection?.saveData) return
        const top = rows.find(r => r.online && r.name?.startsWith('~') && r.name !== '~' + id)
        if (top) prefetchGrant(top.name.slice(1))
      }
      if (typeof requestIdleCallback === 'function') requestIdleCallback(runIdle)
      else setTimeout(runIdle, 1500)
    }
  }
  function handlePrewarm(session, immediate) {
    if (!session?.remote || !session.online || !session.name?.startsWith('~')) return
    const sid = session.name.slice(1)
    if (immediate) prefetchSessionOpen(sid, session.display_name)
    else prefetchGrant(sid)
  }
  $: active=id?'~'+id:null
  $: nextSession=nextWaiting(queue,answered,active)
  // Returns whether it opened another session.
  function sendNext(from) {
    if(location.hash!==hash)return false
    const result=afterSend(queue,answered,active,from)
    if(!result)return false
    answered=result.answered
    notice=''
    tick().then(()=>notice=result.message)
    if(result.next)location.hash=result.next.href
    return !!result.next
  }
  const route=()=>{hash=location.hash;if(hash!=='#boats')follow=''}
  const signedOut=()=>{loggedIn=false;bootstrapEventsSeq=null;idlePrefetched=false;queue=[];answered={};notice='';pilotEvents.stop();clearGrantCache()}
  $: if (loggedIn) pilotEvents.start(bootstrapEventsSeq)
  else pilotEvents.stop()
  async function login(path){
    pending=true;error=''
    try{
      if(path==='me'){
        const boot=await owner('bootstrap',null).catch(e=>{
          if(e.message?.includes('Sign in'))throw e
          return null
        })
        if(boot?.protocol===1){
          initialDirectory=boot.directory||null
          bootstrapEventsSeq=Number.isInteger(boot.events_seq)?boot.events_seq:null
          seedBoats(boot.boats)
          loggedIn=true
          return
        }
      }
      await owner(path,path==='login'?{}:null); loggedIn=true
    }
    catch(e){if(path==='login') error=e.message}
    finally{pending=false}
  }
  async function logout(){
    try{await owner('logout',{});signedOut();location.hash=''}
    catch(e){error='Could not sign out. Check your connection.'}
  }
  onMount(()=>{
    window.addEventListener('devx-signout',signedOut)
    login('me')
    return ()=>{window.removeEventListener('devx-signout',signedOut);pilotEvents.stop()}
  })
  $: id=/^#session=([a-zA-Z0-9_-]+~si_[a-f0-9]{24})$/.exec(hash)?.[1]
</script>
<svelte:window on:hashchange={route} on:devx:queued={queued}/>
<main class="flex flex-col h-full text-gray-200 font-sans">
{#if !loggedIn}
  <div class="m-auto p-7 max-w-sm">
    <div class="text-cyan-300 font-mono tracking-widest">devx / pilot</div>
    <h1 class="text-2xl font-semibold my-3">Managed sessions</h1>
    <p class="text-sm text-slate-400 mb-5">Connect with your Tailscale identity to open chat, terminals and files on your workers.</p>
    <button disabled={pending} class="bg-cyan-300 text-slate-950 w-full p-3 font-semibold rounded-lg" on:click={()=>login('login')}>{pending?'Connecting…':'Continue with Tailscale'}</button>
    {#if error}<p class="mt-4 text-amber-300">{error}</p>{/if}
  </div>
{:else}
  <div class="sr-only" aria-live="polite">{notice}</div>
  <Workspace detailOpen={!!id || hash==='#check' || hash==='#boats'}>
    <svelte:fragment slot="sidebar">
      <div class="flex-1 min-h-0">
        <SessionList {initialDirectory} bind:directoryRows bind:locationFilter onSessionsLoaded={loaded} onPrewarm={handlePrewarm} {sidebarActions} onDeleteSession={()=>location.hash='#sessions'} {managedStart} pilot directoryOnly directoryEnabled activeSessionName={id ? '~'+id : null}/>
      </div>
      {#if error}<p class="text-amber-300 p-2">{error}</p>{/if}
      <div class="max-h-36 overflow-auto"><BoatLeases primary {directoryRows} onSelect={worker=>{locationFilter=worker}}/></div>
      <nav class="flex items-center justify-between px-3 min-h-11 border-t border-[#233044] text-xs text-slate-400 bg-[#0e1522]">
        <a class="py-3 text-cyan-300 font-semibold" href="#boats">Boat VMs</a>
        <a class="py-3 hover:text-cyan-300" href="#check">Connection test</a>
        <button class="py-3 hover:text-cyan-300" on:click={logout}>Sign out</button>
      </nav>
    </svelte:fragment>
    <svelte:fragment slot="detail">
      {#if hash==='#boats'}
        <section class="flex-1 overflow-y-auto p-4 lg:p-7">
          <div class="max-w-3xl mx-auto">
            <a href="#sessions" class="text-cyan-300 text-sm inline-block py-3">← Sessions</a>
            <h1 class="text-xl font-semibold mb-4">Boat VMs</h1>
            <BoatLeases overview {directoryRows} {onReady}/>
          </div>
        </section>
      {:else if hash==='#check'}
        {#if ProbeComp}<svelte:component this={ProbeComp}/>
        {:else if probeLoadError}
          <div class="m-auto p-6 text-center text-sm text-slate-400" role="alert">
            <p>Could not load connection test.</p>
            <button class="mt-2 p-2 text-cyan-300" on:click={ensureProbe}>Retry</button>
          </div>
        {:else}
          <div class="m-auto p-6 text-center text-sm text-slate-400" role="status">Loading connection test…</div>
        {/if}
      {:else if id}
        {#if /^Boat-[a-f0-9]{24}~/.test(id)}<div class="lg:hidden"><BoatLeases active={id.split('~')[0]}/></div>{/if}
        {#if SessionComp}{#key id}<svelte:component this={SessionComp} {directoryRows} {id} {nextSession} onSendNext={sendNext}/>{/key}
        {:else if sessionLoadError}
          <div class="m-auto p-6 text-center text-sm text-slate-400" role="alert">
            <p>Could not load session.</p>
            <button class="mt-2 p-2 text-cyan-300" on:click={ensureSession}>Retry</button>
          </div>
        {:else}
          <div class="m-auto p-6 text-center text-sm text-slate-400" role="status">Loading session…</div>
        {/if}
      {/if}
    </svelte:fragment>

      {#if accepted}
        <div role="status" class="fixed bottom-14 inset-x-3 mx-auto max-w-md z-50 rounded-lg bg-slate-800 p-3 text-sm border border-cyan-700 flex items-center gap-2">
          <a href="#boats" class="flex-1">Hermes accepted the launch. You can close this tab. <span class="text-cyan-300">View Boat VMs →</span></a>
          <button class="p-2" aria-label="Dismiss launch notice" on:click={()=>accepted=null}>✕</button>
        </div>
      {/if}
  </Workspace>
{/if}
</main>
