import { parseMarkdown } from '../chat/chatMarkdown.js'
export function libraryLinks(text){
 const found=new Map()
 const visit=value=>{
  if(Array.isArray(value)){value.forEach(visit);return}
  if(!value||typeof value!=='object'||value.type==='code')return
  if(value.type==='link'){
   try{const u=new URL(value.href);if(u.protocol!=='https:'||u.host!=='agentlibrary.croutonhq.com'||u.username||u.password)return
    const path=(u.hash.startsWith('#/p/')?u.hash.slice(1):u.pathname).replace(/\/preview\/?$/,'')
    if(!/^\/[A-Za-z0-9_-]+\/[A-Za-z0-9_-]+\/a\/art_[A-Za-z0-9_-]+\/?$/.test(path))return
    const key=u.origin+path;if(!found.has(key))found.set(key,{id:key,href:u.href,title:value.text})
   }catch{};return
  }
  Object.values(value).forEach(visit)
 }
 visit(parseMarkdown(text));return [...found.values()]
}
export function libraryFile(item,meta){
 const ext=({'image/png':'png','image/jpeg':'jpg','image/webp':'webp','image/gif':'gif','video/mp4':'mp4','video/webm':'webm','application/pdf':'pdf','text/markdown':'md','text/html':'html','text/plain':'txt'}[meta.mime])||{markdown:'md',html:'html',pdf:'pdf',text:'txt'}[meta.kind]||'bin'
 return {id:item.id,title:meta.title||item.title,file:(meta.title||'File').toLowerCase().endsWith('.'+ext)?meta.title:(meta.title||'File')+'.'+ext,url:'/api/agent-library/file?url='+encodeURIComponent(item.href)+'&content=1&revision='+encodeURIComponent(meta.revision),originalURL:item.href,revision:meta.revision,externalLibrary:true,type:ext==='md'?'markdown':'file'}
}
