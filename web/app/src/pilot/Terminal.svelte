<script>
  import {onMount} from 'svelte'
  import {Terminal} from '@xterm/xterm'
  import {FitAddon} from '@xterm/addon-fit'
  import '@xterm/xterm/css/xterm.css'
  import {TerminalLink} from './terminal.js'
  export let client, handle, refresh
  let target, root, picker, term, link
  let status='Connecting…', warning='', ctrl=false
  const encoder=new TextEncoder()
  const keys=[['Esc','\x1b'],['Tab','\t'],['←','\x1b[D'],['↑','\x1b[A'],['↓','\x1b[B'],['→','\x1b[C'],['Enter','\r']]
  function send(data){
    if(ctrl && /^[a-z@\[\\\]\^_]$/i.test(data)){
      data=String.fromCharCode(data.toUpperCase().charCodeAt(0)&31)
    }
    ctrl=false
    warning=link.input(encoder.encode(data))?'':'Input wasn’t sent. Check the connection or paste less text.'
  }
  async function image(file){
    if(!file)return
    warning='Uploading…'
    try{await link.upload(file);if(warning==='Uploading…')warning=''}
    catch{warning='Image upload failed. Try a smaller PNG or JPEG.'}
  }
  function paste(event){
    const file=Array.from(event.clipboardData?.files||[]).find(f=>f.type.startsWith('image/'))
    if(file){
      event.preventDefault()
      event.stopPropagation()
      image(file)
    }
  }
  onMount(()=>{
    if (!document.head.querySelector('link[data-devx-nerd-font]')) {
      const link = document.createElement('link')
      link.rel = 'stylesheet'
      link.href = '/pilot/nerd-font.css?v=2'
      link.setAttribute('data-devx-nerd-font', '1')
      document.head.appendChild(link)
    }
    const fit=new FitAddon()
    term=new Terminal({fontFamily:'HackNerdFontMono, Menlo, monospace',fontSize:innerWidth<640?12:14,
      cursorBlink:true,scrollback:3000,disableStdin:true,theme:{background:'#0a0e1a',foreground:'#e2e8f0'}})
    term.loadAddon(fit)
    term.open(target)
    link=new TerminalLink(client,handle,{
      size:()=>({columns:term.cols,rows:term.rows}),
      reset:()=>{ctrl=false;term.reset()},
      status:s=>{status=s;term.options.disableStdin=!!s},
      write:data=>term.write(data),paste:path=>term.paste(path)
    })
    term.onData(send)
    term.onBinary(data=>link.input(Uint8Array.from(data,c=>c.charCodeAt(0))))
    term.onResize(()=>link.resize())
    const viewport=window.visualViewport
    let frame
    function layout(){
      cancelAnimationFrame(frame)
      frame=requestAnimationFrame(()=>{
        const bottom=viewport?viewport.height+viewport.offsetTop:innerHeight
        root.style.marginBottom=Math.max(0,root.parentElement.getBoundingClientRect().bottom-bottom)+'px'
        if(target.clientHeight>32 && target.clientWidth>36)fit.fit()
      })
    }
    const watch=new ResizeObserver(layout)
    watch.observe(target)
    const awake=()=>{layout();link.visibility()}
    const listeners=[[document,'visibilitychange',awake],[window,'pageshow',awake],[window,'online',awake],
      [window,'pagehide',()=>link.stop()],[navigator.connection,'change',awake],[viewport,'resize',layout],[viewport,'scroll',layout]]
    for(const [el,name,fn] of listeners)el?.addEventListener(name,fn)
    target.addEventListener('paste',paste,true)
    fit.fit()
    link.connect()
    return ()=>{
      link.stop()
      watch.disconnect()
      for(const [el,name,fn] of listeners)el?.removeEventListener(name,fn)
      target.removeEventListener('paste',paste,true)
      cancelAnimationFrame(frame)
      term.dispose()
    }
  })
</script>

<div aria-label="Worker terminal" role="region" bind:this={root} class="flex flex-col flex-1 min-h-0">
  <div bind:this={target} class="terminal flex-1 min-h-0 px-1 pt-1"></div>
  {#if status || warning}
    <div role="status" class="text-center text-sm py-2 bg-slate-900 text-amber-200">
      {status || warning}
      {#if status.startsWith('Window changed')}
        <button class="ml-2 text-cyan-300" on:click={refresh}>Refresh windows</button>
      {:else if status.startsWith('Terminal disconnected')}
        <button class="ml-2 text-cyan-300" on:click={()=>{link.attempt=0;link.connect()}}>Reconnect</button>
      {/if}
    </div>
  {/if}
  <div class="keys flex overflow-x-auto items-center shrink-0 border-t border-[#1e2d4a] text-sm">
    <button aria-label="Keyboard" on:click={()=>term.focus()}>⌨</button>
    <button aria-pressed={ctrl} class:text-cyan-300={ctrl} on:click={()=>{ctrl=!ctrl;term.focus()}}>Ctrl</button>
    {#each keys as [label,value]}
      <button disabled={!!status} on:pointerdown|preventDefault on:click={()=>send(value)}>{label}</button>
    {/each}
    <button disabled={!!status} on:click={()=>picker.click()}>Image</button>
    <input hidden type="file" accept="image/png,image/jpeg,image/gif,image/webp" bind:this={picker} on:change={()=>{image(picker.files?.[0]);picker.value=''}}/>
  </div>
</div>

<style>
  .keys { padding-bottom:env(safe-area-inset-bottom) }
  .keys button { flex:1 0 auto; min-width:36px; min-height:44px; padding:0 6px }
  .keys button:hover, .keys button[aria-pressed=true] { background:#164e63 }
  .terminal :global(.xterm-helper-textarea) {font-size:16px}
  @media (pointer:fine) and (min-width:1024px) { .keys {display:none} }
</style>
