import { test } from 'node:test'
import assert from 'node:assert/strict'
import { artifactForHref } from './artifactLinks.js'
const origin='https://devx.example', a={id:'1',url:'/sessions/one/artifacts/screen.png'}
test('registered artifact links match absolute/relative URL and fragment',()=>{
 for(const href of [a.url,origin+a.url,origin+a.url+'#details']) assert.equal(artifactForHref(href,[a],origin),a)
})
test('external lookalikes and unregistered paths remain normal links',()=>{
 for(const href of ['https://elsewhere.example'+a.url,'javascript:alert(1)','/sessions/two/artifacts/screen.png',a.url+'?download=1','bad']) assert.equal(artifactForHref(href,[a],origin),null)
})
