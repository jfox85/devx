import { expectComposerValue } from './composer-value.js'
import { test, expect } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { resolve } from 'node:path'

// Chromium's fake microphone beeps, so real capture, resampling and the
// waveform run here. Only DevX's end of the websocket is faked. Set
// DEVX_DICTATION_WAV to a speech recording for realistic screenshots.
const speech = process.env.DEVX_DICTATION_WAV
test.use({
  viewport: { width: 390, height: 844 },
  deviceScaleFactor: 2,
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', ...(speech ? ['--use-file-for-fake-audio-capture=' + speech] : [])] },
})

const dir = resolve(process.cwd(), '../../.artifacts/pi-chat/dictation')
const binding = { instance: 'launch-1', session_id: 'chat-1', pane_id: '%1', window_id: '@1' }

async function setup(page, agent) {
  mkdirSync(dir, { recursive: true })
  const conversation = { ...binding, revision: 1, state: 'idle', agent, model: 'faux/faux-1', capabilities: { commands: true, queue: true, runtime_updates: true, queue_edit: true }, messages: [{ id: 'a1', role: 'assistant', text: 'What should I do next?' }] }
  const posts = [], audio = [], starts = [], texts = []
  await page.addInitScript(data => {
    localStorage.setItem('devx_authed', '1')
    window.EventSource = class { constructor() { this.closed = false } addEventListener(type, callback) { if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0) } close() { this.closed = true } }
  }, conversation)
  await page.route('**/api/**', route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/sessions') json = { sessions: [{ name: 'voice-test', display_name: 'Voice test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { usage_enabled: false, dictation_enabled: true }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: agent, active: true }] }
    if (url.pathname === '/api/projects') json = { projects: ['devx'] }
    if (url.pathname === '/api/models') json = { models: ['faux/faux-1'], default: 'faux/faux-1' }
    if (url.pathname === '/api/sessions/start') { starts.push(route.request().postDataJSON()); json = { name: 'run-the-tests', display_name: 'Run the tests' } }
    if (url.pathname === '/api/pi-chat') json = { available: true, binding, snapshot: conversation }
    if (url.pathname === '/api/pi-chat/capabilities') json = { ...binding, commands: [] }
    if (url.pathname === '/api/pi-chat/commands' && route.request().method() === 'POST') { posts.push(route.request().postDataJSON()); json = { state: 'accepted' } }
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    return route.fulfill({ json })
  })
  await page.routeWebSocket('**/api/dictation/live', socket => {
    let frames = 0
    socket.onMessage(message => {
      if (typeof message === 'string') texts.push(message)
      if (message.startsWith?.('{')) return
      if (message === 'stop+names') { socket.send(JSON.stringify({ transcript: 'Run the tests in Div X.' })); setTimeout(() => socket.send(JSON.stringify({ text: 'Run the tests in DevX.' })), 300); return }
      if (message === 'stop+rewrite') { socket.send(JSON.stringify({ transcript: 'um so run the the tests and uh fix what fails' })); setTimeout(() => socket.send(JSON.stringify({ text: 'Run the tests and fix what fails.' })), 800); return }
      if (message === 'stop') { socket.send(JSON.stringify({ text: 'Run the tests and fix what fails.' })); return }
      audio.push(message)
      if (++frames === 5) socket.send(JSON.stringify({ partial: 'Run the tests and' }))
    })
  })
  await page.goto('/')
  return { posts, audio, starts, texts }
}
const openChat = page => page.getByRole('button', { name: /^Voice test/ }).click()

// Bars must stay thin and undistorted however wide the box is.
async function expectFineWaveform(page) {
  if (speech) await page.waitForTimeout(3500)
  const wave = await page.getByLabel('Microphone level').evaluate(svg => {
    const bars = [...svg.querySelectorAll('rect')].map(bar => bar.getBoundingClientRect())
    return { width: svg.getBoundingClientRect().width, count: bars.length, widest: Math.max(...bars.map(bar => bar.width)), pitch: bars[1].left - bars[0].left }
  })
  expect(wave.widest).toBeCloseTo(2, 1)
  expect(wave.pitch).toBeCloseTo(4, 1)
  expect(wave.count).toBe(Math.floor(wave.width / 4))
}

for (const [agent, label] of [['pi', 'Pi'], ['agy', 'Antigravity']]) {
  test(`dictates to ${label} with a live waveform and sends directly`, async ({ page }) => {
    const { posts, audio } = await setup(page, agent)
    await openChat(page)
    await page.getByRole('button', { name: 'Dictate message' }).click()
    await expect(page.getByLabel('Live transcript')).toHaveText('Run the tests and')
    const heights = () => page.getByLabel('Microphone level').locator('rect').evaluateAll(bars => bars.map(bar => Number(bar.getAttribute('height'))))
    await expect.poll(async () => Math.max(...await heights())).toBeGreaterThan(8)
    // 50 ms of 24 kHz 16-bit audio per frame, and not silence.
    expect(audio[0].length).toBe(2400)
    expect(audio.some(frame => frame.some(byte => byte !== 0))).toBe(true)
    for (const width of [320, 390, 1280]) {
      await page.setViewportSize({ width, height: 844 })
      expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
      await expect(page.getByRole('button', { name: 'Finish and send' })).toBeInViewport({ ratio: 1 })
      await expectFineWaveform(page)
      await page.screenshot({ path: resolve(dir, `${agent}-recording-${width}.png`) })
    }
    await page.getByRole('button', { name: 'Finish and send' }).click()
    await expect.poll(() => posts.length).toBe(1)
    expect(posts[0]).toMatchObject({ action: 'send', text: 'Run the tests and fix what fails.' })
  })
}

test('finishes into the draft for review, and cancel leaves the draft alone', async ({ page }) => {
  const { posts } = await setup(page, 'pi')
  await openChat(page)
  const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await expect(page.getByRole('button', { name: 'Dictate message' })).toBeVisible()
  await page.screenshot({ path: resolve(dir, 'pi-idle-390.png') })
  await editor.fill('Please:')
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await expect(page.getByLabel('Live transcript')).toBeVisible()
  await page.keyboard.press('Escape')
  await expectComposerValue(editor, 'Please:')
  const last = page.getByRole('status', { name: 'Last dictation' })
  await expect(last).toContainText('Recording discarded.')
  await page.screenshot({ path: resolve(dir, 'pi-discarded-390.png') })
  await last.getByRole('button', { name: 'Restore text' }).click()
  await expectComposerValue(editor, 'Please: Run the tests and')
  await expect(last).toBeEmpty()
  // Typed: under load, the editor can miss a second fill(), with or without dictation.
  await editor.press('ControlOrMeta+A')
  await page.keyboard.type('Please:')
  await expectComposerValue(editor, 'Please:')
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await expect(page.getByRole('button', { name: 'Finish dictation' })).toBeFocused()
  await page.getByRole('button', { name: 'Finish dictation' }).click()
  await expectComposerValue(editor, 'Please: Run the tests and fix what fails.')
  await page.screenshot({ path: resolve(dir, 'pi-review-390.png') })
  expect(posts).toHaveLength(0)
})

for (const width of [390, 1280]) {
  test(`keeps a long draft in view while adding to it at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await setup(page, 'pi')
    await openChat(page)
    const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    const draft = 'This is what I said the first time, and it is long enough to wrap on a phone.'
    await editor.fill(draft)
    await page.getByRole('button', { name: 'Dictate message' }).click()
    await expect(page.getByLabel('Live transcript')).toBeVisible()
    await expect(editor).toBeInViewport({ ratio: 1 })
    await expectComposerValue(editor, draft)
    await expect(page.getByText('Adding to your draft')).toBeVisible()
    // The old text sits above the new.
    const old = await editor.boundingBox(), added = await page.getByLabel('Live transcript').boundingBox()
    expect(old.y + old.height).toBeLessThanOrEqual(added.y)
    await expectFineWaveform(page)
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    await page.screenshot({ path: resolve(dir, `pi-adding-${width}.png`) })
    await page.getByRole('button', { name: 'Finish dictation' }).click()
    await expectComposerValue(editor, draft + ' Run the tests and fix what fails.')
  })
}

test('the shortcut works from the editor: tap to start and finish, hold to talk', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 })
  const { posts } = await setup(page, 'pi')
  await openChat(page)
  const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await editor.fill('First.')
  await page.keyboard.press('Alt+KeyD')
  await expect(page.getByLabel('Live transcript')).toBeVisible()
  await page.keyboard.press('Alt+KeyD')
  const once = 'First. Run the tests and fix what fails.'
  await expectComposerValue(editor, once)
  await expect(editor).toBeFocused()
  await page.keyboard.down('Alt')
  await page.keyboard.down('KeyD')
  await expect(page.getByLabel('Live transcript')).toBeVisible()
  await expect(page.getByText('Let go to finish')).toBeVisible()
  await page.screenshot({ path: resolve(dir, 'pi-holding-1280.png') })
  await page.keyboard.up('KeyD')
  await page.keyboard.up('Alt')
  await expectComposerValue(editor, once + ' Run the tests and fix what fails.')
  expect(posts).toHaveLength(0)
})

test('the shortcut can be changed, is remembered, and can be turned off', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 })
  await setup(page, 'pi')
  await openChat(page)
  const bar = page.getByRole('group', { name: 'Voice dictation' })
  const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  const menu = () => page.getByRole('button', { name: 'Add attachment or command' }).click()
  const change = () => page.getByRole('button', { name: /^Shortcut/ }).click()
  await menu()
  await change()
  await page.keyboard.press('d')
  await expect(page.getByText(/or use a function key/)).toBeVisible()
  await page.screenshot({ path: resolve(dir, 'pi-shortcut-1280.png') })
  await page.keyboard.press('Alt+KeyD') // the current one only counts as a choice here
  await expect(bar).toHaveCount(0)
  await change()
  await page.keyboard.press('Control+Alt+KeyM')
  await expect(page.getByRole('button', { name: /^Shortcut .*M/ })).toBeVisible()
  await expect(page.getByText(/^Dictation shortcut is .*M$/)).toHaveCount(1)
  await page.keyboard.press('Control+Alt+KeyM') // works at once, from the button
  await expect(bar).toBeVisible()
  await page.keyboard.press('Escape')
  await editor.click()
  await page.keyboard.press('Alt+KeyD')
  await expect(bar).toHaveCount(0)
  await page.keyboard.press('Control+Alt+KeyM')
  await expect(bar).toBeVisible()
  await page.keyboard.press('Escape')
  await page.reload()
  await openChat(page)
  await editor.click()
  await page.keyboard.press('Control+Alt+KeyM')
  await expect(bar).toBeVisible()
  await page.keyboard.press('Escape')
  await menu()
  await change()
  await page.keyboard.press('Delete')
  await expect(page.getByRole('button', { name: 'Shortcut off' })).toBeVisible()
  await editor.click()
  await page.keyboard.press('Control+Alt+KeyM')
  await expect(bar).toHaveCount(0)
})

test('fixes names from the conversation when chosen', async ({ page }) => {
  const { texts } = await setup(page, 'pi')
  await openChat(page)
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await expect(page.getByLabel('Live transcript')).toBeVisible()
  expect(texts).toEqual([])
  await page.getByText('Fix names', { exact: true }).click()
  await page.screenshot({ path: resolve(dir, 'pi-fix-names-390.png') })
  await page.getByRole('button', { name: 'Finish dictation' }).click()
  await expect(page.getByText('Fixing names…')).toBeVisible()
  await expectComposerValue(page.getByRole('combobox', { name: 'Message Pi', exact: true }), 'Run the tests in DevX.')
  expect(texts[0]).toContain('What should I do next?')
  expect(texts[1]).toBe('stop+names')
})

for (const width of [320, 390, 1280]) {
  test(`tidies when chosen, and gives the exact words back at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const { posts } = await setup(page, 'pi')
    await openChat(page)
    const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
    await editor.fill('Please:')
    await page.getByRole('button', { name: 'Dictate message' }).click()
    await expect(page.getByLabel('Live transcript')).toBeVisible()
    await page.getByText('Tidy', { exact: true }).click()
    await expect(page.getByRole('radio', { name: 'Tidy' })).toBeChecked()
    await expect(page.getByRole('button', { name: 'Finish and send' })).toHaveCount(0) // reviewed first
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    if (speech) await page.waitForTimeout(3500)
    await page.screenshot({ path: resolve(dir, `pi-tidy-choice-${width}.png`) })
    await page.getByRole('button', { name: 'Finish dictation' }).click()
    await expect(page.getByText('Tidying…')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Use as spoken' })).toBeInViewport({ ratio: 1 })
    await expectComposerValue(editor, 'Please: Run the tests and fix what fails.')
    await page.screenshot({ path: resolve(dir, `pi-tidied-${width}.png`) })
    await page.getByRole('button', { name: 'Use my exact words' }).click()
    await expectComposerValue(editor, 'Please: um so run the the tests and uh fix what fails')
    expect(posts).toHaveLength(0)
  })
}

test('tidied words carry on the sentence at the cursor', async ({ page }) => {
  const { texts } = await setup(page, 'pi')
  await openChat(page)
  const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await editor.fill('Update the  before release')
  await editor.evaluate(el => el.setSelectionRange(11, 11))
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await page.getByText('Tidy', { exact: true }).click()
  await page.getByRole('button', { name: 'Finish dictation' }).click()
  await expectComposerValue(editor, 'Update the Run the tests and fix what fails. before release')
  expect(JSON.parse(texts[0])).toMatchObject({ before: 'Update the ', after: ' before release' })
  await page.evaluate(() => localStorage.removeItem('devx_dictation_cleanup'))
})

test('words go after a link chosen in a draft nobody has opened', async ({ page }) => {
  await setup(page, 'pi')
  await openChat(page)
  const editor = page.getByRole('combobox', { name: 'Message Pi', exact: true })
  await editor.fill('See https://example.com before release')
  await page.waitForTimeout(600) // saved
  await page.reload()
  await openChat(page)
  const chip = editor.locator('[data-inline-url]')
  await expect(chip).toHaveCount(1)
  // A touch on the link selects it without focusing the editor.
  await chip.evaluate(el => {
    const box = el.getBoundingClientRect(), point = { identifier: 1, target: el, clientX: box.x + 8, clientY: box.y + 8 }
    for (const type of ['touchstart', 'touchend']) el.dispatchEvent(Object.assign(new Event(type, { bubbles: true, cancelable: true }), { touches: type === 'touchstart' ? [point] : [], changedTouches: [point] }))
  })
  await expect(page.getByRole('dialog', { name: 'Link options' })).toBeVisible()
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await page.getByRole('button', { name: 'Finish dictation' }).click()
  await expectComposerValue(editor, 'See https://example.com Run the tests and fix what fails. before release')
})

test('counts down before the limit', async ({ page }) => {
  await setup(page, 'pi')
  await openChat(page)
  await page.getByRole('button', { name: 'Dictate message' }).click()
  await expect(page.getByLabel('Live transcript')).toBeVisible()
  await page.evaluate(() => { const now = Date.now; Date.now = () => now() + 585_000 })
  await expect(page.getByText(/^1[0-5]s left$/)).toBeVisible()
  await page.screenshot({ path: resolve(dir, 'pi-countdown-390.png') })
})

test('works in a scrolled new session box, and stops when a dialog covers it', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 420 })
  await setup(page, 'pi')
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:newSession')))
  const box = page.getByRole('dialog', { name: 'New session' })
  await expect(box.getByRole('button', { name: 'Dictate prompt' })).toBeVisible()
  await box.locator('#session-prompt').evaluate(el => { let node = el; while (node && node.scrollHeight <= node.clientHeight + 40) node = node.parentElement; node.scrollTop = 190 })
  await page.keyboard.press('Alt+KeyD')
  await expect(box.getByLabel('Live transcript')).toHaveCount(1)
  await page.keyboard.press('Alt+KeyD')
  await expect(box.locator('#session-prompt')).toHaveValue('Run the tests and fix what fails.')
  await page.keyboard.press('Alt+KeyD')
  await expect(box.getByRole('button', { name: 'Finish dictation' })).toHaveCount(1)
  await box.locator('#session-model').click()
  // The picker keeps the focus, and the keys, when the recording ends behind it.
  const picker = page.locator('[data-overlay] section[role=dialog]')
  await expect(picker).toBeVisible()
  await page.waitForTimeout(600)
  expect(await picker.evaluate(el => el.contains(document.activeElement))).toBe(true)
  await expect(box.locator('#session-prompt')).toHaveValue(/fails\. Run the tests and fix what fails\.$/)
  await page.keyboard.press('Alt+KeyD')
  await expect(box.getByRole('group', { name: 'Voice dictation' })).toHaveCount(0) // behind the picker
  await page.keyboard.press('Escape')
  await expect(picker).toHaveCount(0)
  await expect(box).toBeVisible()
})

for (const width of [390, 1280]) {
  test(`dictates a new session's prompt and starts it at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    const { starts } = await setup(page, 'pi')
    await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:newSession')))
    const box = page.getByRole('dialog', { name: 'New session' })
    const prompt = box.locator('#session-prompt')
    await expect(box.getByRole('button', { name: 'Dictate prompt' })).toBeVisible()
    await page.screenshot({ path: resolve(dir, `new-session-idle-${width}.png`) })

    // Escape discards the recording, not the dialog or what was typed.
    await prompt.fill('First:')
    await box.getByRole('button', { name: 'Dictate prompt' }).click()
    await expect(box.getByLabel('Live transcript')).toBeVisible()
    await expect(prompt).toBeVisible()
    await expect(box.getByRole('button', { name: 'start', exact: true })).toBeDisabled()
    await page.keyboard.press('Escape')
    await expect(prompt).toHaveValue('First:')
    await box.getByRole('button', { name: 'Restore text' }).click()
    await expect(prompt).toHaveValue('First: Run the tests and')
    await prompt.fill('First:')

    // Finish puts the text after it for review, without starting anything.
    await box.getByRole('button', { name: 'Dictate prompt' }).click()
    await box.getByRole('button', { name: 'Finish dictation' }).click()
    await expect(prompt).toHaveValue('First: Run the tests and fix what fails.')
    await expect(prompt).toBeFocused()
    expect(starts).toHaveLength(0)

    // Recording keeps the box's size and any attached files.
    await prompt.fill('')
    await box.locator('#session-files').setInputFiles({ name: 'notes.md', mimeType: 'text/markdown', buffer: Buffer.from('# Notes') })
    await expect(box.getByRole('button', { name: 'Remove notes.md' })).toBeVisible()
    const height = async () => (await prompt.locator('..').boundingBox()).height
    const before = await height()
    await box.getByRole('button', { name: 'Dictate prompt' }).click()
    await expect(box.getByLabel('Live transcript')).toBeVisible()
    await expectFineWaveform(page)
    expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
    const bar = await box.getByRole('group', { name: 'Voice dictation' }).evaluate(el => el.parentElement.parentElement.getBoundingClientRect().height)
    expect(Math.abs(bar - before)).toBeLessThanOrEqual(1)
    await page.screenshot({ path: resolve(dir, `new-session-recording-${width}.png`) })
    await box.getByRole('button', { name: 'Finish and start' }).click()
    await expect.poll(() => starts.length).toBe(1)
    expect(starts[0]).toMatchObject({ prompt: 'Run the tests and fix what fails.', project: 'devx' })
    expect(JSON.stringify(starts[0])).toContain('notes.md')
    await expect(box).toHaveCount(0)
  })
}

test('the + menus say what clean up sends, and fit a narrow phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 844 })
  await setup(page, 'pi')
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:newSession')))
  const box = page.getByRole('dialog', { name: 'New session' })
  await box.getByRole('button', { name: 'Add photos or files' }).click()
  await box.getByLabel('Dictation clean up').selectOption('rewrite')
  await expect(box.locator('p', { hasText: 'Sends OpenAI your draft near the cursor' })).toBeVisible()
  await page.screenshot({ path: resolve(dir, 'new-session-menu-320.png') })
  const outer = await box.locator('#session-prompt').locator('..').boundingBox()
  for (const inner of [box.getByRole('button', { name: 'Dictate prompt' }), box.getByRole('group', { name: 'Dictation settings' })]) {
    const rect = await inner.boundingBox()
    expect(rect.x).toBeGreaterThanOrEqual(outer.x)
    expect(rect.x + rect.width).toBeLessThanOrEqual(outer.x + outer.width)
  }
  await box.getByRole('button', { name: 'Dictate prompt' }).click()
  await expect(box.locator('p', { hasText: 'Sends OpenAI your draft near the cursor' })).toBeVisible()
  await expect(box.getByRole('radio', { name: 'Fix names' })).toHaveAccessibleDescription(/Sends OpenAI names/)
  await page.screenshot({ path: resolve(dir, 'new-session-tidy-320.png') })
})
