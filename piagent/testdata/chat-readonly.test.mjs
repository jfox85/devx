import {test} from 'node:test';
import assert from 'node:assert/strict';
import {registerManagedReadState} from '../bridge/devx-bridge.ts';
const identity={agent_id:'pa_123456789abc',launch_nonce:'nonce',pane_id:'%1'};
const state=()=>({...identity,mode:'active',pi_session_id:'pi-session',live_pi_session_id:'pi-session',lease:{holder:'managed',generation:4},current_task:'pt_task'});
function fixture(read=state){let handler,unsubscribed=false;const off=registerManagedReadState({events:{on:(channel,fn)=>{assert.equal(channel,'devx:managed:read-state');handler=fn;return()=>{unsubscribed=true}}}},identity,read);return{call:request=>new Promise(resolve=>handler({...identity,pi_session_id:'pi-session',...request,respond:resolve})),off,get unsubscribed(){return unsubscribed}}}
test('read-only broker copies current lease and cannot mutate or release it',async()=>{const original=state(),f=fixture(()=>original),reply=await f.call();assert.equal(reply.ok,true);assert.equal(reply.read_only,true);assert.deepEqual(reply.lease,{holder:'managed',generation:4});reply.lease.holder='human';assert.equal(original.lease.holder,'managed');f.off();assert.equal(f.unsubscribed,true)});
test('stale launch, pane and Pi session are denied',async()=>{const f=fixture();for(const change of [{launch_nonce:'old'},{pane_id:'%2'},{pi_session_id:'other'},{agent_id:'pa_wrong'}])assert.equal((await f.call(change)).ok,false)});
test('fenced/stopped process, changed session and unreadable state fail closed',async()=>{for(const read of [()=>({...state(),mode:'fenced'}),()=>({...state(),mode:'stopped'}),()=>({...state(),live_pi_session_id:'new'}),()=>{throw Error('secret path')}]){const reply=await fixture(read).call();assert.equal(reply.ok,false);assert.equal(reply.read_only,true);assert.ok(!JSON.stringify(reply).includes('secret path'))}});
test('older fixture API without event bus remains compatible',()=>{assert.equal(registerManagedReadState({},identity,state),undefined)});
