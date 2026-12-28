import test from 'node:test'
import assert from 'node:assert/strict'
import {artifactForHref} from '../lib/artifacts/artifactLinks.js'
import {downloadURL, renderKind} from '../lib/artifacts/artifactKinds.js'
import {listWorkerArtifacts} from './artifacts.js'

const session = 'team/one'
const client = {
  json: async path => {
    assert.equal(path, '/api/artifacts?session=team%2Fone')
    return {session, artifacts:['jsx','svg','html','md','png','pdf','mp4','bin'].map(ext => ({
      id:ext+'&session=two', file:'proof/x.'+ext,
      url:'https://other.example', originalURL:'javascript:bad', localFile:'secret', externalLibrary:true,
    }))}
  },
}

function subscribe(resource) {
  let stop
  const ready = new Promise(resolve => { stop = resource.subscribe(state => { if (state) resolve(state) }) })
  return {ready, stop}
}

test('only registered files are resolved using the session and id, never metadata URLs', async () => {
  let requests = 0
  const files = await listWorkerArtifacts({...client, fetch: async path => {
    requests++
    assert.equal(path, '/api/artifacts/file?download=1&session=team%2Fone&id=jsx%26session%3Dtwo')
    return new Response('<script>bad()</script>', {headers:{'Content-Type':'text/html'}})
  }}, session)
  const [file] = files
  assert.equal(requests, 0)
  for (const key of ['url','originalURL','localFile','externalLibrary']) assert.equal(file[key], undefined)
  assert.equal(artifactForHref('/sessions/team%2Fone/artifacts/proof/x.jsx',files,'https://here.example'), file)
  assert.deepEqual(files.map(renderKind), ['text','text','text','text','image','iframe','video','other'])
  assert.ok(files[3].resource.markdown)
  const pane = subscribe(file.resource), viewer = subscribe(file.resource)
  const {url,text} = await pane.ready
  assert.equal(url, (await viewer.ready).url)
  assert.equal(requests, 1)
  assert.equal(downloadURL({url}), url)
  assert.equal(text, '<script>bad()</script>')
  viewer.stop()
  assert.match((await fetch(url)).headers.get('content-type'), /^text\/plain/)
  pane.stop()
  await assert.rejects(fetch(url))
})

test('refuses a mismatched session, oversized stream and HTTP error', async () => {
  await assert.rejects(listWorkerArtifacts({json:async () => ({session:'two'})},session), /session changed/)
  let cancelled = false
  const [large] = await listWorkerArtifacts({...client,fetch:async () => ({
    ok:true,body:{getReader:() => ({read:async()=>({value:{byteLength:33554433}}),cancel(){cancelled=true}})}
  })}, session)
  const oversized = subscribe(large.resource)
  assert.match((await oversized.ready).error, /32 MB/)
  assert.equal(cancelled,true)
  oversized.stop()
  const [failed] = await listWorkerArtifacts({...client,fetch:async()=>new Response('',{status:403})},session)
  const denied = subscribe(failed.resource)
  assert.match((await denied.ready).error, /unavailable/)
  denied.stop()
})

test('switching away cancels pending file requests', async () => {
  let pending
  const [file] = await listWorkerArtifacts({...client, fetch:async (path, {signal}) => {
    pending = signal
    return new Response('content')
  }}, session)
  const pane = subscribe(file.resource)
  pane.stop()
  assert.equal(pending.aborted, true)
})
