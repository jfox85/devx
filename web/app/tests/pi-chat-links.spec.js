import { expectComposerValue } from './composer-value.js'
import { test, expect } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { resolve } from 'node:path'

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const snapshot = { ...binding, revision: 1, state: 'idle', model: 'devx-faux/faux-1', messages: [
  { id: 'u1', role: 'user', text: 'A message from the terminal' },
  { id: 'a1', role: 'assistant', text: 'The same conversation in Chat.' },
] }

async function setup(page, { available = true, conversation = snapshot, catalog = null } = {}) {
  let active = 0
  const terminalRequests = []
  const commandPosts = []
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/sessions') json = { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { usage_enabled: false }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: 'pi', active: active === 0 }, { index: 1, name: 'shell', active: active === 1 }] }
    if (url.pathname === '/api/switch-window') active = Number(url.searchParams.get('window'))
    if (url.pathname === '/api/pi-chat') json = available && url.searchParams.get('window') === '0' ? { available: true, binding, snapshot: conversation } : { available: false }
    if (url.pathname === '/api/pi-chat/capabilities' && catalog) json = { ...binding, ...(Array.isArray(catalog) ? { commands: catalog } : catalog) }
    if (url.pathname === '/api/pi-chat/commands' && route.request().method() === 'POST') { commandPosts.push(route.request().postDataJSON()); json = { state: 'accepted' } }
    if (url.pathname === '/api/pi-chat/events') return route.fulfill({ contentType: 'text/event-stream', body: 'event: snapshot\ndata: ' + JSON.stringify(conversation) + '\n\n' })
    if (url.pathname === '/api/events') return route.abort()
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    if (url.pathname === '/api/terminal/activity-receipt') json = { receipt: 'fixture-receipt' }
    return route.fulfill({ json })
  })
  await page.route(/^http:\/\/[^/]+\/terminal\//, route => {
    terminalRequests.push(route.request().url())
    return route.fulfill({ contentType: 'text/html', body: '<html><body>Terminal fixture</body></html>' })
  })
  await page.goto('/')
  await page.getByRole('button', { name: /^Chat test/ }).click()
  terminalRequests.commandPosts = commandPosts
  terminalRequests.activateWindow = index => { active = index }
  return terminalRequests
}


const dir=resolve(process.cwd(),'../../.artifacts/pi-chat/compact-links')
const destination='https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ'
const rawUser='Please inspect '+destination+' and https://example.com/deep/path?private=keep#section'
const rawAssistant='Review [the full artifact]('+destination+') or '+destination+'\n\nInline code: `curl '+destination+'`\n\n```text\n'+destination+'\n```'
const conversation={...snapshot,capabilities:{commands:true,models:true,runtime_updates:true,queue_edit:true},bridge_update:{state:'current'},messages:[{id:'u-links',role:'user',text:rawUser},{id:'a-links',role:'assistant',text:rawAssistant}]}
async function start(page,{icons='loaded',data=conversation}={}){await page.context().grantPermissions(['clipboard-read','clipboard-write']);mkdirSync(dir,{recursive:true});const external=[],iconRequests=[];page.on('request',request=>{if(request.url().includes('/service-icons/')||request.url().endsWith('/favicon.ico'))iconRequests.push(request.url())});await page.route('**/service-icons/**',route=>icons==='fail'?route.abort():route.continue());await page.route(/^https:\/\//,route=>{external.push(route.request().url());return icons==='fail'?route.abort():route.fulfill({contentType:'image/png',headers:{'access-control-allow-origin':'*'},body:Buffer.from('iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAIAAACQkWg2AAAAFklEQVR4nGNQmVZBEmIY1TCqYfhqAABafDIQkT+pqAAAAABJRU5ErkJggg==','base64')})});await page.addInitScript(data=>{window.__imageErrors=[];window.addEventListener('error',event=>{if(event.target?.tagName==='IMG')window.__imageErrors.push({src:event.target.src,currentSrc:event.target.currentSrc,html:event.target.outerHTML})},true);window.EventSource=class{constructor(){this.closed=false}addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>{if(!this.closed)callback({data:JSON.stringify(data)})},0)}close(){this.closed=true}}},data);const requests=await setup(page,{conversation:data,catalog:{commands:[]}});requests.external=external;requests.iconRequests=iconRequests;await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).toBeVisible();return requests}
test.use({viewport:{width:390,height:844}})
test('capture links before',async({page})=>{test.skip(process.env.DEVX_LINKS_BASELINE!=='1');await start(page);await page.screenshot({path:resolve(dir,'before-390.png')})})
for(const width of [320,390,1280])test(`compact sent and received links ${width}`,async({page})=>{await page.setViewportSize({width,height:844});const requests=await start(page),user=page.locator('[data-message-id="u-links"]'),assistant=page.locator('[data-message-id="a-links"]');await expect(user.getByRole('link')).toHaveCount(2);const sent=user.getByRole('link').first();await expect(sent).toHaveAttribute('href',destination);await expect(sent).toHaveAttribute('title',destination);await expect(sent).toHaveAttribute('target','_blank');await expect(sent).toHaveAttribute('rel',/noopener/);await expect(sent).toHaveAttribute('rel',/noreferrer/);expect((await sent.innerText()).length).toBeLessThan(70);const links=assistant.getByRole('link');await expect(links).toHaveCount(2);for(const link of await links.all())await expect(link).toHaveAttribute('href',destination);await expect(assistant.locator('pre')).toContainText(destination);await expect(assistant.locator('pre').getByRole('link')).toHaveCount(0);await expect(assistant.locator('code').filter({hasText:destination})).toHaveCount(2);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await page.screenshot({path:resolve(dir,`messages-${width}.png`)});await user.screenshot({path:resolve(dir,`sent-closeup-${width}.png`)});expect(requests.commandPosts).toHaveLength(0)})
test('inline URL presentation preserves editing and exact send payload',async({page})=>{const requests=await start(page),input=page.getByRole('combobox',{name:'Message Pi',exact:true});await input.fill(rawUser);await input.blur();const chips=input.locator('[data-inline-url]');await expect(chips).toHaveCount(2);await expect(chips.first()).toHaveAttribute('title',destination);await expect(page.getByLabel('Links in draft',{exact:true})).toHaveCount(0);await expectComposerValue(input,rawUser);await page.screenshot({path:resolve(dir,'draft-390.png')});await page.getByRole('button',{name:'Send',exact:true}).click();await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0].text).toBe(rawUser)})

test('copy sent and received source remains exact',async({page})=>{await start(page);for(const [id,label,text] of [['u-links','Copy message',rawUser],['a-links','Copy response',rawAssistant]]){await page.locator('[data-message-id="'+id+'"]').getByRole('button',{name:label,exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(text)}})

test('known favicon loads locally and remote icon stays origin-only or falls back safely',async({page})=>{const requests=await start(page);const user=page.locator('[data-message-id="u-links"]'),known=user.getByRole('link').first();await known.scrollIntoViewIfNeeded();await expect.poll(()=>known.locator('img').evaluateAll(els=>els[0]?.naturalWidth||0)).toBeGreaterThan(0);const box=await known.locator('img').boundingBox();expect(box.width).toBeLessThanOrEqual(20);expect(box.height).toBeLessThanOrEqual(20);const unknown=user.getByRole('link').nth(1);await unknown.scrollIntoViewIfNeeded();await expect.poll(async()=>await unknown.locator('img').evaluateAll(els=>els[0]?.naturalWidth||0)>0||await page.evaluate(()=>window.__imageErrors.some(event=>event.src==='https://example.com/favicon.ico'))).toBe(true);if(!await page.evaluate(()=>window.__imageErrors.some(event=>event.src==='https://example.com/favicon.ico'))){await expect.poll(()=>unknown.locator('img').evaluateAll(els=>els[0]?.naturalWidth||0)).toBeGreaterThan(0);expect(requests.external).toContain('https://example.com/favicon.ico');await expect(unknown.locator('img')).toHaveAttribute('referrerpolicy','no-referrer');await expect(unknown.locator('img')).toHaveAttribute('crossorigin','anonymous')}else{await expect(unknown.locator('img')).toHaveCount(0);const errors=await page.evaluate(()=>window.__imageErrors);expect(errors.some(event=>event.src==='https://example.com/favicon.ico'&&event.currentSrc===event.src&&event.html.includes('referrerpolicy="no-referrer"')&&event.html.includes('crossorigin="anonymous"'))).toBe(true);await expect(unknown.locator('svg')).toBeVisible()}expect(requests.iconRequests.some(url=>new URL(url).pathname==='/service-icons/agent-library.png')).toBe(true);for(const url of requests.external)expect(url).toBe('https://example.com/favicon.ico');expect(requests.commandPosts).toHaveLength(0)})

test('failed favicon keeps compact safe destination and decorative fallback',async({page})=>{const requests=await start(page,{icons:'fail'});const link=page.locator('[data-message-id="u-links"]').getByRole('link').first();await expect(link).toHaveAttribute('href',destination);await expect(link.locator('svg')).toBeVisible();await expect(link.locator('img')).toHaveCount(0);await page.screenshot({path:resolve(dir,'favicon-fallback-390.png')});expect(requests.commandPosts).toHaveLength(0)})

test('many inline URLs remain inside a bounded editable composer',async({page})=>{await page.setViewportSize({width:320,height:844});const requests=await start(page),input=page.getByRole('combobox',{name:'Message Pi',exact:true}),text=Array.from({length:12},(_,index)=>'https://example.com/item-'+index+'?private=stay-in-draft').join(' ');await input.fill(text);await input.blur();await expect(input.locator('[data-inline-url]')).toHaveCount(12);await expect(page.getByLabel('Links in draft',{exact:true})).toHaveCount(0);expect((await input.boundingBox()).height).toBeLessThanOrEqual(256);await expectComposerValue(input,text);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await page.screenshot({path:resolve(dir,'bounded-draft-320.png')});expect(requests.commandPosts).toHaveLength(0)})

test('unsafe credentials and scripts never become web links and private links fetch no favicon',async({page})=>{const data={...conversation,messages:[{id:'u-safe',role:'user',text:'https://user:password@example.com/private https://127.0.0.1/private?q=secret http://localhost:3000/path#secret'},{id:'a-safe',role:'assistant',text:'[Do not execute](javascript:alert(1))'}]},requests=await start(page,{data});await expect(page.locator('a[href^="javascript:"]')).toHaveCount(0);await expect(page.locator('a[href*="user:password"]')).toHaveCount(0);await expect(page.locator('[data-message-id="u-safe"]').getByRole('link')).toHaveCount(2);await expect(page.locator('[data-message-id="u-safe"] img')).toHaveCount(0);expect(requests.external).toHaveLength(0);expect(requests.commandPosts).toHaveLength(0)})
test('all five known service icons decode locally',async({page})=>{const urls=['https://toneclone.ai/account','https://mystorymates.com/story','https://croutoncreations.com/projects','https://nibit.app/notes',destination],data={...conversation,messages:[{id:'u-services',role:'user',text:urls.join('\n')}]},requests=await start(page,{data}),card=page.locator('[data-message-id="u-services"]');await expect(card.getByRole('link')).toHaveCount(5);for(const anchor of await card.getByRole('link').all()){await anchor.scrollIntoViewIfNeeded();await expect.poll(()=>anchor.locator('img').evaluateAll(els=>els[0]?.naturalWidth||0)).toBeGreaterThan(0)}expect(requests.external).toHaveLength(0);expect(requests.iconRequests.every(url=>new URL(url).pathname.startsWith('/service-icons/'))).toBe(true);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await card.screenshot({path:resolve(dir,'five-services-closeup-390.png')})})

test('GitHub repository, PR and issue links use the official icon in messages and the editable draft',async({page})=>{
 const repo='https://github.com/jfox85/devx?tab=readme-ov-file#readme',pr='https://github.com/jfox85/devx/pull/123/files?diff=split&x=a%2Fb#diff-abc',issue='https://github.com/jfox85/devx/issues/456#issuecomment-1'
 const source='Review '+repo+' then '+pr+' and '+issue
 const data={...conversation,messages:[{id:'u-github',role:'user',text:source},{id:'a-github',role:'assistant',text:'Review [the implementation]('+pr+') or '+pr}]}
 const requests=await start(page,{data}),sent=page.locator('[data-message-id="u-github"]'),received=page.locator('[data-message-id="a-github"]')
 const expected=[['jfox85/devx',repo],['jfox85/devx / PR #123',pr],['jfox85/devx / Issue #456',issue]]
 for(const [label,href] of expected){const link=sent.getByRole('link',{name:label,exact:true});await link.hover();await expect(link).toHaveAttribute('title',href);await expect(link).toHaveAttribute('href',href);await expect(link.locator('img')).toHaveAttribute('src','/service-icons/github.svg');await link.scrollIntoViewIfNeeded();await expect.poll(()=>link.locator('img').evaluateAll(images=>images[0]?.naturalWidth||0)).toBeGreaterThan(0)}
 await expect(received.getByRole('link',{name:'the implementation',exact:true})).toHaveAttribute('href',pr)
 await expect(received.getByRole('link',{name:'jfox85/devx / PR #123',exact:true})).toHaveAttribute('href',pr)
 const input=page.getByRole('combobox',{name:'Message Pi',exact:true});await input.fill(source);await input.blur();await expect(input.locator('[data-inline-url]')).toHaveCount(3)
 for(const [index,[label,href]] of expected.entries()){const token=input.locator('[data-inline-url]').nth(index);await expect(token).toHaveAttribute('title',href);await expect(token).toHaveText(label);await expect.poll(()=>token.locator('img').evaluateAll(images=>images[0]?.naturalWidth||0)).toBeGreaterThan(0)}
 await expectComposerValue(input,source)
 await page.screenshot({path:resolve(process.cwd(),'../../.artifacts/pi-chat/artifact-gallery/github-links-390.png')})
 await page.getByRole('button',{name:'Send',exact:true}).click();await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0].text).toBe(source);expect(requests.external).toEqual([])
})

const auditLabel='Agent Library hosted onboarding audit, 2026-12-02 (first run, production)'
const auditDestination='https://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD'
const auditEvidence=resolve(process.cwd(),'../../.artifacts/pi-chat/agent-library-links')
for(const escaped of [false,true])test(`Agent Library audit report ${escaped?'escaped':'normal bold'} Markdown is a branded link`,async({page})=>{
 const target=auditDestination+(escaped?'':'?view=full&path=a%2Fb#findings')
 const source=escaped?String.raw`I've copied the audit: \*\*[Agent Library hosted onboarding audit, 2026-12-02 (first run, production)]\(https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD)\*\*`:'I\'ve copied the audit: **['+auditLabel+']('+target+')**'
 const data={...conversation,messages:[{id:'a-audit',role:'assistant',text:source}]},requests=await start(page,{data}),body=page.locator('[data-message-id="a-audit"]'),link=body.getByRole('link',{name:auditLabel,exact:true})
 await expect(body.getByRole('link')).toHaveCount(1)
 await expect(link).toBeVisible();await expect(link).toHaveAttribute('href',target);await link.hover();await expect(link).toHaveAttribute('title',target)
 await expect(link).toHaveAttribute('target','_blank');await expect(link).toHaveAttribute('rel',/noopener/)
 await expect(link.locator('img')).toHaveAttribute('src','/service-icons/agent-library.png');await expect.poll(()=>link.locator('img').evaluateAll(images=>images[0]?.naturalWidth||0)).toBeGreaterThan(0)
 await expect(body.locator('[data-message-text]')).not.toContainText('**');await expect(body.locator('[data-message-text]')).not.toContainText('https\\:')
 await body.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(source)
 mkdirSync(auditEvidence,{recursive:true});await body.screenshot({path:resolve(auditEvidence,escaped?'escaped-audit-390.png':'bold-audit-390.png')})
 expect(requests.commandPosts).toHaveLength(0);expect(requests.external).toEqual([])
})

test('escaped Agent Library URL pasted in the composer compacts without rewriting its raw source',async({page})=>{
 const requests=await start(page,{data:{...conversation,messages:[{id:'a-audit',role:'assistant',text:'Reference: '+auditDestination}]}}),input=page.getByRole('combobox',{name:'Message Pi',exact:true})
 const raw=String.raw`Review https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD?view=full&path=a%2Fb#findings please.`
 await input.focus();await input.evaluate((element,text)=>{const clipboardData=new DataTransfer();clipboardData.setData('text/plain',text);element.dispatchEvent(new ClipboardEvent('paste',{clipboardData,bubbles:true,cancelable:true}))},raw);await input.blur()
 const token=input.locator('[data-inline-url]');await expect(token).toHaveCount(1);await expect(token).toHaveText('Agent Library · xyHdmI…')
 await expect(token).toHaveAttribute('title',auditDestination+'?view=full&path=a%2Fb#findings');await expect(token).toHaveAttribute('aria-label',raw.slice('Review '.length,-' please.'.length)+'; press Enter to edit');await expect(token.locator('img')).toHaveAttribute('src','/service-icons/agent-library.png');await expect.poll(()=>token.locator('img').evaluateAll(images=>images[0]?.naturalWidth||0)).toBeGreaterThan(0)
 await expectComposerValue(input,raw)
 await token.click();await page.getByRole('button',{name:'Edit URL',exact:true}).click()
 await input.evaluate((element,end)=>element.setSelectionRange('Review '.length,end),raw.length-' please.'.length)
 await page.keyboard.insertText('https://example.com/unsaved')
 await input.press('Escape');await expectComposerValue(input,raw)
 await expect(input.locator('[data-inline-url]')).toHaveCount(1);await expect(input.locator('[data-inline-url]')).toHaveText('Agent Library · xyHdmI…')
 expect(requests.commandPosts).toHaveLength(0);expect(requests.external).toEqual([])
 mkdirSync(auditEvidence,{recursive:true});await page.screenshot({path:resolve(auditEvidence,'escaped-url-draft-390.png')})
})

test('Agent Library command snippets, multi-backtick spans and fenced URLs stay literal',async({page})=>{
 const escaped=String.raw`https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD`
 const source='Inline: `curl '+auditDestination+'` and ``'+escaped+'``\n\n```markdown\n**['+auditLabel+']('+auditDestination+')**\n'+escaped+'\n```'
 const requests=await start(page,{data:{...conversation,messages:[{id:'a-audit-code',role:'assistant',text:source}]}}),body=page.locator('[data-message-id="a-audit-code"]')
 await expect(body.getByRole('link')).toHaveCount(0);await expect(body.locator('code')).toHaveCount(3);await expect(body.locator('pre')).toContainText(escaped);await expect(body.locator('pre')).toContainText(auditDestination);await expect(body.locator('img')).toHaveCount(0);expect(requests.commandPosts).toHaveLength(0)
})


test('standalone localhost inline-code URLs are clickable without favicon requests',async({page})=>{
 const destination='http://127.0.0.1:57714/claudini?view=full&path=a%2Fb#review'
 const escaped=String.raw`http\://127.0.0.1:57714/claudini?view=full&path=a%2Fb#review`
 const source='Open `'+destination+'` or `'+escaped+'`.'
 const requests=await start(page,{data:{...conversation,messages:[{id:'a-localhost-code',role:'assistant',text:source}]}}),body=page.locator('[data-message-id="a-localhost-code"]'),links=body.getByRole('link')
 await expect(links).toHaveCount(2)
 for(const link of await links.all()){
  await expect(link).toHaveAttribute('href',destination);await link.hover();await expect(link).toHaveAttribute('title',destination)
  await expect(link).toContainText('127.0.0.1:57714');await expect(link.locator('svg')).toBeVisible();await expect(link.locator('img')).toHaveCount(0)
 }
 await expect(body.locator('code')).toHaveCount(0)
 mkdirSync(auditEvidence,{recursive:true});await body.screenshot({path:resolve(auditEvidence,'inline-localhost-390.png')})
 await body.getByRole('button',{name:'Copy response',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(source)
 expect(requests.commandPosts).toHaveLength(0);expect(requests.external).toEqual([]);expect(requests.iconRequests).toEqual([])
})


test('committing an unchanged escaped URL restores its compact token and original source',async({page})=>{
 const requests=await start(page,{data:{...conversation,messages:[]}}),input=page.getByRole('combobox',{name:'Message Pi',exact:true})
 const raw=String.raw`Review https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD?view=full&path=a%2Fb#findings please.`
 await input.focus();await input.evaluate((element,text)=>{const clipboardData=new DataTransfer();clipboardData.setData('text/plain',text);element.dispatchEvent(new ClipboardEvent('paste',{clipboardData,bubbles:true,cancelable:true}))},raw);await input.blur()
 const token=input.locator('[data-inline-url]');await expect(token).toHaveCount(1)
 await token.click();await page.getByRole('button',{name:'Edit URL',exact:true}).click()
 await input.press('Enter');await expectComposerValue(input,raw)
 await expect(input.locator('[data-inline-url]')).toHaveCount(1);await expect(input.locator('[data-inline-url]')).toHaveText('Agent Library · xyHdmI…')
 await expect(input.locator('[data-inline-url]')).toHaveAttribute('title',auditDestination+'?view=full&path=a%2Fb#findings')
 expect(requests.commandPosts).toHaveLength(0);expect(requests.external).toEqual([])
})
