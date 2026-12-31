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

for (const width of [320, 412]) test(`one tap opens and closes the artifacts panel from Chat and Terminal ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 })
  await start(page, convo, 'Claude Opus 5.5')
  await expect(page.getByRole('button', { name: 'Session settings', exact: true })).toBeVisible()
  const toggle = page.getByRole('group', { name: 'Session header' }).getByRole('button', { name: 'Artifacts', exact: true })
  const panel = page.getByRole('application', { name: 'artifacts panel' })
  const closedAt = await toggle.boundingBox()
  expect(closedAt.width).toBeGreaterThanOrEqual(44)
  expect(closedAt.height).toBeGreaterThanOrEqual(44)
  for (const view of ['Chat', 'Terminal']) {
    await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: view, exact: true }).click()
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await toggle.click()
    await expect(panel).toBeVisible()
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    // It fills everything under the title row.
    expect(await panel.boundingBox()).toEqual({ x: 0, y: 44, width, height: 800 })
    // Same spot, so a second tap closes it.
    expect(await toggle.boundingBox()).toEqual(closedAt)
    await captureEvidence(page, { path: resolve(dir, 'after', `phone-artifacts-${view.toLowerCase()}-${width}.png`) })
    await toggle.click()
    await expect(panel).toHaveCount(0)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
})

const listed = ['notes', 'shot'].map((id, i) => ({ id, title: ['Newest notes', 'Header options'][i], type: 'log', file: id + '.txt', path: `.artifacts/${id}.txt`, url: `/sessions/chat-test/artifacts/${id}.txt`, created: `2026-12-25T08:2${4 - i}:00Z`, agent: 'pi' }))
const historyEntry = page => page.evaluate(() => history.state?.devxModal ?? null)
// What the list reports once an artifact is registered with focus.
const focusShot = page => page.route('**/api/sessions', route => route.fulfill({ json: { sessions: [{ name: 'chat-test', display_name: 'Chat test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {}, focused_artifact_id: 'shot', unseen_artifact_count: 1 }], stale_summary: { total: 1 } } }))
async function startWithArtifacts(page) {
  await start(page, convo, 'Claude Opus 5.5')
  await page.route('**/api/artifacts?*', route => route.fulfill({ json: { artifacts: listed } }))
  await page.route('**/sessions/chat-test/artifacts/**', route => route.fulfill({ contentType: 'text/plain', body: 'Three options' }))
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await expect(page.locator('summary').filter({ hasText: 'Artifacts · 2' })).toBeVisible({ timeout: 10000 })
  return {
    toggle: page.getByRole('group', { name: 'Session header' }).getByRole('button', { name: /^Artifacts/ }),
    panel: page.getByRole('application', { name: 'artifacts panel' }),
    draft: page.getByRole('combobox', { name: 'Message Pi', exact: true }),
    browse: page.getByRole('button', { name: 'Browse 2 artifacts', exact: true }),
  }
}

test('phone artifacts panel covers the chat, keeps the draft and gives way when it is needed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel, draft, browse } = await startWithArtifacts(page)
  // The title row's button is the only one for artifacts on a phone.
  await expect(browse).toHaveCount(0)
  await draft.fill('Look at ')
  await toggle.click()
  await expect(panel).toBeVisible()
  // The covered chat is out of reach, but still there.
  await expect(page.locator('.chat-pane')).toBeAttached()
  expect(await draft.evaluate(el => { el.focus(); return document.activeElement === el })).toBe(false)
  await panel.getByRole('button', { name: '[insert]' }).click()
  await expect(panel).toHaveCount(0)
  await expect(draft).toBeFocused()
  await expect.poll(() => draft.evaluate(el => el.value)).toBe('Look at .artifacts/notes.txt ')
  // Choosing a view closes the panel too.
  await toggle.click()
  await expect(panel).toBeVisible()
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(panel).toHaveCount(0)
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
})

test('Back, the panel\'s own close button and Escape in the menu all lead back to the chat', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel, draft } = await startWithArtifacts(page)
  await toggle.click()
  await expect(panel).toBeVisible()
  await expect.poll(() => historyEntry(page)).toBe('artifact-panel')
  // Back closes the fullscreen viewer first, then the panel, and stays here.
  await panel.getByRole('button', { name: '[view]' }).click()
  const viewer = page.getByRole('dialog', { name: 'artifact viewer' })
  await expect(viewer).toBeVisible()
  expect(await draft.evaluate(el => !!el.closest('[inert]'))).toBe(true)
  await page.goBack()
  await expect(viewer).toHaveCount(0)
  await expect(panel).toBeVisible()
  await page.goBack()
  await expect(panel).toHaveCount(0)
  await expect(draft).toBeVisible()
  await toggle.click()
  await panel.getByRole('button', { name: 'Close artifacts' }).click()
  await expect(panel).toHaveCount(0)
  await expect(toggle).toBeFocused()
  await expect.poll(() => historyEntry(page)).toBeNull()
  const menuButton = page.getByRole('button', { name: 'Session actions' })
  await menuButton.click()
  await expect(page.getByRole('menuitem', { name: 'Pin session' })).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(page.getByRole('menuitem', { name: 'Rename session' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('menu')).toHaveCount(0)
  await expect(menuButton).toBeFocused()
})

test('an open panel splits the view when the window grows, and leaves no Back entry', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel, draft } = await startWithArtifacts(page)
  await toggle.click()
  await expect.poll(() => historyEntry(page)).toBe('artifact-panel')
  await page.setViewportSize({ width: 1280, height: 844 })
  await expect.poll(async () => (await panel.boundingBox()).width).toBeLessThan(600)
  await expect.poll(() => historyEntry(page)).toBeNull()
  expect(await draft.evaluate(el => !!el.closest('[inert]'))).toBe(false)
})

test('growing the window under an open viewer leaves one Back entry, for the viewer', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel } = await startWithArtifacts(page)
  await toggle.click()
  await panel.getByRole('button', { name: '[view]' }).click()
  const viewer = page.getByRole('dialog', { name: 'artifact viewer' })
  await expect.poll(() => historyEntry(page)).toBe('artifact-viewer')
  await page.setViewportSize({ width: 1280, height: 844 })
  await expect.poll(() => page.evaluate(() => history.state?.devxDepth)).toBe(1)
  await page.goBack()
  await expect(viewer).toHaveCount(0)
  await expect(panel).toBeVisible()
  await expect.poll(() => historyEntry(page)).toBeNull()
  // And shrinking again puts the panel's entry back under a new viewer.
  await panel.getByRole('button', { name: '[view]' }).click()
  await page.setViewportSize({ width: 390, height: 844 })
  await expect.poll(() => page.evaluate(() => history.state?.devxDepth)).toBe(2)
  await page.goBack()
  await expect(viewer).toHaveCount(0)
  await expect(panel).toBeVisible()
  await page.goBack()
  await expect(panel).toHaveCount(0)
})

test('leaving the session with the panel open leaves no Back entry', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle } = await startWithArtifacts(page)
  await toggle.click()
  await expect.poll(() => historyEntry(page)).toBe('artifact-panel')
  await page.getByRole('button', { name: 'Back to session list' }).click()
  await expect.poll(() => historyEntry(page)).toBeNull()
  // By keyboard: a second click on the same row within 500ms means rename.
  await page.getByRole('button', { name: /^Chat test/ }).press('Enter')
  // Quick taps settle on what is shown.
  for (let i = 0; i < 5; i++) await toggle.click()
  await expect(toggle).toHaveAttribute('aria-expanded', 'true')
  await expect.poll(() => page.evaluate(() => history.state?.devxDepth ?? 0)).toBe(1)
  await page.goBack()
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await expect.poll(() => historyEntry(page)).toBeNull()
})

test('taps faster than the browser changes history stay in step', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel } = await startWithArtifacts(page)
  const depth = () => page.evaluate(() => history.state?.devxDepth ?? 0)
  // Close the viewer, then Back before that step has landed: the panel closes.
  await toggle.click()
  await panel.getByRole('button', { name: '[view]' }).click()
  await expect.poll(depth).toBe(2)
  await page.evaluate(async () => {
    document.querySelector('[role="dialog"][aria-label="artifact viewer"]').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    for (let i = 0; i < 10; i++) await null
    history.back()
  })
  await expect(page.getByRole('dialog', { name: 'artifact viewer' })).toHaveCount(0)
  await expect(panel).toHaveCount(0)
  await expect.poll(depth).toBe(0)
  // Close the panel and leave the session at once: still in DevX.
  await toggle.click()
  await expect.poll(depth).toBe(1)
  await page.evaluate(async () => {
    document.querySelector('button[aria-label="Artifacts"]').click()
    for (let i = 0; i < 10; i++) await null
    document.querySelector('button[aria-label="Back to session list"]').click()
  })
  await page.waitForTimeout(500)
  await expect(page.getByRole('button', { name: /^Chat test/ })).toBeVisible()
  expect(await depth()).toBe(0)
})

test('a session opened with a focused artifact shows it on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { panel } = await startWithArtifacts(page)
  await focusShot(page)
  await page.reload()
  await page.getByRole('button', { name: /^Chat test/ }).click()
  await expect(panel.getByRole('button', { name: 'Select Header options' })).toHaveAttribute('aria-pressed', 'true')
})

test('an image attached over the panel lands in the visible chat', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { toggle, panel } = await startWithArtifacts(page)
  await toggle.click()
  await expect(panel).toBeVisible()
  await page.getByRole('button', { name: 'Session actions' }).click()
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('menuitem', { name: 'Attach image' }).click()
  await (await chooser).setFiles({ name: 'shot.png', mimeType: 'image/png', buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64') })
  await expect(panel).toHaveCount(0)
  await expect(page.getByLabel('Attachments', { exact: true })).toBeVisible()
})

test('a panel that cannot load says so and can be closed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.route('**/artifacts/ArtifactPane.svelte*', route => route.abort())
  const { toggle, draft } = await startWithArtifacts(page)
  await toggle.click()
  await expect(page.getByRole('alert').filter({ hasText: 'Could not load artifacts' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Retry' })).toBeVisible()
  await toggle.click()
  await expect(page.getByText('Could not load artifacts')).toHaveCount(0)
  await draft.fill('Still usable')
})

for (const [width, opens] of [[390, false], [1280, true]]) test(`a new artifact ${opens ? 'opens the panel' : 'does not cover the chat'} ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 })
  const { toggle, panel, draft, browse } = await startWithArtifacts(page)
  await draft.fill('Half a thought')
  await focusShot(page)
  await page.evaluate(() => window.streams.forEach(s => s.listeners.artifact?.({ data: JSON.stringify({ session: 'chat-test', artifact_id: 'shot', title: 'Header options', focus: true }) })))
  if (opens) {
    await expect(panel).toBeVisible()
    await expect(browse).toBeVisible()
    expect((await panel.boundingBox()).width).toBeLessThan(600)
  } else {
    await page.waitForTimeout(1200)
    await expect(panel).toHaveCount(0)
    await expect(draft).toBeVisible()
    await expect(toggle).toHaveAccessibleName('Artifacts, 1 new')
    await toggle.click()
    await expect(toggle).toHaveAccessibleName('Artifacts')
    await expect(panel.getByRole('button', { name: 'Select Header options' })).toHaveAttribute('aria-pressed', 'true')
    await toggle.click()
  }
  await expect.poll(() => draft.evaluate(el => el.value)).toBe('Half a thought')
})

for (const width of [320, 390, 412]) test(`phone header is two rows in Chat and Terminal ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 })
  await start(page, convo, 'Claude Opus 5.5')
  const header = page.getByRole('group', { name: 'Session header' })
  const views = page.getByRole('group', { name: 'Workspace view' })
  const toolbar = page.getByLabel('Chat toolbar', { exact: true })
  const heightTo = async row => { const top = await header.boundingBox(), last = await row.boundingBox(); return last.y + last.height - top.y }
  await expect(page.getByRole('button', { name: 'Session settings', exact: true })).toBeVisible()
  await expect(page.getByRole('tab')).toHaveCount(0)
  expect(await heightTo(toolbar)).toBeLessThanOrEqual(90)
  for (const name of ['Chat', 'Terminal']) {
    const box = await views.getByRole('button', { name, exact: true }).boundingBox()
    expect(box.width).toBeGreaterThanOrEqual(44)
    expect(box.height).toBeGreaterThanOrEqual(44)
  }
  await captureEvidence(page, { path: resolve(dir, 'after', `phone-chat-${width}.png`) })
  const menuButton = page.getByRole('button', { name: 'Session actions' })
  await menuButton.click()
  await expect(page.getByRole('menuitem', { name: 'Pin session' })).toBeVisible()
  await captureEvidence(page, { path: resolve(dir, 'after', `phone-menu-${width}.png`) })
  await menuButton.click()
  await expect(page.getByRole('menu')).toHaveCount(0)
  await views.getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await expect(toolbar).toHaveCount(0)
  await expect(page.getByRole('tab', { name: '0:pi' })).toBeVisible()
  expect(await heightTo(page.getByRole('tablist', { name: 'tmux windows' }))).toBeLessThanOrEqual(90)
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  await captureEvidence(page, { path: resolve(dir, 'after', `phone-terminal-${width}.png`) })
})

test('compact toolbar is contained in a 640px pane',async({page})=>{await page.setViewportSize({width:1280,height:844});await start(page);const chat=page.getByLabel('Pi chat for chat-test',{exact:true});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeVisible();await chat.evaluate(el=>{el.style.width='640px';el.style.maxWidth='640px';el.style.flex='none'});await expect.poll(async()=>(await measure(page)).paneWidth).toBe(640);expect((await measure(page)).height).toBeLessThanOrEqual(56);expect(await chat.evaluate(el=>el.scrollWidth>el.clientWidth)).toBe(false);await captureEvidence(page, {path:resolve(dir,'after','split-pane-640.png')})})
test('read-only and delayed header controls remain read-only',async({page})=>{await page.setViewportSize({width:390,height:844});const requests=await start(page,{...convo,read_only:true,subagents:{...convo.subagents,state:'stale'}});await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeVisible();await page.getByRole('button',{name:'Subagents',exact:true}).click();await expect(page.getByRole('dialog',{name:'Subagent activity',exact:true})).toContainText('Showing last known activity');await page.keyboard.press('Escape');await expect(page.getByRole('button',{name:'Subagents',exact:true})).toBeFocused();await expect(page.getByRole('button',{name:'Send',exact:true})).toBeDisabled();expect(requests.commandPosts).toHaveLength(0);await captureEvidence(page, {path:resolve(dir,'after','readonly-delayed-390.png')})})
test('waiting and reconnecting remain visible without expanding toolbar',async({page})=>{await page.setViewportSize({width:320,height:844});await start(page);const chat=page.getByLabel('Pi chat for chat-test',{exact:true});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeVisible();await page.evaluate(data=>window.emitHeader(data),{...convo,state:'waiting',revision:2});await expect(chat.locator('header')).toContainText(/needs you/i);expect((await measure(page)).height).toBeLessThanOrEqual(96);await captureEvidence(page, {path:resolve(dir,'after','needs-you-320.png')});await page.evaluate(()=>window.streams.forEach(stream=>stream.onerror?.()));await expect(chat.locator('header')).toContainText('Reconnecting');expect((await measure(page)).height).toBeLessThanOrEqual(96);expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false);await captureEvidence(page, {path:resolve(dir,'after','reconnecting-320.png')})})
test('Escape from a focused history result restores search trigger',async({page})=>{await page.setViewportSize({width:390,height:844});const requests=await start(page);const trigger=page.getByRole('button',{name:'Search messages',exact:true});await trigger.click();const input=page.getByRole('textbox',{name:'Search loaded messages',exact:true});await input.fill('same conversation');const result=page.getByRole('button',{name:/Pi · The same conversation in Chat/});await expect(result).toBeVisible();await result.focus();await page.keyboard.press('Escape');await expect(input).toHaveCount(0);await expect(trigger).toBeFocused();await trigger.click();const close=page.getByRole('button',{name:'Close message search',exact:true});await close.focus();await page.keyboard.press('Escape');await expect(input).toHaveCount(0);await expect(trigger).toBeFocused();expect(requests.commandPosts).toHaveLength(0)})
test('connected empty mobile composer returns to one line',async({page})=>{await page.setViewportSize({width:320,height:844});await start(page);const composer=page.getByRole('combobox',{name:'Message Pi',exact:true});await expect(composer).toBeVisible();await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44);await composer.fill('a short draft');await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44);await composer.fill('');await expect.poll(async()=>(await composer.boundingBox()).height).toBeLessThanOrEqual(44)})

test('canonical model name appears at each toolbar width',async({page})=>{await start(page,convo,'Claude Opus 5.5');for(const width of [320,390,1280]){await page.setViewportSize({width,height:844});await expect(page.getByRole('button',{name:'Session settings',exact:true})).toContainText('Claude Opus');await page.getByRole('combobox',{name:'Message Pi',exact:true}).focus();await captureEvidence(page, {path:resolve(dir,'after',`canonical-opus-${width}.png`)});if(width===390||width===1280){const box=await page.getByLabel('Chat toolbar',{exact:true}).boundingBox();await captureEvidence(page, {path:resolve(dir,'after',width===1280?'header-desktop-closeup.png':'header-mobile-closeup.png'),clip:{x:box.x,y:Math.max(0,box.y-37),width:box.width,height:Math.min(136,844-Math.max(0,box.y-37))}})}}})


test('delayed session focus never steals a restored toolbar control',async({page})=>{await page.setViewportSize({width:390,height:844});await start(page);await page.getByRole('button',{name:'Session settings',exact:true}).click();await expect(page.getByRole('dialog',{name:'Session settings',exact:true})).toBeVisible();await page.getByRole('button',{name:'Close session settings',exact:true}).click();await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeFocused();const search=page.getByRole('button',{name:'Search messages',exact:true});await search.focus();await page.waitForTimeout(350);await expect(search).toBeFocused();await expect(page.getByRole('combobox',{name:'Message Pi',exact:true})).not.toBeFocused()})
