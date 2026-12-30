import test from 'node:test'
import assert from 'node:assert/strict'
import {queueBoat} from './boat.js'

const request='1234567890abcdef1234567890abcdef'
const worker='Boat-'+request.slice(0,24)
const lease=State=>({Worker:worker,Project:'devx',State,Deadline:12345})
test('a lost acknowledgment recovers the same job without provisioning twice',async()=>{
  const input={Worker:'new-boat',Request:request,Project:'devx',Name:'test',Prompt:'abc'}
  const calls=[]
  const job={Worker:worker,Request:request,Project:'devx',Name:'test'}
  const api=async(route,data)=>{
    calls.push(route)
    if(data)throw Error('lost reply')
    return [job]
  }
  assert.equal(await queueBoat(input,api),job)
  assert.deepEqual(calls,['boat/jobs','boat/jobs'])
  await assert.rejects(queueBoat({...input,Name:'different'},api),/unconfirmed/)
})

import {restoreVM} from './boat.js'
test('restore waits for the same worker and never creates a replacement',async()=>{
  const calls=[]
  await restoreVM(worker,()=>{},async(route,body)=>{
    calls.push(route)
    if (body) { assert.deepEqual(body,{Worker:worker}); throw Error('lost') }
    return [{...lease('ready'),Worker:'other'},lease(calls.length===2?'resuming':'ready')]
  },async()=>{})
  assert.deepEqual(calls,['boat/resume','boat/state','boat/state'])
  await assert.rejects(restoreVM('Boat',()=>{}),/managed snapshot/)
  await assert.rejects(restoreVM(worker,()=>{},async()=>[]),/unavailable/)
})

import {refreshBoats, leasesStore} from './boat.js'
test('refreshBoats queues one follow-up refresh when triggered during an active request',async()=>{
  const origFetch = globalThis.fetch
  let calls = 0
  let releaseFirst
  const firstGate = new Promise(resolve => { releaseFirst = resolve })
  globalThis.fetch = async (url) => {
    calls++
    if (calls === 1) {
      await firstGate
      return Response.json([{ Worker: worker, Project: 'devx', State: 'paused', Deadline: 1 }])
    }
    return Response.json([{ Worker: worker, Project: 'devx', State: 'ready', Deadline: 2 }])
  }
  try {
    const p1 = refreshBoats()
    // Second and third notifications coalesce into a single follow-up read.
    const p2 = refreshBoats()
    const p3 = refreshBoats()
    releaseFirst()
    await Promise.all([p1, p2, p3])
    // Let the follow-up fetch settle.
    await new Promise(resolve => setTimeout(resolve, 10))
    let rows = []
    const unsub = leasesStore.subscribe(v => { rows = v })
    unsub()
    assert.equal(calls, 2)
    assert.equal(rows[0]?.State, 'ready')
  } finally {
    globalThis.fetch = origFetch
  }
})
