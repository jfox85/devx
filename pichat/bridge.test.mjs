import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync, writeFileSync, statSync, mkdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { ChatSession } from './bridge.mjs';
import { pathToFileURL } from 'node:url';
import { request as httpRequest } from 'node:http';

function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), 'devx-chat-test-'));
  t.after(() => rmSync(dir, {recursive:true,force:true}));
  let idle=true, editor='', entries=[], aborts=0, calls=[];
  const ctx={isIdle:()=>idle,hasPendingMessages:()=>false,hasUI:true,ui:{getEditorText:()=>editor},model:{provider:'faux',id:'one'},sessionManager:{getSessionId:()=> 'pi-one',getBranch:()=>entries}};
  const pi={sendUserMessage:text=>calls.push(text)};
  ctx.abort=()=>{aborts++};
  const chat=new ChatSession(pi,ctx,{instance:'launch-one',receiptPath:join(dir,'requests.json')});
  t.after(()=>chat.dispose());
  return {chat,ctx,calls,dir,setEntries:x=>entries=x,setIdle:x=>idle=x,setEditor:x=>editor=x,get aborts(){return aborts}};
}
const send=(id='00000000-0000-4000-8000-000000000001',text='hello')=>({instance:'launch-one',session_id:'pi-one',request_id:id,action:'send',text});
test('idle native commands surface persisted custom output even without Pi message events',t=>{
 const f=fixture(t),revision=f.chat.snapshot().revision;
 f.setEntries([{type:'custom_message',id:'command-result',display:true,content:'CONFIRM_RESULT:true'}]);
 const snapshot=f.chat.snapshot();
 assert.ok(snapshot.messages.some(message=>message.text==='CONFIRM_RESULT:true'));
 assert.ok(snapshot.revision>revision);
 assert.equal(f.chat.snapshot().revision,snapshot.revision);
});
test('a failed reply reports its error apart from partial text, and notices are marked',t=>{
 const f=fixture(t);
 f.setEntries([
  {type:'message',id:'a',message:{role:'assistant',content:[{type:'text',text:'Starting'}],stopReason:'error',errorMessage:'usage limit. Try again in ~5 min.'}},
  {type:'custom',id:'n',customType:'devx-command-result',data:{text:'reconnected',request_id:'r'}},
  {type:'custom_message',id:'c',display:true,content:'notice'},
 ]);
 const [failed,result,custom]=f.chat.snapshot().messages;
 assert.equal(failed.text,'Starting');assert.equal(failed.error_message,'usage limit. Try again in ~5 min.');assert.equal(failed.notice,undefined);
 assert.equal(result.notice,true);assert.equal(custom.notice,true);
});
test('an automatic message is refused once the conversation has moved on',t=>{
 const f=fixture(t);
 f.setEntries([{type:'message',id:'a',message:{role:'assistant',content:[],stopReason:'error',errorMessage:'usage limit'}},{type:'custom_message',id:'n',display:true,content:'notice'}]);
 assert.equal(f.chat.command({...send(),after_message:'old'}).state,'rejected');assert.equal(f.calls.length,0);
 f.chat.command({...send('00000000-0000-4000-8000-000000000002'),after_message:'a'});assert.equal(f.calls.length,1);
});
test('a used-up quota holds queued follow-ups instead of spending them',t=>{
 const f=fixture(t);
 f.setIdle(false);f.chat.event('agent_start',{},f.ctx);
 f.chat.command({...send(),delivery:'followUp'});
 f.setEntries([{type:'message',id:'a',message:{role:'assistant',content:[],stopReason:'error',errorMessage:'You have hit your ChatGPT usage limit. Try again in ~5 min.'}}]);
 f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);f.chat.drainQueue();
 const snap=f.chat.snapshot();
 assert.equal(f.calls.length,0);assert.equal(snap.queue_paused_by,'quota');assert.equal(snap.queued_followups.length,1);
 const resume=n=>f.chat.command({instance:'launch-one',session_id:'pi-one',request_id:'00000000-0000-4000-8000-00000000000'+n,action:'queue_resume',text:'',after_message:'a'}).state;
 f.setEditor('a draft');assert.equal(resume(3),'rejected');assert.equal(f.chat.snapshot().queue_paused_by,'quota');
 f.setEditor('');
 const persist=f.chat.persistQueue;f.chat.persistQueue=()=>{throw Error('disk full')};assert.equal(resume(5),'rejected');f.chat.persistQueue=persist;
 assert.equal(f.chat.snapshot().queue_paused_by,'quota');
 assert.equal(resume(4),'accepted');assert.equal(f.calls.length,1);
});
test('a held queue the owner worked past, or emptied, is not resumed for them',t=>{
 const quota={type:'message',id:'a',message:{role:'assistant',content:[],stopReason:'error',errorMessage:'usage limit. Try again in ~5 min.'}};
 const hold=f=>{f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command({...send(),delivery:'followUp'});f.setEntries([quota]);f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);assert.equal(f.chat.snapshot().queue_paused_by,'quota');};
 const past=fixture(t);hold(past);
 past.chat.event('agent_start',{},past.ctx);past.chat.event('agent_settled',{},past.ctx);
 assert.equal(past.chat.snapshot().queue_paused,true);assert.equal(past.chat.snapshot().queue_paused_by,undefined);
 const emptied=fixture(t);hold(emptied);const [item]=emptied.chat.snapshot().queued_followups;
 assert.equal(emptied.chat.command({instance:'launch-one',session_id:'pi-one',request_id:'00000000-0000-4000-8000-000000000007',action:'queue_remove',queue_id:item.id,expected_version:item.version}).state,'accepted');
 assert.equal(emptied.chat.snapshot().queue_paused,false);
});
test('activity follows Pi events without publishing private thinking text and resets after settling',t=>{
 const f=fixture(t);
 f.setIdle(false);
 f.chat.event('agent_start',{},f.ctx);
 assert.equal(f.chat.snapshot().activity,'working');
 f.chat.event('message_start',{message:{role:'assistant',content:[]}},f.ctx);
 f.chat.event('message_update',{message:{role:'assistant',content:[{type:'thinking',thinking:'private reasoning'}]},assistantMessageEvent:{type:'thinking_delta'}},f.ctx);
 assert.equal(f.chat.snapshot().activity,'thinking');
 assert.ok(!JSON.stringify(f.chat.snapshot()).includes('private reasoning'));
 f.chat.event('message_update',{message:{role:'assistant',content:[{type:'text',text:'Hello'}]},assistantMessageEvent:{type:'text_delta'}},f.ctx);
 assert.equal(f.chat.snapshot().activity,'writing');
 f.chat.event('message_end',{message:{role:'assistant',content:[{type:'text',text:'Hello'}]}},f.ctx);
 assert.equal(f.chat.snapshot().activity,'working');
 f.chat.event('tool_execution_start',{toolCallId:'one',toolName:'bash',args:{}},f.ctx);
 assert.equal(f.chat.snapshot().activity,'working');
 f.chat.event('ui_prompt_start',{kind:'confirm'},f.ctx);
 assert.equal(f.chat.snapshot().activity,undefined);
 f.chat.event('ui_prompt_end',{},f.ctx);
 f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);
 assert.equal(f.chat.snapshot().activity,undefined);
 f.setIdle(false);f.chat.event('agent_start',{},f.ctx);
 assert.equal(f.chat.snapshot().activity,'working');
});
test('history is selected branch; live updates replace message text and settled history is not duplicated',t=>{
 const f=fixture(t);
 f.setEntries([{type:'message',id:'u',message:{role:'user',content:'earlier'}}]);
 f.chat.event('session_tree',{},f.ctx);
 assert.equal(f.chat.snapshot().messages[0].text,'earlier');
 f.chat.event('agent_start',{},f.ctx);
 f.chat.event('message_start',{message:{role:'assistant',content:[{type:'text',text:'hi'}]}},f.ctx);
 f.chat.event('message_update',{message:{role:'assistant',content:[{type:'text',text:'hi there'}]}},f.ctx);
 assert.equal(f.chat.snapshot().messages.at(-1).text,'hi there');
 f.setEntries([{type:'message',id:'u',message:{role:'user',content:'earlier'}},{type:'message',id:'a',message:{role:'assistant',content:[{type:'text',text:'hi there'}]}}]);
 f.chat.event('agent_settled',{},f.ctx);
 assert.deepEqual(f.chat.snapshot().messages.map(m=>m.text),['earlier','hi there']);
 f.setEntries([{type:'message',id:'fork',message:{role:'user',content:'different branch'}}]);
 f.chat.event('session_tree',{},f.ctx);
 assert.deepEqual(f.chat.snapshot().messages.map(m=>m.text),['different branch']);
});
test('send is idempotent and persisted before dispatch, request ids cannot be reused for different text',t=>{
 const f=fixture(t);
 f.chat.command(send()); f.chat.command(send());
 assert.equal(f.calls.length,1);
 assert.ok(readFileSync(join(f.dir,'requests.json'),'utf8').includes(send().request_id));
 assert.ok(!readFileSync(join(f.dir,'requests.json'),'utf8').includes('hello'));
 assert.equal(f.chat.command(send(undefined,'different')).state,'rejected');
});
test('busy, unsent editor, UI prompt and stale binding all fail closed',t=>{
 const f=fixture(t);
 f.setIdle(false); assert.equal(f.chat.command(send()).state,'rejected');
 f.setIdle(true); f.setEditor('draft'); assert.equal(f.chat.command(send('00000000-0000-4000-8000-000000000002')).state,'rejected');
 f.setEditor(''); f.chat.event('ui_prompt_start',{kind:'confirm',title:'Approve?'},f.ctx);
 assert.equal(f.chat.snapshot().state,'waiting');
 assert.equal(f.chat.command(send('00000000-0000-4000-8000-000000000003')).state,'rejected');
 assert.equal(f.chat.command({...send(),instance:'old'}).state,'rejected');
 assert.equal(f.calls.length,0);
});
test('Stop pins a run so delayed stop cannot abort a later run',t=>{
 const f=fixture(t); f.chat.event('agent_start',{},f.ctx);f.setIdle(false);
 const run=f.chat.snapshot().run_id;
 assert.ok(run);
 f.chat.event('agent_settled',{},f.ctx);f.chat.event('agent_start',{},f.ctx);
 assert.equal(f.chat.command({...send(),action:'stop',run_id:run}).state,'rejected');
 assert.equal(f.aborts,0);
 assert.equal(f.chat.command({...send('00000000-0000-4000-8000-000000000002'),action:'stop',run_id:f.chat.snapshot().run_id}).state,'accepted');
 assert.equal(f.aborts,1);
});
test('tool output is structured and bounded; snapshots are complete and revisioned',t=>{
 const f=fixture(t);const old=f.chat.snapshot().revision;
 f.chat.event('tool_execution_start',{toolCallId:'call',toolName:'bash',args:{command:'echo hi'}},f.ctx);
 f.chat.event('tool_execution_update',{toolCallId:'call',toolName:'bash',partialResult:{content:[{type:'text',text:'x'.repeat(20000)}]}},f.ctx);
 const s=f.chat.snapshot();assert.ok(s.revision>old);assert.equal(s.messages.at(-1).role,'tool');assert.ok(s.messages.at(-1).text.length<20000);assert.ok(s.truncated);
});
test('reserved Send excludes another browser; receipt confirms only after user message enters history',t=>{
 const f=fixture(t); const receipt=f.chat.command(send());
 assert.equal(receipt.state,'unknown');
 assert.equal(f.chat.command(send('00000000-0000-4000-8000-000000000002')).state,'rejected');
 f.chat.origin.run(send().request_id,()=>f.chat.event('message_start',{message:{role:'user',content:'hello'}},f.ctx));
 assert.equal(f.chat.receipt(send().request_id).state,'accepted');
});

test('saved tool result updates its live tool card instead of duplicating ids',t=>{
 const f=fixture(t);
 f.chat.event('tool_execution_start',{toolCallId:'call',toolName:'bash',args:{}},f.ctx);
 f.chat.event('message_start',{message:{role:'toolResult',toolCallId:'call',toolName:'bash',content:[{type:'text',text:'done'}]}},f.ctx);
 const messages=f.chat.snapshot().messages;
 assert.equal(messages.length,1);assert.equal(messages[0].text,'done');
});

test('input transformations still reconcile, while handled input releases reservation without retrying',t=>{
 const f=fixture(t);
 f.chat.command(send());
 f.chat.event('input',{source:'extension',text:'modified hello'},f.ctx);
 f.chat.origin.run(send().request_id,()=>f.chat.event('message_start',{message:{role:'user',content:'modified hello'}},f.ctx));
 assert.equal(f.chat.receipt(send().request_id).state,'accepted');
});
test('visible persisted custom messages survive settlement and hidden entries stay hidden',t=>{
 const f=fixture(t);
 f.setEntries([{type:'custom_message',id:'visible',display:true,content:'extension result'},{type:'custom_message',id:'hidden',display:false,content:'private state'}]);
 f.chat.event('agent_settled',{},f.ctx);
 assert.deepEqual(f.chat.snapshot().messages.map(m=>m.text),['extension result']);
});
test('handled input times out as uncertain without leaving Pi permanently busy',t=>{
 const f=fixture(t);f.chat.command(send());
 f.chat.pending.sent_at=Date.now()-5000;
 assert.equal(f.chat.snapshot().state,'idle');
 assert.equal(f.chat.receipt(send().request_id).state,'unknown');
 assert.match(f.chat.receipt(send().request_id).error,/Terminal/);
 assert.equal(f.calls.length,1);
});

test('async input retains request identity across transformations',async t=>{
 const f=fixture(t);
 f.chat.pi.sendUserMessage=()=>{setTimeout(()=>f.chat.event('message_start',{message:{role:'user',content:'transformed by extension'}},f.ctx),5)};
 f.chat.command(send());
 await new Promise(resolve=>setTimeout(resolve,20));
 assert.equal(f.chat.receipt(send().request_id).state,'accepted');
});
test('a terminal user repeating the same prompt cannot confirm an uncertain web request',t=>{
 const f=fixture(t);f.chat.command(send());
 f.chat.event('message_start',{message:{role:'user',content:'hello'}},f.ctx);
 assert.equal(f.chat.receipt(send().request_id).state,'unknown');
});
test('hidden live custom messages cannot leak into web snapshots',t=>{
 const f=fixture(t);
 f.chat.event('message_start',{message:{role:'custom',display:false,content:'hidden extension state'}},f.ctx);
 f.chat.event('message_update',{message:{role:'custom',display:false,content:'still hidden'}},f.ctx);
 assert.equal(f.chat.snapshot().messages.length,0);
});

test('snapshots bound encoded size even when text needs JSON escaping',t=>{
 const f=fixture(t);
 f.setEntries(Array.from({length:240},(_,i)=>({type:'message',id:String(i),message:{role:'assistant',content:[{type:'text',text:'\\u0001'.repeat(16000)}]}})));
 f.chat.event('session_tree',{},f.ctx);
 const snapshot=f.chat.snapshot();
 assert.ok(snapshot.truncated);
 assert.ok(Buffer.byteLength(JSON.stringify(snapshot))<=3*1024*1024);
 assert.ok(snapshot.messages.length<=200);
});
test('a stale process/session cannot reuse an earlier command id',t=>{
 const f=fixture(t);f.chat.command(send());
 assert.equal(f.chat.command({...send(),session_id:'new-session'}).state,'rejected');
 assert.equal(f.calls.length,1);
});

test('long assistant answers continue streaming beyond 8KiB without clipping the visible answer',t=>{
 const f=fixture(t), at=Date.UTC(2026,10,26,12,0,0);
 f.chat.event('message_start',{message:{role:'assistant',timestamp:at,content:[]}},f.ctx);
 const first='a'.repeat(12000), second=first+'\ncontinuing after the old limit';
 f.chat.event('message_update',{message:{role:'assistant',timestamp:at,content:[{type:'text',text:first}]},assistantMessageEvent:{type:'text_delta'}},f.ctx);
 assert.equal(f.chat.snapshot().messages.at(-1).text,first);
 f.chat.event('message_update',{message:{role:'assistant',timestamp:at,content:[{type:'thinking',thinking:'PRIVATE REASONING'},{type:'text',text:second}]},assistantMessageEvent:{type:'text_delta'}},f.ctx);
 const current=f.chat.snapshot().messages.at(-1);
 assert.equal(current.text,second);assert.equal(current.streaming,true);assert.equal(current.truncated,undefined);
 assert.ok(!JSON.stringify(f.chat.snapshot()).includes('PRIVATE REASONING'));
});
test('actual message timestamp stays stable over live updates, settlement, and reconstructed history',t=>{
 const f=fixture(t), at=Date.UTC(2026,10,26,12,0,0), expected=new Date(at).toISOString();
 f.chat.event('message_start',{message:{role:'assistant',timestamp:at,content:[]}},f.ctx);
 assert.equal(f.chat.snapshot().messages.at(-1).timestamp,expected);
 f.chat.event('message_update',{message:{role:'assistant',timestamp:at+60000,content:[{type:'text',text:'partial'}]}},f.ctx);
 assert.equal(f.chat.snapshot().messages.at(-1).timestamp,expected);
 f.chat.event('message_end',{message:{role:'assistant',content:[{type:'text',text:'final'}]}},f.ctx);
 assert.equal(f.chat.snapshot().messages.at(-1).timestamp,expected);
 f.setEntries([{type:'message',id:'settled',timestamp:'2026-11-26T12:00:45.000Z',message:{role:'assistant',timestamp:at,content:[{type:'text',text:'final'}]}}]);
 f.chat.event('agent_settled',{},f.ctx);
 assert.equal(f.chat.snapshot().messages[0].timestamp,expected);
 // Recreate the projection as a process reconnect would, from Pi-owned history.
 const resumed=new ChatSession(f.chat.pi,f.ctx,{instance:'resumed',receiptPath:join(f.dir,'resumed.json')});
 assert.equal(resumed.snapshot().messages[0].timestamp,expected);
});
test('impossible persisted clock times are omitted rather than normalized into another day',t=>{
 const f=fixture(t);
 f.setEntries(['2026-11-26T24:00:00Z','2026-11-26T12:60:00Z','2026-11-26T12:00:60Z'].map((timestamp,id)=>({type:'message',id:String(id),timestamp,message:{role:'assistant',content:'history'}})));
 f.chat.syncHistory();
 for(const m of f.chat.snapshot().messages) assert.equal(m.timestamp,undefined);
});
test('persisted timestamps fall back to valid entry timestamps, never invented current time',t=>{
 const f=fixture(t);
 f.setEntries([
  {type:'message',id:'fallback',timestamp:'2026-11-26T12:34:56.123Z',message:{role:'user',content:'old user'}},
  {type:'message',id:'no-time',message:{role:'assistant',content:'no timestamp'}},
  {type:'message',id:'invalid',timestamp:'not a time',message:{role:'assistant',timestamp:Infinity,content:'invalid'}},
  {type:'message',id:'invalid-number',message:{role:'assistant',timestamp:NaN,content:'invalid number'}},
  {type:'message',id:'wrong-type',message:{role:'assistant',timestamp:'2026-11-26T00:00:00.000Z',content:'message timestamps are numbers'}},
  {type:'custom_message',id:'custom',timestamp:'2026-11-26T12:35:00.000Z',display:true,content:'visible custom'},
  {type:'compaction',id:'compact',timestamp:'2026-11-26T12:36:00.000Z',summary:'summary'}
 ]);
 f.chat.event('session_tree',{},f.ctx);
 const messages=f.chat.snapshot().messages;
 assert.equal(messages[0].timestamp,'2026-11-26T12:34:56.123Z');
 for(const m of messages.slice(1,5)) assert.equal(m.timestamp,undefined);
 assert.equal(messages[5].timestamp,'2026-11-26T12:35:00.000Z');
 assert.equal(messages[6].timestamp,'2026-11-26T12:36:00.000Z');
 for(const invalid of [null,undefined,NaN,Infinity,-Infinity,1e30,'bad',{},true]) {
  f.chat.event('message_start',{message:{role:'assistant',timestamp:invalid,content:'live no time'}},f.ctx);
  assert.equal(f.chat.snapshot().messages.at(-1).timestamp,undefined);
 }
});
test('assistant/user limits are64KiB, tool limits8KiB, with individual UTF8-safe truncation flags',t=>{
 const f=fixture(t), long='🙂'.repeat(20000);
 f.setEntries([
  {type:'message',id:'user',message:{role:'user',content:long}},
  {type:'message',id:'assistant',message:{role:'assistant',content:[{type:'text',text:long},{type:'thinking',thinking:'secret internal plan'}]}},
  {type:'message',id:'tool',message:{role:'toolResult',toolCallId:'large',toolName:'bash',content:[{type:'text',text:long}]}}
 ]);
 f.chat.event('session_tree',{},f.ctx);
 const snapshot=f.chat.snapshot();assert.equal(snapshot.truncated,true);
 for(const m of snapshot.messages){
  assert.equal(m.truncated,true);assert.ok(!m.text.includes('\ufffd'));
  const limit=m.role==='tool'?8192:65536;
  assert.ok(Buffer.byteLength(m.text)<=limit);assert.ok(Buffer.byteLength(m.text)>=limit-3);
 }
 assert.ok(!JSON.stringify(snapshot).includes('secret internal plan'));
});

test('many64KiB answers retain a maximal newest suffix within the encoded snapshot budget',t=>{
 const f=fixture(t), text='\u0001'.repeat(64*1024), budget=3*1024*1024;
 f.setEntries(Array.from({length:200},(_,i)=>({type:'message',id:String(i),message:{role:'assistant',content:[{type:'text',text}]}})));
 f.chat.event('session_tree',{},f.ctx);
 const started=performance.now(), snapshot=f.chat.snapshot(), elapsed=performance.now()-started;
 assert.ok(Buffer.byteLength(JSON.stringify(snapshot))<=budget);
 assert.equal(snapshot.truncated,true);
 assert.ok(snapshot.messages.length>0&&snapshot.messages.length<200);
 assert.equal(snapshot.messages.at(-1).id,'199');
 assert.deepEqual(snapshot.messages.map(m=>Number(m.id)),Array.from({length:snapshot.messages.length},(_,i)=>200-snapshot.messages.length+i));
 for(const message of snapshot.messages){assert.equal(message.text,text);assert.equal(message.truncated,undefined)}
 const previous={id:String(199-snapshot.messages.length),role:'assistant',text};
 assert.ok(Buffer.byteLength(JSON.stringify({...snapshot,messages:[previous,...snapshot.messages]}))>budget,'do not drop an older answer that still fits');
 // This is an intentionally escape-heavy real transcript. The limit keeps a
 // single browser refresh from serializing gigabytes while shedding history.
 assert.ok(elapsed<2000,`snapshot took ${elapsed.toFixed(0)}ms for13MiB of text`);
});

function richFixture(t) {
 const f=fixture(t), registered=new Map();
 f.ctx.model={provider:'faux',id:'one',name:'Faux One',input:['text','image'],reasoning:true};
 f.ctx.modelRegistry={getAvailable:()=>[f.ctx.model,{provider:'faux',id:'two',name:'Faux Two',input:['text']}],find:(provider,id)=>f.ctx.modelRegistry.getAvailable().find(m=>m.provider===provider&&m.id===id)};
 f.chat.pi.getCommands=()=>[{name:'review',description:'Review work',source:'extension'},{name:'brief',source:'prompt'},{name:'skill:test',source:'skill'}];
 f.chat.pi.getThinkingLevel=()=>f.ctx.thinkingLevel??'medium';
 f.chat.pi.setThinkingLevel=level=>{f.ctx.thinkingLevel=level};
 f.chat.pi.setModel=async model=>{f.ctx.model=model;return true};
 f.chat.pi.setSessionName=name=>{f.name=name};
 f.chat.pi.sendUserMessage=(content,options)=>{f.calls.push({content,options});if(typeof content==='string'&&content.startsWith('/devx-chat-dispatch '))return void f.chat.dispatch(content.split(' ')[1],f.ctx)};
 f.ctx.newSession=async()=>({cancelled:false});f.ctx.compact=()=>{f.compacted=true};
 return f;
}
const action=(kind,fields={},id='11111111-1111-4111-8111-111111111111')=>({...send(id),action:kind,...fields});
const turn=()=>new Promise(resolve=>setTimeout(resolve,10));
test('capabilities discover real commands and reject unknown builtin model prompts',async t=>{
 const f=richFixture(t), c=f.chat.capabilities();
 assert.ok(c.commands.some(x=>x.name==='review'&&x.native));
 assert.ok(c.commands.some(x=>x.name==='settings'&&!x.native));
 assert.equal(f.chat.command(action('command',{text:'/not-a-real-command'})).state,'rejected');
 assert.equal(f.calls.length,0);
 assert.deepEqual({...f.chat.command(action('command',{text:'/review src'}))},{request_id:action().request_id,state:'accepted'},'the POST reply itself is accepted');await turn();
 assert.equal(f.chat.receipt(action().request_id).state,'accepted');
 assert.ok(f.calls.some(x=>x.content==='/review src'&&x.options.expandPromptTemplates));
 assert.ok(!f.calls.some(x=>x.content==='/not-a-real-command'));
});
test('native model receipt waits for actual asynchronous success or failure',async t=>{
 const f=richFixture(t);let finish;
 f.chat.pi.setModel=()=>new Promise(resolve=>finish=resolve);
 const receipt=f.chat.command(action('set_model',{provider:'faux',model_id:'two'}));
 assert.equal(receipt.state,'unknown');
 await turn();assert.equal(f.chat.receipt(action().request_id).state,'unknown');
 finish(false);await turn();
 assert.equal(f.chat.receipt(action().request_id).state,'rejected');
 assert.match(f.chat.receipt(action().request_id).error,/authentication/);
});
const accepted={request_id:action().request_id,state:'accepted'};
const resultEntries=f=>{const entries=[];f.chat.pi.appendEntry=(type,data)=>{assert.equal(type,'devx-command-result');entries.push(data)};return entries};
test('/compact is accepted in the POST reply, stays busy while it runs, and shows a later failure in Chat',async t=>{
 const f=richFixture(t),entries=resultEntries(f);let options;
 f.ctx.compact=value=>{options=value;};
 const cmd=action('command',{text:'/compact keep important context'});
 assert.deepEqual({...f.chat.command(cmd)},accepted);await turn();
 assert.equal(options.customInstructions,'keep important context');
 assert.equal(f.chat.snapshot().state,'running','Pi still looks idle just before compaction starts');
 assert.equal(f.chat.snapshot().capabilities.queue,false,'Chat must not offer a follow-up that would be refused');
 f.setIdle(false);
 const during=f.chat.command(action('send',{text:'next',delivery:'followUp'},'88888888-8888-4888-8888-888888888888'));
 assert.equal(during.state,'rejected');assert.match(during.error,/still running the last command/);
 f.setIdle(true);
 options.onError(new Error('Nothing to compact'));await turn();
 assert.deepEqual(entries,[{text:'Error: Nothing to compact',request_id:cmd.request_id}]);
 assert.deepEqual({...f.chat.receipt(cmd.request_id)},accepted,'a settled receipt is not rewritten');
 assert.equal(f.chat.controlPending,null);assert.equal(f.chat.snapshot().state,'idle');assert.equal(f.chat.snapshot().capabilities.queue,true);
});
test('/name, /thinking and /model with an argument are accepted in the POST reply',async t=>{
 for(const [text,check] of [['/name New title',f=>f.name==='New title'],['/thinking high',f=>f.ctx.thinkingLevel==='high'],['/model faux/two',f=>f.ctx.model.id==='two']]){
  const f=richFixture(t),entries=resultEntries(f);
  assert.deepEqual({...f.chat.command(action('command',{text}))},accepted,text);
  await turn();assert.ok(check(f),text);assert.deepEqual(entries,[]);
 }
});
test('/name, /thinking and /model without an argument are accepted before their question is answered',async t=>{
 for(const [text,kind] of [['/name','input'],['/thinking','select'],['/model','select']]){
  const f=richFixture(t);let answer;f.ctx.ui[kind]=()=>new Promise(resolve=>answer=resolve);
  assert.deepEqual({...f.chat.command(action('command',{text}))},accepted,text);
  answer(undefined);await turn();assert.equal(f.chat.controlPending,null);
 }
});
test('a command that fails before it is accepted is rejected, and one that fails later says so in Chat',async t=>{
 const early=richFixture(t),none=resultEntries(early);
 for(const [index,text] of ['/name '+'x'.repeat(257),'/thinking enormous','/model missing'].entries()){
  const id=`77777777-7777-4777-8777-00000000000${index}`;
  const reply={...early.chat.command(action('command',{text},id))};assert.equal(reply.state,'rejected',text);assert.ok(reply.error);
  await turn();assert.deepEqual({...early.chat.receipt(id)},reply);
 }
 assert.deepEqual(none,[]);
 const late=richFixture(t),entries=resultEntries(late);late.chat.pi.setModel=async()=>false;
 assert.deepEqual({...late.chat.command(action('command',{text:'/model faux/two'}))},accepted);await turn();
 assert.equal(entries.length,1);assert.match(entries[0].text,/^Error: .*authentication/);
});
test('managed observers never install question wrappers or accept any write action',t=>{
 const f=richFixture(t),ui=f.ctx.ui,input=ui.input;
 const observer=new ChatSession(f.chat.pi,f.ctx,{instance:'observer',receiptPath:join(f.dir,'observer.json'),readOnly:true});
 assert.equal(ui.input,input);
 assert.equal(observer.snapshot().read_only,true);
 assert.equal(observer.snapshot().capabilities.questions,false);
 for(const kind of ['send','stop','command','answer','set_model','set_thinking']){
  const receipt=observer.command({...action(kind),instance:'observer'});
  assert.equal(receipt.state,'rejected');assert.match(receipt.error,/read.only/i);
 }
 assert.equal(f.calls.length,0);
});
test('native model/thinking/name controls never become LLM messages',async t=>{
 const f=richFixture(t);
 f.chat.command(action('set_model',{provider:'faux',model_id:'two'}));await turn();
 assert.equal(f.ctx.model.id,'two');assert.equal(f.chat.receipt(action().request_id).state,'accepted');
 f.chat.command(action('set_thinking',{level:'high'},'22222222-2222-4222-8222-222222222222'));await turn();
 assert.equal(f.ctx.thinkingLevel,'high');
 f.chat.command(action('command',{text:'/name New title'},'33333333-3333-4333-8333-333333333333'));await turn();
 assert.equal(f.name,'New title');
 assert.ok(!f.calls.some(x=>typeof x.content==='string'&&(/^\/model|^\/thinking|^\/name/).test(x.content)));
});
test('effort levels are reported per model and a level the model lacks is refused',async t=>{
 const f=richFixture(t);
 assert.ok(!('thinking_levels' in f.chat.capabilities().models[0]),'unknown levels are left out');
 f.chat.supportedThinkingLevels=model=>model.reasoning?['low','high']:['off'];
 assert.deepEqual(f.chat.capabilities().models.map(m=>m.thinking_levels),[['low','high'],['off']]);
 const bad=action('set_thinking',{level:'max'});
 f.chat.command(bad);await turn();
 assert.equal(f.chat.receipt(bad.request_id).state,'rejected');
 assert.match(f.chat.receipt(bad.request_id).error,/low, high/);
 assert.equal(f.ctx.thinkingLevel,undefined);
});
test('an open chat picks up effort levels added to the model settings after it started',async t=>{
 const f=richFixture(t),old={provider:'faux',id:'one',reasoning:false},fresh={...old,reasoning:true};let listed=old;
 f.ctx.model=old;f.ctx.modelRegistry={getAvailable:()=>[listed],find:()=>listed,refresh:async options=>{assert.equal(options.allowNetwork,false);listed=fresh}};
 f.chat.supportedThinkingLevels=model=>model.reasoning?['low','high']:['off'];
 assert.deepEqual(f.chat.capabilities().thinking_levels,['off']);
 await f.chat.refreshModels();
 assert.deepEqual(f.chat.capabilities().thinking_levels,['low','high']);
 const set=action('set_thinking',{level:'high'});f.chat.command(set);await turn();
 assert.equal(f.chat.receipt(set.request_id).state,'accepted');
 assert.equal(f.ctx.model,fresh,'Pi must hold the new settings before the level is set');
 assert.equal(f.ctx.thinkingLevel,'high');
 f.ctx.modelRegistry.refresh=async()=>{throw new Error('bad models.json')};await f.chat.refreshModels();
});
test('inline question answers arbitrate with the terminal and stale answers cannot run twice',async t=>{
 const f=richFixture(t);let terminalResolve,aborted=false;
 f.ctx.ui.confirm=(title,message,opts)=>new Promise(resolve=>{terminalResolve=resolve;opts.signal.addEventListener('abort',()=>{aborted=true;resolve(false)})});
 f.chat.installQuestions(f.ctx);
 const pending=f.ctx.ui.confirm('Approve?','Proceed with this change?');
 await turn();const q=f.chat.snapshot().waiting;
 assert.equal(q.kind,'confirm');assert.ok(q.id);assert.equal(q.message,'Proceed with this change?');
 assert.equal(f.chat.command(action('answer',{prompt_id:q.id,value:true})).state,'accepted');
 assert.equal(await pending,true);assert.ok(aborted);
 assert.equal(f.chat.command(action('answer',{prompt_id:q.id,value:false},'44444444-4444-4444-8444-444444444444')).state,'rejected');
 const next=f.ctx.ui.confirm('Another?','Choose in Terminal');await turn();terminalResolve(false);
 assert.equal(await next,false);assert.equal(f.chat.snapshot().waiting,undefined);
});
test('inline select validates options and input supports cancellation',async t=>{
 const f=richFixture(t);
 f.ctx.ui.select=(title,options,opts)=>new Promise(resolve=>opts.signal.addEventListener('abort',()=>resolve(undefined)));
 f.ctx.ui.input=(title,placeholder,opts)=>new Promise(resolve=>opts.signal.addEventListener('abort',()=>resolve(undefined)));
 f.chat.installQuestions(f.ctx);
 const selection=f.ctx.ui.select('Choose',['one','two']);await turn();const id=f.chat.snapshot().waiting.id;
 assert.equal(f.chat.command(action('answer',{prompt_id:id,value:'invalid'})).state,'rejected');
 f.chat.command(action('answer',{prompt_id:id,value:'two'},'55555555-5555-4555-8555-555555555555'));assert.equal(await selection,'two');
 const input=f.ctx.ui.input('Your name','Name');await turn();f.chat.command(action('answer',{prompt_id:f.chat.snapshot().waiting.id,value:null},'66666666-6666-4666-8666-666666666666'));assert.equal(await input,undefined);
});
test('explicit followup/steering use Pi delivery API and idempotency includes delivery mode',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);
 const cmd=action('send',{text:'after this',delivery:'steer'});f.chat.command(cmd);f.chat.command(cmd);
 assert.equal(f.calls.filter(x=>x.content==='after this').length,1);
 assert.equal(f.calls.at(-1).options.deliverAs,'steer');
 assert.equal(f.chat.command({...cmd,delivery:'followUp'}).state,'rejected');
 assert.equal(f.chat.snapshot().queue[0].request_id,cmd.request_id);
});
test('older history pages are active-branch bounded and preserve ascending order',t=>{
 const f=richFixture(t);f.setEntries(Array.from({length:260},(_,i)=>({type:'message',id:`entry-${i}`,message:{role:'assistant',content:`answer ${i}`}})));f.chat.event('session_tree',{},f.ctx);
 const s=f.chat.snapshot();assert.equal(s.history_has_more,true);assert.equal(s.history_cursor,'entry-60');
 const p=f.chat.historyPage({limit:25});assert.equal(p.messages[0].id,'entry-35');assert.equal(p.messages.at(-1).id,'entry-59');assert.equal(p.before,'entry-35');assert.equal(p.has_more,true);
 assert.throws(()=>f.chat.historyPage({before:'not-on-branch',limit:25}),/cursor/i);
 assert.throws(()=>f.chat.historyPage({limit:1000}),/limit/i);
});
test('explicit queued sends receive correlated Pi input admission without matching prompt text',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);
 const cmd=action('send',{text:'queued request',delivery:'steer'});
 f.chat.command(cmd);
 assert.equal(f.chat.receipt(cmd.request_id).state,'unknown');
 f.chat.event('input',{source:'interactive',streamingBehavior:'steer',text:'unrelated'},f.ctx);
 assert.equal(f.chat.receipt(cmd.request_id).state,'unknown');
 f.chat.origin.run(cmd.request_id,()=>f.chat.event('input',{source:'extension',streamingBehavior:'steer',text:'transformed queued request'},f.ctx));
 assert.equal(f.chat.receipt(cmd.request_id).state,'accepted');
 assert.equal(f.chat.snapshot().queue[0].status,'accepted');
 assert.equal(f.calls.filter(x=>x.content==='queued request').length,1);
});
test('image and named text attachments use structured Pi content and reject invalid payloads',t=>{
 const f=richFixture(t), image={type:'image',mimeType:'image/png',data:'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII='};
 f.chat.command(action('send',{text:'inspect',images:[image],attachments:[{name:'notes.txt',mimeType:'text/plain',text:'attached notes'}]}));
 const call=f.calls.at(-1);assert.ok(Array.isArray(call.content));assert.deepEqual(call.content.at(-1),image);assert.match(call.content[0].text,/notes.txt/);assert.match(call.content[0].text,/attached notes/);
 const g=richFixture(t);g.ctx.model.input=['text'];assert.equal(g.chat.command(action('send',{images:[image]})).state,'rejected');assert.equal(g.calls.length,0);
 assert.equal(g.chat.command(action('send',{attachments:[{name:'../escape',mimeType:'text/plain',text:'bad'}]})).state,'rejected');
});

test('history generation changes only on branch selection or compaction, not streaming',t=>{
 const f=richFixture(t);assert.equal(f.chat.snapshot().history_generation,0);
 f.chat.event('agent_start',{},f.ctx);f.chat.event('message_update',{message:{role:'assistant',content:[]}},f.ctx);
 assert.equal(f.chat.snapshot().history_generation,0);
 f.chat.event('session_tree',{},f.ctx);assert.equal(f.chat.snapshot().history_generation,1);
 f.chat.event('session_compact',{},f.ctx);assert.equal(f.chat.historyPage().history_generation,2);
 f.chat.event('agent_settled',{},f.ctx);assert.equal(f.chat.snapshot().history_generation,2);
});
test('native command admission timeout cannot execute later or block the next request',t=>{
 const f=richFixture(t);f.chat.pi.sendUserMessage=(content,options)=>f.calls.push({content,options});
 const cmd=action('command',{text:'/name unchanged'});f.chat.command(cmd);
 f.chat.jobs.get(cmd.request_id).sent_at=Date.now()-3000;
 f.chat.snapshot();assert.equal(f.chat.receipt(cmd.request_id).state,'unknown');assert.equal(f.chat.controlPending,null);
 f.chat.dispatch(cmd.request_id,f.ctx);assert.equal(f.name,undefined);
});
test('caller abort cancels both inline and terminal dialog without choosing an affirmative answer',async t=>{
 const f=richFixture(t);let terminalAborted=false;
 f.ctx.ui.confirm=(_title,_message,opts)=>new Promise(resolve=>opts.signal.addEventListener('abort',()=>{terminalAborted=true;resolve(false)}));
 f.chat.installQuestions(f.ctx);const signal=new AbortController();
 const answer=f.ctx.ui.confirm('Permission','Approve?',{signal:signal.signal});await turn();signal.abort();
 assert.equal(await answer,false);assert.equal(f.chat.snapshot().waiting,undefined);assert.equal(terminalAborted,true);
});
test('attachment fingerprints prevent duplicate image delivery and text files reject invalid UTF8 strings',t=>{
 const f=richFixture(t), cmd=action('send',{attachments:[{name:'ok.txt',mimeType:'text/plain',text:'one'}]});
 f.chat.command(cmd);f.chat.command(cmd);assert.equal(f.calls.length,1);
 assert.equal(f.chat.command({...cmd,attachments:[{name:'ok.txt',mimeType:'text/plain',text:'two'}]}).state,'rejected');
 const g=richFixture(t);assert.equal(g.chat.command(action('send',{attachments:[{name:'bad.txt',mimeType:'text/plain',text:'\ud800'}]})).state,'rejected');
});

test('command catalog documents native usage and preserves actual extension descriptions without inventing completions',t=>{
 const f=richFixture(t);
 f.chat.pi.getCommands=()=>[{name:'review',description:'Review a patch; --base <ref> is provided by this extension.',source:'extension',getArgumentCompletions:()=>{throw Error('metadata must not execute extension completion callbacks')}}];
 const catalog=f.chat.capabilities(),model=catalog.commands.find(c=>c.name==='model'),review=catalog.commands.find(c=>c.name==='review');
 assert.equal(model.usage,'/model [provider/model]');assert.equal(model.argument_hint,'[provider/model]');assert.match(model.description,/model/i);assert.notEqual(model.description,'Pi /model');
 assert.equal(catalog.commands.find(c=>c.name==='new').description,'Start a new conversation');
 assert.match(catalog.commands.find(c=>c.name==='settings').description,/settings/i);
 assert.equal(review.description,'Review a patch; --base <ref> is provided by this extension.');
 assert.equal(review.usage,undefined);assert.equal(review.argument_hint,undefined);assert.equal(review.completions,undefined);
});

const qid=n=>`55555555-5555-4555-8555-${String(n).padStart(12,'0')}`;
const queuedSend=(n,text='original',extra={})=>action('send',{text,delivery:'followUp',...extra},qid(n));
const queueAction=(n,kind,fields)=>action(kind,fields,qid(n));
test('owned followups stage durably, edit with CAS, preserve attachments and dispatch once after settlement',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);
 const command=queuedSend(1,'original',{attachments:[{name:'notes.txt',mimeType:'text/plain',text:'attached'}]});
 assert.equal(f.chat.command(command).state,'accepted');assert.equal(f.calls.length,0);
 assert.equal(f.chat.snapshot().queued_followups[0].text,'original');
 assert.equal(f.chat.command(queueAction(2,'queue_update',{queue_id:qid(1),expected_version:1,text:'edited'})).state,'accepted');
 assert.equal(f.chat.command(queueAction(3,'queue_update',{queue_id:qid(1),expected_version:1,text:'stale'})).state,'rejected');
 assert.equal(f.chat.command(queueAction(4,'queue_update',{queue_id:qid(1),expected_version:2,text:'/new'})).state,'rejected');
 f.setIdle(true);f.chat.runId=null;f.chat.drainQueue();assert.equal(f.calls.length,0,'idle gap is not settlement');
 f.chat.event('agent_settled',{aborted:false},f.ctx);f.chat.drainQueue();assert.equal(f.calls.length,1);assert.match(f.calls[0].content,/edited/);assert.match(f.calls[0].content,/attached/);
 assert.equal(f.chat.snapshot().queued_followups[0].status,'dispatching');
 assert.equal(f.chat.command(queueAction(5,'queue_remove',{queue_id:qid(1),expected_version:3})).state,'rejected');
 f.chat.drainQueue();assert.equal(f.calls.length,1);
 f.chat.origin.run(qid(1),()=>f.chat.event('input',{source:'extension'},f.ctx));assert.deepEqual(f.chat.snapshot().queued_followups,[]);
 f.chat.command(command);assert.equal(f.calls.length,1);
});
test('owned followup removal survives repeated bridge restarts without resurrection',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.command(queuedSend(10,'never resurrect'));f.chat.dispose();
 const create=instance=>{const chat=new ChatSession(f.chat.pi,f.ctx,{instance,receiptPath:join(f.dir,instance+'.requests.json')});t.after(()=>chat.dispose());return chat};
 const b=create('launch-two');assert.equal(b.snapshot().queued_followups[0].status,'unknown');
 const dismiss={...queueAction(11,'queue_remove',{queue_id:qid(10),expected_version:1,acknowledge_unknown:true}),instance:'launch-two'};
 assert.equal(b.command({...dismiss,acknowledge_unknown:false}).state,'rejected');assert.equal(b.command(dismiss).state,'accepted');b.dispose();
 const c=create('launch-three');assert.deepEqual(c.snapshot().queued_followups,[]);assert.equal(f.calls.length,0);
});
test('Stop and terminal abort pause owned followups until explicit resume',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(20));
 assert.equal(f.chat.command(action('stop',{run_id:f.chat.runId},qid(21))).state,'accepted');assert.equal(f.chat.snapshot().queue_paused,true);
 f.setIdle(true);f.chat.event('agent_settled',{aborted:true},f.ctx);f.chat.drainQueue();assert.equal(f.calls.length,0);
 assert.equal(f.chat.command(queueAction(22,'queue_resume',{})).state,'accepted');f.chat.drainQueue();assert.equal(f.calls.length,1);
 const g=richFixture(t);g.setIdle(false);g.chat.event('agent_start',{},g.ctx);g.chat.command(queuedSend(23));g.setIdle(true);g.chat.event('agent_settled',{aborted:true},g.ctx);g.chat.drainQueue();assert.equal(g.calls.length,0);assert.equal(g.chat.snapshot().queue_paused,true);
});
test('owned queue persistence errors fail closed before admission or native dispatch',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.persistQueue=()=>{throw Error('disk full')};
 assert.equal(f.chat.command(queuedSend(30)).state,'rejected');assert.equal(f.calls.length,0);assert.deepEqual(f.chat.snapshot().queued_followups,[]);
 const g=richFixture(t);g.setIdle(false);g.chat.event('agent_start',{},g.ctx);g.chat.command(queuedSend(31));g.chat.persistQueue=()=>{throw Error('disk full')};g.setIdle(true);g.chat.event('agent_settled',{aborted:false},g.ctx);g.chat.drainQueue();assert.equal(g.calls.length,0);assert.equal(g.chat.snapshot().queued_followups[0].status,'queued');
});
test('unacknowledged native dispatch remains unknown and is never replayed',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(40));f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);f.chat.drainQueue();assert.equal(f.calls.length,1);
 f.chat.pending.sent_at=Date.now()-3000;assert.equal(f.chat.snapshot().queued_followups[0].status,'unknown');f.chat.drainQueue();assert.equal(f.calls.length,1);
 assert.equal(f.chat.command(queueAction(41,'queue_resume',{})).state,'rejected');
});
test('corrupt saved queue fails closed without discarding or overwriting drafts',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.command(queuedSend(50));f.chat.dispose();
 const document=JSON.parse(readFileSync(f.chat.queuePath,'utf8'));document.items[0].command.attachments=[{name:'../bad',mimeType:'text/plain',text:'keep evidence'}];const bytes=JSON.stringify(document);writeFileSync(f.chat.queuePath,bytes);
 const restored=new ChatSession(f.chat.pi,f.ctx,{instance:'next-launch',receiptPath:join(f.dir,'next.requests.json')});t.after(()=>restored.dispose());
 assert.match(restored.snapshot().queue_error,/saved|attachment/i);assert.equal(readFileSync(f.chat.queuePath,'utf8'),bytes);
 assert.equal(restored.command({...queuedSend(51),instance:'next-launch'}).state,'rejected');assert.equal(readFileSync(f.chat.queuePath,'utf8'),bytes);assert.equal(f.calls.length,0);
});
test('admitted followup handled without a turn pauses the rest with explicit resume recovery',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(60,'handled'));f.chat.command(queuedSend(61,'next'));
 f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);f.chat.drainQueue();assert.equal(f.calls.length,1);
 f.chat.origin.run(qid(60),()=>f.chat.event('input',{source:'extension'},f.ctx));
 assert.ok(f.chat.queueAdmission);f.chat.queueAdmission.at=Date.now()-3000;f.chat.drainQueue();assert.equal(f.chat.snapshot().queue_paused,true);assert.match(f.chat.snapshot().queue_error,/without starting a turn/);assert.equal(f.calls.length,1);
 assert.equal(f.chat.command(queueAction(62,'queue_resume',{})).state,'accepted');f.chat.drainQueue();assert.equal(f.calls.length,2);assert.equal(f.calls[1].content,'next');
});
test('branch changes and compaction pause owned followups and storage is private',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(70));if(process.platform!=='win32')assert.equal(statSync(f.chat.queuePath).mode&0o777,0o600);
 f.chat.event('session_tree',{},f.ctx);assert.equal(f.chat.snapshot().queue_paused,true);f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);f.chat.drainQueue();assert.equal(f.calls.length,0);
});
test('recovered queue IDs cannot be admitted twice or reused for a different payload',t=>{
 const f=richFixture(t);f.setIdle(false);const original=queuedSend(80);f.chat.command(original);f.chat.dispose();
 const restored=new ChatSession(f.chat.pi,f.ctx,{instance:'restored-launch',receiptPath:join(f.dir,'restored.requests.json')});t.after(()=>restored.dispose());
 assert.equal(restored.command({...original,instance:'restored-launch'}).state,'accepted');assert.equal(restored.snapshot().queued_followups.length,1);
 assert.equal(restored.command({...original,instance:'restored-launch',text:'different'}).state,'rejected');assert.equal(restored.snapshot().queued_followups.length,1);assert.equal(f.calls.length,0);
});
test('dispatch storage failure publishes a new paused revision and retries only after explicit resume',t=>{
 const f=richFixture(t);f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(90));f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);
 const save=f.chat.persistQueue.bind(f.chat),revision=f.chat.snapshot().revision;let attempts=0;f.chat.persistQueue=()=>{attempts++;throw Error('disk full')};
 f.chat.drainQueue();const snapshot=f.chat.snapshot();assert.equal(snapshot.queue_paused,true);assert.ok(snapshot.revision>revision);assert.match(snapshot.queue_error,/save queue dispatch/);f.chat.drainQueue();assert.equal(attempts,1);assert.equal(f.calls.length,0);
 f.chat.persistQueue=save;assert.equal(f.chat.command(queueAction(91,'queue_resume',{})).state,'accepted');f.chat.drainQueue();assert.equal(f.calls.length,1);
});

test('runtime update readiness gates every writer, draft, queue and uncertain request',t=>{
 const f=richFixture(t);f.ctx.mode='tui';assert.equal(f.chat.updateState().ready,true);
 for(const field of ['runId','pending','controlPending','waiting','question']){f.chat[field]={};assert.equal(f.chat.updateState().ready,false,field);f.chat[field]=null;}
 f.chat.jobs.set('job',{});assert.equal(f.chat.updateState().ready,false);f.chat.jobs.clear();
 f.chat.queue.push({});assert.equal(f.chat.updateState().ready,false);f.chat.queue=[];
 f.chat.followups.push({});assert.equal(f.chat.updateState().ready,false);f.chat.followups=[];
 f.setEditor('unsent terminal draft');assert.equal(f.chat.updateState().ready,false);f.setEditor('');
 f.ctx.hasPendingMessages=()=>true;assert.equal(f.chat.updateState().ready,false);f.ctx.hasPendingMessages=()=>false;
 f.chat.receipts.uncertain={receipt:{state:'unknown'}};assert.equal(f.chat.updateState().ready,false);delete f.chat.receipts.uncertain;
 f.setIdle(false);assert.equal(f.chat.updateState().ready,false);f.setIdle(true);assert.equal(f.chat.updateState().ready,true);
});
test('runtime update status changes revision and raw bridges request a one-time new launcher',t=>{
 const f=fixture(t);assert.equal(f.chat.snapshot().capabilities.runtime_updates,false);assert.equal(f.chat.snapshot().bridge_update.state,'manual');
 f.chat.runtimeVersion='version-one';const before=f.chat.revision;f.chat.setUpdateStatus({state:'waiting',current_version:'version-one',available_version:'version-two',reason:'Terminal draft'});
 const snapshot=f.chat.snapshot();assert.equal(snapshot.capabilities.runtime_updates,true);assert.equal(snapshot.bridge_update.available_version,'version-two');assert.ok(snapshot.revision>before);
 f.chat.setUpdateStatus({...snapshot.bridge_update});assert.equal(f.chat.revision,snapshot.revision);
});
test('hot updates cannot cross admitted input before a real settled turn, even after idle recovery',t=>{
 const f=richFixture(t);f.ctx.mode='tui';f.setIdle(false);f.chat.event('agent_start',{},f.ctx);f.chat.command(queuedSend(100));f.setIdle(true);f.chat.event('agent_settled',{},f.ctx);f.chat.drainQueue();
 f.chat.origin.run(qid(100),()=>f.chat.event('input',{source:'extension'},f.ctx));
 assert.equal(f.chat.updateState().ready,false);assert.match(f.chat.updateState().reason,/settle|input/i);
 f.chat.queueAdmission.at=Date.now()-3000;f.chat.drainQueue();assert.equal(f.chat.updateState().ready,false);
 f.chat.settledReady=true;assert.equal(f.chat.updateState().ready,false,'idle time cannot prove another extension finished input');
 f.chat.event('agent_settled',{},f.ctx);assert.equal(f.chat.updateState().ready,true);
});
test('catalog passes through a bounded actual Pi version and omits unknown values',t=>{
 const f=fixture(t);
 const create=agentVersion=>{const chat=new ChatSession(f.chat.pi,f.ctx,{instance:'version-check',receiptPath:join(f.dir,'version.requests.json'),agentVersion});t.after(()=>chat.dispose());return chat.capabilities()};
 assert.equal(create('1.6.1-dev+build.7').agent_version,'1.6.1-dev+build.7');
 for(const unknown of [undefined,null,42,'','  ','x'.repeat(129),'1.6.1\nsecret'])assert.equal(create(unknown).agent_version,undefined);
});
test('factory reports the actual CLI public package version over a competing runtime package',{skip:process.platform==='win32'?'factory integration requires a Unix-domain socket':false},async t=>{
 const f=fixture(t),runtime=join(f.dir,'runtime'),host=join(f.dir,'host','node_modules','@earendil-works','pi-coding-agent');mkdirSync(runtime,{recursive:true});mkdirSync(host,{recursive:true});
 const writePackage=(directory,version)=>{mkdirSync(directory,{recursive:true});writeFileSync(join(directory,'package.json'),JSON.stringify({name:'@earendil-works/pi-coding-agent',type:'module',exports:{'.':{import:'./index.mjs',default:'./index.mjs'}}}));writeFileSync(join(directory,'index.mjs'),`export const VERSION=${JSON.stringify(version)};`)};
 writePackage(host,'9.8.7-host');writeFileSync(join(host,'cli.mjs'),'// actual process entry fixture');writePackage(join(runtime,'node_modules','@earendil-works','pi-coding-agent'),'0.0.0-wrong');
 writeFileSync(join(runtime,'bridge.mjs'),readFileSync(new URL('./bridge.mjs',import.meta.url)));writeFileSync(join(runtime,'subagents.mjs'),readFileSync(new URL('./subagents.mjs',import.meta.url)));
 const argv=process.argv[1],env={};for(const key of ['DEVX_PI_CHAT_DIR','TMUX_PANE','DEVX_PI_AGENT_ID','DEVX_PI_CHAT_CONTAINER_ID'])env[key]=process.env[key];
 t.after(()=>{process.argv[1]=argv;for(const[key,value]of Object.entries(env)){if(value===undefined)delete process.env[key];else process.env[key]=value;}});
 const writeAI=(root,levels)=>{const dir=join(root,'node_modules','@earendil-works','pi-ai');mkdirSync(dir,{recursive:true});writeFileSync(join(dir,'package.json'),JSON.stringify({name:'@earendil-works/pi-ai',type:'module',exports:{'.':{import:'./index.mjs'}}}));writeFileSync(join(dir,'index.mjs'),`export const getSupportedThinkingLevels=()=>${JSON.stringify(levels)};`)};
 writeAI(join(f.dir,'host'),['low','max']);writeAI(runtime,['off']);
 f.ctx.model={provider:'faux',id:'one',reasoning:true};f.ctx.modelRegistry={getAvailable:()=>[f.ctx.model]};
 process.argv[1]=join(host,'cli.mjs');process.env.DEVX_PI_CHAT_DIR=join(f.dir,'registry');process.env.TMUX_PANE='%999';delete process.env.DEVX_PI_AGENT_ID;delete process.env.DEVX_PI_CHAT_CONTAINER_ID;
 const {default:init}=await import(pathToFileURL(join(runtime,'bridge.mjs')).href);const lifecycle=await init({on(){return()=>{}},registerCommand(){}});t.after(()=>lifecycle.shutdown());f.ctx.mode='tui';await lifecycle.start(f.ctx);
 const registry=JSON.parse(readFileSync(join(f.dir,'registry','999.json'),'utf8'));
 const catalog=await new Promise((resolve,reject)=>{const req=httpRequest({socketPath:registry.socket,path:'/capabilities',headers:{Authorization:'Bearer '+registry.token}},res=>{let data='';res.on('data',chunk=>data+=chunk);res.on('end',()=>resolve(JSON.parse(data)))});req.on('error',reject);req.end()});
 assert.equal(catalog.agent_version,'9.8.7-host');
 assert.deepEqual(catalog.thinking_levels,['low','max'],'levels come from the running Pi, not a package near the bridge');
 assert.deepEqual(catalog.models[0].thinking_levels,['low','max']);
});
const previewPng={type:'image',mimeType:'image/png',data:'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII='};
const imageQuery=(f,id,index=0)=>({instance:'launch-one',session_id:'pi-one',history_generation:f.chat.historyGeneration,message_id:id,index});
test('sent image metadata stays small while authenticated reads retrieve original raster bytes',t=>{
 const f=fixture(t);f.setEntries([{type:'message',id:'photo-entry',message:{role:'user',content:[{type:'text',text:'Look at this'},previewPng]}}]);f.chat.event('session_tree',{},f.ctx);
 const snap=f.chat.snapshot(),message=snap.messages[0];assert.deepEqual(message.images,[{index:0,mime_type:'image/png'}]);assert.equal(message.text,'Look at this');assert.ok(!JSON.stringify(snap).includes(previewPng.data));
 const image=f.chat.image(imageQuery(f,'photo-entry'));assert.equal(image.data,previewPng.data);assert.equal(image.message_id,'photo-entry');assert.equal(image.mime_type,'image/png');
 assert.throws(()=>f.chat.image({...imageQuery(f,'photo-entry'),session_id:'wrong'}),/changed/i);assert.throws(()=>f.chat.image({...imageQuery(f,'photo-entry'),history_generation:-1}),/changed/i);
 f.setEntries([]);f.chat.event('session_tree',{},f.ctx);assert.throws(()=>f.chat.image(imageQuery(f,'photo-entry')),/unavailable/i);
});
test('live and older image-only messages survive history pagination without inline bytes',t=>{
 const f=fixture(t);f.chat.event('message_start',{message:{role:'user',content:[previewPng]}},f.ctx);const live=f.chat.snapshot().messages[0];assert.equal(live.text,'');assert.equal(live.images.length,1);assert.equal(f.chat.image(imageQuery(f,live.id)).data,previewPng.data);
 f.setEntries(Array.from({length:230},(_,i)=>({type:'message',id:'entry-'+i,message:{role:'user',content:[previewPng]}})));f.chat.event('session_tree',{},f.ctx);const page=f.chat.historyPage({before:'entry-30',limit:10});assert.equal(page.messages[0].images[0].mime_type,'image/png');assert.equal(f.chat.image(imageQuery(f,'entry-20')).data,previewPng.data);
});
test('unsupported or oversized images retain a text fallback and tool/private images are never exposed',t=>{
 const f=fixture(t);const oversized=Buffer.alloc(2*1024*1024+1);Buffer.from([137,80,78,71,13,10,26,10]).copy(oversized);
 f.setEntries([{type:'message',id:'invalid',message:{role:'user',content:[{type:'image',mimeType:'image/svg+xml',data:'PHN2Zz4='},{...previewPng,data:oversized.toString('base64')}] }},{type:'message',id:'tool',message:{role:'toolResult',toolCallId:'secret-tool',content:[previewPng]}}]);f.chat.event('session_tree',{},f.ctx);const snap=f.chat.snapshot();assert.equal(snap.messages[0].text,'[Image]\n[Image]');assert.equal(snap.messages[0].images,undefined);assert.equal(snap.messages[1].text,'[Image]');assert.equal(snap.messages[1].images,undefined);
 assert.throws(()=>f.chat.image(imageQuery(f,'invalid')),/unavailable/i);assert.throws(()=>f.chat.image(imageQuery(f,'tool')),/unavailable/i);
});
test('preview ordinal limits and live source replacement cannot authorize removed or changed bytes',t=>{
 const f=fixture(t);f.setEntries([{type:'message',id:'many',message:{role:'user',content:[...Array.from({length:8},()=>({type:'image',mimeType:'image/svg+xml',data:'bad'})),previewPng]}}]);f.chat.event('session_tree',{},f.ctx);assert.equal(f.chat.snapshot().messages[0].images,undefined);
 const image={...previewPng};f.chat.event('message_start',{message:{role:'user',content:[image]}},f.ctx);let live=f.chat.snapshot().messages.at(-1),query=imageQuery(f,live.id);const generation=query.history_generation;
 image.data=Buffer.concat([Buffer.from(previewPng.data,'base64'),Buffer.from([0])]).toString('base64');f.chat.event('message_end',{message:{role:'user',content:[image]}},f.ctx);assert.ok(f.chat.historyGeneration>generation);assert.throws(()=>f.chat.image(query),/changed/i);
 query=imageQuery(f,live.id);f.chat.event('message_end',{message:{role:'user',content:'image removed'}},f.ctx);assert.throws(()=>f.chat.image(query),/changed/i);assert.throws(()=>f.chat.image(imageQuery(f,live.id)),/unavailable/i);assert.equal(f.chat.snapshot().messages.at(-1).images,undefined);
});
const noticeEvent={type:'needs_attention',to:'needs_attention',ts:1700000000000,agent:'reviewer',reason:'tool_open_threshold',runId:'private-run-id',message:'Please inspect the current tool',currentTool:'bash',currentToolDurationMs:240000,elapsedMs:600000,turns:80,tokens:133800,toolCount:93,currentPath:'/PRIVATE/path',childIntercomTarget:'PRIVATE-command',workflowKey:'review'};
test('exact custom control notices project safe historical and live cards while retaining raw text',t=>{
 const f=fixture(t),raw='Subagent needs attention\nrunId: private-run-id\nTool open: bash 4m\nCommands: do not execute';
 f.setEntries([{type:'custom_message',id:'notice',display:true,customType:'subagent_control_notice',content:raw,details:{event:noticeEvent,childIntercomTarget:'PRIVATE command'}}]);f.chat.event('session_tree',{},f.ctx);
 const message=f.chat.snapshot().messages[0];assert.equal(message.text,raw);assert.equal(message.subagent_notice.kind,'attention');assert.equal(message.subagent_notice.reason,'Long-running tool');assert.equal(message.subagent_notice.tool_duration_ms,240000);assert.equal(message.subagent_notice.tokens,133800);assert.equal(message.subagent_notice.current_tool,'bash');assert.ok(!JSON.stringify(message.subagent_notice).includes('PRIVATE'));assert.ok(!JSON.stringify(message.subagent_notice).includes('private-run-id'));
 f.chat.event('message_start',{message:{role:'custom',customType:'subagent_control_notice',content:raw,details:{event:{...noticeEvent,type:'active_long_running',reason:'active_long_running'}}}},f.ctx);assert.equal(f.chat.snapshot().messages.at(-1).subagent_notice.kind,'activity');
});
test('user quotes, assistant prose, hidden messages and unknown custom notices are never typed controls',t=>{
 const f=fixture(t);for(const message of [{role:'user',customType:'subagent_control_notice',details:{event:noticeEvent},content:'quoted notice'},{role:'assistant',customType:'subagent_control_notice',details:{event:noticeEvent},content:'assistant quote'},{role:'custom',customType:'unknown_notice',details:{event:noticeEvent},content:'unknown'},{role:'custom',customType:'subagent_control_notice',details:{event:{...noticeEvent,type:'future_type'}},content:'future'}])assert.equal(f.chat.message(message,'id').subagent_notice,undefined);
 assert.equal(f.chat.message({role:'custom',display:false,customType:'subagent_control_notice',details:{event:noticeEvent},content:'hidden'},'id'),null);
});
test('typed control notice metadata is bounded and ignores malformed metrics and tool paths',t=>{
 const f=fixture(t),event={...noticeEvent,agent:'🤖'.repeat(200),currentTool:'/private/command',turns:-1,tokens:Infinity,toolCount:1.5,currentToolDurationMs:NaN,elapsedMs:0,workflowKey:'../../private'};
 const projected=f.chat.message({role:'custom',customType:'subagent_control_notice',content:'raw',details:{event}},'id').subagent_notice;assert.ok(Buffer.byteLength(projected.agent)<=128);assert.ok(!projected.agent.includes('\uFFFD'));for(const key of ['current_tool','turns','tokens','tool_count','tool_duration_ms','step'])assert.equal(projected[key],undefined);assert.equal(projected.elapsed_ms,0);
});
test('notice summaries are bounded plain text and live replacements clear obsolete typed cards',t=>{
 const f=fixture(t),message={role:'custom',customType:'subagent_control_notice',content:'original raw',details:{event:{...noticeEvent,message:'\u001b[31m'+ '🤖'.repeat(500)+'\u0000'}}};const notice=f.chat.message(message,'n').subagent_notice;assert.ok(Buffer.byteLength(notice.summary)<=512);assert.ok(!notice.summary.includes('\uFFFD'));assert.ok(!notice.summary.includes('\u001b'));assert.ok(!notice.summary.includes('\u0000'));
 f.chat.event('message_start',{message},f.ctx);assert.ok(f.chat.snapshot().messages.at(-1).subagent_notice);
 f.chat.event('message_end',{message:{role:'custom',customType:'future_notice',content:'plain replacement',details:{event:noticeEvent}}},f.ctx);const final=f.chat.snapshot().messages.at(-1);assert.equal(final.text,'plain replacement');assert.equal(final.subagent_notice,undefined);
});
const resultNotice=(runs,content='raw completion details')=>({role:'custom',customType:'subagent-notify',display:true,content,details:{runs}});
test('visible completion notices become typed results in live and persisted history without exposing source metadata',t=>{
 const f=fixture(t),runs=[{agent:'reviewer',status:'completed',source:'foreground',durationMs:0,runId:'PRIVATE-ID',asyncDir:'/PRIVATE/path'}],content='Detached foreground task completed: **reviewer**\n\nFound one improvement.\n\nWorkflow run: PRIVATE-ID';
 f.setEntries([{type:'custom_message',id:'result',display:true,customType:'subagent-notify',content,details:{runs}}]);f.chat.event('session_tree',{},f.ctx);let message=f.chat.snapshot().messages[0];assert.equal(message.text,content);assert.equal(message.subagent_notice.kind,'results');assert.equal(message.subagent_notice.runs[0].summary,'Found one improvement.');assert.equal(message.subagent_notice.runs[0].duration_ms,0);assert.ok(!JSON.stringify(message.subagent_notice).includes('PRIVATE'));
 f.chat.event('message_start',{message:resultNotice([{agent:'tester',status:'failed'}])},f.ctx);message=f.chat.snapshot().messages.at(-1);assert.equal(message.subagent_notice.runs[0].status,'failed');
});
test('completion outcomes come only from structured metadata and mixed or unknown rows are never all completed',t=>{
 const f=fixture(t);for(const status of ['completed','failed','partial','stopped','paused','rejected','timed_out','future_status']){const n=f.chat.message(resultNotice([{agent:'reviewer',status}],'Background task completed: **reviewer**\n\nAll good.'),'r').subagent_notice;assert.equal(n.runs[0].status,status==='future_status'?'unknown':status);assert.equal(n.status,status==='future_status'?'unknown':status);if(status!=='completed')assert.notEqual(n.runs[0].summary,'All good.');}
 const group=f.chat.message(resultNotice([{agent:'one',status:'completed'},{agent:'two',status:'failed'}],'Background tasks completed (2)\n\nAmbiguous output'),'g').subagent_notice;assert.equal(group.status,'mixed');assert.equal(group.runs[0].summary,undefined);assert.equal(group.runs[1].summary,undefined);
});
test('completed runs retain unresolved blockers, child errors and resume context visibly',t=>{
 const f=fixture(t),n=f.chat.message(resultNotice([{agent:'workflow',status:'completed',resumeNotice:'Not auto-resumed: parent was stopped',watchdogBlockers:[{agent:'reviewer',summary:'Acceptance remains unmet',addressed:false,stalemate:true}],childOutputs:[{agent:'tester',status:'failed',error:'Tests failed',savedOutputPath:'/PRIVATE/path',preview:'PRIVATE preview'}]}]),'b').subagent_notice;
 assert.equal(n.has_issues,true);assert.equal(n.runs[0].has_issues,true);assert.equal(n.runs[0].blockers[0].stalemate,true);assert.match(n.runs[0].summary,/Tests failed/);assert.match(n.runs[0].resume_notice,/Not auto-resumed/);assert.ok(!JSON.stringify(n).includes('PRIVATE'));
});
test('result cards remain bounded and hidden, quoted, malformed or unknown source notices stay untouched',t=>{
 const f=fixture(t),runs=Array.from({length:100},()=>({agent:'🤖'.repeat(100),status:'completed',durationMs:-1,watchdogBlockers:Array.from({length:10},()=>({agent:'reviewer',summary:'x'.repeat(2000),addressed:true}))}));
 const n=f.chat.message(resultNotice(runs),'many').subagent_notice;assert.equal(n.runs.length,8);assert.equal(n.omitted,92);assert.notEqual(n.status,'completed');assert.equal(n.runs[0].blockers.length,4);assert.equal(n.runs[0].blockers_omitted,6);assert.equal(n.has_issues,true);assert.ok(Buffer.byteLength(n.runs[0].agent)<=128);assert.equal(n.runs[0].duration_ms,undefined);
 assert.equal(f.chat.message({...resultNotice([{agent:'r',status:'completed'}]),display:false},'hidden'),null);for(const source of [{...resultNotice([{agent:'r',status:'completed'}]),role:'user'},{...resultNotice([{agent:'r',status:'completed'}]),customType:'future_completion'},resultNotice([])])assert.equal(f.chat.message(source,'plain').subagent_notice,undefined);
});
test('unshown child failures cannot become a clean completed result card',t=>{
 const f=fixture(t),children=Array.from({length:9},(_,i)=>({agent:'child-'+i,status:i===8?'failed':'completed',...(i===8?{error:'Ninth child failed'}:{})}));
 const n=f.chat.message(resultNotice([{agent:'workflow',status:'completed',childOutputs:children}]),'overflow').subagent_notice;assert.equal(n.has_issues,true);assert.equal(n.runs[0].has_issues,true);assert.equal(n.runs[0].diagnostics_omitted,1);
 const explicit=f.chat.message(resultNotice([{agent:'workflow',status:'completed',childRuns:[{agent:'tester',status:'failed'}]}]),'child').subagent_notice;assert.equal(explicit.has_issues,true);assert.match(explicit.runs[0].summary,/failed/);
});
test('single result preview follows only verified producer slots and never metadata or reasoning headings',t=>{
 const f=fixture(t),run={agent:'reviewer',status:'completed',source:'async',workflowReceiptPath:'/PRIVATE/receipt',scheduleOrigin:{id:'nightly',name:'Nightly check'},resultPreview:'PRIVATE metadata preview'};
 const raw='Background task completed: **reviewer**\nWorkflow receipt: /PRIVATE/receipt\n\nScheduled run from **Nightly check** (schedule nightly).\n\nUseful final result.\n\nChild outputs:\nPRIVATE output paths\n\nParent action: PRIVATE';
 const n=f.chat.message(resultNotice([run],raw),'single').subagent_notice;assert.equal(n.runs[0].summary,'Useful final result.');assert.ok(!JSON.stringify(n).includes('PRIVATE'));
 for(const content of [raw.replace('**reviewer**','**different**'),raw.replace('Nightly check','Other schedule'),'Background task completed: **reviewer**\n\n<think>PRIVATE reasoning</think>'])assert.equal(f.chat.message(resultNotice([run],content),'mismatch').subagent_notice.runs[0].summary,undefined);
});
test('a tool result can anchor pagination at the 200-message snapshot boundary',t=>{
 const f=richFixture(t);
 f.setEntries(Array.from({length:201},(_,index)=>({type:'message',id:'entry-'+index,message:index===1?{role:'toolResult',toolCallId:'call_123|fc_456.1',toolName:'bash',content:[{type:'text',text:'tool output'}]}:{role:'assistant',content:'answer '+index}})));
 f.chat.event('session_tree',{},f.ctx);
 const snapshot=f.chat.snapshot();
 assert.equal(snapshot.messages.length,200);
 assert.equal(snapshot.messages[0].id,'tool:call_123|fc_456.1');
 assert.equal(snapshot.history_cursor,'tool:call_123|fc_456.1');
 assert.equal(snapshot.history_has_more,true);
 const page=f.chat.historyPage({before:snapshot.history_cursor,limit:50});
 assert.deepEqual(page.messages.map(message=>message.id),['entry-0']);
 assert.equal(page.has_more,false);
});

test('web extension command notifications are visible without forwarding unrelated Terminal notifications',async t=>{
 const f=fixture(t),shown=[],persisted=[];
 f.ctx.ui.notify=(...args)=>shown.push(args);f.chat.pi.sendMessage=()=>assert.fail('notification must never enter model context');f.chat.pi.appendEntry=(customType,data)=>persisted.push({customType,data});
 f.chat.pi.getCommands=()=>[{name:'mcp',description:'Manage MCP servers',source:'extension'}];
 f.chat.installQuestions(f.ctx);
 const c={...send(),action:'command',text:'/mcp reconnect local'};
 f.chat.command(c);
 f.chat.pi.sendUserMessage=(text)=>{assert.equal(text,c.text);setTimeout(()=>f.ctx.ui.notify('Reconnected to MCP server "local".','info'),0)};
 await f.chat.dispatch(c.request_id,f.ctx);
 await new Promise(resolve=>setTimeout(resolve,15));
 assert.equal(persisted.length,1);assert.match(persisted[0].data.text,/Reconnected/);assert.equal(persisted[0].customType,'devx-command-result');
 f.setEntries([{type:'custom',id:'notify-1',customType:persisted[0].customType,data:persisted[0].data}]);assert.match(f.chat.snapshot().messages.at(-1).text,/Reconnected/);
 f.ctx.ui.notify('Terminal-only notification','info');assert.equal(persisted.length,1);assert.equal(shown.length,2);
 assert.deepEqual(f.chat.receipt(c.request_id),{request_id:c.request_id,state:'accepted'},'a submitted command leaves no result to dismiss');
 const catalog=f.chat.commands().find(c=>c.name==='mcp');assert.match(catalog.usage,/reconnect/);
});

test('a command whose output could not be shown is not reported as accepted',async t=>{
 const f=fixture(t);f.ctx.ui.notify=()=>{};f.chat.pi.appendEntry=()=>{throw new Error('disk full')};f.chat.pi.getCommands=()=>[{name:'mcp',source:'extension'}];f.chat.installQuestions(f.ctx);
 const c={...send(),action:'command',text:'/mcp reconnect local'};f.chat.command(c);
 f.chat.pi.sendUserMessage=()=>f.ctx.ui.notify('Reconnected','info');await f.chat.dispatch(c.request_id,f.ctx);
 assert.equal(f.chat.receipt(c.request_id).state,'unknown');assert.match(f.chat.receipt(c.request_id).error,/Check Terminal/);
});

test('web command notification errors remain observable and wrappers restore on dispose',async t=>{
 const f=fixture(t),original=()=>{},messages=[];f.ctx.ui.notify=original;f.chat.pi.appendEntry=(_type,data)=>messages.push(data);f.chat.pi.getCommands=()=>[{name:'mcp',source:'extension'}];f.chat.installQuestions(f.ctx);
 const c={...send(),action:'command',text:'/mcp reconnect unavailable'};f.chat.command(c);
 f.chat.pi.sendUserMessage=()=>f.ctx.ui.notify('Server unavailable','error');await f.chat.dispatch(c.request_id,f.ctx);
 assert.equal(f.chat.receipt(c.request_id).state,'rejected');assert.match(f.chat.receipt(c.request_id).error,/Server unavailable/);assert.match(messages[0].text,/Error/);
 f.chat.dispose();assert.equal(f.ctx.ui.notify,original);
});

test('ordinary web model turns do not mirror unrelated extension notifications',t=>{
 const f=fixture(t),messages=[];f.ctx.ui.notify=()=>{};f.chat.pi.sendMessage=message=>messages.push(message);f.chat.installQuestions(f.ctx);
 f.chat.pi.sendUserMessage=()=>f.ctx.ui.notify('Model turn notification','info');f.chat.command(send());assert.equal(messages.length,0);
});

 test('MCP custom screens and authentication never dispatch from Chat',t=>{
  const f=fixture(t);f.chat.pi.getCommands=()=>[{name:'mcp',source:'extension'}];
  for(const text of ['/mcp','/mcp login','/mcp logout','/mcp reconnect a b','/mcp unknown']){const receipt=f.chat.command({...send(),action:'command',text});assert.equal(receipt.state,'rejected');assert.match(receipt.error,/Terminal/)}
  assert.equal(f.calls.length,0);assert.equal(f.chat.commands().find(c=>c.name==='mcp').usage,'/mcp reconnect [server]');
 });
 test('late errors do not rewrite settled receipts and notification attribution expires',async t=>{
  const f=fixture(t),entries=[];f.ctx.ui.notify=()=>{};f.chat.pi.appendEntry=(_type,data)=>entries.push(data);f.chat.pi.getCommands=()=>[{name:'mcp',source:'extension'}];f.chat.installQuestions(f.ctx);
  const c={...send(),action:'command',text:'/mcp reconnect'};f.chat.command(c);f.chat.pi.sendUserMessage=()=>{setTimeout(()=>f.ctx.ui.notify('late error','error'),50)};await f.chat.dispatch(c.request_id,f.ctx);const accepted=structuredClone(f.chat.receipt(c.request_id));await new Promise(resolve=>setTimeout(resolve,70));assert.deepEqual(f.chat.receipt(c.request_id),accepted);assert.equal(entries.length,1);
  f.chat.origin.run(c.request_id,()=>f.ctx.ui.notify('background error','error'));assert.equal(entries.length,1);
  const expired={...c,request_id:'00000000-0000-4000-8000-000000000002'};f.chat.command(expired);f.chat.commandRequests.set(expired.request_id,Date.now()-1);f.chat.origin.run(expired.request_id,()=>f.ctx.ui.notify('expired','error'));assert.equal(entries.length,1);
 });

test('pending command notification survives more than 200 other admissions within its deadline',async t=>{
 const f=fixture(t),entries=[];f.ctx.ui.notify=()=>{};f.chat.pi.appendEntry=(_type,data)=>entries.push(data);f.chat.pi.getCommands=()=>[{name:'mcp',source:'extension'}];f.chat.installQuestions(f.ctx);
 for(let index=0;index<202;index++){
  const request_id=`00000000-0000-4000-8000-${String(index+1).padStart(12,'0')}`;
  const command={...send(request_id),action:'command',text:'/mcp reconnect fixture'};
  assert.equal(f.chat.command(command).state,'unknown');await f.chat.dispatch(request_id,f.ctx);
 }
 const first=send().request_id;
 assert.ok(f.chat.commandRequests.has(first));
 f.chat.origin.run(first,()=>f.ctx.ui.notify('Delayed reconnect result','info'));
 assert.equal(entries.length,1);assert.equal(entries[0].request_id,first);assert.match(entries[0].text,/Delayed reconnect result/);
 const expired='00000000-0000-4000-8000-000000000002';f.chat.commandRequests.set(expired,Date.now()-1);
 f.chat.command({...send('00000000-0000-4000-8000-000000000203'),action:'command',text:'/mcp reconnect fixture'});
 assert.equal(f.chat.commandRequests.has(expired),false);
});

test('waitForChange returns immediately when stale, wakes on revision bump, times out, and closes cleanly',async t=>{
 const f=fixture(t);
 const rev=f.chat.revision;
 // Already stale -> resolves immediately.
 await f.chat.waitForChange(rev-1,500);
 // Keep Node's event loop alive during assertions (waitForChange unrefs its timer).
 const keepAlive=setTimeout(()=>{},2000);
 try{
  // Wakes immediately on revision increment.
  const start=Date.now();
  const waiting=f.chat.waitForChange(rev,2000);
  setTimeout(()=>{f.chat.revision++;},20);
  await waiting;
  assert.ok(Date.now()-start<500,'expected immediate wake on revision bump');
  assert.equal(f.chat._waiters.size,0);
  // Timeout resolves without leaking waiters.
  const tStart=Date.now();
  await f.chat.waitForChange(f.chat.revision,100);
  assert.ok(Date.now()-tStart>=80);
  assert.equal(f.chat._waiters.size,0);
  // Dispose wakes pending waiter cleanly.
  const disposeWait=f.chat.waitForChange(f.chat.revision,5000);
  const dStart=Date.now();
  f.chat.dispose();
  await disposeWait;
  assert.ok(Date.now()-dStart<500,'expected immediate wake on dispose');
  assert.equal(f.chat._waiters.size,0);
 }finally{
  clearTimeout(keepAlive);
 }
});

test('toolOutputs returns matching bounded tool entries from history and live',t=>{
 const f=fixture(t);
 f.chat.history.push({id:'tool:h1',role:'tool',name:'bash',text:'x'.repeat(9000)});
 f.chat.history.push({id:'u1',role:'user',text:'hi'});
 f.chat.live.push({id:'tool:l1',role:'tool',name:'read',text:'partial',streaming:true});
 const res=f.chat.toolOutputs(['tool:h1','tool:l1','u1','tool:missing']);
 assert.equal(res.instance,f.chat.instance);
 assert.equal(res.session_id,f.chat.sessionId);
 assert.equal(res.history_generation,f.chat.historyGeneration);
 assert.equal(res.outputs['tool:h1'].truncated,true);
 assert.equal(res.outputs['tool:h1'].text.length,8192);
 assert.deepEqual(res.outputs['tool:l1'],{text:'partial',streaming:true});
 assert.equal(res.outputs['u1'],undefined);
 assert.equal(res.outputs['tool:missing'],undefined);
});
