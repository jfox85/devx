<script>
 import {onMount,onDestroy,tick} from 'svelte'

 export let url
 let canvas,host,documentPDF,task,renderTask,controller=new AbortController(),dead=false,page=1,pages=0,error='',busy=true
 async function render(){
  if(!documentPDF||dead)return
  busy=true;error=''
  try{
   renderTask?.cancel();const pdfPage=await documentPDF.getPage(page);if(dead)return
   const original=pdfPage.getViewport({scale:1}),width=Math.max(240,(host?.clientWidth||600)-24)
   const scale=Math.min(width/original.width,2,Math.sqrt(4000000/(original.width*original.height)))
   const viewport=pdfPage.getViewport({scale});await tick();if(dead)return
   canvas.width=Math.ceil(viewport.width);canvas.height=Math.ceil(viewport.height)
   renderTask=pdfPage.render({canvas,viewport});await renderTask.promise
  }catch(e){if(e.name!=='RenderingCancelledException'&&!dead)error='This PDF could not be rendered. Use Open or Download above.'}
  finally{if(!dead)busy=false}
 }
 async function load(){
  busy=true;error=''
  try{
   const [{getDocument,GlobalWorkerOptions},{default:workerURL}]=await Promise.all([import('pdfjs-dist'),import('pdfjs-dist/build/pdf.worker.min.mjs?url')])
   if(dead)return
   GlobalWorkerOptions.workerSrc=workerURL
   const response=await fetch(url,{credentials:'same-origin',signal:controller.signal});if(!response.ok)throw Error('load')
   const bytes=await response.arrayBuffer();if(bytes.byteLength>32*1024*1024)throw Error('size')
   task=getDocument({data:bytes,enableXfa:false,isEvalSupported:false,useWasm:false,useWorkerFetch:false,maxImageSize:4000000,canvasMaxAreaInBytes:16000000})
   task.onPassword=()=>{error='Password-protected PDF. Use Open or Download above.';busy=false;task.destroy()}
   const loaded=await task.promise;if(dead){await loaded.destroy();return}
   if(loaded.numPages>1000){await loaded.destroy();throw Error('pages')}
   documentPDF=loaded;pages=loaded.numPages;await render()
  }catch(e){documentPDF=null;pages=0;if(!dead&&!error)error='This PDF could not be rendered. Use Open or Download above.';busy=false}
 }
 function go(step){if(!documentPDF||busy||error||!pages)return;page=Math.max(1,Math.min(pages,page+step));render()}
 onMount(load)
 onDestroy(()=>{dead=true;controller.abort();renderTask?.cancel();task?.destroy()})
</script>
<div bind:this={host} class="pdf-preview">
 <div class="pdf-controls"><button disabled={busy||!!error||!pages||page===1} on:click={()=>go(-1)} aria-label="Previous PDF page">‹</button><span role="status">{error?'PDF unavailable':pages?`Page ${page} of ${pages}`:'Loading PDF…'}</span><button disabled={busy||!!error||page===pages||!pages} on:click={()=>go(1)} aria-label="Next PDF page">›</button></div>
 {#if error}<div class="pdf-error" role="alert">{error}</div>{/if}
 <div class="pdf-page"><canvas bind:this={canvas} aria-label={'PDF page '+page} role="img" hidden={!!error}></canvas></div>
</div>
<style>.pdf-preview{position:absolute;inset:0;display:flex;flex-direction:column;background:#252932}.pdf-controls{display:flex;align-items:center;justify-content:center;gap:16px;flex-shrink:0;background:#101622;padding:4px}.pdf-controls button{min-width:44px;min-height:44px;border:1px solid #ffffff22;border-radius:8px;font-size:24px}.pdf-controls button:disabled{opacity:.4}.pdf-controls button:focus-visible{outline:2px solid #67e8f9}.pdf-controls span{font-size:12px}.pdf-page{overflow:auto;flex:1;min-height:0;padding:12px;text-align:center}canvas{max-width:100%;display:inline-block;background:white;box-shadow:0 3px 18px #0008}.pdf-error{padding:24px;text-align:center;font-size:14px}</style>
