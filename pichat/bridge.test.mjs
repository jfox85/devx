import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { ChatSession } from './bridge.mjs';

function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), 'devx-chat-test-'));
  t.after(() => rmSync(dir, {recursive:true,force:true}));
  let idle=true, editor='', entries=[], aborts=0, calls=[];
  const ctx={isIdle:()=>idle,hasPendingMessages:()=>false,hasUI:true,ui:{getEditorText:()=>editor},model:{provider:'faux',id:'one'},sessionManager:{getSessionId:()=> 'pi-one',getBranch:()=>entries}};
  const pi={sendUserMessage:text=>calls.push(text)};
  ctx.abort=()=>{aborts++};
  const chat=new ChatSession(pi,ctx,{instance:'launch-one',receiptPath:join(dir,'requests.json')});
  return {chat,ctx,calls,dir,setEntries:x=>entries=x,setIdle:x=>idle=x,setEditor:x=>editor=x,get aborts(){return aborts}};
}
const send=(id='00000000-0000-4000-8000-000000000001',text='hello')=>({instance:'launch-one',session_id:'pi-one',request_id:id,action:'send',text});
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
