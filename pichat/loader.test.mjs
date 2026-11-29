import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync,mkdirSync,writeFileSync,rmSync,chmodSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {createHash} from 'node:crypto';
import loadBridge from './loader.mjs';
const unixRuntime={skip:process.platform==='win32'?'runtime activation requires POSIX private ownership and permissions':false};

const source=label=>`export default async function(pi){
const f=pi.fixture;f.prepares.push(${JSON.stringify(label)});
if(f.prepareBlock)await f.prepareBlock(${JSON.stringify(label)});
if(f.failFactory===${JSON.stringify(label)})throw Error('factory failed');
const lifecycle={updateState:()=>({ready:f.ready,reason:'busy fixture'}),setUpdateStatus:s=>f.statuses.push(s),shutdown:async()=>{f.log.push('stop:'+${JSON.stringify(label)});if(f.shutdownBlock)await f.shutdownBlock(${JSON.stringify(label)});},start:async ctx=>{f.log.push('start:'+${JSON.stringify(label)});if(f.failStart===${JSON.stringify(label)})throw Error('start failed');}};
pi.on('session_start',(_e,ctx)=>lifecycle.start(ctx));pi.on('input',e=>f.inputs.push([${JSON.stringify(label)},e.text]));pi.on('session_shutdown',()=>lifecycle.shutdown());pi.registerCommand('devx-chat-dispatch',{description:'private dispatcher',handler:()=>f.commands.push(${JSON.stringify(label)})});return lifecycle;}`;
function fixture(t){
 const dir=mkdtempSync(join(tmpdir(),'devx-loader-'));mkdirSync(join(dir,'versions'),{mode:0o700});
 const fixture={ready:true,log:[],inputs:[],commands:[],statuses:[],prepares:[]},listeners=new Map(),commands=new Map(),registrations=[];
 const pi={fixture,on(name,callback){const handlers=listeners.get(name)??[];handlers.push(callback);listeners.set(name,handlers);return()=>handlers.splice(handlers.indexOf(callback),1)},registerCommand(name,options){registrations.push(name);commands.set(name,options)}};
 const ctx={mode:'tui',sessionManager:{getSessionId:()=> 'native-pi-session'}};
 const emit=async(name,event={})=>{for(const fn of [...(listeners.get(name)??[])])await fn(event,ctx)};
 const publish=(label,code=source(label))=>{const version=createHash('sha256').update(code).digest('hex');writeFileSync(join(dir,'versions',version+'.mjs'),code,{mode:0o600});writeFileSync(join(dir,'current.json'),JSON.stringify({protocol:1,version,file:version+'.mjs'}),{mode:0o600});return version};
 t.after(()=>rmSync(dir,{recursive:true,force:true}));
 return{dir,fixture,pi,ctx,emit,publish,listeners,commands,registrations};
}
async function start(t,f){const handle=await loadBridge(f.pi,{directory:f.dir,pollIntervalMs:100000});t.after(()=>handle.shutdown());await f.emit('session_start');return handle}
test('safe swaps keep one native listener/dispatcher and change only bridge delegates',unixRuntime,async t=>{
 const f=fixture(t),old=f.publish('old'),handle=await start(t,f),next=f.publish('new');
 assert.equal(await handle.pollOnce(),true);assert.equal(handle.status.state,'current');assert.equal(handle.status.current_version,next);
 await f.emit('input',{text:'native input'});await f.commands.get('devx-chat-dispatch').handler();
 assert.deepEqual(f.fixture.inputs,[['new','native input']]);assert.deepEqual(f.fixture.commands,['new']);assert.deepEqual(f.registrations,['devx-chat-dispatch']);
 for(const callbacks of f.listeners.values())assert.equal(callbacks.length,1);
 assert.deepEqual(f.fixture.log,['start:old','stop:old','start:new']);assert.notEqual(old,next);
});
test('busy and in-flight preparation gates defer without disposing the active bridge',unixRuntime,async t=>{
 const f=fixture(t);f.publish('old');const handle=await start(t,f);f.publish('new');f.fixture.ready=false;
 assert.equal(await handle.pollOnce(),false);assert.equal(handle.status.state,'waiting');assert.deepEqual(f.fixture.log,['start:old']);
 f.fixture.ready=true;let release;f.fixture.prepareBlock=()=>new Promise(resolve=>release=resolve);
 const polling=handle.pollOnce();while(!release)await new Promise(resolve=>setTimeout(resolve,1));f.fixture.ready=false;release();await polling;
 assert.equal(handle.status.state,'waiting');assert.equal(f.fixture.log.includes('stop:old'),false);await f.emit('input',{text:'still native'});assert.deepEqual(f.fixture.inputs,[['old','still native']]);
});
test('bad hash or writable runtime files cannot replace the current bridge',unixRuntime,async t=>{
 const f=fixture(t);f.publish('old');const handle=await start(t,f),next=f.publish('new');
 writeFileSync(join(f.dir,'versions',next+'.mjs'),'tampered');assert.equal(await handle.pollOnce(),false);assert.equal(handle.status.state,'error');
 f.publish('new');chmodSync(join(f.dir,'versions',next+'.mjs'),0o666);assert.equal(await handle.pollOnce(),false);assert.match(handle.status.reason,/owner-controlled/);assert.deepEqual(f.fixture.log,['start:old']);
});
test('failed factory retains old delegates and is never retried for the same hash',unixRuntime,async t=>{
 const f=fixture(t);f.publish('old');const handle=await start(t,f);f.fixture.failFactory='bad';f.publish('bad');
 assert.equal(await handle.pollOnce(),false);assert.equal(await handle.pollOnce(),false);assert.equal(f.fixture.prepares.filter(label=>label==='bad').length,1);assert.deepEqual(f.fixture.log,['start:old']);
 await f.emit('input',{text:'safe'});assert.deepEqual(f.fixture.inputs,[['old','safe']]);
});
test('failed activation recreates the old bridge with no duplicate commands or listeners',unixRuntime,async t=>{
 const f=fixture(t),version=f.publish('old'),handle=await start(t,f);f.fixture.failStart='bad';f.publish('bad');
 assert.equal(await handle.pollOnce(),false);assert.equal(handle.status.state,'error');assert.equal(handle.status.current_version,version);
 await f.emit('input',{text:'after rollback'});assert.deepEqual(f.fixture.inputs,[['old','after rollback']]);assert.deepEqual(f.registrations,['devx-chat-dispatch']);
 assert.deepEqual(f.fixture.log,['start:old','stop:old','start:bad','stop:bad','start:old']);
});
test('events arriving during bridge socket replacement are delivered once to the replacement',unixRuntime,async t=>{
 const f=fixture(t);f.publish('old');const handle=await start(t,f);f.publish('new');let release;
 f.fixture.shutdownBlock=label=>label==='old'?new Promise(resolve=>release=resolve):undefined;
 const polling=handle.pollOnce();while(!release)await new Promise(resolve=>setTimeout(resolve,1));await f.emit('input',{text:'arrived during swap'});release();await polling;
 assert.deepEqual(f.fixture.inputs,[['new','arrived during swap']]);f.fixture.shutdownBlock=null;
});
test('only one poll may prepare or activate a candidate at a time',unixRuntime,async t=>{
 const f=fixture(t);f.publish('old');const handle=await start(t,f);f.publish('new');let release;
 f.fixture.prepareBlock=()=>new Promise(resolve=>release=resolve);const first=handle.pollOnce();while(!release)await new Promise(resolve=>setTimeout(resolve,1));assert.equal(await handle.pollOnce(),false);release();await first;assert.equal(f.fixture.prepares.filter(label=>label==='new').length,1);f.fixture.prepareBlock=null;
});
test('candidate factories cannot submit model input or mutate Pi before activation',unixRuntime,async t=>{
 const f=fixture(t);f.fixture.modelInputs=[];f.pi.sendUserMessage=text=>f.fixture.modelInputs.push(text);f.publish('old');const handle=await start(t,f);
 f.publish('bad',`export default async pi=>{pi.sendUserMessage('must never be submitted');throw Error('candidate failed')}`);
 assert.equal(await handle.pollOnce(),false);assert.deepEqual(f.fixture.modelInputs,[]);assert.deepEqual(f.fixture.log,['start:old']);
});
test('a publication superseded during preparation is not activated',unixRuntime,async t=>{
 const f=fixture(t),old=f.publish('old'),handle=await start(t,f);f.publish('intermediate');let release;
 f.fixture.prepareBlock=()=>new Promise(resolve=>release=resolve);const polling=handle.pollOnce();while(!release)await new Promise(resolve=>setTimeout(resolve,1));const latest=f.publish('latest');release();assert.equal(await polling,false);
 assert.equal(handle.status.current_version,old);assert.equal(handle.status.available_version,latest);assert.equal(f.fixture.log.includes('stop:old'),false);f.fixture.prepareBlock=null;assert.equal(await handle.pollOnce(),true);assert.equal(handle.status.current_version,latest);
});

test('Windows fails closed before activating a non-POSIX-private runtime',{skip:process.platform!=='win32'?'Windows-only runtime privacy contract':false},async t=>{
 const f=fixture(t);f.publish('must-not-run');
 await assert.rejects(loadBridge(f.pi,{directory:f.dir,pollIntervalMs:100000}),/owner-controlled/);
 assert.deepEqual(f.fixture.prepares,[]);
});
