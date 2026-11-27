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
