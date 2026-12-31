import { describe,it,expect,afterEach,vi } from 'vitest'
import { createPromptHistory } from './promptHistory.js'
import { createPiChatController } from './chatController.js'
import { createComposerStorage,PI_PROMPT_HISTORY_KEY,PREFS_KEY } from '../composer/composerStorage.js'
import { fakeStorage,makeFakeEventSource,makeFakeFetch,json,BINDING,snapshot } from './testFakes.js'
const logger={warn(){}}
const user=(id,text,at)=>({id,role:'user',text,...(at===undefined?{}:{timestamp:new Date(at).toISOString()})})
const store=(storage=fakeStorage(),at=10000)=>createPromptHistory({storage,now:()=>at,logger})
const texts=(history,sid='s')=>history.list(sid).map(row=>row.text)
const controllers=[]
afterEach(()=>{for(const c of controllers.splice(0))c.destroy();vi.useRealTimers()})
function controller({messages=[],storage=fakeStorage(),handler}={}){
 const ES=makeFakeEventSource();let state,n=0
 const c=createPiChatController({sessionName:'alpha',windowIndex:0,initial:{available:true,binding:BINDING,snapshot:snapshot({messages})},deps:{localStorage:storage,sessionStorage:fakeStorage(),EventSource:ES,fetch:makeFakeFetch(handler??(()=>json({available:false}))),uuid:()=>`r-${++n}`,now:()=>10000,logger}})
 c.subscribe(value=>{state=value});controllers.push(c);c.start();ES.instances[0].emit('snapshot',snapshot({revision:2,messages}));return {c,ES,get state(){return state}}
}
describe('bounded private Pi prompt history',()=>{
 it('preserves multiline text, isolates sessions, survives reload and bounds count and bytes',()=>{
  const storage=fakeStorage(),h=store(storage);h.record('other','x','other session',1);h.record('s','multiline','one\n  two',2)
  expect(texts(store(storage))).toEqual(['one\n  two'])
  for(let i=0;i<110;i++)h.record('s',`request:${i}`,`${i} ${'x'.repeat(3000)}`,i+3)
  expect(h.list('s').length).toBeLessThanOrEqual(100);expect(new TextEncoder().encode(storage.getItem(PI_PROMPT_HISTORY_KEY)).length).toBeLessThanOrEqual(256*1024);expect(texts(h)).not.toContain('other session')
 })
 it('bounds serialized escaped text even when a single valid prompt exceeds document budget',()=>{
  const storage=fakeStorage(),h=store(storage);h.record('s','a','\u0000'.repeat(65536),1)
  expect(new TextEncoder().encode(storage.getItem(PI_PROMPT_HISTORY_KEY)).length).toBeLessThanOrEqual(256*1024)
 })
 it('reconciles two accepted echoes without collapsing a later repeated prompt',()=>{
  const h=store();h.record('s','request:a','A',1000);h.record('s','request:b','B',1001);h.seed('s',[user('a','A',1002),user('b','B',1003)])
  expect(texts(h)).toEqual(['B','A']);h.seed('s',[user('a','A',1002),user('b','B',1003),user('a2','A',1004)]);expect(texts(h)).toEqual(['A','B','A'])
 })
 it('does not attach an old same-text message to a newer accepted request',()=>{
  const h=store();h.record('s','request:a','A',1000);h.record('s','request:b','B',1001);h.seed('s',[user('old','A',100),user('new','A',1002),user('b','B',1003)])
  expect(h.list('s')).toHaveLength(3);expect(h.list('s').map(row=>row.at)).toEqual([1001,1000,100])
 })
 it('clear survives reload, unchanged snapshots and late accepted receipts',()=>{
  const storage=fakeStorage(),h=store(storage,1000);h.seed('s',[user('a','old',100)]);h.clear('s');const next=store(storage,2000)
  next.seed('s',[user('a','old',100),user('undated','old undated')]);next.record('s','late','old receipt',900);expect(texts(next)).toEqual([])
  next.record('s','new','fresh',1001);expect(texts(next)).toEqual(['fresh'])
 })
 it('terminal privacy off/on purges unmounted Chat history and old snapshots',()=>{
  const storage=fakeStorage(),h=store(storage,1000);h.record('s','a','private',100)
  const composer=createComposerStorage(storage,{now:()=>2000,logger});composer.setPrefs({history:false});composer.setPrefs({history:true});composer.dispose()
  const next=store(storage,3000);next.seed('s',[user('old','private',100)]);expect(texts(next)).toEqual([])
 })
 it.each(['off','clear'])('quota %s removes the old blob and persists suppression',action=>{
  const storage=fakeStorage(),h=store(storage,1000);h.record('s','a','private '.repeat(1000),100)
  const set=storage.setItem;storage.setItem=(key,value)=>{if(storage.getItem(PI_PROMPT_HISTORY_KEY)?.length>1000)throw Error('quota');set(key,value)}
  if(action==='off')h.setEnabled(false);else h.clear('s')
  const next=store(storage,2000);next.seed('s',[user('old','private',100)]);expect(texts(next)).toEqual([]);if(action==='off')expect(next.enabled()).toBe(false)
 })
 it('off remains off in memory if all writes fail and reports page-only storage',()=>{
  const storage=fakeStorage(),h=store(storage);storage.setItem(PREFS_KEY,JSON.stringify({history:true}));storage.setItem=()=>{throw Error('denied')}
  h.setEnabled(false);expect(h.enabled()).toBe(false);expect(h.isPersistent()).toBe(false)
 })
 it('allowlists stored fields and never imports attached file bodies',()=>{
  const storage=fakeStorage();storage.setItem(PI_PROMPT_HISTORY_KEY,JSON.stringify({version:1,entries:[{sid:'s',key:'a',text:'safe',at:1,images:['secret']}],seen:[],clears:[],seedAfter:0}))
  const h=store(storage);h.record('s','b','new',2);expect(storage.getItem(PI_PROMPT_HISTORY_KEY)).not.toContain('secret')
  h.seed('s',[user('file','caption\n\n[User-provided attached file: notes.txt; text/plain]\nPRIVATE BODY',3),user('literal','literal [Image]',4),{...user('image','',5),images:[{index:0,mime_type:'image/png'}]}])
  expect(texts(h)).toContain('caption');expect(texts(h)).toContain('literal [Image]');expect(storage.getItem(PI_PROMPT_HISTORY_KEY)).not.toContain('PRIVATE BODY')
 })
})
describe('prompt recall controller',()=>{
 it('records one composed review after rejection, retry and transcript reconciliation',async()=>{
  const sent=[]
  const t=controller({handler:req=>{
   sent.push(req.body.text)
   return json({request_id:req.body.request_id,state:sent.length===1?'rejected':'accepted'})
  }})
  t.c.setDraft('General')
  t.c.addAttachment({id:'note',kind:'note',review:{source:'report',note:'Fix table'}})
  await t.c.send()
  expect(t.state.draft).toBe('General')
  expect(t.state.attachments).toHaveLength(1)
  expect(t.state.promptHistory).toEqual([])
  await t.c.send()
  const composed='General\n\nArtifact: report\nFix table'
  expect(sent).toEqual([composed,composed])
  t.ES.instances[0].emit('snapshot',snapshot({revision:3,messages:[user('persisted',composed,10001)]}))
  expect(t.state.promptHistory.map(row=>row.text)).toEqual([composed])
 })
 it('restores exact drafts and restores before clearing',()=>{
  const t=controller({messages:[user('a','older',1),user('b','newer\nline',2)]});t.c.setDraft('unfinished\n draft')
  expect(t.c.recallPrompt('older')).toBe(true);expect(t.state.draft).toBe('newer\nline');t.c.recallPrompt('older');expect(t.state.draft).toBe('older')
  t.c.recallPrompt('newer');t.c.recallPrompt('newer');expect(t.state.draft).toBe('unfinished\n draft');expect(t.state.promptHistoryIndex).toBe(-1)
  t.c.selectPromptHistory(1);t.c.clearPromptHistory();expect(t.state.draft).toBe('unfinished\n draft');expect(t.state.promptHistory).toEqual([]);expect(t.c.recallPrompt('older')).toBe(false)
 })
 it('keeps the original persisted draft through preview remount, editing resets navigation, and disabling restores',()=>{
  const storage=fakeStorage(),messages=[user('a','old',1)],t=controller({messages,storage})
  t.c.setDraft('original');t.c.recallPrompt('older');expect(t.state.draft).toBe('old');t.c.destroy()
  const next=controller({messages,storage});expect(next.state.draft).toBe('original')
  next.c.recallPrompt('older');next.c.setDraft('edited');expect(next.state.promptHistoryIndex).toBe(-1);expect(next.c.restorePromptDraft()).toBe(false)
  next.c.recallPrompt('older');next.c.setPromptHistoryEnabled(false);expect(next.state.draft).toBe('edited');expect(next.state.promptHistory).toEqual([])
 })
 it('honors another mounted tab clearing history and isolates a new Pi session',()=>{
  const storage=fakeStorage(),messages=[user('a','old',1)],t=controller({messages,storage});t.c.setDraft('original');t.c.recallPrompt('older')
  store(storage,20000).clear(BINDING.session_id);t.c.refreshPromptHistory();expect(t.state.draft).toBe('original');expect(t.state.promptHistory).toEqual([])
  t.ES.instances[0].emit('snapshot',snapshot({revision:3,session_id:'other',messages:[user('b','other session',2)]}))
  expect(t.state.promptHistoryIndex).toBe(-1);expect(t.state.promptHistory.map(row=>row.text)).not.toContain('old')
 })
 it('leaves history browsing after sending a recalled prompt',async()=>{
  const t=controller({messages:[user('a','old',1)],handler:req=>json({request_id:req.body?.request_id,state:'accepted'})})
  t.c.setDraft('original');t.c.recallPrompt('older');await t.c.send()
  expect(t.state.draft).toBe('');expect(t.state.promptHistoryIndex).toBe(-1);expect(t.c.restorePromptDraft()).toBe(false)
 })
 it('records only accepted sends including a late reconciled receipt exactly once',async()=>{
  let outcome='rejected';const t=controller({handler:req=>json({request_id:req.body?.request_id??req.query.request_id,state:outcome,error:'no'})})
  t.c.setDraft('rejected');await t.c.send();expect(t.state.promptHistory).toEqual([])
  outcome='unknown';t.c.setDraft('accepted later');await t.c.send();expect(t.state.promptHistory).toEqual([])
  outcome='accepted';await t.c.checkPending();expect(t.state.promptHistory.map(row=>row.text)).toEqual(['accepted later']);await t.c.checkPending();expect(t.state.promptHistory).toHaveLength(1)
 })
 it('avoids large-document reads on assistant deltas and normal typing',()=>{
  const storage=fakeStorage();let reads=0;const get=storage.getItem;storage.getItem=key=>{if(key===PI_PROMPT_HISTORY_KEY)reads++;return get(key)}
  const messages=[user('a','hello',1)],t=controller({messages,storage}),before=reads
  for(let i=0;i<30;i++){t.ES.instances[0].emit('snapshot',snapshot({revision:3+i,messages:[...messages,{id:'as',role:'assistant',text:'x'.repeat(i)}]}));t.c.setDraft('draft'+i)}expect(reads).toBe(before)
 })
})
