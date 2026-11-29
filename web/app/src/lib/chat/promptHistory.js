// Text only: no files, images, delivery retries, or terminal composer drafts.
import { createComposerStorage, PREFS_KEY, PI_PROMPT_HISTORY_KEY } from '../composer/composerStorage.js'

const encoder=new TextEncoder(),MAX_BYTES=256*1024,MAX_TEXT=64*1024
const size=value=>encoder.encode(value).length
const empty=()=>({version:1,entries:[],seen:[],clears:[],seedAfter:0})
const validTime=value=>typeof value==='number'&&Number.isFinite(value)&&value>=0&&value<=8640000000000000
const validId=value=>typeof value==='string'&&value.length>0&&size(value)<=256
const validText=value=>typeof value==='string'&&!!value.trim()&&size(value)<=MAX_TEXT

export function createPromptHistory({storage,now=Date.now,logger=console}={}) {
 let memory=empty(),persistent=!!storage,memoryEnabled=true,lastEnabled=true,logged=false,localOff=false,lastRaw=undefined
 const clock=()=>{const value=now();return validTime(value)?value:Date.now()}
 function fail(){persistent=false;if(!logged){logged=true;try{logger.warn('Pi prompt history is using memory-only storage')}catch{}}}
 function prefs(){if(localOff)return false;try{const raw=storage?.getItem(PREFS_KEY);return raw?JSON.parse(raw)?.history!==false:memoryEnabled}catch{return memoryEnabled}}
 function normalize(raw){
  if(!raw||raw.version!==1)return empty()
  return {version:1,seedAfter:validTime(raw.seedAfter)?raw.seedAfter:0,
   entries:(Array.isArray(raw.entries)?raw.entries:[]).filter(row=>validId(row?.sid)&&validId(row.key)&&validText(row.text)&&validTime(row.at)).slice(0,100).map(row=>({sid:row.sid,key:row.key,text:row.text,at:row.at,...(validId(row.alias)?{alias:row.alias}:{}),...(validId(row.requestAlias)?{requestAlias:row.requestAlias}:{})})),
   seen:(Array.isArray(raw.seen)?raw.seen:[]).filter(row=>validId(row?.sid)&&validId(row.key)).slice(-512).map(row=>({sid:row.sid,key:row.key})),
   clears:(Array.isArray(raw.clears)?raw.clears:[]).filter(row=>validId(row?.sid)&&validTime(row.at)).slice(-40).map(row=>({sid:row.sid,at:row.at}))}
 }
 function read(){
  if(storage){try{const raw=storage.getItem(PI_PROMPT_HISTORY_KEY);if(raw!==lastRaw){
   const disk=raw&&size(raw)<=MAX_BYTES*2?normalize(JSON.parse(raw)):empty()
   if(persistent)memory=bound(disk)
   else {memory.seedAfter=Math.max(memory.seedAfter,disk.seedAfter);for(const clear of disk.clears){const old=memory.clears.find(row=>row.sid===clear.sid);if(old)old.at=Math.max(old.at,clear.at);else memory.clears.push(clear)}memory.entries=memory.entries.filter(row=>row.at>cutoff(memory,row.sid));bound(memory)}
   lastRaw=raw
  }}catch{fail()}}
  return memory
 }
 function bound(doc){
  doc.entries.sort((a,b)=>b.at-a.at);doc.entries=doc.entries.slice(0,100);doc.seen=doc.seen.slice(-512)
  while(doc.clears.length>40){const retired=doc.clears.shift();doc.seedAfter=Math.max(doc.seedAfter,retired.at)}
  let textBytes=doc.entries.reduce((sum,row)=>sum+size(row.text),0)
  while(textBytes>MAX_BYTES-32768&&doc.entries.length>1)textBytes-=size(doc.entries.pop().text)
  while(size(JSON.stringify(doc))>MAX_BYTES&&doc.entries.length)doc.entries.pop()
  while(size(JSON.stringify(doc))>MAX_BYTES&&doc.seen.length)doc.seen.shift()
  return doc
 }
 function save(doc,destructive=false){
  memory=bound(doc);const encoded=JSON.stringify(memory)
  if(persistent){try{storage.setItem(PI_PROMPT_HISTORY_KEY,encoded);lastRaw=encoded;return}catch{fail()}}
  if(destructive&&storage){
   try{storage.removeItem(PI_PROMPT_HISTORY_KEY);lastRaw=null;const safe={...empty(),seedAfter:memory.seedAfter,clears:memory.clears};const raw=JSON.stringify(safe);storage.setItem(PI_PROMPT_HISTORY_KEY,raw);lastRaw=raw}catch{/* No durable storage: the UI reports page-only privacy changes. */}
  }
 }
 function policy(){const enabled=prefs();if(!enabled&&lastEnabled){const doc=read();save({...empty(),seedAfter:Math.max(doc.seedAfter,clock())},true)}lastEnabled=enabled;return enabled}
 function cutoff(doc,sid){return Math.max(doc.seedAfter,...doc.clears.filter(row=>row.sid===sid).map(row=>row.at),0)}
 function add(doc,sid,key,text,at){
  if(doc.seen.some(row=>row.sid===sid&&row.key===key))return false
  doc.seen.push({sid,key})
  if(key.startsWith('message:')){
   const accepted=[...doc.entries].reverse().find(row=>row.sid===sid&&row.key.startsWith('request:')&&!row.alias&&row.text===text&&at>=row.at)
   if(accepted){accepted.alias=key;return true}
  }else if(key.startsWith('request:')){
   const source=doc.entries.find(row=>row.sid===sid&&row.key.startsWith('message:')&&!row.requestAlias&&row.text===text&&row.at>=at&&row.at<=clock())
   if(source){source.requestAlias=key;return true}
  }
  const top=doc.entries.find(row=>row.sid===sid)
  if(top?.text===text){top.at=Math.max(top.at,at);return true}
  doc.entries.unshift({sid,key,text,at});return true
 }
 return {
  enabled:()=>policy(),
  list(sid){if(!policy()||!validId(sid))return [];return read().entries.filter(row=>row.sid===sid).map(({text,at})=>({text,at}))},
  policyKey(sid){policy();const doc=read();return `${prefs()}:${cutoff(doc,sid)}`},
  record(sid,key,text,at){
   if(!policy()||!validId(sid)||!validId(key)||!validText(text))return false
   const doc=read(),floor=cutoff(doc,sid);if(floor&&(!validTime(at)||at<=floor))return false
   if(!add(doc,sid,key,text,validTime(at)?at:clock()))return false;save(doc);return true
  },
  seed(sid,messages){
   if(!policy()||!validId(sid))return
   const doc=read(),floor=cutoff(doc,sid),source=(Array.isArray(messages)?messages:[]).filter(message=>message?.role==='user'&&validId(message.id)).slice(-100)
   let changed=false
   for(let index=0;index<source.length;index++){
    const message=source[index];if(message.truncated||!validText(message.text)||!validId('message:'+message.id))continue
    // DevX's named-file envelope is not a prompt and must not persist its body.
    const marker=/\n\n\[User-provided attached file: [^\r\n\x00]{1,128}; (?:text\/plain|text\/markdown|application\/json)\]\n/.exec(message.text)
    const text=marker?message.text.slice(0,marker.index):message.text;if(!validText(text))continue
    const parsed=typeof message.timestamp==='string'?Date.parse(message.timestamp):NaN
    if(floor&&(!validTime(parsed)||parsed<=floor))continue
    const at=validTime(parsed)?parsed:Math.max(0,clock()-source.length+index)
    changed=add(doc,sid,'message:'+message.id,text,at)||changed
   }
   if(changed)save(doc)
  },
  clear(sid){if(!validId(sid))return;const doc=read();doc.entries=doc.entries.filter(row=>row.sid!==sid);doc.seen=doc.seen.filter(row=>row.sid!==sid);doc.clears=doc.clears.filter(row=>row.sid!==sid);doc.clears.push({sid,at:clock()});save(doc,true)},
  setEnabled(enabled){
   memoryEnabled=!!enabled;localOff=!memoryEnabled
   try{const privacy=createComposerStorage(storage??null,{logger,now:clock});privacy.setPrefs({history:memoryEnabled});const confirmed=privacy.isPersistent();privacy.dispose();if(!confirmed)fail();else if(JSON.parse(storage.getItem(PREFS_KEY))?.history===memoryEnabled)localOff=false}catch{fail()}
   if(!memoryEnabled){const doc=read();save({...empty(),seedAfter:Math.max(doc.seedAfter,clock())},true);if(localOff&&storage){try{const saved=JSON.parse(storage.getItem(PREFS_KEY)||'{}');storage.setItem(PREFS_KEY,JSON.stringify({draft:saved.draft!==false,history:false}));localOff=false}catch{}}}
   lastEnabled=memoryEnabled;return memoryEnabled
  },
  isPersistent:()=>persistent,
 }
}
