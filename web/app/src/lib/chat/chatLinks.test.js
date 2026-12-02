import { describe,it,expect } from 'vitest'
import { linkPresentation,webLinkHref } from './chatLinks.js'
import { parseInline,parseMarkdown,parseUserText,extractDraftLinks } from './chatMarkdown.js'
const links=tokens=>tokens.filter(token=>token.type==='link')
const exact='https://agentlibrary.croutonhq.com/documents/01234567-89ab?view=full&x=a%2Fb#section/one?extra=1'
describe('safe readable chat links',()=>{
 it('preserves the complete Agent Library destination in input and output',()=>{
  expect(links(parseUserText(exact))[0].href).toBe(exact);expect(links(parseInline(exact))[0].href).toBe(exact)
  expect(linkPresentation(exact)).toEqual({href:exact,label:'Agent Library · 01234567-89ab',service:'Agent Library',iconURL:'/service-icons/agent-library.png'})
 })
 it('compacts canonicalized bare roots and bounds useful known-service deep links',()=>{
  for(const raw of ['https://toneclone.ai','HTTPS://TONECLONE.AI'])expect(linkPresentation({type:'link',text:raw,href:new URL(raw).href}).label).toBe('ToneClone')
  expect(linkPresentation('https://agentlibrary.croutonhq.com/#/p/prj_123/a/art_AKbzFS123456?secret=1').label).toBe('Agent Library · AKbzFS…')
  expect(linkPresentation('https://toneclone.ai/workspaces/hello-world?token=private').label).toBe('ToneClone · hello-world')
  expect(linkPresentation('https://toneclone.ai/'+ 'long'.repeat(40)).label.length).toBeLessThanOrEqual(40)
  expect(linkPresentation({href:'https://toneclone.ai/',text:'My custom title'}).label).toBe('My custom title')
 })
 it('handles balanced parentheses and strips only surrounding prose punctuation',()=>{
  const text='Read (https://example.com/wiki/Thing_(test)). Then https://example.com/q?a=(b)#c!'
  for(const parse of [parseInline,parseUserText])expect(links(parse(text)).map(link=>link.href)).toEqual(['https://example.com/wiki/Thing_(test)','https://example.com/q?a=(b)#c'])
 })
 it('keeps explicit Markdown labels and balanced destinations',()=>{
  const [token]=parseInline('[My document](https://example.com/a_(b)?x=1#hash)')
  expect(token).toEqual({type:'link',text:'My document',href:'https://example.com/a_(b)?x=1#hash'})
  expect(linkPresentation(token).label).toBe('My document')
 })
 it('does not link inline or fenced code and preserves literal user formatting',()=>{
  const input='**literal** `https://code.example/a`\n```text\nhttps://fence.example\n```\nhttps://visible.example'
  expect(links(parseUserText(input)).map(link=>link.href)).toEqual(['https://visible.example/'])
  expect(parseUserText(input).filter(t=>t.type==='text').map(t=>t.text).join('')).toContain('**literal** `https://code.example/a`')
  expect(parseInline('``https://code.example``')).toEqual([{type:'code',text:'https://code.example'}])
  expect(parseMarkdown('```\nhttps://code.example\n```')[0].type).toBe('code')
 })
 it('keeps multiline user code spans unlinked while preserving all literal text',()=>{
  const input='before `code\nhttps://private.example/path\n` after https://visible.example/path'
  expect(links(parseUserText(input)).map(token=>token.href)).toEqual(['https://visible.example/path'])
  expect(parseUserText(input).map(token=>token.type==='br'?'\n':token.text).join('')).toBe(input)
 })
 it('rejects credentials, control characters, backslashes and unsafe schemes',()=>{
  for(const href of ['javascript:alert(1)','data:text/html,evil','https://user:secret@example.com/a','https://user@example.com','https://good.example\\@evil.example','https://good.example/\u0000bad'])expect(webLinkHref(href)).toBe(null)
  expect(links(parseUserText('https://user:secret@example.com/a'))).toEqual([])
  expect(links(parseInline('[bad](javascript:alert(1)) [bad](https://user:pw@host.example)'))).toEqual([])
 })
 it('never treats spoofed service hosts as known and uses fixed-origin favicon paths',()=>{
  for(const href of ['https://agentlibrary.croutonhq.com.evil.example/path','https://evil.example/agentlibrary.croutonhq.com','https://agentlibrary.croutonhq.com@evil.example'])expect(linkPresentation(href)?.service).toBeUndefined()
  expect(linkPresentation('https://example.com/路径?private=123#secret').iconURL).toBe('https://example.com/favicon.ico')
  expect(linkPresentation('https://example.com/路径?private=123#secret').label).toBe('example.com / 路径')
 })
 it('uses bundled icons only for exact verified services and avoids private-network icon requests',()=>{
  const examples=[['https://app.toneclone.ai/x','ToneClone','toneclone.ico'],['https://www.mystorymates.com/a','MyStoryMates','mystorymates.png'],['https://croutoncreations.com/a','CroutonCreations','croutoncreations.ico'],['https://nibit.app/a','Nibit','nibit.svg']]
  for(const [href,service,icon] of examples){expect(linkPresentation(href).service).toBe(service);expect(linkPresentation(href).iconURL).toBe('/service-icons/'+icon)}
  for(const href of ['http://localhost/a','http://127.0.0.1/a','http://192.168.1.1/a','http://[::1]/a','https://router.local/a','https://intranet/a','https://example.com:8443/a'])expect(linkPresentation(href).iconURL).toBeUndefined()
 })
 it('keeps ports distinct and the actual ending domain visible in long untrusted hosts',()=>{
  expect(linkPresentation('http://localhost:3000/a').label).toBe('localhost:3000 / a')
  expect(linkPresentation('http://localhost:4000/a').label).toBe('localhost:4000 / a')
  const spoof='toneclone.ai.'+'a'.repeat(55)+'.evil.com'
  const presentation=linkPresentation('https://'+spoof+'/long-path')
  expect(presentation.service).toBeUndefined();expect(presentation.label).toContain('evil.com');expect(presentation.label.length).toBeLessThanOrEqual(64)
  expect(presentation.label).toContain('…')
 })
 it('bounds malformed Markdown destination scanning and preserves its full literal text',()=>{
  const source='['.repeat(30000)+'](https://example.com'+'('.repeat(30000)
  const start=performance.now(),tokens=parseInline(source)
  expect(performance.now()-start).toBeLessThan(1000)
  expect(tokens.map(token=>token.text||'').join('')).toBe(source)
  expect(links(tokens)).toEqual([])
 })
 it('bounds unique composer previews and never links HTML as executable markup',()=>{
  const text=Array.from({length:12},(_,i)=>`https://example.com/${i}`).join(' ')
  expect(extractDraftLinks(text+' '+text)).toHaveLength(8)
  expect(parseUserText('<img onerror=alert(1)> https://example.com')).toEqual([{type:'text',text:'<img onerror=alert(1)> '},{type:'link',text:'https://example.com',href:'https://example.com/'}])
 })
})

describe('GitHub link presentation',()=>{
 it('uses a bundled official icon and repository context for canonical GitHub links',()=>{
  for(const host of ['github.com','www.github.com']){
   const href='https://'+host+'/jfox85/devx?tab=readme-ov-file#readme'
   expect(linkPresentation(href)).toEqual({href,label:'jfox85/devx',service:'GitHub',iconURL:'/service-icons/github.svg'})
  }
 })
 it('identifies pull requests, issues and commits including detail subpages',()=>{
  const examples=[['pull/123','jfox85/devx / PR #123'],['pull/123/files?diff=split#diff-a','jfox85/devx / PR #123'],['issues/456#issuecomment-1','jfox85/devx / Issue #456'],['commit/abcdef0123456789?diff=split','jfox85/devx / abcdef0']]
  for(const [tail,label] of examples)expect(linkPresentation('https://github.com/jfox85/devx/'+tail).label).toBe(label)
 })
 it('preserves custom Markdown labels and exact destinations through parsing',()=>{
  const href='https://github.com/jfox85/devx/pull/123/files?diff=split&x=a%2Fb#diff-abc'
  const token=links(parseInline('[Review this change]('+href+')'))[0]
  expect(linkPresentation(token)).toEqual({href,label:'Review this change',service:'GitHub',iconURL:'/service-icons/github.svg'})
  expect(links(parseUserText(href))[0].href).toBe(href)
  expect(linkPresentation(href).label).toBe('jfox85/devx / PR #123')
 })
 it('handles roots, profiles and generic GitHub destinations with bounded labels',()=>{
  expect(linkPresentation('https://github.com/').label).toBe('GitHub')
  expect(linkPresentation('https://github.com/jfox85').label).toBe('GitHub / jfox85')
  expect(linkPresentation('https://github.com/jfox85/devx/tree/main/web').label).toBe('jfox85/devx / tree')
  expect(linkPresentation('https://github.com/'+ 'a'.repeat(50)+'/'+ 'b'.repeat(50)+'/pull/9').label.length).toBeLessThanOrEqual(64)
 })
 it('never assigns the GitHub identity to lookalikes, trailing-dot hosts or custom ports',()=>{
  for(const href of ['https://github.com.evil.example/org/repo','https://evil.example/github.com/org/repo','https://github.com@evil.example/org/repo','https://github.com./org/repo','https://github.com:8443/org/repo','https://www.github.com:8443/org/repo']){
   const presentation=linkPresentation(href);expect(presentation?.service).toBeUndefined();expect(presentation?.iconURL).not.toBe('/service-icons/github.svg')
  }
  expect(linkPresentation('https://github.com:8443/org/repo').label).toContain('github.com:8443')
 })
})


describe('Agent Library report links',()=>{
 const href='https://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD'
 it('shortens path artifact IDs and keeps custom report titles',()=>{
  expect(linkPresentation(href).label).toBe('Agent Library · xyHdmI…')
  expect(linkPresentation({href,text:'First report'}).label).toBe('First report')
 })
 it('parses formatted and escaped Markdown report destinations',()=>{
  expect(parseInline('**[First report]('+href+')**')[0].inline).toEqual([{type:'link',text:'First report',href}])
  const source=String.raw`\*\*[First report]\(https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD)\*\*`
  expect(parseInline(source)[0].inline).toEqual([{type:'link',text:'First report',href}])
  expect(parseUserText(source).map(t=>t.type==='br'?'\n':t.text).join('')).toBe(source)
  expect(links(parseUserText(source))[0].href).toBe(href)
 })
 it('preserves escaped bare source while presenting its normalized URL',()=>{
  const raw=href.replace('https:','https\\:')
  const token=links(parseUserText(raw))[0]
  expect(token).toEqual({type:'link',text:raw,href})
  expect(linkPresentation(token).label).toBe('Agent Library · xyHdmI…')
  expect(webLinkHref(raw)).toBeNull()
 })
})

 it('keeps stars inside formatted Markdown destinations',()=>{
  const href='https://example.com/a*b?x=c*d'
  expect(parseInline('**[Report]('+href+')**')[0].inline).toEqual([{type:'link',text:'Report',href}])
 })

 it('bounds a long message of unmatched label openings',()=>{
  const source='['.repeat(65536),start=performance.now()
  expect(parseInline(source)).toEqual([{type:'text',text:source}])
  expect(performance.now()-start).toBeLessThan(250)
 })

 it('balances escaped destination parentheses in escaped link wrappers',()=>{
  for(const close of [')',String.raw`\)`]){
   const source=String.raw`[Report]\(https\://example.com/a\(b\)c`+close
   expect(parseInline(source)).toEqual([{type:'link',text:'Report',href:'https://example.com/a(b)c'}])
   expect(parseUserText(source).map(t=>t.text).join('')).toBe(source)
  }
 })

 describe('standalone inline preview URLs',()=>{
  it('links normal and escaped standalone inline-code URLs with full local destinations',()=>{
   const href='http://127.0.0.1:57714/claudini'
   for(const raw of [href,href.replace('http:','http\\:')]){
    const token=parseInline('`'+raw+'`')[0]
    expect(token).toEqual({type:'link',text:raw,href})
    expect(linkPresentation(token)).toEqual({href,label:'127.0.0.1:57714 / claudini'})
   }
  })
  it('keeps commands, fences, multiple backticks and unsafe destinations literal',()=>{
   for(const raw of ['curl http://127.0.0.1:57714/claudini','javascript:alert(1)','http://user:password@127.0.0.1/','http://127.0.0.1/ a'])expect(parseInline('`'+raw+'`')[0].type).toBe('code')
   expect(parseInline('``http://127.0.0.1:57714/claudini``')[0].type).toBe('code')
   expect(parseMarkdown('```\nhttp://127.0.0.1:57714/claudini\n```')[0].type).toBe('code')
   expect(links(parseUserText('`http://127.0.0.1:57714/claudini`'))).toEqual([])
  })
 })

 it('retains decoded text-only emphasis children',()=>{
  expect(parseInline(String.raw`**a\!**`)[0].inline).toEqual([{type:'text',text:'a!'}])
  expect(parseInline(String.raw`*a\!*`)[0].inline).toEqual([{type:'text',text:'a!'}])
 })
