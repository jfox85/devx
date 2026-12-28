import test from 'node:test'
import assert from 'node:assert/strict'
import {WorkerClient} from './worker.js'
import {TerminalLink} from './terminal.js'

test('terminal capability is separate and upload is scoped to the worker window',async t=>{
  const session={id:'mac~si_one',name:'chat'}
  const client=new WorkerClient(session.id,assert.fail)
  client.grant={session,origin:'https://worker.invalid',token:'chat'}
  let changed=false
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    if(url==='/pilot/api/terminal'){
      assert.deepEqual(JSON.parse(opts.body),{ID:session.id})
      return Response.json({session,origin:changed?'https://other.invalid':client.grant.origin,token:'term'})
    }
    assert.equal(opts.credentials,'omit')
    assert.equal(opts.headers.Authorization,'Bearer term')
    assert.equal(opts.method,'POST')
    assert.equal(opts.redirect,'error')
    if(url==='https://worker.invalid/api/terminal/ticket?window=%401')return Response.json({ticket:'one'})
    assert.equal(url,'https://worker.invalid/api/terminal/image?window=%401')
    assert.deepEqual([...opts.body.keys()],['image'])
    return Response.json({path:'/tmp/paste.png'})
  })
  const signal=new AbortController().signal
  const permit=await client.terminal('@1',signal)
  assert.equal(permit.url,'wss://worker.invalid/api/terminal/socket')
  assert.equal(permit.ticket,'one')
  assert.equal(await permit.upload(new Blob(['pic'])),'/tmp/paste.png')
  assert.equal(client.grant.token,'chat')
  changed=true
  await assert.rejects(client.terminal('@1',signal),/changed/)
})

test('foreground liveness blocks input, switching drops late uploads and never replays keys',async t=>{
  const previous=Object.getOwnPropertyDescriptors(globalThis)
  class Socket {
    readyState=1
    sent=[]
    send(data){this.sent.push(data)}
    close(){this.readyState=3}
  }
  Object.defineProperty(globalThis,'WebSocket',{configurable:true,value:Socket})
  Object.defineProperty(globalThis,'document',{configurable:true,value:{hidden:false}})
  t.after(()=>{
    for(const k of ['WebSocket','document']){
      if(previous[k])Object.defineProperty(globalThis,k,previous[k])
      else delete globalThis[k]
    }
  })
  let count=0,finish
  const client={terminal:async()=>({ticket:'t'+(++count),upload:()=>new Promise(resolve=>finish=resolve)})}
  const link=new TerminalLink(client,'@1',{size:()=>({columns:80,rows:24}),status:()=>{},reset:()=>{},write:assert.fail,paste:assert.fail})
  t.after(()=>link.stop())
  await link.connect()
  const old=link.socket
  old.onopen()
  assert.equal(old.sent[0],'t1')
  assert.equal(link.input([1]),false)
  old.onmessage({data:'ready'})
  assert.equal(link.input([2]),true)
  link.visibility()
  assert.equal(old.sent.at(-1),'ping')
  assert.equal(link.input([3]),false)
  old.onmessage({data:'pong'})
  assert.equal(link.input([4]),true)
  const pending=link.upload('a')
  old.onclose()
  assert.equal(link.input([5]),false)
  await link.connect()
  link.socket.onopen()
  link.socket.onmessage({data:'ready'})
  old.onmessage({data:new ArrayBuffer(1)})
  finish('/tmp/old.png')
  await pending
  assert.equal(link.socket.sent[0],'t2')
  assert.equal(link.socket.sent.some(Array.isArray),false)
})
