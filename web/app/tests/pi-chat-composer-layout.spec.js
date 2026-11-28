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


const dir=resolve(process.cwd(),'../../.artifacts/pi-chat/composer-layout')
const destination='https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ'
const conversation={...snapshot,capabilities:{commands:true,models:true,runtime_updates:true,queue_edit:true,queue:true},bridge_update:{state:'current'}}
const input=page=>page.getByRole('combobox',{name:'Message Pi',exact:true})
async function start(page,data=conversation){mkdirSync(dir,{recursive:true});await page.addInitScript(data=>{window.EventSource=class{constructor(){this.closed=false}addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>{if(!this.closed)callback({data:JSON.stringify(data)})},0)}close(){this.closed=true}}},data);const requests=await setup(page,{conversation:data,catalog:{commands:[]}});await expect(input(page)).toBeVisible();return requests}
async function geometry(page){const editor=input(page),panel=editor.locator('..'),add=page.getByRole('button',{name:'Add attachment or command',exact:true});return {editor:await editor.boundingBox(),panel:await panel.boundingBox(),add:await add.boundingBox()}}
test.use({viewport:{width:390,height:844}})
test('capture composer layout before tightening',async({page})=>{test.skip(process.env.DEVX_COMPOSER_LAYOUT_BASELINE!=='1');await start(page);await input(page).fill('A short message');for(const width of [320,390,1280]){await page.setViewportSize({width,height:844});await page.screenshot({path:resolve(dir,`before-${width}.png`)});await input(page).locator('..').screenshot({path:resolve(dir,`before-closeup-${width}.png`)});}})
for(const width of [320,390,1280])test(`draft editor spans card above compact controls ${width}`,async({page})=>{await page.setViewportSize({width,height:844});const requests=await start(page),editor=input(page);await editor.locator('..').screenshot({path:resolve(dir,`empty-closeup-${width}.png`)});await editor.fill('A short message');const box=await geometry(page);expect(box.editor.y+box.editor.height).toBeLessThanOrEqual(box.add.y+1);expect(box.editor.width).toBeGreaterThanOrEqual(box.panel.width-40);for(const name of ['Add attachment or command','Send']){const button=page.getByRole('button',{name,exact:true}),rect=await button.boundingBox();expect(rect.width).toBeGreaterThanOrEqual(44);expect(rect.height).toBeGreaterThanOrEqual(44);expect(rect.width).toBeLessThanOrEqual(48);expect(rect.height).toBeLessThanOrEqual(48);const face=await button.locator('.composer-control-face').boundingBox();expect(face.width).toBe(36);expect(face.height).toBe(36)}expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await editor.locator('..').screenshot({path:resolve(dir,`short-closeup-${width}.png`)});await page.screenshot({path:resolve(dir,`short-${width}.png`)});await editor.fill('Before '+destination+' after.');await editor.blur();await expect(editor.locator('[data-inline-url]')).toHaveCount(1);await editor.locator('..').screenshot({path:resolve(dir,`inline-url-closeup-${width}.png`)});expect(requests.commandPosts).toHaveLength(0)})
test('empty draft text and clear keep the same editor focus and caret',async({page})=>{const requests=await start(page),editor=input(page);await editor.evaluate(el=>window.__layoutEditor=el);await editor.focus();await page.keyboard.insertText('Hi');await expectComposerValue(editor,'Hi');await expect(editor).toBeFocused();expect(await editor.evaluate(el=>el===window.__layoutEditor)).toBe(true);expect(await editor.evaluate(el=>el.selectionStart)).toBe(2);let box=await geometry(page);expect(box.editor.y+box.editor.height).toBeLessThanOrEqual(box.add.y+1);await editor.fill(' ');await expectComposerValue(editor,' ');box=await geometry(page);expect(box.editor.y+box.editor.height).toBeLessThanOrEqual(box.add.y+1);await editor.fill('');await expectComposerValue(editor,'');await expect(editor).toBeFocused();expect(await editor.evaluate(el=>el===window.__layoutEditor)).toBe(true);expect(await editor.evaluate(el=>el.selectionStart)).toBe(0);box=await geometry(page);expect(box.editor.y).toBeLessThan(box.add.y+box.add.height);expect(box.editor.y+box.editor.height).toBeGreaterThan(box.add.y);expect(requests.commandPosts).toHaveLength(0)})
test('multiline inline URL uses full width and retains its DOM while typing',async({page})=>{await page.setViewportSize({width:320,height:844});const requests=await start(page),editor=input(page),raw='First line\nLook '+destination+'\nLast line';await editor.fill(raw);await editor.blur();await expect(editor.locator('[data-inline-url]')).toHaveCount(1);await editor.locator('[data-inline-url]').evaluate(el=>window.__layoutAtom=el);await editor.focus();await editor.evaluate(el=>el.setSelectionRange(el.value.length));await page.keyboard.insertText(' more');await expectComposerValue(editor,raw+' more');expect(await editor.locator('[data-inline-url]').evaluate(el=>el===window.__layoutAtom)).toBe(true);const box=await geometry(page);expect(box.editor.width).toBeGreaterThanOrEqual(box.panel.width-40);expect(box.editor.y+box.editor.height).toBeLessThanOrEqual(box.add.y+1);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await editor.locator('..').screenshot({path:resolve(dir,'multiline-url-closeup-320.png')});expect(requests.commandPosts).toHaveLength(0)})
test('keyboard send preserves raw text then restores compact empty row',async({page})=>{const requests=await start(page),editor=input(page),raw='Send this exact '+destination;await editor.fill(raw);await editor.press('Meta+Enter');await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0].text).toBe(raw);await expectComposerValue(editor,'');const box=await geometry(page);expect(box.editor.y).toBeLessThan(box.add.y+box.add.height);await expect(page.getByRole('button',{name:'Send',exact:true})).toBeDisabled()})
test('busy empty Stop and nonempty Queue Redirect retain accessible actions',async({page})=>{const requests=await start(page,{...conversation,state:'running',run_id:'fixture-run',activity:'thinking'}),editor=input(page),stop=page.getByRole('button',{name:'Stop',exact:true});await expect(stop).toBeEnabled();const stopBox=await stop.boundingBox();await editor.locator('..').screenshot({path:resolve(dir,'busy-stop-closeup-390.png')});expect(stopBox.width).toBeGreaterThanOrEqual(44);expect(stopBox.width).toBeLessThanOrEqual(48);expect((await stop.locator('.composer-control-face').boundingBox()).width).toBe(36);await expect(stop.locator('svg rect')).toHaveCount(1);await editor.fill('Queued follow-up');await expect(page.getByRole('button',{name:'Queue',exact:true})).toBeEnabled();await editor.locator('..').screenshot({path:resolve(dir,'busy-queue-closeup-390.png')});await page.getByRole('combobox',{name:'Message delivery',exact:true}).selectOption('steer');await expect(page.getByRole('button',{name:'Redirect',exact:true})).toBeEnabled();await editor.locator('..').screenshot({path:resolve(dir,'busy-redirect-closeup-390.png')});await page.getByRole('button',{name:'Redirect',exact:true}).click();await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0]).toMatchObject({action:'send',text:'Queued follow-up',delivery:'steer'})})
test('read-only keeps compact controls and the prompt-history menu available',async({page})=>{const requests=await start(page,{...conversation,read_only:true}),editor=input(page);await expect(editor).toHaveAttribute('contenteditable','false');await editor.locator('..').screenshot({path:resolve(dir,'readonly-closeup-390.png')});await expect(page.getByRole('button',{name:'Send',exact:true})).toBeDisabled();await page.getByRole('button',{name:'Add attachment or command',exact:true}).click();await expect(page.getByRole('button',{name:'Prompt history',exact:true})).toBeVisible();expect(requests.commandPosts).toHaveLength(0)})
