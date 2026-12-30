<script>
 import { onDestroy } from 'svelte'
 import ArtifactThumbnail from './ArtifactThumbnail.svelte'
 import {libraryLinks,libraryFile} from './libraryLinks.js'
 let ArtifactViewerComp = null
 let artifactViewerPromise
 let viewerOpenNotified = false
 function ensureArtifactViewer() {
  if (!ArtifactViewerComp && !artifactViewerPromise) {
   artifactViewerPromise = import('./ArtifactViewer.svelte').then(m => { ArtifactViewerComp = m.default }).catch(() => { artifactViewerPromise = null; if (viewer) close() })
  }
 }
 $: if (viewer) ensureArtifactViewer()
 export let text=''
 export let closeNonce=0
 let previousCloseNonce=closeNonce
 $: if(closeNonce!==previousCloseNonce){previousCloseNonce=closeNonce;viewer=null;viewerOpenNotified=false}
 export let onViewerOpened=()=>{}
 export let onViewerClosed=()=>{}
 const controller=new AbortController()
 let entries=[],files=[],errors={},loading={},viewer=null,destroyed=false
 $: entries=libraryLinks(text)
 $: resolve(entries)
 async function resolve(list){
  for(const item of list){
   if(loading[item.id]||files.some(f=>f.id===item.id)||errors[item.id])continue
   loading={...loading,[item.id]:true}
   try{const res=await fetch('/api/agent-library/file?url='+encodeURIComponent(item.href),{signal:controller.signal});if(!res.ok)throw new Error(res.status===503?'Sign in with al auth login on the DevX host':'Preview unavailable');const meta=await res.json();if(!destroyed)files=[...files,libraryFile(item,meta)]}
   catch(e){if(!destroyed)errors={...errors,[item.id]:e.message}}
  }
 }
 $: ordered=entries.map(e=>files.find(f=>f.id===e.id)).filter(Boolean)
 function close(){viewer=null;if(viewerOpenNotified){viewerOpenNotified=false;onViewerClosed()}}
 function show(id){viewer=id;if(!viewerOpenNotified){viewerOpenNotified=true;onViewerOpened()}}
 function retry(id){delete errors[id];delete loading[id];errors={...errors};loading={...loading};resolve(entries)}
 onDestroy(()=>{destroyed=true;controller.abort();if(viewerOpenNotified){viewerOpenNotified=false;onViewerClosed()}})
</script>
{#if entries.length}
 <section class="library-files" aria-label="Agent Library files">
  <div class="library-heading" role="status">Agent Library <span>{entries.length} {entries.length===1?'file':'files'}</span></div>
  <div class="library-strip">
   {#each entries as entry (entry.id)}
    {@const file=files.find(f=>f.id===entry.id)}
    {#if file}<button class="library-card" aria-label={'Preview '+file.title} on:click={()=>show(file.id)}><ArtifactThumbnail artifact={file}/><span>{file.title}</span></button>
    {:else}<div class="library-card library-pending"><span>{entry.title}</span><small>{errors[entry.id]||'Loading preview…'}</small>{#if errors[entry.id]}<button on:click={()=>retry(entry.id)}>Retry preview</button><a href={entry.href} target="_blank" rel="noopener noreferrer">Open in Agent Library ↗</a>{/if}</div>{/if}
   {/each}
  </div>
 </section>
{/if}
{#if viewer && ArtifactViewerComp}<svelte:component this={ArtifactViewerComp} items={ordered} startID={viewer} onClose={close}/>{/if}
<style>
 .library-files{margin-top:12px;max-width:100%}.library-heading{font-size:12px;font-weight:600;color:#b6c2d4;margin-bottom:8px}.library-heading span{font-weight:400;color:#78869b;margin-left:8px}.library-strip{display:flex;gap:10px;overflow-x:auto;padding-bottom:5px}.library-card{flex:0 0 156px;min-width:0;border:1px solid #ffffff16;background:#101824;border-radius:12px;padding:7px;text-align:left;color:#dbe4f2}.library-card>span{display:block;font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:7px 2px 2px}.library-card:hover{border-color:#67e8f9}.library-pending{min-height:116px;display:flex;flex-direction:column;gap:8px}.library-pending small,.library-pending a{font-size:11px;color:#a5b6cb}.library-pending a{color:#67e8f9;min-height:32px}
.library-pending button,.library-pending a{display:inline-flex;align-items:center;min-height:44px;padding:4px}.library-card:focus-visible,.library-pending button:focus-visible,.library-pending a:focus-visible{outline:2px solid #67e8f9;outline-offset:2px}</style>
