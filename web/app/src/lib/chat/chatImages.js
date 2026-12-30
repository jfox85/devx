// Image bytes are fetched separately from transcript snapshots and retained only
// in a bounded, in-memory blob cache. Never put preview URLs in durable storage.
export const imageKey = (messageId,index) => JSON.stringify([messageId,index])
const types=new Set(['image/png','image/jpeg','image/gif','image/webp'])
const ownerKey = owner => owner ? JSON.stringify([owner.instance,owner.session_id,owner.history_generation]) : ''
export function createMessageImageCache({getOwner,fetchImage,onChange,createURL=blob=>URL.createObjectURL(blob),revokeURL=url=>URL.revokeObjectURL(url),maxBytes=16*1024*1024}={}) {
 const entries=new Map(),pending=new Map();let queue=[],active=0,epoch=0,disposed=false,pinned=null,clock=0,cacheOwner=''
 const publish=()=>onChange(Object.fromEntries([...entries].map(([key,entry])=>[key,{status:entry.status,...(entry.url?{url:entry.url}:{})}])))
 const remove=key=>{const entry=entries.get(key);if(entry?.url)revokeURL(entry.url);entries.delete(key)}
 function trim(){
  let bytes=[...entries.values()].reduce((n,e)=>n+(e.bytes||0),0)
  for(const [key,entry]of [...entries].sort((a,b)=>a[1].used-b[1].used)){
   if(bytes<=maxBytes&&entries.size<=64)break
   if(key===pinned||entry.status==='loading')continue
   bytes-=entry.bytes||0;remove(key)
  }
 }
 function validBytes(mimeType,bytes){
  if(!(bytes instanceof Uint8Array)||!bytes.length||bytes.length>2*1024*1024)return false
  if(mimeType==='image/png')return [137,80,78,71,13,10,26,10].every((n,i)=>bytes[i]===n)
  if(mimeType==='image/jpeg')return bytes[0]===255&&bytes[1]===216&&bytes[2]===255
  if(mimeType==='image/gif'){const head=String.fromCharCode(...bytes.subarray(0,6));return /^GIF8[79]a$/.test(head)}
  if(mimeType==='image/webp')return bytes.length>=12&&String.fromCharCode(...bytes.subarray(0,4))==='RIFF'&&String.fromCharCode(...bytes.subarray(8,12))==='WEBP'
  return false
 }
 function validate(body,job){
  if(!body||ownerKey(body)!==ownerKey(job.owner)||body.message_id!==job.messageId||body.index!==job.index||!types.has(body.mime_type))throw Error('Image unavailable')
  if(body.binary){
   if(!validBytes(body.mime_type,body.bytes))throw Error('Image unavailable')
   return new Blob([body.bytes],{type:body.mime_type})
  }
  if(typeof body.data!=='string'||body.data.length>4*Math.ceil(2*1024*1024/3)||body.data.length%4||!/^[A-Za-z0-9+/]*={0,2}$/.test(body.data))throw Error('Image unavailable')
  const binary=atob(body.data)
  if(!binary.length||binary.length>2*1024*1024||btoa(binary)!==body.data)throw Error('Image unavailable')
  const bytes=Uint8Array.from(binary,c=>c.charCodeAt(0))
  if(!validBytes(body.mime_type,bytes))throw Error('Image unavailable')
  return new Blob([bytes],{type:body.mime_type})
 }
 function pump(){
  while(!disposed&&active<2&&queue.length){
   const job=queue.shift();active++;job.controller=new AbortController()
   let rejectTimeout;const timeout=new Promise((resolve,reject)=>{rejectTimeout=reject})
   job.timer=setTimeout(()=>{job.controller.abort();rejectTimeout(Error('Image timed out'))},10000)
   ;(async()=>{
    try{
     const body=await Promise.race([fetchImage(job.owner,job.messageId,job.index,job.controller.signal),timeout])
     if(disposed||job.controller.signal.aborted||job.epoch!==epoch||ownerKey(getOwner())!==ownerKey(job.owner))return
     const blob=validate(body,job),url=createURL(blob)
     entries.set(job.key,{status:'ready',url,bytes:blob.size,used:++clock});trim();publish()
    }catch{
     if(!disposed&&job.epoch===epoch&&ownerKey(getOwner())===ownerKey(job.owner)){entries.set(job.key,{status:'error',used:++clock});trim();publish()}
    }finally{
     clearTimeout(job.timer)
     if(job.epoch===epoch){active--;pending.delete(job.key);pump()}
     job.resolve(true)
    }
   })()
  }
 }
 return {
  load(messageId,index,retry=false){
   const owner=getOwner();if(disposed||!owner||typeof messageId!=='string'||!Number.isSafeInteger(index)||index<0)return Promise.resolve(false)
   if(cacheOwner!==ownerKey(owner)){this.reset();cacheOwner=ownerKey(owner)}
   const key=imageKey(messageId,index),existing=entries.get(key)
   if(existing?.status==='ready'){existing.used=++clock;return Promise.resolve(true)}
   if(pending.has(key))return pending.get(key).promise
   if(existing?.status==='error'&&!retry)return Promise.resolve(false)
   if(queue.length>=64)return Promise.resolve(false)
   let resolve;const promise=new Promise(done=>resolve=done),job={owner:{...owner},key,messageId,index,epoch,resolve,promise}
   entries.set(key,{status:'loading',used:++clock});pending.set(key,job);queue.push(job);publish();pump();return promise
  },
  pin(key=null){pinned=key;trim();publish()},
  fail(key,url){if(!url||entries.get(key)?.url!==url)return;remove(key);entries.set(key,{status:'error',used:++clock});trim();publish()},
  reset(){epoch++;cacheOwner='';for(const job of pending.values()){clearTimeout(job.timer);job.controller?.abort();job.resolve(false)}pending.clear();queue=[];active=0;pinned=null;for(const key of [...entries.keys()])remove(key);publish()},
  destroy(){this.reset();disposed=true},
 }
}
