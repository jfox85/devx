import {test} from 'node:test';
import assert from 'node:assert/strict';
import {randomUUID} from 'node:crypto';
import {SubagentObserver} from './subagents.mjs';

const sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
async function waitFor(predicate){
 const deadline=Date.now()+2000;
 while(!predicate()){assert.ok(Date.now()<deadline,'timed out waiting for observer state');await sleep(5)}
}
function fixture(t){
 const listeners=new Map(),requests=[],changes=[];let session='parent-one',provider;
 const events={on(name,callback){const set=listeners.get(name)??new Set();set.add(callback);listeners.set(name,set);return()=>{set.delete(callback);if(!set.size)listeners.delete(name)}},emit(name,value){for(const callback of [...(listeners.get(name)??[])])callback(value)}};
 const ctx={sessionManager:{getSessionId:()=>session,getBranch:()=>[]}};
 const ping={version:1,session:{sessionId:'parent-one'},capabilities:{fleetStatus:{version:1},asyncStatusSnapshot:{version:1}},events:{jobsChanged:'subagent:jobs-changed',asyncStarted:'subagent:async-started',childStatus:'subagent:child-status',asyncComplete:'subagent:async-complete',processTerminal:'subagent:process-terminal'}};
 let data={fleet:{version:1,entries:[],totalActive:0,omitted:0},asyncSnapshot:{version:1,kind:'pi-subagents.async-status-snapshot',runs:[]}};
 events.on('subagents:rpc:v1:request',request=>{requests.push(request);provider?.(request)});
 const reply=(request,value)=>events.emit('subagents:rpc:v1:reply:'+request.requestId,{version:1,requestId:request.requestId,method:request.method,success:true,data:value});
 provider=request=>queueMicrotask(()=>reply(request,request.method==='ping'?ping:data));
 const observer=new SubagentObserver({events},{getContext:()=>ctx,onChange:value=>changes.push(value),randomId:randomUUID,timeoutMs:25,coalesceMs:5});t.after(()=>observer.dispose());
 return{observer,events,ctx,ping,requests,changes,listeners,reply,setSession:value=>session=value,setData:value=>data=value,setProvider:value=>provider=value};
}
const asyncData=(state='running')=>({fleet:{version:1,entries:[{key:'opaque-one',agent:'reviewer'}],totalActive:1,omitted:0},asyncSnapshot:{version:1,kind:'pi-subagents.async-status-snapshot',runs:[{id:'run-one',kind:'subagent',label:'Review the patch',agent:'reviewer',state,model:'faux/one',startedAt:1700000000000,activity:{state:'active_long_running',currentTool:'read'},progressText:'Checking changes',thinking:'PRIVATE REASONING',sessionFile:'/private/secret.json',currentToolArgs:'SECRET ARGS'}]}});
test('public ping/status snapshots expose only bounded display data and no controls',async t=>{
 const f=fixture(t);f.setData(asyncData());f.observer.start(f.ctx);await sleep(10);const view=f.observer.snapshot();
 assert.equal(view.available,true);assert.equal(view.state,'live');assert.equal(view.active_count,1);assert.equal(view.items[0].agent,'reviewer');assert.equal(view.items[0].current_tool,'read');assert.equal(view.items[0].started_at,'2023-11-14T22:13:20.000Z');
 assert.ok(!JSON.stringify(view).includes('PRIVATE'));assert.ok(!JSON.stringify(view).includes('SECRET'));assert.ok(!JSON.stringify(view).includes('/private'));assert.ok(!JSON.stringify(view).includes('run-one'));
 assert.deepEqual(f.requests.map(request=>request.method),['ping','status']);assert.ok(f.requests.every(request=>JSON.stringify(request.params)==='{}'));
});
test('timeouts preserve stale running evidence and late previous-session replies cannot apply',async t=>{
 const f=fixture(t);f.setData(asyncData());f.observer.start(f.ctx);await sleep(10);
 f.setProvider(request=>{if(request.method==='ping')f.reply(request,f.ping)});f.events.emit('subagent:jobs-changed',{});await waitFor(()=>f.observer.snapshot().state==='stale');
 assert.equal(f.observer.snapshot().state,'stale');assert.equal(f.observer.snapshot().items[0].status,'running');
 let held;f.setProvider(request=>{held=request});f.observer.refresh();await sleep(1);f.setSession('other-parent');f.reply(held,f.ping);await sleep(30);assert.deepEqual(f.observer.snapshot().items,[]);assert.equal(f.observer.snapshot().state,'unavailable');
});
test('wrong publisher session and missing structured capabilities are unavailable, not fake empty live',async t=>{
 const f=fixture(t);f.ping.session.sessionId='other-parent';f.observer.start(f.ctx);await sleep(10);assert.equal(f.observer.snapshot().state,'unavailable');assert.equal(f.requests.filter(request=>request.method==='status').length,0);
 const g=fixture(t);g.ping.capabilities={status:true};g.observer.start(g.ctx);await sleep(10);assert.equal(g.observer.snapshot().available,false);assert.equal(g.observer.snapshot().state,'unavailable');
});
test('event bursts coalesce and an event during a read schedules one trailing refresh',async t=>{
 const f=fixture(t);f.observer.start(f.ctx);await sleep(10);let held;
 f.setProvider(request=>{if(request.method==='ping')f.reply(request,f.ping);else if(!held)held=request;else f.reply(request,asyncData())});
 f.events.emit('subagent:jobs-changed',{});await sleep(2);for(let i=0;i<30;i++)f.events.emit('subagent:child-status',{});f.reply(held,asyncData());await sleep(20);
 assert.equal(f.requests.filter(request=>request.method==='status').length,3);
});
test('foreground execution progress and final results correlate stable indices without reasoning',t=>{
 const f=fixture(t);f.observer.sessionId='parent-one';
 f.observer.observe('tool_execution_start',{toolName:'subagent',toolCallId:'tool-one',args:{agent:'reviewer'}});
 f.observer.observe('tool_execution_update',{toolCallId:'tool-one',partialResult:{details:{mode:'parallel',runId:'fg-one',progress:[{index:7,agent:'reviewer',status:'running',task:'Review',currentTool:'bash',progressText:'Running tests',recentOutput:['PRIVATE']}],results:[{index:7,agent:'reviewer',exitCode:0,messages:[{content:[{type:'thinking',thinking:'PRIVATE'}]}]}]}}});
 const before=f.observer.snapshot();assert.equal(before.items[0].status,'running');assert.equal(before.items[0].current_tool,'bash');assert.ok(!JSON.stringify(before).includes('PRIVATE'));
 f.observer.observe('tool_execution_end',{toolCallId:'tool-one',result:{details:{mode:'parallel',runId:'fg-one',results:[{index:7,agent:'reviewer',task:'Review',exitCode:0}],progress:[{index:7,agent:'reviewer',status:'running'}]}}});
 const after=f.observer.snapshot();assert.equal(after.items[0].id,before.items[0].id);assert.equal(after.items[0].status,'completed');
});
test('status/management tool endings never pretend child completion; history reconstructs real results',t=>{
 const f=fixture(t);f.observer.sessionId='parent-one';f.observer.observe('tool_execution_end',{toolName:'subagent',toolCallId:'status',result:{details:{mode:'management',runId:'fg',results:[{index:0,agent:'reviewer',exitCode:0}]}}});assert.deepEqual(f.observer.snapshot().items,[]);
 f.observer.hydrate([{type:'message',message:{role:'toolResult',toolName:'subagent',toolCallId:'fg',details:{mode:'single',runId:'history-run',results:[{index:0,agent:'tester',task:'Test changes',exitCode:1,sessionFile:'/SECRET'}]}}},{type:'custom_message',customType:'subagent-notify',details:{runs:[{runId:'async-done',agent:'reviewer',status:'completed',asyncDir:'/SECRET'}]}}]);
 const view=f.observer.snapshot();assert.equal(view.items.length,2);assert.ok(view.items.some(item=>item.status==='failed'));assert.ok(view.items.some(item=>item.status==='completed'));assert.ok(!JSON.stringify(view).includes('SECRET'));
});
test('opaque fleet fallback is not duplicated with detailed children and preserves overflow',async t=>{
 const f=fixture(t),data=asyncData();data.fleet.totalActive=8;data.fleet.omitted=6;f.setData(data);f.observer.start(f.ctx);await sleep(10);const view=f.observer.snapshot();assert.equal(view.items.length,1);assert.equal(view.active_count,8);assert.equal(view.omitted,7);
});
test('dispose removes event and reply subscriptions and prevents trailing refreshes',async t=>{
 const f=fixture(t);f.setProvider(()=>{});f.observer.start(f.ctx);assert.ok([...f.listeners.keys()].some(name=>name.startsWith('subagents:rpc:v1:reply:')));f.observer.dispose();await sleep(5);
 assert.deepEqual([...f.listeners.keys()],['subagents:rpc:v1:request']);const before=f.requests.length;f.events.emit('subagents:rpc:v1:ready',f.ping);await sleep(10);assert.equal(f.requests.length,before);
});
test('actual async single-run root plus step projects one child and bounds output',async t=>{
 const f=fixture(t),data=asyncData();data.asyncSnapshot.runs[0].children=[{id:'step:0',kind:'step',label:'Reviewer',agent:'reviewer',state:'running',progressText:'x'.repeat(20000)}];f.setData(data);f.observer.start(f.ctx);await sleep(10);assert.equal(f.observer.snapshot().items.length,1);assert.equal(f.observer.snapshot().items[0].progress.length,512);
});
test('malformed fleet counts are not fabricated as an authoritative live zero',async t=>{
 const f=fixture(t);f.setData({fleet:{version:1,entries:[{key:'one',agent:'reviewer'}]}});f.observer.start(f.ctx);await sleep(10);assert.equal(f.observer.snapshot().state,'unavailable');assert.equal(f.observer.snapshot().available,false);
});
test('completed async status and completion notice reconcile to one record',async t=>{
 const f=fixture(t),data=asyncData('complete');data.fleet={version:1,entries:[],totalActive:0,omitted:0};f.setData(data);f.observer.start(f.ctx);await sleep(10);f.observer.notification({customType:'subagent-notify',details:{runs:[{runId:'run-one',agent:'reviewer',status:'completed'}]}});assert.equal(f.observer.snapshot().items.length,1);
});
test('a parent completion never marks an independently active nested subagent completed',async t=>{
 const f=fixture(t),data=asyncData('complete');data.asyncSnapshot.runs[0].children=[{id:'nested-active',kind:'subagent',label:'Nested checker',agent:'tester',state:'running'}];f.setData(data);f.observer.start(f.ctx);await sleep(10);f.observer.notification({customType:'subagent-notify',details:{runs:[{runId:'run-one',agent:'reviewer',status:'completed'}]}});
 const rows=f.observer.snapshot().items;assert.equal(rows.length,2);assert.equal(rows.find(row=>row.agent==='tester').status,'running');assert.equal(rows.find(row=>row.agent==='reviewer').status,'completed');
});
test('omitted foreground indices become unknown rather than running forever or falsely completed',t=>{
 const f=fixture(t);f.observer.sessionId='parent-one';f.observer.details({mode:'parallel',runId:'run',progress:[{index:0,agent:'one',status:'running'},{index:1,agent:'two',status:'running'}]},'tool',false);
 f.observer.details({mode:'parallel',runId:'run',results:[{index:0,agent:'one',exitCode:0}]},'tool',true);
 const rows=f.observer.snapshot().items;assert.equal(rows.find(row=>row.agent==='one').status,'completed');assert.equal(rows.find(row=>row.agent==='two').status,'unknown');assert.equal(f.observer.snapshot().active_count,0);
});
test('a partly valid status never keeps an old projection labeled live',async t=>{
 const f=fixture(t),first=asyncData();first.fleet.totalActive=8;f.setData(first);f.observer.start(f.ctx);await sleep(10);assert.equal(f.observer.snapshot().active_count,8);
 f.setData({...asyncData(),fleet:{version:1,entries:[]}});await f.observer.refresh();assert.equal(f.observer.snapshot().active_count,1);
 f.setData({fleet:{version:1,entries:[],totalActive:0,omitted:0},asyncSnapshot:{version:1,kind:'wrong',runs:[]}});await f.observer.refresh();assert.equal(f.observer.snapshot().active_count,0);assert.deepEqual(f.observer.snapshot().items,[]);
});
test('fresh foreground progress is visible while the public fleet snapshot still lags',async t=>{
 const f=fixture(t);f.observer.start(f.ctx);await sleep(10);f.observer.details({mode:'single',runId:'live',progress:[{index:0,agent:'reviewer',status:'running'}]},'tool',false);assert.equal(f.observer.snapshot().active_count,1);
 f.observer.observe('agent_settled',{});assert.equal(f.observer.snapshot().items[0].status,'unknown');assert.equal(f.observer.snapshot().active_count,0);
});
