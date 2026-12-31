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

test.use({ viewport: { width: 390, height: 844 } })

test('Pi opens Chat without attaching a terminal; switching views preserves shared history', async ({ page }) => {
  const requests = await setup(page)
  await expect(page.getByText('A message from the terminal', { exact: true })).toBeVisible()
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  expect(requests).toHaveLength(0)
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await page.getByRole('button', { name: 'Chat', exact: true }).click()
  await expect(page.getByText('The same conversation in Chat.', { exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
})

test('shell tab retains the terminal and hides the Pi view toggle', async ({ page }) => {
  await setup(page)
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  // On a phone the tmux tabs belong to the Terminal view.
  await expect(page.getByRole('tab')).toHaveCount(0)
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await page.getByRole('tab', { name: '1:shell', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
})

test('explicit Terminal preference survives reopening the Pi tab', async ({ page }) => {
  await setup(page)
  await page.getByRole('group', { name: 'Workspace view' }).getByRole('button', { name: 'Terminal', exact: true }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await page.reload()
  await page.getByRole('button', { name: /^Chat test/ }).click()
  await expect(page.getByTitle('Terminal — chat-test')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toBeVisible()
})

test('non-Pi session keeps existing terminal experience', async ({ page }) => {
  await setup(page, { available: false })
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
})

test('external window selection disables the old Pi composer even if new discovery fails', async ({ page }) => {
  const requests = await setup(page)
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  await page.route('**/api/pi-chat?**', route => {
    if (new URL(route.request().url()).searchParams.get('window') === '1') return route.abort('timedout')
    return route.fallback()
  })
  requests.activateWindow(1)
  await expect(page.getByRole('tab', { name: '1:shell', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 10000 })
  await expect(page.getByLabel('Message Pi')).toHaveCount(0)
  await expect(page.getByLabel('terminal input composer')).toBeVisible()
})

test('mobile chat uses readable prose while code and long output remain contained', async ({ page }, testInfo) => {
  const prose = 'A calmer reading experience, with room for the answer to breathe.'
  const conversation = { ...snapshot, model: 'anthropic-cli/claude-opus-5-5', messages: [
    { id: 'u1', role: 'user', text: 'Can you make this easier to read on my phone?' },
    { id: 'a1', role: 'assistant', text: '## A little more breathing room\n\n' + prose + '\n\nYour conversation stays with the same Pi session. **Terminal is always one tap away.**' },
    { id: 't1', role: 'tool', name: 'read', text: 'Reviewed the mobile chat components.' },
    { id: 'a2', role: 'assistant', text: 'Code keeps its own space:\n\n' + String.fromCharCode(96).repeat(3) + 'js\nconst conversation = ' + JSON.stringify('shared history '.repeat(20)) + '\n' + String.fromCharCode(96).repeat(3) },
  ] }
  // Deterministic live presentation fixture; actual transport is covered by
  // TestPiChatRealPiE2E. Keep the visual capture out of reconnect races.
  await page.addInitScript(data => {
    window.EventSource = class {
      constructor() { this.closed = false }
      addEventListener(type, callback) {
        if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0)
      }
      close() { this.closed = true }
    }
  }, conversation)
  await setup(page, { conversation })
  const paragraph = page.getByText(prose, { exact: true })
  await expect(paragraph).toBeVisible()
  await expect(page.getByLabel('Message Pi')).toBeVisible()
  await page.getByRole('log').evaluate(el => { el.scrollTop = 0 })
  const capture = process.env.DEVX_PI_CHAT_CAPTURE
  if (capture) await page.screenshot({ path: capture })
  else await page.screenshot({ path: testInfo.outputPath('mobile-chat.png') })
  const typography = await paragraph.evaluate(el => {
    const style = getComputedStyle(el)
    return { font: style.fontFamily, size: parseFloat(style.fontSize), line: parseFloat(style.lineHeight), gap: parseFloat(style.marginBottom) }
  })
  expect(typography.font).not.toMatch(/monospace|Menlo|Monaco|Consolas/i)
  expect(typography.size).toBeGreaterThanOrEqual(16)
  expect(typography.line / typography.size).toBeGreaterThanOrEqual(1.5)
  expect(typography.gap).toBeGreaterThanOrEqual(12)
  const code = page.getByRole('log').locator('pre code').first()
  await expect(code).toBeAttached()
  expect(await code.evaluate(el => getComputedStyle(el).fontFamily)).toMatch(/monospace|Menlo|Monaco|Consolas/i)
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  const send = page.getByRole('button', { name: 'Send', exact: true })
  expect((await send.boundingBox()).height).toBeGreaterThanOrEqual(44)
  // Larger prose and an unbroken code line must remain usable on a small
  // phone as well as a wider reading surface.
  for (const width of [320, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    expect(await page.getByLabel('Message Pi').evaluate(el => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16)
    expect((await send.boundingBox()).height).toBeGreaterThanOrEqual(44)
  }
})

function stableConversationEvents(page, conversation) {
  return page.addInitScript(data => {
    const listeners=[]
    window.__emitPiSnapshot = next => listeners.forEach(({source,callback})=>{if(!source.closed)callback({data:JSON.stringify(next)})})
    window.EventSource = class {
      constructor() { this.closed = false }
      addEventListener(type, callback) {
        if (type === 'snapshot') { listeners.push({source:this,callback});setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0) }
      }
      close() { this.closed = true }
    }
  }, conversation)
}

const rawUserMessage = '# Raw user\n\nKeep **literal markup**, `inline code`, and exact spacing.\n'
const rawPiResponse = '## A clear response\n\n**Keep Markdown** and [the link](https://example.com).\n\n```js\nconst answer = "' + 'an-unbroken-code-line-'.repeat(40) + '"\n```\n\nFinal paragraph.\n'
const messagePolishSnapshot = {
  ...snapshot,
  state: 'running', run_id: 'message-polish-run', activity: 'writing',
  messages: [
    { id: 'legacy-user', role: 'user', text: 'Legacy message without a timestamp' },
    { id: 'dated-user', role: 'user', text: rawUserMessage, timestamp: '2026-11-26T22:03:04.000Z' },
    { id: 'dated-response', role: 'assistant', text: rawPiResponse, timestamp: '2026-11-26T22:03:05.000Z' },
    { id: 'bad-date', role: 'assistant', text: 'Older history with an invalid timestamp', timestamp: 'not-a-date' },
    { id: 'streaming-response', role: 'assistant', text: 'Partial output while the response is streaming', timestamp: '2026-11-26T22:03:06.000Z', streaming: true },
  ],
}

test('message footers copy exact raw text and preserve actual timestamps across reload', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await stableConversationEvents(page, messagePolishSnapshot)
  await setup(page, { conversation: messagePolishSnapshot })
  const user = page.getByRole('article', { name: 'Your message', exact: true }).filter({ hasText: 'Raw user' })
  const response = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'A clear response' })
  await expect(user).toBeVisible()
  await user.getByRole('button', { name: 'Copy message', exact: true }).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(rawUserMessage)
  await response.getByRole('button', { name: 'Copy response', exact: true }).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(rawPiResponse)
  await expect(user.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:04.000Z')
  await expect(response.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:05.000Z')
  await expect(page.getByRole('article', { name: 'Your message', exact: true }).filter({ hasText: 'Legacy message' }).locator('time')).toHaveCount(0)
  await expect(page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'invalid timestamp' }).locator('time')).toHaveCount(0)
  const partial = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'Partial output' })
  await expect(partial.getByRole('button', { name: 'Copy response', exact: true })).toHaveCount(0)
  await expect(partial.getByLabel('Streaming response')).toBeAttached()
  await expect(partial.locator('[class*="animate-pulse"], [class*="animate-blink"]')).toHaveCount(0)
  await page.reload()
  await page.getByRole('button', { name: /^Chat test/ }).click()
  await expect(user.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:04.000Z')
  await expect(response.locator('time')).toHaveAttribute('datetime', '2026-11-26T22:03:05.000Z')
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    const copy = response.getByRole('button', { name: 'Copy response', exact: true })
    expect((await copy.boundingBox()).height).toBeGreaterThanOrEqual(44)
  }
})

test('clipboard denial gives actionable feedback and leaves the message readable', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async () => { throw new DOMException('Clipboard permission denied', 'NotAllowedError') } },
    })
  })
  await stableConversationEvents(page, messagePolishSnapshot)
  await setup(page, { conversation: messagePolishSnapshot })
  const response = page.getByRole('article', { name: 'Pi response', exact: true }).filter({ hasText: 'A clear response' })
  const copy = response.getByRole('button', { name: 'Copy response', exact: true })
  await copy.click()
  await expect(response.getByRole('alert')).toContainText(/copy|clipboard/i)
  await expect(copy).not.toHaveText('Copied')
  await expect(response.getByText('Final paragraph.', { exact: true })).toBeVisible()
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  }
})


const autocompleteCatalog = [
  { name: 'name', native: true, usage: '/name [session name]', argument_hint: '[session name]', description: 'Rename this Pi conversation. Full descriptions remain visible while editing arguments.' },
  { name: 'new', native: true, usage: '/new', description: 'Start a fresh Pi conversation.' },
  { name: 'model', native: true, usage: '/model [provider/model]', description: 'Choose a model for this Pi session.' },
  { name: 'notes', native: false, usage: '/notes <long-note-name-without-spaces> [details]', description: 'Open extension notes in Terminal. '+ 'Long command documentation wraps cleanly on a small phone. '.repeat(4) },
]

async function setupAutocomplete(page) {
  const conversation = { ...snapshot, capabilities: { commands: true } }
  await stableConversationEvents(page, conversation)
  return setup(page, { conversation, catalog: autocompleteCatalog })
}

test('slash keyboard completion filters, browses, completes, escapes and never submits', async ({ page }) => {
  const requests = await setupAutocomplete(page)
  const composer = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  const options = page.getByRole('listbox', { name: 'Slash command suggestions' }).getByRole('option')
  await composer.fill('/n')
  await expect(options).toHaveCount(3)
  await expect(options.nth(0)).toHaveAttribute('aria-selected', 'true')
  await composer.press('ArrowDown')
  await expect(options.nth(1)).toHaveAttribute('aria-selected', 'true')
  await expect(composer).toHaveAttribute('aria-activedescendant', await options.nth(1).getAttribute('id'))
  await composer.press('Enter')
  await expectComposerValue(composer,'/new ')
  await expect(composer).toBeFocused()
  await expect(options).toHaveCount(0)
  expect(requests.commandPosts).toHaveLength(0)
  await composer.fill('/na')
  await composer.press('Tab')
  await expectComposerValue(composer,'/name ')
  await expect(composer).toBeFocused()
  await composer.fill('/n')
  await composer.press('ArrowUp')
  await expect(options.last()).toHaveAttribute('aria-selected', 'true')
  await composer.press('Escape')
  await expect(options).toHaveCount(0)
  await expectComposerValue(composer,'/n')
  expect(requests.commandPosts).toHaveLength(0)
})

test('IME Enter leaves slash text untouched; selection keeps focus and documents arguments', async ({ page }) => {
  const requests = await setupAutocomplete(page)
  const composer = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await composer.fill('/na')
  await composer.dispatchEvent('keydown', { key: 'Enter', code: 'Enter', isComposing: true, bubbles: true, cancelable: true })
  await expectComposerValue(composer,'/na')
  await composer.dispatchEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, bubbles: true, cancelable: true })
  await expectComposerValue(composer,'/na')
  await expect(page.getByRole('option')).toHaveCount(1)
  expect(requests.commandPosts).toHaveLength(0)
  await page.getByRole('option').click()
  await expectComposerValue(composer,'/name ')
  await expect(composer).toBeFocused()
  await composer.fill('/name Pixel preview')
  const docs = page.getByLabel('Command documentation', { exact: true })
  await expect(docs).toContainText('/name [session name]')
  await expect(docs).toContainText(autocompleteCatalog[0].description)
  await expect(page.getByRole('listbox')).toHaveCount(0)
  expect(requests.commandPosts).toHaveLength(0)
  await composer.fill('\n/name')
  await expect(page.getByRole('listbox')).toHaveCount(0)
  await composer.fill('/name\nsecond line')
  await expect(page.getByRole('listbox')).toHaveCount(0)
  expect(requests.commandPosts).toHaveLength(0)
})

test.describe('touch command selection', () => {
 test.use({ hasTouch: true })
 for (const width of [390, 1280]) {
  test(`command touch selection and full documentation remain contained at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const requests = await setupAutocomplete(page)
    const composer = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await composer.fill('/n')
    const capture = resolve('..', '..', '.artifacts', 'pi-chat', 'autocomplete')
    mkdirSync(capture, { recursive: true })
    await page.screenshot({ path: resolve(capture, `suggestions-${width}.png`) })
    const option = page.getByRole('option').filter({ hasText: '/notes' })
    await expect(option).toContainText(autocompleteCatalog[3].description)
    // A real browser touch tap must return focus to the software-keyboard composer.
    await option.tap()
    await expect(composer).toBeFocused()
    await expectComposerValue(composer,'/notes ')
    await composer.fill('/notes release notes')
    const docs = page.getByLabel('Command documentation', { exact: true })
    await expect(docs).toContainText(autocompleteCatalog[3].usage)
    await expect(docs).toContainText(autocompleteCatalog[3].description)
    await expect(docs).toContainText('This command opens in Terminal.')
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    await page.screenshot({ path: resolve(capture, `documentation-${width}.png`) })
    expect(requests.commandPosts).toHaveLength(0)
  })
}

})

test('older live Pi bridge explains missing slash commands without sending or restarting it', async ({ page }) => {
  await stableConversationEvents(page, snapshot)
  const requests = await setup(page, { conversation: snapshot })
  const composer = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await composer.fill('/')
  await expect(page.getByText(/This Pi connection needs an update for slash commands.*editable queues/)).toBeVisible()
  await expect(page.getByText(/When its current turn finishes, exit Pi normally and resume with/)).toContainText('devx pi --continue')
  await expect(page.getByRole('listbox', { name: 'Slash command suggestions' })).toHaveCount(0)
  await expectComposerValue(composer,'/')
  expect(requests.commandPosts).toHaveLength(0)
  expect(requests).toHaveLength(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
  const evidence=resolve('..','..','.artifacts','pi-chat','queue')
  mkdirSync(evidence,{recursive:true})
  await page.screenshot({path:resolve(evidence,'legacy-bridge-mobile.png')})
})


test('queue editor preserves unsent edits when another client wins and gates uncertain items', async ({ page }) => {
  const conversation = { ...snapshot, capabilities: { queue: true, queue_edit: true, commands: true }, queue_paused: true, queued_followups: [
    { id: 'q1', version: 1, text: 'First queued follow-up', status: 'queued', image_count: 1, text_attachment_count: 2 },
    { id: 'q2', version: 1, text: 'Already starting', status: 'dispatching' },
    { id: 'q3', version: 1, text: 'Delivery needs checking', status: 'unknown' },
  ] }
  await stableConversationEvents(page, conversation)
  const requests = await setup(page, { conversation, catalog: autocompleteCatalog })
  const region=page.getByRole('region',{name:'Queued messages',exact:true})
  await region.locator('summary').click()
  await expect(region.getByRole('button',{name:'Resume queue',exact:true})).toBeVisible()
  await expect(region.getByRole('article',{name:'Queued message 1',exact:true})).toContainText('1 images · 2 files')
  await expect(region.getByRole('button',{name:'Edit queued message 2',exact:true})).toHaveCount(0)
  await expect(region.getByRole('button',{name:'Edit queued message 3',exact:true})).toHaveCount(0)
  const dismiss=region.getByRole('button',{name:'Dismiss uncertain queued message 3',exact:true})
  await expect(dismiss).toBeDisabled()
  await region.getByRole('checkbox',{name:"I've checked Terminal",exact:true}).check()
  await expect(dismiss).toBeEnabled()
  await region.getByRole('button',{name:'Edit queued message 1',exact:true}).click()
  const editor=page.getByRole('textbox',{name:'Edit queued message',exact:true})
  await editor.fill('My local edit must survive the race')
  const updated={...conversation,revision:2,queued_followups:conversation.queued_followups.map(item=>item.id==='q1'?{...item,version:2,text:'Changed on another client'}:item)}
  await page.evaluate(next=>window.__emitPiSnapshot(next),updated)
  await expect(region.getByText('This message changed or may have started. Your edit has not been sent.')).toBeVisible()
  await expect(editor).toHaveValue('My local edit must survive the race')
  await expect(region.getByRole('button',{name:'Save queued message',exact:true})).toBeDisabled()
  expect(requests.commandPosts).toHaveLength(0)
  await region.getByRole('button',{name:'Copy edit to composer',exact:true}).click()
  await expectComposerValue(page.getByRole('combobox',{name:'Message Pi',exact:true}),'My local edit must survive the race')
  await expect(editor).toHaveCount(0)
  expect(requests.commandPosts).toHaveLength(0)
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
})

const modelPickerCatalog = {
  commands: autocompleteCatalog,
  agent_version: '1.6.1',
  thinking_levels: ['off', 'low', 'medium', 'high', 'xhigh', 'maximum-supported-effort-with-a-long-label'],
  models: [
    { provider: 'anthropic', id: 'claude-opus-5-5', name: 'Claude Opus 5.5', supports_images: true },
    { provider: 'anthropic', id: 'claude-sonnet-5-5', name: 'Claude Sonnet', supports_images: true },
    { provider: 'openai', id: 'gpt-5.5', name: 'GPT 5.5', supports_images: true },
    { provider: 'openai', id: 'gpt-5.5-mini', name: 'GPT 5.5 Mini', supports_images: false },
    { provider: 'anthropic', id: 'shared-a', name: 'Shared model', supports_images: true },
    { provider: 'openai', id: 'shared-o', name: 'Shared model', supports_images: true },
    { provider: 'google', id: 'gemini-pro', name: 'Gemini Pro', supports_images: true },
    { provider: 'a-provider-name-that-is-intentionally-long', id: 'long-model-id-that-must-remain-contained-on-a-phone', name: 'An intentionally long model name for checking narrow layouts', supports_images: true },
  ],
}

async function setupModelPicker(page, {catalog=modelPickerCatalog,currentModel='anthropic/claude-opus-5-5'}={}) {
  const conversation = { ...snapshot, model: currentModel, thinking_level: 'medium', capabilities: { commands: true, models: true, thinking: true, queue_edit: true, runtime_updates: true } }
  await stableConversationEvents(page, conversation)
  const requests = await setup(page, { conversation, catalog })
  await page.getByRole('button', { name: 'Session settings', exact: true }).click()
  return requests
}

test('model picker provider rail, global search and local radio choices do not apply implicitly', async ({ page }) => {
  const requests = await setupModelPicker(page)
  const dialog = page.getByRole('dialog', { name: 'Session settings', exact: true })
  const providers = dialog.getByRole('navigation', { name: 'Model providers', exact: true })
  const search = dialog.getByRole('searchbox', { name: 'Search models', exact: true })
  await expect(search).toBeFocused()
  await expect(providers.getByRole('button')).toHaveCount(4)
  await expect(providers.getByRole('button', { name: 'Provider Anthropic', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(dialog.getByRole('radio')).toHaveCount(3)
  await expect(dialog.getByRole('radio', { name: 'Claude Opus 5.5 · Anthropic', exact: true })).toBeChecked()
  await expect(dialog.getByRole('radio', { name: 'Claude Sonnet 5.5 · Anthropic', exact: true })).toBeVisible()
  await expect(dialog.getByRole('radio', { name: 'Claude Sonnet · Anthropic', exact: true })).toHaveCount(0)
  await expect(dialog.getByText('Current', { exact: true })).toBeVisible()
  await providers.getByRole('button', { name: 'Provider OpenAI', exact: true }).click()
  await expect(dialog.getByRole('radio')).toHaveCount(3)
  await expect(dialog.getByRole('radio', { name: 'Claude Opus 5.5 · Anthropic', exact: true })).toHaveCount(0)
  await dialog.getByRole('radio', { name: 'GPT 5.5 · OpenAI', exact: true }).check()
  await dialog.getByLabel('Thinking level', { exact: true }).selectOption('high')
  await expect(dialog.locator('footer')).toContainText('Effort')
  await expect(dialog.getByLabel('Thinking level', { exact: true })).toHaveValue('high')
  expect(requests.commandPosts).toHaveLength(0)
  await search.fill('Sonnet 5.5')
  await expect(dialog.getByRole('radio', { name: 'Claude Sonnet 5.5 · Anthropic', exact: true })).toBeVisible()
  await expect(dialog.getByRole('radio')).toHaveCount(1)
  await search.fill('Shared model')
  await expect(dialog.getByRole('radio')).toHaveCount(2)
  await expect(dialog.getByRole('radio',{name:'Shared model · Anthropic',exact:true})).toBeVisible()
  await expect(dialog.getByRole('radio',{name:'Shared model · OpenAI',exact:true})).toBeVisible()
  await search.fill('  gEmInI  ')
  await expect(dialog.getByRole('radio')).toHaveCount(1)
  await expect(dialog.getByRole('radio', { name: 'Gemini Pro · Google', exact: true })).toBeVisible()
  await expect(dialog).toContainText('Across all providers')
  await expect(providers.locator('[aria-pressed="true"]')).toHaveCount(0)
  await search.fill('')
  await expect(dialog.getByRole('radio', { name: 'GPT 5.5 · OpenAI', exact: true })).toBeChecked()
  await search.fill('no such model in this catalog')
  await expect(dialog.getByText('No models found', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('radio')).toHaveCount(0)
  await providers.getByRole('button', { name: 'Provider Google', exact: true }).click()
  await expect(search).toHaveValue('')
  await expect(dialog.getByRole('radio', { name: 'Gemini Pro · Google', exact: true })).toBeVisible()
  expect(requests.commandPosts).toHaveLength(0)
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  const trigger=page.getByRole('button', { name: 'Session settings', exact: true })
  await expect(trigger).toBeFocused()
  await trigger.click()
  await expect(dialog.getByRole('radio', { name: 'Claude Opus 5.5 · Anthropic', exact: true })).toBeChecked()
  await expect(dialog.getByLabel('Thinking level', { exact: true })).toHaveValue('medium')
  expect(requests.commandPosts).toHaveLength(0)
})

test('model radio list supports keyboard selection and modal focus without sending changes', async ({ page }) => {
  const requests=await setupModelPicker(page)
  const dialog=page.getByRole('dialog',{name:'Session settings',exact:true})
  await dialog.getByRole('button',{name:'Provider OpenAI',exact:true}).click()
  const first=dialog.getByRole('radio',{name:'GPT 5.5 · OpenAI',exact:true})
  const second=dialog.getByRole('radio',{name:'GPT 5.5 Mini · OpenAI',exact:true})
  await first.check();await first.focus();await first.press('ArrowDown')
  await expect(second).toBeChecked();await expect(second).toBeFocused()
  await second.press('ArrowUp');await expect(first).toBeChecked()
  const apply=dialog.getByRole('button',{name:'Apply settings',exact:true})
  await apply.focus();await apply.press('Tab')
  await expect(dialog.getByRole('button',{name:'Provider Anthropic',exact:true})).toBeFocused()
  const workspaceFocus=await page.evaluate(()=>{
    const label=()=>document.activeElement?.getAttribute('aria-label')
    const before=label()
    window.dispatchEvent(new Event('devx:focusTerminal'))
    return {before,after:label()}
  })
  expect(workspaceFocus).toEqual({before:'Provider Anthropic',after:'Provider Anthropic'})
  await expect(dialog.getByRole('button',{name:'Provider Anthropic',exact:true})).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('button',{name:'Session settings',exact:true})).toBeFocused()
  expect(requests.commandPosts).toHaveLength(0)
})

for(const width of [390,1280]){
  test(`compact model picker current, search and empty views fit ${width}px`, async ({page})=>{
    await page.setViewportSize({width,height:844})
    const requests=await setupModelPicker(page)
    const dialog=page.getByRole('dialog',{name:'Session settings',exact:true})
    const output=resolve('..','..','.artifacts','pi-chat','model-picker')
    mkdirSync(output,{recursive:true})
    await expect(dialog.getByRole('radio',{name:'Claude Opus 5.5 · Anthropic',exact:true})).toBeChecked()
    const box=await dialog.boundingBox();expect(box.width).toBeLessThanOrEqual(420);expect(box.height).toBeLessThan(744)
    expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
    await page.screenshot({path:resolve(output,`selected-${width}.png`)})
    await dialog.getByRole('searchbox',{name:'Search models',exact:true}).fill('gpt')
    await expect(dialog.getByRole('radio')).toHaveCount(2)
    await expect(dialog).toContainText('Across all providers')
    await page.screenshot({path:resolve(output,`search-${width}.png`)})
    await dialog.getByRole('searchbox',{name:'Search models',exact:true}).fill('no match expected')
    await expect(dialog.getByText('No models found',{exact:true})).toBeVisible()
    await page.screenshot({path:resolve(output,`empty-${width}.png`)})
    await dialog.getByRole('button',{name:'Provider a-provider-name-that-is-intentionally-long',exact:true}).click()
    await expect(dialog.getByRole('radio',{name:'An intentionally long model name for checking narrow layouts · a-provider-name-that-is-intentionally-long',exact:true})).toBeVisible()
    expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
    await page.screenshot({path:resolve(output,`long-label-${width}.png`)})
    expect(requests.commandPosts).toHaveLength(0)
    // Clicking the dimmed backdrop cancels this local preview as Escape does.
    await page.getByRole('button',{name:'Dismiss model picker',exact:true}).click({position:{x:5,y:5}})
    await expect(dialog).toHaveCount(0)
    expect(requests.commandPosts).toHaveLength(0)
  })
}

test('pending model Apply keeps its submitted effort and cannot close a reopened picker', async ({page})=>{
  const requests=await setupModelPicker(page)
  const dialog=page.getByRole('dialog',{name:'Session settings',exact:true})
  const controls=[]
  let releaseModel
  const modelReply=new Promise(resolve=>{releaseModel=resolve})
  await page.route('**/api/pi-chat/commands?**',async route=>{
    if(route.request().method()!=='POST')return route.fallback()
    const command=route.request().postDataJSON();controls.push(command)
    if(command.action==='set_model')await modelReply
    return route.fulfill({json:{request_id:command.request_id,state:'accepted'}})
  })
  await dialog.getByRole('button',{name:'Provider OpenAI',exact:true}).click()
  await dialog.getByRole('radio',{name:'GPT 5.5 · OpenAI',exact:true}).check()
  await dialog.getByLabel('Thinking level',{exact:true}).selectOption('high')
  await dialog.getByRole('button',{name:'Apply settings',exact:true}).click()
  await expect.poll(()=>controls.length).toBe(1)
  expect(controls[0]).toMatchObject({action:'set_model',provider:'openai',model_id:'gpt-5.5'})
  await expect(dialog.getByRole('button',{name:'Apply settings',exact:true})).toBeDisabled()
  // These later edits were never submitted. The old Apply must keep High.
  await dialog.getByLabel('Thinking level',{exact:true}).selectOption('low')
  await dialog.getByRole('button',{name:'Provider Google',exact:true}).click()
  await dialog.getByRole('radio',{name:'Gemini Pro · Google',exact:true}).check()
  await dialog.getByRole('button',{name:'Close session settings',exact:true}).click()
  await page.getByRole('button',{name:'Session settings',exact:true}).click()
  await expect(dialog.getByRole('radio',{name:'Claude Opus 5.5 · Anthropic',exact:true})).toBeChecked()
  await expect(dialog.getByLabel('Thinking level',{exact:true})).toHaveValue('medium')
  releaseModel()
  await expect.poll(()=>controls.length).toBe(2)
  expect(controls[1]).toMatchObject({action:'set_thinking',level:'high'})
  await expect(dialog.getByRole('button',{name:'Apply settings',exact:true})).toBeEnabled()
  await expect(dialog).toBeVisible()
  await expect(dialog.getByLabel('Thinking level',{exact:true})).toHaveValue('medium')
  expect(controls.map(command=>command.action)).toEqual(['set_model','set_thinking'])
  expect(requests.commandPosts).toHaveLength(0)
})


for(const width of [320,390,1280]){
 test(`model controls share one footer row with long effort at ${width}px`,async({page})=>{
  await page.setViewportSize({width,height:844})
  const requests=await setupModelPicker(page)
  const dialog=page.getByRole('dialog',{name:'Session settings',exact:true})
  const effort=dialog.getByLabel('Thinking level',{exact:true})
  const output=resolve('..','..','.artifacts','pi-chat','model-picker-polish')
  mkdirSync(output,{recursive:true})
  await effort.selectOption('xhigh')
  await page.screenshot({path:resolve(output,`footer-${width}.png`)})
  await effort.selectOption('maximum-supported-effort-with-a-long-label')
  const apply=dialog.getByRole('button',{name:'Apply settings',exact:true})
  const [selectBox,applyBox,dialogBox]=await Promise.all([effort.boundingBox(),apply.boundingBox(),dialog.boundingBox()])
  expect(Math.abs(selectBox.y+selectBox.height/2-applyBox.y-applyBox.height/2)).toBeLessThanOrEqual(2)
  expect(selectBox.x).toBeGreaterThanOrEqual(dialogBox.x)
  expect(selectBox.x+selectBox.width).toBeLessThanOrEqual(dialogBox.x+dialogBox.width)
  expect(applyBox.x+applyBox.width).toBeLessThanOrEqual(dialogBox.x+dialogBox.width)
  expect(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)).toBe(false)
  await page.screenshot({path:resolve(output,`footer-long-effort-${width}.png`)})
  expect(requests.commandPosts).toHaveLength(0)
 })
}


test('provider logos load from local SVG bytes and picker reports catalog Pi version',async({page})=>{
 const imageRequests=[]
 page.on('request',request=>{if(request.resourceType()==='image')imageRequests.push(request.url())})
 const requests=await setupModelPicker(page)
 const dialog=page.getByRole('dialog',{name:'Session settings',exact:true})
 await expect(dialog.getByLabel('Pi version',{exact:true})).toHaveText('Pi 1.6.1')
 const bytes=[]
 for(const provider of ['Anthropic','OpenAI','Google']){
  const icon=dialog.getByRole('button',{name:'Provider '+provider,exact:true}).locator('img')
  await expect(icon).toHaveCount(1);await expect(icon).toHaveAttribute('alt','')
  await expect.poll(()=>icon.evaluate(image=>image.complete&&image.naturalWidth>0)).toBe(true)
  const src=await icon.getAttribute('src')
  let svg
  if(src.startsWith('data:')){
   const split=src.indexOf(',')
   svg=src.slice(0,split).includes(';base64')?Buffer.from(src.slice(split+1),'base64').toString('utf8'):decodeURIComponent(src.slice(split+1))
  }else{
   const url=new URL(src,page.url());expect(url.origin).toBe(new URL(page.url()).origin)
   const response=await page.request.get(url.href);expect(response.status()).toBe(200)
   expect(response.headers()['content-type']).toMatch(/image\/svg\+xml/)
   svg=await response.text()
  }
  expect(svg).toMatch(/<svg[\s>]/);expect(svg).toMatch(/<(path|circle|polygon|rect|g)[\s>]/)
  bytes.push(svg)
 }
 expect(new Set(bytes).size).toBe(3)
 await expect(dialog.getByRole('button',{name:'Provider a-provider-name-that-is-intentionally-long',exact:true}).locator('svg,img')).toHaveCount(1)
 const external=imageRequests.filter(src=>/^https?:/.test(src)&&new URL(src).origin!==new URL(page.url()).origin)
 expect(external).toEqual([]);expect(requests.commandPosts).toHaveLength(0)
 const output=resolve('..','..','.artifacts','pi-chat','model-picker-polish')
 mkdirSync(output,{recursive:true})
 await dialog.screenshot({path:resolve(output,'picker-closeup-390.png')})
 const versionOutput=resolve('..','..','.artifacts','pi-chat','model-versions')
 mkdirSync(versionOutput,{recursive:true})
 await expect(dialog.getByRole('radio',{name:'Claude Sonnet 5.5 · Anthropic',exact:true})).toBeVisible()
 await dialog.screenshot({path:resolve(versionOutput,'picker-closeup-390.png')})
})

test('missing Pi catalog version uses explicit unavailable wording',async({page})=>{
 const {agent_version,...catalog}=modelPickerCatalog
 const requests=await setupModelPicker(page,{catalog,currentModel:'anthropic/claude-sonnet-5-5'})
 const version=page.getByRole('dialog',{name:'Session settings',exact:true}).getByLabel('Pi version',{exact:true})
 await expect(version).toContainText('Version unavailable')
 await expect(version).not.toContainText('1.6.1')
 await page.getByRole('button',{name:'Close session settings',exact:true}).click()
 await expect(page.getByRole('button',{name:'Session settings',exact:true})).toContainText('Claude Sonnet 5.5')
 expect(requests.commandPosts).toHaveLength(0)
})
