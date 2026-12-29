import { captureEvidence } from './evidence.js'
import { test, expect } from '@playwright/test'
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


const dir=resolve(process.cwd(),'../../.artifacts/pi-chat/compact-header')
const convo={...snapshot,model:'private-provider/claude-opus-5-5-long-private-deployment-name',thinking_level:'high',capabilities:{models:true,thinking:true,commands:true,queue_edit:true,runtime_updates:true},bridge_update:{state:'current'},subagents:{available:true,state:'live',active_count:12,items:[{id:'a',agent:'worker',status:'running'},{id:'b',agent:'reviewer',status:'failed'}]}}
async function start(page,data=convo,modelName='Claude Opus 5.5 long private deployment name'){await page.addInitScript(data=>{window.streams=[];window.EventSource=class{constructor(){this.listeners={};window.streams.push(this)}addEventListener(type,callback){this.listeners[type]=callback;if(type==='snapshot')setTimeout(()=>callback({data:JSON.stringify(data)}),0)}close(){}};window.emitHeader=data=>window.streams.forEach(s=>s.listeners.snapshot?.({data:JSON.stringify(data)}))},data);return setup(page,{conversation:data,catalog:{agent_version:'1.6.1',models:[{provider:'private-provider',id:'claude-opus-5-5-long-private-deployment-name',name:modelName}],thinking_levels:['off','medium','high'],commands:[]}})}
async function measure(page){return page.getByLabel('Pi chat for chat-test',{exact:true}).evaluate(section=>{const h=section.querySelector('header').getBoundingClientRect(),s=section.querySelector('button[aria-label="Subagents"]')?.getBoundingClientRect();return {height:Math.max(h.bottom,s?.bottom||h.bottom)-h.top,paneWidth:h.width}})}
for(const width of [320,390,1280])test(`compact toolbar ${width}`,async({page})=>{await page.setViewportSize({width,height:844});const requests=await start(page);const chat=page.getByLabel('Pi chat for chat-test',{exact:true});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeVisible();expect((await measure(page)).height).toBeLessThanOrEqual(width<768?96:56);for(const name of ['Session settings','Search messages','Subagents']){const rect=await page.getByRole('button',{name,exact:true}).boundingBox();expect(rect.height).toBeGreaterThanOrEqual(44);expect(rect.width).toBeGreaterThanOrEqual(44)}await expect(chat.locator('header').getByRole('button',{name:'Terminal',exact:true})).toHaveCount(0);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await page.getByRole('button',{name:'Session settings',exact:true}).click();await expect(page.getByRole('dialog',{name:'Session settings',exact:true})).toBeVisible();await page.getByRole('button',{name:'Close session settings',exact:true}).click();await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeFocused();await page.getByRole('button',{name:'Search messages',exact:true}).click();await expect(page.getByRole('textbox',{name:'Search loaded messages',exact:true})).toBeFocused();await page.getByRole('button',{name:'Close message search',exact:true}).click();await page.getByRole('button',{name:'Subagents',exact:true}).click();await expect(page.getByRole('dialog',{name:'Subagent activity',exact:true})).toBeVisible();await page.keyboard.press('Escape');await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeFocused();await captureEvidence(page, {path:resolve(dir,'after',`active-failed-${width}.png`)});expect(requests.commandPosts).toHaveLength(0);await page.getByRole('group',{name:'Workspace view',exact:true}).getByRole('button',{name:'Terminal',exact:true}).click();await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()})

test('compact toolbar is contained in a 640px pane',async({page})=>{await page.setViewportSize({width:1280,height:844});await start(page);const chat=page.getByLabel('Pi chat for chat-test',{exact:true});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeVisible();await chat.evaluate(el=>{el.style.width='640px';el.style.maxWidth='640px';el.style.flex='none'});await expect.poll(async()=>(await measure(page)).paneWidth).toBe(640);expect((await measure(page)).height).toBeLessThanOrEqual(56);expect(await chat.evaluate(el=>el.scrollWidth>el.clientWidth)).toBe(false);await captureEvidence(page, {path:resolve(dir,'after','split-pane-640.png')})})
test('read-only and delayed header controls remain read-only',async({page})=>{await page.setViewportSize({width:390,height:844});const requests=await start(page,{...convo,read_only:true,subagents:{...convo.subagents,state:'stale'}});await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeVisible();await page.getByRole('button',{name:'Subagents',exact:true}).click();await expect(page.getByRole('dialog',{name:'Subagent activity',exact:true})).toContainText('Showing last known activity');await page.keyboard.press('Escape');await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeFocused();await expect(page.getByRole('button',{name:'Send',exact:true})).toBeDisabled();expect(requests.commandPosts).toHaveLength(0);await captureEvidence(page, {path:resolve(dir,'after','readonly-delayed-390.png')})})
test('waiting and reconnecting remain visible without expanding toolbar',async({page})=>{await page.setViewportSize({width:320,height:844});await start(page);const chat=page.getByLabel('Pi chat for chat-test',{exact:true});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeVisible();await page.evaluate(data=>window.emitHeader(data),{...convo,state:'waiting',revision:2});await expect(chat.locator('header')).toContainText(/needs you/i);expect((await measure(page)).height).toBeLessThanOrEqual(96);await captureEvidence(page, {path:resolve(dir,'after','needs-you-320.png')});await page.evaluate(()=>window.streams.forEach(stream=>stream.onerror?.()));await expect(chat.locator('header')).toContainText('Reconnecting');expect((await measure(page)).height).toBeLessThanOrEqual(96);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await captureEvidence(page, {path:resolve(dir,'after','reconnecting-320.png')})})
test('Escape from a focused history result restores search trigger',async({page})=>{await page.setViewportSize({width:390,height:844});const requests=await start(page);const trigger=page.getByRole('button',{name:'Search messages',exact:true});await trigger.click();const input=page.getByRole('textbox',{name:'Search loaded messages',exact:true});await input.fill('same conversation');const result=page.getByRole('button',{name:/Pi · The same conversation in Chat/});await expect(result).toBeVisible();await result.focus();await page.keyboard.press('Escape');await expect(input).toHaveCount(0);await expect(trigger).toBeFocused();await trigger.click();const close=page.getByRole('button',{name:'Close message search',exact:true});await close.focus();await page.keyboard.press('Escape');await expect(input).toHaveCount(0);await expect(trigger).toBeFocused();expect(requests.commandPosts).toHaveLength(0)})
test('connected empty mobile composer returns to one line',async({page})=>{await page.setViewportSize({width:320,height:844});await start(page);const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});await expect(composer).toBeVisible();await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44);await composer.fill('a short draft');await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44);await composer.fill('');await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44)})

test('canonical model name appears at each toolbar width',async({page})=>{await start(page,convo,'Claude Opus 5.5');for(const width of [320,390,1280]){await page.setViewportSize({width,height:844});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toContainText('Claude Opus');await page.getByRole('combobox',{name:'Message Pi',exact:true}).focus();await captureEvidence(page, {path:resolve(dir,'after',`canonical-opus-${width}.png`)});if(width===390||width===1280){const box=await page.getByLabel('Chat toolbar',{exact:true}).boundingBox();await captureEvidence(page, {path:resolve(dir,'after',width===1280?'header-desktop-closeup.png':'header-mobile-closeup.png'),clip:{x:box.x,y:Math.max(0,box.y-37),width:box.width,height:Math.min(136,844-Math.max(0,box.y-37))}})}}})


test('delayed session focus never steals a restored toolbar control',async({page})=>{await page.setViewportSize({width:390,height:844});await start(page);await page.getByRole('button',{name:'Session settings',exact:true}).click();await expect(page.getByRole('dialog',{name:'Session settings',exact:true})).toBeVisible();await page.getByRole('button',{name:'Close session settings',exact:true}).click();await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeFocused();const search=page.getByRole('button',{name:'Search messages',exact:true});await search.focus();await page.waitForTimeout(350);await expect(search).toBeFocused();await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).not.toBeFocused()})
