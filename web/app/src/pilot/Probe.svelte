<script>
  import {onMount} from 'svelte'
  import {Terminal} from '@xterm/xterm'
  import {FitAddon} from '@xterm/addon-fit'
  import '@xterm/xterm/css/xterm.css'
  import {Events,WorkerClient} from './worker.js'
  import {readDirectory} from '../lib/directory.js'
  let target, socket, client, term, observer, stream, error='', details=[], ready=false, run=0, choice='', workers=[]
  const note=text=>{details=[...details,text]}
  const ms=start=>Math.round(performance.now()-start)+' ms'
  function reset(){
    run++;socket?.close();stream?.close();client?.close();observer?.disconnect();term?.dispose()
    details=[];error='';ready=false
  }
  async function start(){
    reset()
    const seq=run
    const fail=message=>{if(seq===run)error=message}
    try{
      const started=performance.now()
      client=new WorkerClient(choice+'~probe',fail)
      const grant=await client.authorize()
      if(seq!==run)return
      note('Hermes grant · '+ms(started))
      const file=await client.fetch('/probe/file')
      if(await file.text()!=='DevX worker attachment\n') throw Error('Attachment check failed')
      if(seq!==run)return
      note('Direct HTTPS · attachment received')
      const eventAt=performance.now()
      stream=new Events(client.fetch.bind(client),'/probe/events')
      stream.addEventListener('snapshot',e=>{
        if(e.data==='1')note('Chat stream · first event '+ms(eventAt))
        if(e.data==='3'){note('Chat stream · 3/3 events');stream.close()}
      })
      stream.onerror=()=>fail('Stream interrupted. Run the test again.')
      const {ticket}=await client.json('/probe/ticket',{method:'POST'})
      if(seq!==run)return
      const wsAt=performance.now()
      term=new Terminal({fontSize:14,scrollback:60,theme:{background:'#0a0e1a'}})
      const fit=new FitAddon()
      term.loadAddon(fit);term.open(target);fit.fit()
      let echoAt=0
      const ws=new WebSocket(grant.origin.replace(/^https:/,'wss:')+'/probe/socket')
      socket=ws
      ws.binaryType='arraybuffer'
      const send=obj=>{if(ws.readyState===1 && ready)ws.send(JSON.stringify(obj))}
      term.onData(text=>send({text}))
      term.onResize(size=>send(size))
      ws.onopen=()=>ws.send(ticket)
      ws.onmessage=e=>{
        if(seq!==run)return
        if(typeof e.data==='string'){
          ready=true;note('WebSocket · connected '+ms(wsAt))
          send({rows:term.rows,cols:term.cols})
          echoAt=performance.now();send({text:'devx '})
          return
        }
        if(echoAt){note('Scratch terminal · echo '+ms(echoAt));echoAt=0}
        term.write(new Uint8Array(e.data))
      }
      ws.onclose=()=>{if(seq===run){ready=false;fail('Test socket closed. Run again to reconnect.')}}
      observer=new ResizeObserver(()=>fit.fit());observer.observe(target)
    }catch(e){fail(e.message)}
  }
  onMount(()=>{
    readDirectory(null,undefined,true).then(rows=>{
      workers=[...new Set(rows.filter(s=>s.online).map(s=>s.worker))]
      if(workers.length){choice=workers[0];start()}else error='No online workers'
    }).catch(e=>error=e.message)
    return reset
  })
</script>
<section class="p-4 overflow-y-auto w-full max-w-xl mx-auto">
  <a href="#sessions" class="block rounded-lg bg-cyan-300 !text-slate-950 text-center font-semibold p-3 mb-5">Browse sessions</a>
  <h1 class="font-semibold text-lg">Connection test</h1>
  <p class="text-sm text-slate-400 mt-1">Tap the terminal to type or paste. It only echoes input on the worker. No shell or agent receives it.</p>
  <div class="flex items-center justify-between py-3">
    <select class="bg-slate-900" aria-label="Worker" bind:value={choice} on:change={()=>queueMicrotask(start)}>{#each workers as worker}<option>{worker}</option>{/each}</select>
    <button disabled={!choice} class="text-cyan-300 p-2" on:click={start}>Run again</button>
  </div>
  {#each details as line}<p class="text-emerald-300 text-sm mb-1">✓ {line}</p>{/each}
  {#if error}<p class="text-amber-300 text-sm" role="alert">{error}</p>{/if}
  <div class="my-3 rounded-lg p-1 border border-slate-700 h-48" bind:this={target}></div>
  {#if ready}<button class="text-cyan-300" on:click={()=>term.focus()}>Show keyboard</button>{/if}
</section>
