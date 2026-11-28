import { test } from 'node:test'
import assert from 'node:assert/strict'
import { artifactForHref, artifactReferences } from './artifactLinks.js'
const origin='https://devx.example', a={id:'1',url:'/sessions/one/artifacts/screen.png'}
test('registered artifact links match absolute/relative URL and fragment',()=>{
 for(const href of [a.url,origin+a.url,origin+a.url+'#details']) assert.equal(artifactForHref(href,[a],origin),a)
})
test('external lookalikes and unregistered paths remain normal links',()=>{
 for(const href of ['https://elsewhere.example'+a.url,'javascript:alert(1)','/sessions/two/artifacts/screen.png',a.url+'?download=1','bad']) assert.equal(artifactForHref(href,[a],origin),null)
})

const screenshot={id:'shot',file:'screens/login.png',path:'.artifacts/screens/login.png'}
const report={id:'report',file:'report.html',path:'.artifacts/report.html'}
const registered=[screenshot,report]
test('registered local paths match relative, inline-code and markdown destinations',()=>{
 for(const text of ['See `.artifacts/screens/login.png`.', '[Screenshot](.artifacts/screens/login.png)', './.artifacts/screens/login.png', 'screens/login.png', 'Look: .artifacts/screens/login.png, then continue.']) {
  assert.deepEqual(artifactReferences(text,registered),[screenshot],text)
 }
 assert.deepEqual(artifactReferences('.artifacts/report.html',registered),[report])
})
test('local references are deduplicated in first-reference order',()=>{
 assert.deepEqual(artifactReferences('.artifacts/report.html then .artifacts/screens/login.png and `.artifacts/report.html`',registered),[report,screenshot])
})
test('unregistered names, prefixes, suffixes, URLs and traversal never create artifact cards',()=>{
 for(const text of ['/Users/jfox/devx/.artifacts/screens/login.png','/Users/jfox/other/.artifacts/screens/login.png','https:[.artifacts/screens/login.png]','login.png','report.html','other/screens/login.png','x.artifacts/screens/login.png','.artifacts/screens/login.png.bak','.artifacts/screens/login.png/more','.artifacts/screens/login.png?download=1','.artifacts/screens/login.png#x','https://evil.example/.artifacts/screens/login.png','https://evil.example/screens/login.png','https://evil.example/[.artifacts/screens/login.png]','[external](https://evil.example/.artifacts/screens/login.png)','file:///Users/me/.artifacts/screens/login.png','../.artifacts/screens/login.png','/Users/me/../devx/.artifacts/screens/login.png','/Users/me/.artifacts/../.artifacts/screens/login.png','.artifacts/screens/../screens/login.png','.artifacts/screens%2flogin.png','prefix/.artifacts/screens/login.png','.artifacts/screens/login.png_suffix','not/screens/login.png']) {
  assert.deepEqual(artifactReferences(text,registered),[],text)
 }
})
test('invalid metadata and non-string content are ignored',()=>{
 assert.deepEqual(artifactReferences(null,registered),[])
 assert.deepEqual(artifactReferences('.artifacts/a.png',[{file:'../a.png'},{file:'/a.png'},{file:'a.png/../b.png'}]),[])
 assert.deepEqual(artifactReferences('.artifacts/report.html',null),[])
})
