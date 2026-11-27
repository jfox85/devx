import { test } from 'node:test'
import assert from 'node:assert/strict'
import { piChatFetch, PiChatEventSource } from './piChatTransport.js'

test('native Pi requests preserve JSON bodies and fixed operation identity', async () => {
 const calls=[]
 globalThis.window={__DEVX_DESKTOP:{},go:{main:{Host:{PiChatRequest:async arg=>{calls.push(arg);return {status:200,body:'{"ok":true}'}}}}}}
 try{
  const response=await piChatFetch('/api/pi-chat/commands?name=preview&window=2',{method:'POST',body:'{"action":"send","text":"hello"}'})
  assert.deepEqual(await response.json(),{ok:true})
  assert.deepEqual(calls[0],{operation:'command',session:'preview',window:2,payload:'{"action":"send","text":"hello"}'})
  await piChatFetch('/api/pi-chat/history?name=preview&window=2&instance=one&before=entry&limit=30')
  assert.equal(calls[1].operation,'history');assert.equal(calls[1].before,'entry');assert.equal(calls[1].limit,30)
 }finally{delete globalThis.window}
})

test('native streams deliver only their own events and cancel late subscriptions', async()=>{
 const events=new EventTarget();let release;const stopped=[]
 const host={PiChatSubscribe:()=>new Promise(r=>release=r),PiChatUnsubscribe:async id=>stopped.push(id)}
 globalThis.window={__DEVX_DESKTOP:{},go:{main:{Host:host}},addEventListener:events.addEventListener.bind(events),removeEventListener:events.removeEventListener.bind(events),EventSource:class{}}
 try{
  const stream=new PiChatEventSource('/api/pi-chat/events?name=preview&window=0&instance=one')
  const received=[];stream.addEventListener('snapshot',event=>received.push(event.data))
  await Promise.resolve();await Promise.resolve()
  const event=new Event('devx:pi-chat');event.detail={id:stream.id,type:'snapshot',data:'{"revision":1}'};events.dispatchEvent(event)
  assert.deepEqual(received,['{"revision":1}'])
  stream.close();release();await Promise.resolve();await Promise.resolve()
  events.dispatchEvent(event);assert.equal(received.length,1);assert.ok(stopped.length>=1)
 }finally{delete globalThis.window}
})

test('native abort rejects without treating a late command reply as a new request',async()=>{
 let finish;let calls=0
 globalThis.window={__DEVX_DESKTOP:{},go:{main:{Host:{PiChatRequest:()=>{calls++;return new Promise(r=>finish=r)}}}}}
 try{
  const controller=new AbortController()
  const response=piChatFetch('/api/pi-chat/commands?name=preview&window=0',{method:'POST',body:'{}',signal:controller.signal})
  await Promise.resolve();controller.abort()
  await assert.rejects(response,{name:'AbortError'})
  finish({status:200,body:'{}'});assert.equal(calls,1)
 }finally{delete globalThis.window}
})

test('abort before native dispatch does not send a command after the view closes',async()=>{
 let calls=0
 globalThis.window={__DEVX_DESKTOP:{},go:{main:{Host:{PiChatRequest:async()=>{calls++;return {status:200,body:'{}'}}}}}}
 try{
  const controller=new AbortController()
  const response=piChatFetch('/api/pi-chat/commands?name=preview&window=0',{method:'POST',body:'{}',signal:controller.signal})
  controller.abort()
  await assert.rejects(response,{name:'AbortError'})
  await Promise.resolve();assert.equal(calls,0)
 }finally{delete globalThis.window}
})
test('native image reads preserve all identity fences without exposing an arbitrary route',async()=>{
 const calls=[];globalThis.window={__DEVX_DESKTOP:{},go:{main:{Host:{PiChatRequest:async arg=>{calls.push(arg);return{status:200,body:'{}'}}}}}};try{await piChatFetch('/api/pi-chat/image?name=preview&window=2&instance=one&session_id=pi-one&history_generation=3&message_id=live%3A1&index=0');assert.deepEqual(calls[0],{operation:'image',session:'preview',window:2,instance:'one',session_id:'pi-one',history_generation:3,message_id:'live:1',index:0})}finally{delete globalThis.window}
});
