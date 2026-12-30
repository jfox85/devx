import test from 'node:test'
import assert from 'node:assert/strict'
import {WorkerClient,Events,createWorktree} from './worker.js'

test('grant single flight, cookie isolation, renewal and session switching',async t=>{
  let n=0
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    if(url==='/pilot/api/grant'){
      n++
      return Response.json({session:{name:'shared'},expires:Date.now()/1000+300,origin:'https://worker.test',token:'short'+n})
    }
    assert.equal(url,'https://worker.test/api/windows')
    assert.equal(opts.credentials,'omit')
    assert.equal(opts.redirect,'error')
    assert.equal(opts.headers.get('Authorization'),'Bearer short'+n)
    return Response.json({windows:[]})
  })
  const c=new WorkerClient('mac~si_one',assert.fail)
  await Promise.all([c.json('/api/windows'),c.json('/api/windows')])
  assert.equal(n,1)
  c.grant.expires=0
  await Promise.all([c.json('/api/windows'),c.json('/api/windows')])
  assert.equal(n,2)
  const store=new Map()
  const original=Object.getOwnPropertyDescriptor(globalThis,'sessionStorage')
  Object.defineProperty(globalThis,'sessionStorage',{configurable:true,value:{getItem:k=>store.get(k),setItem:(k,v)=>store.set(k,v)}})
  try {
    c.deps(1).sessionStorage.setItem('pending','first')
    for(const id of ['mac~si_two','boat~si_one']){
      const other=new WorkerClient(id,assert.fail)
      assert.equal(other.deps(1).sessionStorage.getItem('pending'),undefined)
    }
    assert.equal(c.deps(2).sessionStorage.getItem('pending'),undefined)
    assert.equal(c.deps(1).sessionStorage.getItem('pending'),'first')
  }finally{
    if(original)Object.defineProperty(globalThis,'sessionStorage',original)
    else delete globalThis.sessionStorage
  }
  c.close()
  await assert.rejects(c.json('/api/windows'),/Closed/)
})

test('SSE split across chunks, comments, CRLF and clean close',async ()=>{
  const data=[': ping\n\nevent: snap','shot\r\ndata: hello\r','\n\r\nevent: offline\ndata: bye\n\n']
  const response=new Response(new ReadableStream({start(c){for(const part of data)c.enqueue(new TextEncoder().encode(part));c.close()}}),{headers:{'Content-Type':'text/event-stream'}})
  const stream=new Events(async ()=>response,'/api/pi-chat/events')
  const received=[]
  await new Promise((resolve,reject)=>{
    stream.onerror=reject
    stream.addEventListener('snapshot',e=>received.push(e.data))
    stream.addEventListener('offline',e=>{received.push(e.data);stream.close();resolve()})
  })
  assert.deepEqual(received,['hello','bye'])
})

test('the same online worker can have both live and stopped sessions', async t=>{
  const {readDirectory}=await import('../lib/directory.js')
  const rows=['a','b'].map(ch=>{
    const id='si_'+ch.repeat(24)
    return {session_id:id,id:'mac~'+id,worker:'mac',online:true,origin:'https://mac.example',state:'attention'}
  })
  t.mock.method(globalThis,'fetch',async ()=>Response.json({sessions:rows,availability:{[rows[0].id]:'stopped',[rows[1].id]:'chat'}}))
  const managed=await readDirectory(null,undefined,true)
  assert.deepEqual(managed.map(row=>row.availability),['stopped','chat'])
  assert.equal(managed[0].href,'#session='+rows[0].id)
  const old=await readDirectory(null)
  assert.equal(old[0].availability,undefined)
  assert.equal(old[0].href,'https://mac.example/#session='+rows[0].id)
})

test('restore is explicit, separate from chat, and never retries a launch',async t=>{
  const session={id:'mac~si_one',name:'one',agent:'pi'}
  const grant={origin:'https://worker.test',session,canResume:true,expires:Date.now()/1000+300}
  let starts=0, changed=false
  t.mock.method(globalThis,'fetch',async(url,opts)=>{
    if(url==='/pilot/api/grant')return Response.json({...grant,token:'chat'})
    if(url==='/pilot/api/resume')return Response.json({...grant,token:'once',session:changed?{...session,name:'two'}:session})
    assert.equal(url,grant.origin+'/api/resume')
    assert.equal(opts.credentials,'omit')
    assert.equal(opts.method,'POST')
    assert.equal(opts.headers.Authorization,'Bearer once')
    starts++
    throw Error('lost response')
  })
  const client=new WorkerClient(session.id,assert.fail)
  await client.authorize()
  assert.equal(starts,0)
  await assert.rejects(client.resume(),/could not be confirmed/)
  assert.equal((await client.authorize()).token,'chat')
  changed=true
  await assert.rejects(client.resume(),/changed/)
  assert.equal(starts,1)
})

test('discovery can renew once after a 401, commands are never replayed',async t=>{
  let grants=0, reads=0, posts=0, errors=0
  t.mock.method(globalThis,'fetch',async(url,opts)=>{
    if(url==='/pilot/api/grant')return Response.json({
      token:'token'+(++grants),session:{name:'saved'},origin:'https://worker.test',expires:Date.now()/1000+300,
    })
    if(opts.method==='POST')posts++
    else if(++reads===2){
      assert.equal(opts.headers.get('Authorization'),'Bearer token2')
      return Response.json({windows:[]})
    }
    return new Response('',{status:401})
  })
  const c=new WorkerClient('mac~si_one',()=>errors++)
  assert.deepEqual(await c.json('/api/windows?name=saved'),{windows:[]})
  assert.equal(errors,0)
  assert.equal((await c.fetch('/api/pi-chat/commands?name=saved',{method:'POST'})).status,401)
  assert.equal(posts,1)
  assert.equal((await c.fetch('/api/pi-chat?name=saved')).status,401)
  assert.equal(reads,4)
  assert.equal(errors,2)
})

test('full tmux requests a separate grant with the reviewed layout and fails closed on edits',async t=>{
  const session={id:'mac~si_one',name:'one',agent:'pi'}
  const grant={origin:'https://worker.test',session,canResume:true,expires:Date.now()/1000+300}
  const calls=[]
  t.mock.method(globalThis,'fetch',async(url,opts)=>{
    calls.push(url)
    if(url==='/pilot/api/grant')return Response.json({...grant,token:'chat'})
    if(url==='/pilot/api/resume-full'){
      assert.deepEqual(JSON.parse(opts.body),{ID:session.id,Layout:'reviewed'})
      return Response.json({...grant,token:'full'})
    }
    assert.equal(opts.headers.Authorization,'Bearer full')
    assert.equal(opts.body,undefined)
    return new Response('',{status:412})
  })
  const client=new WorkerClient(session.id,assert.fail)
  await client.authorize()
  await assert.rejects(client.resume('reviewed'),/layout changed/)
  assert.deepEqual(calls,['/pilot/api/grant','/pilot/api/resume-full',grant.origin+'/api/resume-full'])
})

test('insufficient capacity never falls back to a different launch',async t=>{
  const session={id:'mac~si_one',name:'one',agent:'pi'}
  const grant={origin:'https://worker.test',session,canResume:true,expires:Date.now()/1000+300}
  let launches=0
  t.mock.method(globalThis,'fetch',async url=>{
    if(url.startsWith('/pilot/api/'))return Response.json({...grant,token:'test'})
    assert.equal(url,grant.origin+'/api/resume-full')
    launches++
    return new Response('',{status:507})
  })
  const client=new WorkerClient(session.id,assert.fail)
  await client.authorize()
  await assert.rejects(client.resume('layout'),{capacity:true})
  assert.equal(launches,1)
})

test('creation uses an isolated POST and never replays a lost response',async t=>{
  const calls=[]
  t.mock.method(globalThis,'fetch',async(url,opts)=>{
    calls.push(url)
    if(url==='/pilot/api/create'){
      assert.deepEqual(JSON.parse(opts.body),{Worker:'Boat',Project:'devx',Name:'fix'})
      return Response.json({origin:'https://boat.example',token:'one'})
    }
    assert.equal(opts.credentials,'omit')
    assert.equal(opts.headers.Authorization,'Bearer one')
    assert.equal(opts.body,undefined)
    throw Error('lost')
  })
  await assert.rejects(createWorktree('Boat','devx','fix',new AbortController().signal),/Check Sessions/)
  assert.deepEqual(calls,['/pilot/api/create','https://boat.example/api/create'])
})

test('selected harness and model are bound at grant issuance, never added to worker URL', async t => {
  const signal = new AbortController().signal
  const options = {agent:'agy-chat', model:'agy/neon', yolo:false, target:'host'}
  const id = 'MacBook~si_' + 'b'.repeat(24)
  let calls = 0
  t.mock.method(globalThis,'fetch',async (url, opts) => {
    calls++
    if (url === '/pilot/api/create') {
      assert.deepEqual(JSON.parse(opts.body), {Worker:'MacBook', Project:'devx', Name:'check', Agent:'agy-chat', Model:'agy/neon', Yolo:false})
      return Response.json({origin:'https://mac.example',token:'grant'})
    }
    assert.equal(url,'https://mac.example/api/create')
    assert.equal(opts.body,undefined)
    return Response.json({id})
  })
  assert.equal(await createWorktree('MacBook','devx','check',signal,options),id)
  await assert.rejects(createWorktree('MacBook','devx','check',signal,{...options,target:'docker'}),/host target/)
  assert.equal(calls,2)
})

test('openSession retries without tool_summary when older worker returns 400', async t => {
  const bodies = []
  t.mock.method(globalThis, 'fetch', async (url, opts) => {
    if (url === '/pilot/api/grant') {
      return Response.json({ token: 'tok', origin: 'https://old-worker.example', session: { name: 'alpha' }, expires: Date.now() / 1000 + 300 })
    }
    const body = JSON.parse(opts.body)
    bodies.push(body)
    if (body.tool_summary) return new Response('unknown field', { status: 400 })
    return Response.json({ protocol: 1, windows: [{ index: 0, name: 'pi', active: true }] })
  })
  const client = new WorkerClient('old~si_one', assert.fail)
  const opened = await client.openSession('alpha')
  assert.equal(opened.protocol, 1)
  assert.equal(bodies.length, 2)
  assert.equal(bodies[0].tool_summary, true)
  assert.equal('tool_summary' in bodies[1], false)
  // Cached origin omits tool_summary immediately on the next call.
  await client.openSession('alpha')
  assert.equal(bodies.length, 3)
  assert.equal('tool_summary' in bodies[2], false)

  // Unrelated 400 (retry also fails with 400) does not disable tool_summary.
  const otherBodies = []
  t.mock.method(globalThis, 'fetch', async (url, opts) => {
    if (url === '/pilot/api/grant') {
      return Response.json({ token: 'tok', origin: 'https://bad-req-worker.example', session: { name: 'alpha' }, expires: Date.now() / 1000 + 300 })
    }
    otherBodies.push(JSON.parse(opts.body))
    return new Response('bad request', { status: 400 })
  })
  const badClient = new WorkerClient('bad~si_one', assert.fail)
  await assert.rejects(() => badClient.openSession('alpha'), /400/)
  await assert.rejects(() => badClient.openSession('alpha'), /400/)
  assert.equal(otherBodies[0].tool_summary, true)
  assert.equal(otherBodies[2].tool_summary, true)
})
