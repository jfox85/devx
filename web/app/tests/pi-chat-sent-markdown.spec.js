import { captureEvidence } from './evidence.js'
import { expectComposerValue } from './composer-value.js'
import { test, expect } from '@playwright/test'
import { resolve } from 'node:path'

const binding = { instance: 'launch-1', session_id: 'pi-1', pane_id: '%1', window_id: '@1' }
const snapshot = { ...binding, revision: 1, state: 'idle', capabilities:{commands:true,models:true,runtime_updates:true,queue_edit:true},bridge_update:{state:'current'}, model: 'devx-faux/faux-1', messages: [
  { id: 'u1', role: 'user', text: 'A message from the terminal' },
  { id: 'a1', role: 'assistant', text: 'The same conversation in Chat.' },
] }

async function setup(page, { available = true, conversation = snapshot, catalog = null, holdSend = false } = {}) {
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
    if (url.pathname === '/api/pi-chat/commands' && route.request().method() === 'POST') { commandPosts.push(route.request().postDataJSON()); if(holdSend)return; json = { state: 'accepted' } }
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



import fixture from './fixtures/sent-markdown-session.json' with { type: 'json' }
for(const width of [320,390,1280])test(`sent Markdown from session log renders tables at ${width}px`,async({page})=>{
 await page.setViewportSize({width,height:900});await page.context().grantPermissions(['clipboard-read','clipboard-write'])
 const conversation={...snapshot,messages:[{id:'user-markdown',role:'user',text:fixture.text}]}
 await page.addInitScript(snapshot=>{window.EventSource=class{addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>callback({data:JSON.stringify(snapshot)}),0)}close(){}}},conversation)
 const requests=await setup(page,{conversation}),message=page.locator('[data-message-id="user-markdown"]')
 await expect(message.locator('table')).toHaveCount(1);await expect(message.getByRole('columnheader')).toHaveCount(4)
 await expect(message.locator('tbody tr')).toHaveCount(3);await expect(message.locator('table strong').first()).toHaveText('WXT')
 await expect(message.locator('[data-message-text] > p').first()).toHaveCSS('font-size','16px');await expect(message.locator('ul li')).toHaveCount(2);await expect(message.locator('blockquote')).toContainText('Review before implementation.')
 await expect(message.locator('pre')).toContainText('| this | stays literal |')
 expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
 if(width<400){const region=message.getByRole('region',{name:'Table',exact:true});expect(await region.evaluate(el=>el.scrollWidth>el.clientWidth)).toBe(true);await region.evaluate(el=>el.scrollLeft=el.scrollWidth);expect(await region.evaluate(el=>el.scrollLeft)).toBeGreaterThan(0);await region.evaluate(el=>el.scrollLeft=0)}
 await message.getByRole('button',{name:'Copy message',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(fixture.text)
 expect(requests.commandPosts).toHaveLength(0)
 const dir=resolve(process.cwd(),'../../.artifacts/pi-rich-responses');await captureEvidence(message, {path:resolve(dir,`sent-markdown-${width}.png`)});await captureEvidence(page, {path:resolve(dir,`sent-markdown-viewport-${width}.png`)});if(width<400){await message.getByRole('region',{name:'Table',exact:true}).evaluate(el=>el.scrollLeft=el.scrollWidth);await captureEvidence(page, {path:resolve(dir,`sent-markdown-scrolled-${width}.png`)})}
})

test('optimistic sent message renders Markdown table while preserving send payload',async({page})=>{
 await page.setViewportSize({width:390,height:900});await page.addInitScript(snapshot=>{window.EventSource=class{addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>callback({data:JSON.stringify(snapshot)}),0)}close(){}}},snapshot)
 const requests=await setup(page,{holdSend:true}),input=page.getByRole('combobox',{name:'Message Pi',exact:true})
 await input.fill(fixture.text);await page.getByRole('button',{name:'Send',exact:true}).click()
 await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0].text).toBe(fixture.text)
 await expect(page.getByRole('table')).toHaveCount(1);await expect(page.getByRole('columnheader')).toHaveCount(4)
 expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
})

test('sent prose preserves unfenced indentation and repeated spaces alongside Markdown',async({page})=>{
 const text='**Configuration**\nconfig:\n    a: 1\n      b: 2\nlabel:    spaced',conversation={...snapshot,messages:[{id:'user-indent',role:'user',text}]}
 await page.addInitScript(snapshot=>{window.EventSource=class{addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>callback({data:JSON.stringify(snapshot)}),0)}close(){}}},conversation)
 await setup(page,{conversation});const body=page.locator('[data-message-id="user-indent"] [data-message-text]')
 await expect(body.locator('strong')).toHaveText('Configuration');await expect(body.locator('p')).toHaveCSS('white-space','pre-wrap')
 const rendered=await body.innerText();expect(rendered).toContain('\n    a: 1\n      b: 2\nlabel:    spaced')
})

test('table scroll control stays visible and hint stays fixed while scrolling',async({page})=>{
 await page.setViewportSize({width:390,height:900});const conversation={...snapshot,messages:[{id:'wide',role:'user',text:fixture.text}]}
 await page.addInitScript(s=>{window.EventSource=class{addEventListener(t,cb){if(t==='snapshot')setTimeout(()=>cb({data:JSON.stringify(s)}),0)}close(){}}},conversation)
 await setup(page,{conversation});const region=page.getByRole('region',{name:'Table',exact:true}),bar=page.getByRole('slider',{name:'Scroll table horizontally'}),hint=page.getByText('Scroll sideways to see all columns',{exact:true})
 await expect(bar).toBeVisible();const before=await hint.boundingBox()
 await bar.focus();await bar.press('ArrowRight');await expect.poll(()=>region.evaluate(el=>el.scrollLeft)).toBeGreaterThanOrEqual(24);await bar.press('End')
 await expect.poll(()=>region.evaluate(el=>el.scrollLeft)).toBeGreaterThan(100)
 expect((await hint.boundingBox()).x).toBe(before.x);await expect(hint).toBeVisible();await expect(bar).toBeVisible()
 await region.evaluate(el=>el.scrollLeft=0);await expect.poll(()=>bar.inputValue()).toBe('0')
 await bar.press('End');await captureEvidence(page, {path:'.artifacts/table-persistent-scroll-mobile.png'})
 await page.setViewportSize({width:1280,height:900});await expect(hint).toBeVisible();await expect(bar).toBeVisible()
 await captureEvidence(page, {path:'.artifacts/table-persistent-scroll-desktop.png'})
})

test('fitting tables omit scroll chrome and detect later content growth',async({page})=>{
 await page.setViewportSize({width:390,height:900});const conversation={...snapshot,messages:[{id:'fits',role:'assistant',text:'| A | B |\n|---|---|\n| One | Two |'}]}
 await page.addInitScript(s=>{window.EventSource=class{addEventListener(t,cb){if(t==='snapshot')setTimeout(()=>cb({data:JSON.stringify(s)}),0)}close(){}}},conversation)
 await setup(page,{conversation});const region=page.getByRole('region',{name:'Table',exact:true}),bar=page.getByRole('slider',{name:'Scroll table horizontally'})
 await expect(region).toBeVisible();await expect(bar).toHaveCount(0)
 await expect(region).not.toHaveAttribute("tabindex","0");await expect(region).not.toHaveAttribute("aria-description",/Scroll/)
 await region.locator('table').evaluate(el=>el.style.minWidth='900px')
 await expect(bar).toBeVisible()
 await expect(region).toHaveAttribute("tabindex","0");await expect(region).toHaveAttribute("aria-description",/Scroll/)
 await bar.fill('200');await expect.poll(()=>region.evaluate(el=>el.scrollLeft)).toBe(200)
 await region.locator('table').evaluate(el=>el.style.minWidth='')
 await expect(bar).toHaveCount(0);await expect(page.getByText('Scroll sideways to see all columns',{exact:true})).toHaveCount(0)
 await expect(region).not.toHaveAttribute('tabindex','0');await expect(region).not.toHaveAttribute('aria-description',/Scroll/)
})

test('touch table scroll control has a full-height target and percentage label',async({browser})=>{
 const context=await browser.newContext({viewport:{width:390,height:900},hasTouch:true,isMobile:true});const page=await context.newPage()
 try{
  const conversation={...snapshot,messages:[{id:'touch',role:'user',text:fixture.text}]}
  await page.addInitScript(s=>{window.EventSource=class{addEventListener(t,cb){if(t==='snapshot')setTimeout(()=>cb({data:JSON.stringify(s)}),0)}close(){}}},conversation)
  await setup(page,{conversation});const bar=page.getByRole('slider',{name:'Scroll table horizontally'})
  await expect(bar).toHaveCSS('height','44px');await expect(bar).toHaveAttribute('aria-valuetext','0% scrolled')
  const box=await bar.boundingBox();await page.touchscreen.tap(box.x+box.width-10,box.y+box.height/2)
  await expect.poll(async()=>Number(await bar.inputValue())).toBeGreaterThan(100)
  await expect(bar).toHaveAttribute('aria-valuetext',/\d+% scrolled/)
  await captureEvidence(page, {path:'.artifacts/table-persistent-scroll-touch.png'})
 }finally{await context.close()}
})
