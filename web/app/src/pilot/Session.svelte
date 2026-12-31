<script>
  import {label,restoreVM,refresh} from './boat.js'
  import {onMount} from 'svelte'
  import SessionTopbar from '../lib/terminal/SessionTopbar.svelte'
  import MobileSessionHeader from '../lib/terminal/MobileSessionHeader.svelte'
  import WindowTabs from '../lib/terminal/WindowTabs.svelte'
  import {listWorkerArtifacts} from './artifacts.js'
  import {WorkerClient,owner} from './worker.js'
  import {prefetchGrant} from './grantCache.js'
  import {changeSession,sessionDetails} from './sidebar.js'
  import SessionStatusPanel from '../lib/terminal/SessionStatusPanel.svelte'
  let ChatViewComp = null, ArtifactPaneComp = null, TerminalComp = null
  let chatPromise, artifactPromise, terminalPromise
  let chatLoadError = false, artifactLoadError = false, terminalLoadError = false
  function ensureChatView() {
    if (!ChatViewComp && !chatPromise) {
      chatLoadError = false
      chatPromise = import('../lib/chat/ChatView.svelte').then(m => { ChatViewComp = m.default }).catch(() => { chatPromise = null; chatLoadError = true })
    }
  }
  function ensureArtifactPane() {
    if (!ArtifactPaneComp && !artifactPromise) {
      artifactLoadError = false
      artifactPromise = import('../lib/artifacts/ArtifactPane.svelte').then(m => { ArtifactPaneComp = m.default }).catch(() => { artifactPromise = null; artifactLoadError = true })
    }
  }
  function ensureTerminal() {
    if (!TerminalComp && !terminalPromise) {
      terminalLoadError = false
      terminalPromise = import('./Terminal.svelte').then(m => { TerminalComp = m.default }).catch(() => { terminalPromise = null; terminalLoadError = true })
    }
  }
  $: if (files) ensureArtifactPane()
  $: if (!fault && !busy && (terminal || !initial) && handle) ensureTerminal()
  export let id
  export let directoryRows=[]
  import {managedBoat} from '../lib/directory.js'
  $: legacy=id.startsWith('Boat~') && fault.includes('original Boat pilot')
  export let nextSession = null
  export let onSendNext = () => {}
  $: if (nextSession?.online && nextSession?.name?.startsWith('~')) prefetchGrant(nextSession.name.slice(1))
  let opened=false
  let meta={}, statusOpen=false, pinPending=false, actionError=''
  function rowChanged({detail}) {
    if(detail.key==='~'+id && detail.session) meta={...meta,...detail.session}
  }
  async function togglePin() {
    pinPending=true;actionError=''
    try {await changeSession('~'+id,meta.pinned?'unpin':'pin')}
    catch(e){actionError=e.message}
    finally {pinPending=false}
  }
  async function toggleStatus(){
    if(statusOpen){statusOpen=false;return}
    actionError=''
    try {meta={...meta,...await sessionDetails('~'+id,true)};statusOpen=true}
    catch(e){actionError=e.message}
  }
  let terminal=false, enabled=false
  $: handle=enabled && windows.find(w=>w.index===selected)?.handle
  let client, session, busy=true, fault='', selected, windows=[], initial=null, initialArtifacts=null, files=false, filesFull=false
  let full=null, canResume=false, confirming='', restoring='', capacityError='', attempt=0, external=''
  $: workerID=label(id.split('~')[0])
  $: header={name:session?.name||(snapshot?'Boat snapshot':fault?'Disconnected':'Opening…'),project_alias:session?.project,branch:session?.branch,...meta}
  const enc=encodeURIComponent
  let snapshot=false, progress=''
  async function fail(e){
    fault=e.message||e
    busy=false
    const seq=attempt, worker=id.split('~')[0]
    if(worker==='Boat' && fault.includes('offline')){
      fault='This original Boat pilot worker is offline. Hermes has no managed snapshot for it.'
      return
    }
    if(!/^Boat-[a-f0-9]{24}$/.test(worker))return
    const rows=await owner('boat/state').catch(()=>[])
    if(seq!==attempt)return
    const lease=rows.find(l=>l.Worker===worker)
    snapshot=['paused','resume-failed','resuming'].includes(lease?.State)
    if(snapshot)fault=lease.Detail || (lease.State==='resuming'?'VM is resuming.':'VM paused. Resume from the saved disk for up to four hours, then choose Pi or the full layout.')
  }
  async function wake(){
    if(busy)return
    const seq=++attempt
    busy=true
    progress='Starting Boat VM…'
    try{
      await restoreVM(id.split('~')[0],v=>progress=v)
      // The directory reporter can trail the access server after a wake.
      progress='Reconnecting to your session…'
      for(let n=0;seq===attempt && n<30;n++){
        try{await owner('grant',{ID:id});break}
        catch(e){
          if(!/offline|Managed access/.test(e.message))throw e
          await new Promise(resolve=>setTimeout(resolve,2000))
        }
      }
      if(seq===attempt)connect()
    }catch(e){if(seq===attempt){busy=false;fault=e.message}}
    finally{progress='';refresh()}
  }
  function switchWindow(index){
    if(index===selected)return
    if(terminal && windows.some(w=>w.index===index && w.handle)){
      // Mount a fresh socket with the immutable handle from this tab list.
      // Rediscover chat only when the user returns to chat mode.
      selected=index
      initial=null
      closeFiles()
    }else connect(index)
  }
  async function connect(index, resume=''){
    ensureChatView()
    if(resume && (busy || !confirming || windows.length || !canResume))return
    const layout=resume==='full'?full?.layout:null
    if(resume==='full' && !layout)return
    snapshot=false
    terminal=false
    confirming=''
    capacityError=''
    restoring=resume
    const seq=++attempt
    if(!resume){
      client?.close()
      client=new WorkerClient(id,e=>{if(seq===attempt) fail(e)})
    }else{
      client.onError=e=>{if(seq===attempt) fail(e)}
    }
    busy=true;fault='';initial=null;initialArtifacts=null;closeFiles()
    try{
      if(resume)await client.resume(layout)
      if(seq!==attempt)return
      const grant=await client.authorize()
      if(seq!==attempt)return
      session=grant.session
      if (!meta.editable) meta={...grant.sidebar}
      enabled=grant.canTerminal
      canResume=false
      external=id.startsWith('Boat-') ? '' : session.origin+'/#session='+id
      const q='?name='+enc(session.name)
      const deadline=Date.now()+30000
      do{
        const opened = await client.openSession(session.name, { windowIndex: index ?? null, maxMessages: 40 })
        if(seq!==attempt)return
        if (opened) {
          windows = opened.windows || []
          if (Array.isArray(opened.artifacts)) initialArtifacts = opened.artifacts
          if (!windows.length && grant.canResume && !resume && opened.resume_plan) {
            canResume = opened.resume_plan.supported
            full = opened.resume_plan.full
          }
          if (opened.pi_chat?.available) {
            selected = opened.selected_window
            initial = { ...opened.pi_chat, ...(opened.capabilities ? { capabilities: opened.capabilities } : {}) }
          } else {
            selected = index ?? opened.selected_window ?? windows[0]?.index
          }
        } else {
          const result=await client.json('/api/windows'+q)
          if(seq!==attempt)return
          windows=result.windows||[]
          if(!windows.length && grant.canResume && !resume){
            const plan=await client.json('/api/resume-plan'+q)
            if(seq!==attempt)return
            canResume=plan.supported
            full=plan.full
          }
          const ordered=windows.slice().sort((a,b)=>Number(b.active)-Number(a.active))
          for(const win of ordered){
            if(index!=null && win.index!==index)continue
            const found=await client.json('/api/pi-chat'+q+'&window='+win.index)
            if(seq!==attempt)return
            if(found.available){selected=win.index;initial=found;break}
          }
          if(!initial)selected=index??ordered[0]?.index
        }
        if(initial || !resume || (layout && windows.length && Date.now()>deadline-15000))break
        if(Date.now()>=deadline)throw Error('Chat is still unavailable. Check the worker terminal or reconnect to check again.')
        await new Promise(resolve=>setTimeout(resolve,1200))
        if(seq!==attempt)return
      }while(true)
      busy=false
      if(!opened && windows.length && !document.hidden){
        opened=true
        const flag=grant.sidebar
        if(flag?.editable && flag.attention_at && !flag.attention_seen)
          changeSession('~'+id,'seen',flag.attention_at).catch(()=>{})
      }
    }catch(e){
      if(seq!==attempt)return
      if(resume && e.capacity){
        capacityError=e.message
        busy=false
        return
      }
      if(!external && e.message.includes('Managed access')){
        try{
          const url='/pilot/api/directory?worker='+encodeURIComponent(id.split('~')[0])+'&limit=100'
          let cursor=''
          do{
            const res=await fetch(url+(cursor?'&cursor='+encodeURIComponent(cursor):''),{signal:client.controller.signal})
            if(!res.ok)break
            const page=await res.json()
            const row=page.sessions.find(s=>s.id===id && s.online)
            if(row?.origin){external=row.origin+'/#session='+id;session=row;break}
            cursor=page.next_cursor
          }while(cursor && seq===attempt)
        }catch{}
      }
      if(seq===attempt)fail(e)
    }
  }
  function closeFiles(){files=false;filesFull=false}
  function openFiles(){files=true}
  function listFiles(){return listWorkerArtifacts(client, session.name)}
  onMount(()=>{
    connect()
    return ()=>{attempt++;client?.close();closeFiles()}
  })
</script>
<svelte:window on:devx:row={rowChanged}/>
{#if actionError}<p role="alert" class="text-amber-300 text-xs">{actionError}</p>{/if}
<MobileSessionHeader session={header} {workerID} readOnly={!meta.editable} {pinPending} onTogglePin={togglePin} onStatus={meta.editable?toggleStatus:null} rename={(_,value)=>changeSession('~'+id,'rename',value||'')} onBack={()=>location.hash='#sessions'}/>
<SessionTopbar session={header} {workerID} readOnly={!meta.editable} {pinPending} onTogglePin={togglePin} {statusOpen} onToggleStatus={toggleStatus}/>
{#if statusOpen}<SessionStatusPanel session={header} onClose={()=>statusOpen=false}/>{/if}
<div class="flex items-stretch bg-[#0a0e1a] border-b border-[#1e2d4a] shrink-0 h-[45px] lg:h-9">
  {#if !busy && !fault && windows.length}
    <WindowTabs windows={windows.map(w=>({...w,active:w.index===selected}))} chatActive={!!initial && !terminal} {switchWindow}/>
  {:else}
    <span class="flex-1"></span>
  {/if}
  {#if !busy && !fault && handle && (initial || terminal)}
    <button class="px-3 text-xs text-cyan-300 border-l border-[#1e2d4a]" on:click={()=>terminal?connect(selected):terminal=true}>{terminal?'Chat':'Terminal'}</button>
  {/if}
  {#if !busy && !fault}
    <button class="px-3 text-xs text-gray-300 border-l border-[#1e2d4a]" on:click={()=>files?closeFiles():openFiles()}>{files?'Close files':'Files'}</button>
  {/if}
  {#if external}<a class="px-3 flex items-center text-xs text-gray-300 border-l border-[#1e2d4a]" target="_blank" rel="noopener noreferrer" href={external}>Worker ↗</a>{/if}
</div>
{#if files}
  <section style="background:#0b1020;padding:env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left)"
    class={filesFull ? 'fixed inset-0 z-50' : 'fixed inset-0 z-50 lg:inset-auto lg:right-0 lg:top-0 lg:bottom-0 lg:w-[min(760px,70vw)] lg:shadow-2xl'}>
    {#if ArtifactPaneComp}
      <svelte:component this={ArtifactPaneComp} {session} readOnlyList={listFiles} fullScreen={filesFull}
        onToggleFullScreen={()=>filesFull=!filesFull} onClose={closeFiles}/>
    {:else if artifactLoadError}
      <div class="p-6 text-center text-sm text-slate-400" role="alert">
        <p>Could not load files.</p>
        <button class="mt-2 p-2 text-cyan-300" on:click={ensureArtifactPane}>Retry</button>
        <button class="mt-2 p-2 text-slate-400" on:click={closeFiles}>Close</button>
      </div>
    {:else}
      <div class="p-6 text-center text-sm text-slate-400" role="status">Loading files…</div>
    {/if}
  </section>
{/if}
{#if !fault && !busy && (terminal || !initial) && handle}
  {#if TerminalComp}{#key handle}<svelte:component this={TerminalComp} {client} {handle} refresh={()=>connect()}/>{/key}
  {:else if terminalLoadError}
    <div class="m-auto p-6 text-center text-sm text-slate-400" role="alert">
      <p>Could not load terminal.</p>
      <button class="mt-2 p-2 text-cyan-300" on:click={ensureTerminal}>Retry</button>
    </div>
  {:else}
    <div class="m-auto p-6 text-center text-sm text-slate-400" role="status">Loading terminal…</div>
  {/if}
{:else if fault || busy || !initial}
  <section class="m-auto w-full p-5 max-w-sm min-h-0 overflow-y-auto text-center">
    {#if fault || busy}
      <p role="status">{progress || fault || (restoring?'Waiting for chat on '+session.worker+'…':'Connecting to worker…')}</p>
      {#if legacy}
        <p class="mt-4 text-sm text-slate-400">Choose a managed session below or use New to start a Boat VM.</p>
        {#each directoryRows.filter(row=>managedBoat(row.worker) && row.href) as row (row.name)}
          <a class="block text-left mt-3 p-3 rounded-lg bg-slate-800 break-words" href={row.href}>
            <span class="block text-cyan-300 text-xs">{label(row.worker)} · {row.project_alias}</span>
            {row.display_name}
          </a>
        {/each}
        <a class="inline-block p-3 text-cyan-300" href="#sessions">All sessions</a>
      {:else if snapshot && !busy}<button class="p-3 rounded-lg bg-cyan-300 text-gray-950 mt-4" on:click={wake}>Resume VM</button>
      {:else if fault && !busy}<button class="p-3 text-cyan-300" on:click={()=>connect()}>Reconnect</button>{/if}
    {:else}
      {#if windows.length}
        <h2 class="font-medium text-lg">No live chat in this window</h2>
        <p class="text-slate-400 text-sm my-3">Choose a chat tab or use worker Web for the terminal.</p>
      {:else if !canResume}
        <h2 class="font-medium text-lg">Session stopped</h2>
        <p class="text-slate-400 text-sm my-3">Open this session in worker Web to check the worktree or restore its terminal.</p>
      {:else if confirming}
        <h2 class="font-medium text-lg">{confirming==='full'?'Start full tmux':'Resume chat'} on {workerID}?</h2>
        <p class="text-sm text-cyan-200 break-words mt-2">{session.name}</p>
        {#if confirming==='full'}
          <p class="text-slate-300 text-sm my-3 break-words">{full.panes} {full.panes===1?'pane':'panes'} · {full.windows.join(' · ')}</p>
          <p class="text-amber-200 text-sm my-3">Runs the saved .tmuxp.yaml startup commands and agent flags, including any project services. Only continue if you trust this worktree.</p>
          {#if full.autoApprove}<p class="text-amber-300 text-sm my-3">This layout includes an automatic approval flag.</p>{/if}
        {:else}
          <p class="text-slate-400 text-sm my-3">Continue the latest saved conversation or start a new chat if none exists. Project services stay stopped.</p>
        {/if}
        <button class="w-full rounded-lg font-medium bg-cyan-300 text-slate-950 p-3" on:click={()=>connect(undefined,confirming)}>{confirming==='full'?'Start full tmux':'Resume chat'} on {workerID}</button>
        <button class="p-3 text-slate-300" on:click={()=>confirming=''}>Cancel</button>
      {:else}
        <h2 class="font-medium text-lg">Session stopped</h2>
        {#if capacityError}
          <p role="alert" class="text-amber-300 text-sm my-3">{capacityError}</p>
        {:else}
          <p class="text-slate-400 text-sm my-3">Choose what to start on {workerID}.</p>
        {/if}
        <button class="w-full rounded-lg bg-cyan-300 text-slate-950 p-3 text-left" on:click={()=>confirming='chat'}>
          <strong class="block text-sm">Chat only</strong>
          <span class="text-xs">Continue {session.agent==='pi'?'Pi':'agy'} without starting services</span>
        </button>
        {#if full}
          <button class="w-full mt-2 rounded-lg border border-slate-600 hover:border-cyan-300 p-3 text-left" on:click={()=>confirming='full'}>
            <strong class="block text-sm">Full tmux</strong>
            <span class="text-xs text-slate-300">Restore {full.windows.length} {full.windows.length===1?'window':'windows'} and run startup commands</span>
          </button>
        {/if}
      {/if}
      {#if external && !confirming && !canResume}
        <a class="block text-sm text-slate-300 p-3 mt-2" href={external} target="_blank" rel="noopener noreferrer">Open in {session.worker} Web ↗</a>
      {/if}
      {#if !confirming}<button class="p-3 text-cyan-300" on:click={()=>connect()}>Check for chat again</button>{/if}
    {/if}
  </section>
{:else}
  <div class="flex-1 min-h-0">
    {#if ChatViewComp}
      {#key client}<svelte:component this={ChatViewComp} {nextSession} onSendNext={()=>onSendNext('~'+id)} sessionName={session.name} windowIndex={selected} {initial} {initialArtifacts} deps={{...client.deps(selected),openFiles,listArtifacts:listFiles}} showTerminal={!!handle} onTerminal={()=>{if(handle)terminal=true;else window.open(external,"_blank","noopener,noreferrer")}}/>{/key}
    {:else if chatLoadError}
      <div class="p-6 text-center text-sm text-slate-400" role="alert">
        <p>Could not load chat.</p>
        <button class="mt-2 p-2 text-cyan-300" on:click={ensureChatView}>Retry</button>
      </div>
    {:else}
      <div class="p-6 text-center text-sm text-slate-400" role="status">Loading chat…</div>
    {/if}
  </div>
{/if}
