import {test} from 'node:test'
import assert from 'node:assert/strict'
import {libraryLinks,libraryFile} from './libraryLinks.js'
test('collects response links in order, deduplicates and excludes code and lookalikes',()=>{
 const a='https://agentlibrary.croutonhq.com/team/project/a/art_one',b='https://agentlibrary.croutonhq.com/#/p/prj_a/a/art_two'
 assert.deepEqual(libraryLinks(`**[One](${a})** ${b} ${a}\n\n\`\`\`\n${a}\n\`\`\`\nhttps://agentlibrary.croutonhq.com.evil/a/b/a/art_three`).map(x=>x.href),[a,b])
 assert.equal(libraryLinks('https://user@agentlibrary.croutonhq.com/a/b/a/art_three').length,0)
})
test('builds same origin metadata URLs and markdown kind',()=>{
 const f=libraryFile({id:'one',href:'https://agentlibrary.croutonhq.com/team/project/a/art_one',title:'label'},{title:'Report',kind:'markdown'})
 assert.equal(f.type,'markdown');assert.equal(f.file,'Report.md');assert.ok(f.url.startsWith('/api/agent-library/file?'));assert.ok(f.externalLibrary)
})

test('preview suffix is recognized and deduplicated with its document',()=>{
 const url='https://agentlibrary.croutonhq.com/team/demo/a/art_one'
 assert.equal(libraryLinks(`${url}/preview ${url}`).length,1)
})
