import test from 'node:test'
import assert from 'node:assert/strict'
import {readDirectory} from './directory.js'
import {sessionBucket, filterSessions} from './sessionOrdering.js'

test('managed sidebar keeps same-name sessions distinct and honors owner state by worker', async t=>{
  const sid='si_'+'a'.repeat(24)
  const sessions=['mac','boat'].map(worker=>({
    worker,id:worker+'~'+sid,session_id:sid,name:'shared',state:'working',online:true,
    origin:'https://'+worker+'.invalid',last_seen:new Date().toISOString(),
  }))
  const [mac,boat]=sessions.map(s=>s.id)
  t.mock.method(globalThis,'fetch',async()=>Response.json({
    sessions,availability:{[mac]:'stopped',[boat]:'chat'},
    sidebar:{[mac]:{pinned:true},[boat]:{snoozed_until:new Date(Date.now()+60000).toISOString()}},
  }))
  const rows=await readDirectory(null,undefined,true)
  assert.deepEqual(rows.map(s=>s.href),['#session='+mac,'#session='+boat])
  assert.deepEqual(rows.map(s=>sessionBucket(s)),['pinned','snoozed'])
  assert.equal(rows[0].working_since,null)
  assert.equal(filterSessions(rows,'boat')[0].availability,'chat')
  const standalone=await readDirectory('mac',undefined,false)
  assert.equal(standalone.length,1)
  assert.equal(standalone[0].snoozed_until,undefined)
  assert.match(standalone[0].href,/^https:\/\/boat\.invalid\//)
})

test('managed labels and sidebar actions belong to the online instance only',async t=>{
  const sid='si_'+'b'.repeat(24)
  const sessions=['Boat','MacBook'].map(worker=>({worker,id:worker+'~'+sid,session_id:sid,name:'shared',online:worker==='Boat',origin:'https://worker.invalid'}))
  const sidebar=Object.fromEntries(sessions.map(s=>[s.id,{display_name:'renamed',editable:true,has_routes:true,deletable:true}]))
  t.mock.method(globalThis,'fetch',async()=>Response.json({sessions,sidebar}))
  const [online,offline]=await readDirectory(null,undefined,true)
  assert.equal(online.name,'~Boat~'+sid)
  assert.equal(online.display_name,'renamed')
  assert.ok(online.editable && online.hasRoutes && online.deletable)
  assert.equal(offline.display_name,'shared')
  assert.ok(!offline.editable && !offline.deletable)
})

test('only managed offline workers keep an internal recovery link',async t=>{
  const sid='si_'+'a'.repeat(24)
  const sessions=['Boat-'+'a'.repeat(24),'MacBook'].map(worker=>({
    worker,id:worker+'~'+sid,session_id:sid,name:'paused',state:'idle',online:false,
    origin:'https://hermes.invalid',last_seen:new Date().toISOString(),
  }))
  t.mock.method(globalThis,'fetch',async()=>Response.json({sessions}))
  const rows=await readDirectory(null,undefined,true)
  assert.deepEqual(rows.map(s=>s.href),['#session='+sessions[0].id,''])
})

import {locationMatches,boatGroup} from './directory.js'
test('Boat group includes managed VMs and hides the offline original only in pilot',async t=>{
  const sid='si_'+'c'.repeat(24)
  const sessions=['Boat','Boat-'+'a'.repeat(24),'Boat-'+'b'.repeat(24),'MacBook'].map(worker=>({
    worker,id:worker+'~'+sid,session_id:sid,name:'shared',online:false,
  }))
  t.mock.method(globalThis,'fetch',async()=>Response.json({sessions}))
  const rows=await readDirectory(null,undefined,true)
  assert.equal(rows.length,3)
  assert.deepEqual(rows.filter(s=>locationMatches(boatGroup,s.worker)).map(s=>s.worker),sessions.slice(1,3).map(s=>s.worker))
  assert.equal(rows.filter(s=>locationMatches(sessions[1].worker,s.worker)).length,1)
  assert.equal((await readDirectory(null,undefined,false)).length,4)
})
