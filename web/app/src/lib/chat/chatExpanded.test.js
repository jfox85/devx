import { describe, it, expect, vi } from 'vitest'
import { createPiChatController } from './chatController.js'
import { fakeStorage, makeFakeEventSource, makeFakeFetch, json, BINDING, snapshot } from './testFakes.js'
import { commandMatches, classifySlash } from './chatCommands.js'
import { prepareAttachment, validateAttachments } from './chatAttachments.js'

const flush = async () => { for (let i=0;i<15;i++) await Promise.resolve() }
const flags={commands:true,questions:true,queue:true,models:true,thinking:true,history:true,images:true,text_attachments:true}
const catalog={...BINDING,commands:[{name:'help',description:'Show help',native:true},{name:'editor',description:'Open editor',native:false}],models:[{provider:'faux',id:'one',name:'Faux One',supports_images:true}],thinking_levels:['off','low','high']}
function fixture(handler, overrides={}, storage=fakeStorage(), binding=BINDING) {
 const ES=makeFakeEventSource();let n=0,state
 const fetch=makeFakeFetch(handler || (req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted'})))
 const controller=createPiChatController({sessionName:'s',windowIndex:0,initial:{available:true,binding,snapshot:snapshot({capabilities:flags,...overrides})},deps:{fetch,EventSource:ES,uuid:()=>`request-${++n}`,localStorage:fakeStorage(),sessionStorage:storage,logger:{warn(){}}}})
 controller.subscribe(value=>state=value);controller.start();ES.instances[0].emit('snapshot',snapshot({revision:2,capabilities:flags,...overrides}))
 return{controller,ES,fetch,storage,get state(){return state}}
}

describe('expanded chat admission and typed controls',()=>{
 it('resolves only a native new-conversation intent after observing the actual replacement session',async()=>{
  const replacement={...BINDING,instance:'replacement',session_id:'fresh-pi'}
  const fresh=snapshot({instance:replacement.instance,session_id:replacement.session_id,revision:1,capabilities:flags})
  const t=fixture(req=>{
   if(req.path.endsWith('capabilities'))return json({...catalog,commands:[{name:'new',native:true}]})
   if(req.path==='/api/pi-chat')return json({available:true,binding:replacement,snapshot:fresh})
   return json({request_id:req.body?.request_id||'request-1',state:'unknown'})
  })
  await flush();t.controller.setDraft('/new');await t.controller.send()
  expect(t.state.pending?.status).toBe('unknown')
  t.controller.wake();await flush()
  t.ES.instances.at(-1).emit('snapshot',{...fresh,revision:2})
  t.controller.setDraft('new question')
  expect(t.state.pending).toBeNull();expect(t.state.canSend).toBe(true);expect(t.state.commandResult).toBe('');expect(t.state.commandNote).toBe('New conversation started')
  t.controller.destroy()
 })
 it('unknown and terminal-only slash commands never become model messages',async()=>{
  const f=fixture();await flush()
  f.controller.setDraft('/not-a-command');await f.controller.send()
  expect(f.fetch.calls.filter(c=>c.method==='POST')).toHaveLength(0)
  expect(f.state.commandHandoff).toContain('/not-a-command')
  f.controller.setDraft('/editor');await f.controller.send()
  expect(f.fetch.calls.filter(c=>c.method==='POST')).toHaveLength(0)
  f.controller.destroy()
 })
 it('native slash commands travel as action command and preserve result receipts',async()=>{
  const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id,state:'accepted',result:{text:'Help result'}}));await flush()
  f.controller.setDraft('/help');await f.controller.send()
  const post=f.fetch.calls.find(c=>c.method==='POST')
  expect(post.body.action).toBe('command');expect(post.body.text).toBe('/help')
  expect(f.state.commandResult).toBe('Help result');expect(f.state.commandNote).toBe('');f.controller.destroy()
 })
 it('a command without a result leaves a brief note that clears itself',async()=>{
  vi.useFakeTimers()
  try{
   const f=fixture();await flush()
   f.controller.setDraft('/help now');await f.controller.send()
   expect(f.state.commandResult).toBe('');expect(f.state.commandNote).toBe('Sent /help')
   vi.advanceTimersByTime(4000);expect(f.state.commandNote).toBe('')
   f.controller.destroy()
   // Unmounting in response to the acceptance must not leave a timer behind.
   const g=fixture();await flush();g.controller.setDraft('/help now')
   g.controller.subscribe(value=>{if(value.commandNote){expect(value.pending).toBeNull();g.controller.destroy()}})
   await g.controller.send();expect(vi.getTimerCount()).toBe(0)
  }finally{vi.useRealTimers()}
 })
 it('busy sends use explicit queue delivery and include ready attachments',async()=>{
  const f=fixture(undefined,{state:'running',run_id:'run'});await flush()
  f.controller.setDraft('follow up');f.controller.setDelivery('followUp')
  f.controller.addAttachment({id:'text1',kind:'text',name:'notes.md',mimeType:'text/markdown',size:2,text:'hi'})
  expect(f.state.canSend).toBe(true);await f.controller.send()
  expect(f.fetch.calls.find(c=>c.method==='POST').body).toMatchObject({action:'send',delivery:'followUp',attachments:[{name:'notes.md',mimeType:'text/markdown',text:'hi'}]})
  expect(f.state.attachments).toEqual([]);f.controller.destroy()
 })
 it('answers pin the exact prompt and a second click cannot race another answer',async()=>{
  let finish;const f=fixture(req=>req.path.endsWith('capabilities')?json(catalog):new Promise(r=>finish=()=>r(json({request_id:req.body.request_id,state:'accepted'}))),{state:'waiting',waiting:{id:'prompt-1',kind:'confirm',title:'Continue?'}});await flush()
  const first=f.controller.answer('prompt-1',true);await f.controller.answer('prompt-1',false)
  expect(f.fetch.calls.filter(c=>c.method==='POST')).toHaveLength(1)
  expect(f.fetch.calls.find(c=>c.method==='POST').body).toMatchObject({action:'answer',prompt_id:'prompt-1',value:true})
  finish();await first;f.controller.destroy()
 })
 it('model and thinking settings use typed operations instead of LLM text',async()=>{
  const f=fixture();await flush();await f.controller.setModel('faux','one');await f.controller.setThinking('high')
  expect(f.fetch.calls.filter(c=>c.method==='POST').map(c=>c.body.action)).toEqual(['set_model','set_thinking']);f.controller.destroy()
 })
 it('older history merges without duplicates and is discarded when the Pi binding changes',async()=>{
  const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{...BINDING,revision:2,messages:[{id:'older',role:'user',text:'old'},{id:'new',role:'assistant',text:'now'}],before:'older',has_more:false}),{messages:[{id:'new',role:'assistant',text:'now'}],history_cursor:'new',history_has_more:true});await flush();await f.controller.loadOlder()
  expect(f.state.messages.map(m=>m.id)).toEqual(['older','new'])
  f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,messages:[{id:'branch',role:'user',text:'branch'}],history_cursor:'branch',history_has_more:false}))
  expect(f.state.messages.map(m=>m.id)).toEqual(['branch']);f.controller.destroy()
 })
})

describe('commands and attachment boundaries',()=>{
 it('filters command catalog without executing unknown input',()=>{
  expect(commandMatches('/he',catalog.commands)[0].name).toBe('help')
  expect(classifySlash('/editor',catalog.commands)).toBe('terminal')
  expect(classifySlash('/wat',catalog.commands)).toBe('unknown')
 })
 it('accepts bounded UTF-8 text but rejects binary and excessive combined images',async()=>{
  const text=await prepareAttachment({name:'notes.md',type:'text/markdown',size:2,text:async()=>'hi'})
  expect(text).toMatchObject({kind:'text',text:'hi',mimeType:'text/markdown'})
  await expect(prepareAttachment({name:'file.pdf',type:'application/pdf',size:2})).rejects.toThrow(/image|text/i)
  expect(validateAttachments([{kind:'image',size:1024*1024},{kind:'image',size:1024*1024},{kind:'image',size:1}])).toMatch(/2 MiB|combined/i)
 })
})

it('history generation fences an in-flight page without rejecting normal streaming updates',async()=>{
 let finish
 const f=fixture(req=>req.path.endsWith('capabilities')?json(catalog):new Promise(resolve=>finish=()=>resolve(json({...BINDING,history_generation:1,messages:[{id:'stale',role:'user',text:'old branch'}],has_more:false}))),{history_generation:1,history_cursor:'now',history_has_more:true,messages:[{id:'now',role:'user',text:'now'}]})
 await flush();const pending=f.controller.loadOlder()
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:2,history_cursor:'new-branch',history_has_more:false,messages:[{id:'new-branch',role:'user',text:'new branch'}]}))
 finish();await pending;expect(f.state.messages.map(m=>m.id)).toEqual(['new-branch']);f.controller.destroy()
})

it('a generic command opening a question can be answered without replacing its unresolved receipt',async()=>{
 const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id || req.query.request_id,state:req.body?.action==='command'||req.method==='GET'?'unknown':'accepted'}));await flush()
 f.controller.setDraft('/help');await f.controller.send()
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,state:'waiting',waiting:{id:'prompt',kind:'input',title:'Question'}}))
 expect(f.state.pending.status).toBe('unknown')
 await f.controller.answer('prompt','answer')
 expect(f.fetch.calls.filter(c=>c.method==='POST').map(c=>c.body.action)).toEqual(['command','answer'])
 expect(f.state.pending.command.action).toBe('command');f.controller.destroy()
})

function quotaStorage(max=5*1024*1024,failPending=false) {
 const storage=fakeStorage(),write=storage.setItem
 storage.setItem=(key,value)=>{
  const length=[...storage._map].reduce((sum,[existingKey,existingValue])=>sum+(existingKey===key?0:existingKey.length+existingValue.length),0)+key.length+String(value).length
  if(length>max||(failPending&&key.includes('pending')))throw new DOMException('Quota exceeded','QuotaExceededError')
  write(key,value)
 }
 return storage
}
it('two maximum-size images retain one durable payload copy and an unknown request across reload',async()=>{
 const storage=quotaStorage(),handler=req=>req.path.endsWith('capabilities')?json(catalog):req.method==='POST'?Promise.reject(new Error('connection lost')):json({request_id:req.query.request_id,state:'unknown'})
 const f=fixture(handler,{},storage);await flush()
 const data='a'.repeat(1398104)
 f.controller.addAttachment({id:'image-one',kind:'image',name:'one.png',mimeType:'image/png',size:1024*1024,data})
 f.controller.addAttachment({id:'image-two',kind:'image',name:'two.png',mimeType:'image/png',size:1024*1024,data})
 f.controller.setDraft('two photos');await f.controller.send()
 expect(f.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(1)
 const id=f.state.pending.command.request_id
 const pending=[...storage._map].find(([key])=>key.includes('pending'))
 expect(pending[1].length).toBeLessThan(2048)
 f.controller.destroy()
 const reloaded=fixture(handler,{},storage);await flush()
 expect(reloaded.state.pending.command.request_id).toBe(id)
 expect(reloaded.state.attachments).toHaveLength(2)
 expect(reloaded.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 reloaded.controller.destroy()
})
it('a receipt journal write failure fences Send and typed controls before any POST',async()=>{
 const f=fixture(undefined,{},quotaStorage(5*1024*1024,true));await flush()
 f.controller.addAttachment({id:'image',kind:'image',name:'one.png',mimeType:'image/png',size:2,data:'aGk='})
 f.controller.setDraft('keep this draft');await f.controller.send();await f.controller.setThinking('high')
 expect(f.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(0)
 expect(f.state.draft).toBe('keep this draft');expect(f.state.attachments).toHaveLength(1)
 expect(f.state.pending).toBeNull();expect(f.state.controlPending).toBeNull()
 expect(f.state.error).toMatch(/save|storage|record/i);f.controller.destroy()
})

it('settings sequence waits for final model receipt before posting thinking',async()=>{
 vi.useFakeTimers();let modelDone=false
 const f=fixture(req=>{
  if(req.path.endsWith('capabilities'))return json(catalog)
  if(req.method==='GET')return json({request_id:req.query.request_id,state:modelDone?'accepted':'unknown'})
  return json({request_id:req.body.request_id,state:req.body.action==='set_model'?'unknown':'accepted'})
 });await flush()
 const sequence=(async()=>{if(await f.controller.setModel('faux','one'))await f.controller.setThinking('high')})()
 await flush();expect(f.fetch.calls.filter(call=>call.method==='POST').map(call=>call.body.action)).toEqual(['set_model'])
 await vi.advanceTimersByTimeAsync(300)
 expect(f.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(1)
 modelDone=true;await vi.advanceTimersByTimeAsync(1000);await sequence
 expect(f.fetch.calls.filter(call=>call.method==='POST').map(call=>call.body.action)).toEqual(['set_model','set_thinking'])
 f.controller.destroy();vi.useRealTimers()
})
it('acceptance clears only sent attachment IDs and preserves a newer text draft',async()=>{
 let finish
 const f=fixture(req=>req.path.endsWith('capabilities')?json(catalog):new Promise(resolve=>finish=()=>resolve(json({request_id:req.body.request_id,state:'accepted'}))));await flush()
 f.controller.addAttachment({id:'old',kind:'text',name:'notes.txt',mimeType:'text/plain',size:2,text:'hi'})
 f.controller.setDraft('first');const sent=f.controller.send();f.controller.setDraft('new text')
 expect(f.controller.addAttachment({id:'new',kind:'text',name:'later.txt',mimeType:'text/plain',size:2,text:'no'})).toBe(false)
 expect(f.state.attachments.map(file=>file.id)).toEqual(['old'])
 finish();await sent
 expect(f.state.draft).toBe('new text');expect(f.state.attachments).toEqual([])
 expect([...f.storage._map.keys()].some(key=>key.includes('pending')||key.includes('attachments'))).toBe(false)
 f.controller.destroy()
})

it('manual dismissal cancels a waiting settings continuation without a second mutation',async()=>{
 const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id || req.query.request_id,state:'unknown'}));await flush()
 const waiting=f.controller.setModel('faux','one');await flush();f.controller.dismissControlPending()
 expect(await waiting).toBe(false);expect(f.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(1);f.controller.destroy()
})

it('native new survives an intermediate launch change before the Pi session changes',async()=>{
 let current={...BINDING,instance:'intermediate'}
 const f=fixture(req=>{
  if(req.path.endsWith('capabilities'))return json({...catalog,commands:[{name:'new',native:true}]})
  if(req.path==='/api/pi-chat')return json({available:true,binding:current,snapshot:snapshot({...current,capabilities:flags})})
  return json({request_id:req.body?.request_id || req.query.request_id,state:'unknown'})
 });await flush();f.controller.setDraft('/new');await f.controller.send()
 f.controller.wake();await flush();expect(f.state.pending).not.toBeNull()
 current={...current,session_id:'new-conversation'};f.controller.wake();await flush()
 f.ES.instances.at(-1).emit('snapshot',snapshot({...current,revision:3,capabilities:flags}))
 f.controller.setDraft('next question');expect(f.state.pending).toBeNull();expect(f.state.canSend).toBe(true);f.controller.destroy()
})
it('a remounted new-conversation view resolves its durable native intent only on the same pane',async()=>{
 const storage=fakeStorage()
 const handler=req=>req.path.endsWith('capabilities')?json({...catalog,commands:[{name:'new',native:true}]}):json({request_id:req.body?.request_id || req.query.request_id,state:'unknown'})
 const old=fixture(handler,{},storage);await flush();old.controller.setDraft('/new');await old.controller.send();old.controller.destroy()
 const saved=[...storage._map.values()].find(value=>value.includes('request-1'))
 const unrelated={...BINDING,instance:'new-launch',session_id:'new-conversation',pane_id:'%99'}
 const wrong=fixture(handler,{...unrelated},storage,unrelated);await flush();expect(wrong.state.pending).not.toBeNull();wrong.controller.destroy()
 expect([...storage._map.values()]).toContain(saved)
 const fresh={...BINDING,instance:'new-launch',session_id:'new-conversation'}
 const remounted=fixture(handler,{...fresh},storage,fresh);await flush();remounted.controller.setDraft('next question')
 expect(remounted.state.pending).toBeNull();expect(remounted.state.canSend).toBe(true)
 expect(remounted.fetch.calls.filter(call=>call.method==='POST')).toHaveLength(0);remounted.controller.destroy()
})
it('ordinary unknown sends remain uncertain after a replacement session on the same pane',async()=>{
 const storage=fakeStorage(),handler=req=>json(req.path.endsWith('capabilities')?catalog:{request_id:req.body?.request_id || req.query.request_id,state:'unknown'})
 const old=fixture(handler,{},storage);await flush();old.controller.setDraft('ordinary message');await old.controller.send();old.controller.destroy()
 const fresh={...BINDING,instance:'new-launch',session_id:'new-conversation'}
 const remounted=fixture(handler,{...fresh},storage,fresh);await flush();remounted.controller.setDraft('another message')
 expect(remounted.state.pending?.status).toBe('unknown');expect(remounted.state.canSend).toBe(false)
 remounted.controller.destroy()
})

for(const hasMore of [false,true])it(`retains the loaded history prefix as the live window advances (has_more=${hasMore})`,async()=>{
 const message=(id,text=id)=>({id,role:'assistant',text})
 const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{...BINDING,history_generation:1,messages:[message('a')],before:'a',has_more:hasMore}),{
  history_generation:1,history_cursor:'b',history_has_more:true,messages:[message('b'),message('c','streaming')],
 })
 await flush();expect(await f.controller.loadOlder()).toBe(true)
 expect(f.state.messages.map(m=>m.id)).toEqual(['a','b','c'])
 const advance=snapshot({revision:3,capabilities:flags,history_generation:1,history_cursor:'c',history_has_more:true,messages:[message('c','complete'),message('d')]})
 f.ES.instances[0].emit('snapshot',advance)
 expect(f.state.messages.map(m=>m.id)).toEqual(['a','b','c','d'])
 expect(f.state.messages.find(m=>m.id==='c').text).toBe('complete')
 expect(f.state.historyBefore).toBe('a');expect(f.state.historyHasMore).toBe(hasMore)
 f.ES.instances[0].emit('snapshot',advance)
 expect(f.state.messages.map(m=>m.id)).toEqual(['a','b','c','d'])
 // Several messages may arrive between snapshots. A versioned history still
 // belongs to the same branch even when its bounded windows no longer overlap.
 f.ES.instances[0].emit('snapshot',snapshot({revision:4,capabilities:flags,history_generation:1,history_cursor:'e',history_has_more:true,messages:[message('e'),message('f')]}))
 expect(f.state.messages.map(m=>m.id)).toEqual(['a','b','c','d','e','f'])
 expect(f.state.messages.find(m=>m.id==='c').text).toBe('complete')
 expect(f.state.historyBefore).toBe('a');expect(f.state.historyHasMore).toBe(hasMore)
 f.controller.destroy()
})

it('discards retained live prefixes on generation or same-instance Pi session changes',async()=>{
 const message=id=>({id,role:'user',text:id})
 for(const changed of ['generation','session']){
  const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{...BINDING,history_generation:1,messages:[message('a')],before:'a',has_more:false}),{history_generation:1,history_cursor:'b',history_has_more:true,messages:[message('b'),message('c')]})
  await flush();await f.controller.loadOlder()
  f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:1,history_cursor:'c',history_has_more:true,messages:[message('c'),message('d')]}))
  const replacement=snapshot({revision:4,capabilities:flags,history_generation:changed==='generation'?2:1,session_id:changed==='session'?'pi-new':BINDING.session_id,history_cursor:'fresh',history_has_more:true,messages:[message('fresh')]})
  f.ES.instances[0].emit('snapshot',replacement)
  expect(f.state.messages.map(m=>m.id)).toEqual(['fresh'])
  expect(f.state.historyBefore).toBe('fresh');expect(f.state.historyHasMore).toBe(true)
  f.controller.destroy()
 }
})

it('keeps unopened history bounded to the authoritative live snapshot',async()=>{
 const f=fixture(undefined,{history_generation:1,history_cursor:'b',history_has_more:true,messages:[{id:'b',role:'user',text:'b'},{id:'c',role:'assistant',text:'c'}]})
 await flush()
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:1,history_cursor:'c',history_has_more:true,messages:[{id:'c',role:'assistant',text:'complete'},{id:'d',role:'user',text:'d'}]}))
 expect(f.state.messages.map(m=>m.id)).toEqual(['c','d'])
 expect(f.state.historyBefore).toBe('c');f.controller.destroy()
})

it('preserves streaming prefixes during an in-flight history page and later pagination order',async()=>{
 const message=(id,text=id)=>({id,role:'assistant',text})
 let finishPage,historyCalls=0
 const f=fixture(req=>{
  if(req.path.endsWith('capabilities'))return json(catalog)
  historyCalls++
  if(historyCalls===1)return new Promise(resolve=>finishPage=()=>resolve(json({...BINDING,history_generation:1,messages:[message('a')],before:'a',has_more:true})))
  expect(req.query.before).toBe('a')
  return json({...BINDING,history_generation:1,messages:[message('z'),message('a')],has_more:false})
 },{history_generation:1,history_cursor:'b',history_has_more:true,messages:[message('b'),message('c','streaming')]})
 await flush();const pending=f.controller.loadOlder()
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:1,history_cursor:'c',history_has_more:true,messages:[message('c','complete'),message('d')]}))
 f.ES.instances[0].emit('snapshot',snapshot({revision:4,capabilities:flags,history_generation:1,history_cursor:'e',history_has_more:true,messages:[message('e'),message('f')]}))
 finishPage();await pending
 expect(f.state.messages.map(m=>m.id)).toEqual(['a','b','c','d','e','f'])
 expect(f.state.messages.find(m=>m.id==='c').text).toBe('complete')
 expect(await f.controller.loadOlder()).toBe(true)
 expect(f.state.messages.map(m=>m.id)).toEqual(['z','a','b','c','d','e','f'])
 expect(f.state.historyHasMore).toBe(false);f.controller.destroy()
})

for(const startDuringLive of [false,true])for(const failedPage of [false,true])it(`drops replaced transient IDs from expanded history (started live=${startDuringLive}, retry=${failedPage})`,async()=>{
 const persisted={id:'b',role:'user',text:'Persisted question'}
 const live={id:'live:1',role:'assistant',text:'Partial response',streaming:true}
 const tool={id:'tool:call-1',role:'tool',name:'bash',text:'running',streaming:true}
 let pages=0
 const f=fixture(req=>{
  if(req.path.endsWith('capabilities'))return json(catalog)
  if(failedPage&&++pages===1)return Promise.reject(new Error('Disconnected while loading history'))
  return json({...BINDING,history_generation:1,messages:[{id:'a',role:'user',text:'Earlier question'}],before:'a',has_more:false})
 },{history_generation:1,history_cursor:'b',history_has_more:true,messages:[persisted,...(startDuringLive?[live,tool]:[])]})
 await flush();expect(await f.controller.loadOlder()).toBe(!failedPage)
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:1,state:'running',run_id:'run-1',history_cursor:'b',history_has_more:true,messages:[persisted,{...live,text:'Latest partial response'},tool]}))
 // The current authoritative window must continue to display live text.
 expect(f.state.messages.find(message=>message.id==='live:1')).toMatchObject({text:'Latest partial response',streaming:true})
 if(failedPage)expect(await f.controller.loadOlder()).toBe(true)
 f.ES.instances[0].emit('snapshot',snapshot({revision:4,capabilities:flags,history_generation:1,state:'running',run_id:'run-1',history_cursor:'b',history_has_more:true,messages:[persisted,{...live,text:'Completed live response',streaming:false},{...tool,text:'tool complete',streaming:false}]}))
 expect(f.state.messages.find(message=>message.id==='live:1')).toMatchObject({text:'Completed live response',streaming:false})
 // bridge.syncHistory clears this.live at turn_end and projects persisted IDs
 // without changing history_generation. tool:<callId> remains the same ID.
 const completed={id:'assistant-entry',role:'assistant',text:'Completed response'}
 f.ES.instances[0].emit('snapshot',snapshot({revision:5,capabilities:flags,history_generation:1,history_cursor:'b',history_has_more:true,messages:[persisted,completed,{...tool,text:'tool complete',streaming:false}]}))
 expect(f.state.messages.map(message=>message.id)).toEqual(['a','b','assistant-entry','tool:call-1'])
 expect(f.state.messages.some(message=>message.streaming)).toBe(false)
 f.ES.instances[0].emit('snapshot',snapshot({revision:6,capabilities:flags,history_generation:1,history_cursor:'d',history_has_more:true,messages:[{id:'d',role:'user',text:'Next question'},{id:'e',role:'assistant',text:'Next answer'}]}))
 expect(f.state.messages.map(message=>message.id)).toEqual(['a','b','assistant-entry','tool:call-1','d','e'])
 expect(f.state.messages.find(message=>message.id==='tool:call-1')).toMatchObject({text:'tool complete',streaming:false})
 expect(f.state.messages.some(message=>message.id==='live:1')).toBe(false)
 expect(f.state.historyHasMore).toBe(false)
 f.controller.destroy()
})

it('does not retain an evicted in-progress tool row after the turn settles',async()=>{
 const tool={id:'tool:evicted-call',role:'tool',name:'bash',text:'partial output',streaming:true}
 const f=fixture(req=>json(req.path.endsWith('capabilities')?catalog:{...BINDING,history_generation:1,messages:[{id:'a',role:'user',text:'Earlier question'}],before:'a',has_more:false}),{
  history_generation:1,history_cursor:'b',history_has_more:true,state:'running',run_id:'run-1',messages:[{id:'b',role:'user',text:'Question'},{id:'live:1',role:'assistant',text:'Working',streaming:true},tool],
 })
 await flush();await f.controller.loadOlder()
 expect(f.state.messages.find(message=>message.id===tool.id)).toMatchObject({streaming:true})
 // A long turn can evict the running tool from the bounded suffix before its
 // completed persisted result is observed. Its partial row is not history.
 f.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,history_generation:1,state:'idle',history_cursor:'finished',history_has_more:true,messages:[{id:'finished',role:'assistant',text:'Done'}]}))
 expect(f.state.messages.map(message=>message.id)).toEqual(['a','b','finished'])
 expect(f.state.messages.some(message=>message.streaming)).toBe(false)
 f.controller.destroy()
})

describe('live catalog changes',()=>{
 it('reloads commands when the bridge reports a new catalog revision',async()=>{
  let commands=[{name:'help',description:'Help',native:true}]
  const t=fixture(req=>json(req.path.endsWith('capabilities')?{...catalog,commands}:{request_id:req.body?.request_id,state:'accepted'}),{catalog_revision:1})
  await flush()
  expect(t.state.catalog.commands.map(c=>c.name)).toEqual(['help'])
  const loads=()=>t.fetch.calls.filter(c=>c.path.endsWith('capabilities')).length
  const before=loads()
  t.ES.instances[0].emit('snapshot',snapshot({revision:3,capabilities:flags,catalog_revision:1}));await flush()
  expect(loads()).toBe(before)
  commands=[...commands,{name:'compact',description:'Compact',native:true}]
  t.ES.instances[0].emit('snapshot',snapshot({revision:4,capabilities:flags,catalog_revision:2}));await flush()
  expect(loads()).toBe(before+1)
  expect(t.state.catalog.commands.map(c=>c.name)).toEqual(['help','compact'])
 })
})
