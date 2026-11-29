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


const dir=resolve(process.cwd(),'../../.artifacts/pi-chat/inline-composer')
const destination='https://agentlibrary.croutonhq.com/#/p/prj_xt-szoeM56qMFJph/a/art_AKbzFSEGZErf9lzJ'
const raw='Before '+destination+' after.'
const conversation={...snapshot,capabilities:{commands:true,models:true,runtime_updates:true,queue_edit:true},bridge_update:{state:'current'}}
async function start(page,data=conversation){mkdirSync(dir,{recursive:true});const external=[];await page.route('https://**/*',route=>{external.push(route.request().url());return route.abort()});await page.context().grantPermissions(['clipboard-read','clipboard-write']);await page.addInitScript(data=>{window.EventSource=class{constructor(){this.closed=false}addEventListener(type,callback){if(type==='snapshot')setTimeout(()=>{if(!this.closed)callback({data:JSON.stringify(data)})},0)}close(){this.closed=true}}},data);const requests=await setup(page,{conversation:data,catalog:{commands:[{name:'help',kind:'native',description:'Show help',usage:'/help'}]}});await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).toBeVisible();requests.external=external;return requests}
const composer=page=>page.getByRole('combobox',{name:'Message Pi',exact:true})
async function value(input,text){await expect.poll(()=>input.evaluate(el=>el.value)).toBe(text)}
async function paste(page,text){await page.evaluate(text=>navigator.clipboard.writeText(text),text);await composer(page).focus();await page.keyboard.press('ControlOrMeta+V')}
test.use({viewport:{width:390,height:844},hasTouch:true})
test('capture separate preview before inline composer',async({page})=>{test.skip(process.env.DEVX_INLINE_BASELINE!=='1');await start(page);await composer(page).fill(raw);await expect(page.getByLabel('Links in draft',{exact:true})).toBeVisible();await page.screenshot({path:resolve(dir,'before-separate-preview-390.png')})})
for(const width of [320,390,1280])test(`inline compact URL stays between editable text ${width}`,async({page})=>{await page.setViewportSize({width,height:844});const requests=await start(page);await paste(page,raw);const input=composer(page);await value(input,raw);await expect(input.locator('[data-inline-url]')).toHaveCount(1);await expect(page.getByLabel('Links in draft',{exact:true})).toHaveCount(0);await expect(input).toContainText('Before');await expect(input).toContainText('after.');await expect(input).not.toContainText('prj_xt-szoeM56qMFJph');expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await page.screenshot({path:resolve(dir,`inline-${width}.png`)});await input.screenshot({path:resolve(dir,`composer-closeup-${width}.png`)});await input.locator('..').screenshot({path:resolve(dir,`composer-wrapper-closeup-${width}.png`)});expect(requests.commandPosts).toHaveLength(0)})
async function select(input,start,end=start){await input.evaluate((el,{start,end})=>el.setSelectionRange(start,end),{start,end})}
test('copy and cut across inline URL serialize exact plain text',async({page})=>{const requests=await start(page),input=composer(page);await paste(page,raw);await select(input,raw.length);for(let index=0;index<8;index++)await input.press('Shift+ArrowLeft');await page.keyboard.press('ControlOrMeta+C');expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(destination+' after.');await select(input,3,raw.length-2);await page.keyboard.press('ControlOrMeta+C');expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(raw.slice(3,-2));await select(input,7,7+destination.length);await page.keyboard.press('ControlOrMeta+X');expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(destination);await value(input,'Before  after.');await page.keyboard.press('ControlOrMeta+Z');await value(input,raw);await expect(input.locator('[data-inline-url]')).toHaveCount(1);expect(requests.commandPosts).toHaveLength(0)})
test('paste and atom deletion undo redo are single editing steps',async({page})=>{const requests=await start(page),input=composer(page);await paste(page,raw);await value(input,raw);await page.keyboard.press('ControlOrMeta+Z');await value(input,'');await page.keyboard.press('ControlOrMeta+Shift+Z');await value(input,raw);await select(input,7+destination.length);await input.press('Backspace');await value(input,'Before  after.');await page.keyboard.press('ControlOrMeta+Z');await value(input,raw);await select(input,7);await input.press('Delete');await value(input,'Before  after.');expect(requests.commandPosts).toHaveLength(0)})
test('typed URL waits for delimiter and then compacts without changing raw text',async({page})=>{const requests=await start(page),input=composer(page);await input.pressSequentially('See '+destination);await value(input,'See '+destination);await expect(input.locator('[data-inline-url]')).toHaveCount(0);await input.press('Space');await value(input,'See '+destination+' ');await expect(input.locator('[data-inline-url]')).toHaveCount(1);expect(requests.commandPosts).toHaveLength(0)})
test('native rich clipboard paste uses plain text and sends exact URL',async({page})=>{const requests=await start(page),input=composer(page);await page.evaluate(text=>navigator.clipboard.write([new ClipboardItem({'text/plain':new Blob([text],{type:'text/plain'}),'text/html':new Blob(['<b>Wrong rich text</b><img src="https://example.com/unwanted">'],{type:'text/html'})})]),raw);await input.focus();await page.keyboard.press('ControlOrMeta+V');await value(input,raw);await expect(input.locator('[data-inline-url]')).toHaveCount(1);await expect(input.locator('b,img[src*="unwanted"]')).toHaveCount(0);expect(requests.external.some(url=>url.includes('/unwanted'))).toBe(false);await page.getByRole('button',{name:'Send',exact:true}).click();await expect.poll(()=>requests.commandPosts.length).toBe(1);expect(requests.commandPosts[0].text).toBe(raw)})
test('inline draft survives reload with raw URL and compact rendering',async({page})=>{const requests=await start(page);await paste(page,raw);await value(composer(page),raw);await page.reload();await page.getByRole('button',{name:/^Chat test/}).click();await value(composer(page),raw);await expect(composer(page).locator('[data-inline-url]')).toHaveCount(1);expect(requests.commandPosts).toHaveLength(0)})
test('touch URL actions can expand edit and recompact without posting',async({page})=>{const requests=await start(page),input=composer(page);await paste(page,raw);await input.locator('[data-inline-url]').tap();await page.getByRole('dialog',{name:'Link options',exact:true}).screenshot({path:resolve(dir,'link-options-390.png')});await expect(page.getByRole('link',{name:'Open link',exact:true})).toHaveAttribute('href',destination);await page.getByRole('button',{name:'Copy URL',exact:true}).click();expect(await page.evaluate(()=>navigator.clipboard.readText())).toBe(destination);await page.getByRole('button',{name:'Edit URL',exact:true}).click();await input.locator('..').screenshot({path:resolve(dir,'edit-url-390.png')});await expect(input).toContainText(destination);await value(input,raw);await select(input,7,7+destination.length);await page.keyboard.insertText('https://nibit.app/updated');await input.press('Enter');await value(input,'Before https://nibit.app/updated after.');await expect(input.locator('[data-inline-url]')).toHaveCount(1);await page.keyboard.press('ControlOrMeta+Z');await value(input,raw);expect(requests.commandPosts).toHaveLength(0)})
test('IME Enter never submits while composition is active',async({page})=>{const requests=await start(page),input=composer(page);await input.focus();await input.evaluate(el=>el.dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true})));await page.keyboard.insertText('日本語');await input.evaluate(el=>el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',code:'Enter',keyCode:229,isComposing:true,bubbles:true,cancelable:true})));expect(requests.commandPosts).toHaveLength(0);await input.evaluate(el=>el.dispatchEvent(new CompositionEvent('compositionend',{data:'日本語',bubbles:true})));await value(input,'日本語')})

test('prompt history Escape restores the original inline URL draft',async({page})=>{const requests=await start(page),input=composer(page);await paste(page,raw);await select(input,0);await input.press('ArrowUp');await value(input,'A message from the terminal');await input.press('Escape');await value(input,raw);await expect(input.locator('[data-inline-url]')).toHaveCount(1);expect(requests.commandPosts).toHaveLength(0)})
test('read-only inline composer cannot edit or send',async({page})=>{const requests=await start(page,{...conversation,read_only:true}),input=composer(page);await expect(input).toHaveAttribute('contenteditable','false');await expect(page.getByRole('button',{name:'Send',exact:true})).toBeDisabled();expect(requests.commandPosts).toHaveLength(0)})

test('Escape cancels expanded URL edits and restores original atom',async({page})=>{const requests=await start(page),input=composer(page);await paste(page,raw);await input.locator('[data-inline-url]').click();await page.getByRole('button',{name:'Edit URL',exact:true}).click();await select(input,7,7+destination.length);await page.keyboard.insertText('https://nibit.app/unsaved');await input.press('Escape');await value(input,raw);await expect(input.locator('[data-inline-url]')).toHaveCount(1);expect(requests.commandPosts).toHaveLength(0)})
for(const key of ['Enter','Escape'])test('editing URL through an autolinked space and tail keeps ranges valid: '+key,async({page})=>{const requests=await start(page),input=composer(page),errors=[];page.on('pageerror',error=>errors.push(error.message));await paste(page,raw);await input.locator('[data-inline-url]').click();await page.getByRole('button',{name:'Edit URL',exact:true}).click();await select(input,7,7+destination.length);await page.keyboard.insertText('https://nibit.app/updated');await input.press('Space');await input.pressSequentially('tail');await value(input,'Before https://nibit.app/updated tail after.');await input.press(key);await value(input,key==='Enter'?'Before https://nibit.app/updated tail after.':raw);expect(errors).toEqual([]);expect(requests.commandPosts).toHaveLength(0)})
