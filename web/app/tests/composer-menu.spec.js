import { test, expect } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { resolve } from 'node:path'

const dir = resolve(process.cwd(), '../../.artifacts/composer-menu')
const binding = { instance: 'launch-1', session_id: 'chat-1', pane_id: '%1', window_id: '@1' }

async function setup(page) {
  mkdirSync(dir, { recursive: true })
  const conversation = { ...binding, revision: 1, state: 'idle', agent: 'pi', model: 'faux/faux-1', capabilities: { commands: true, queue: true, images: true, text_attachments: true }, messages: [{ id: 'a1', role: 'assistant', text: 'What should I do next?' }] }
  await page.addInitScript(data => {
    localStorage.setItem('devx_authed', '1')
    localStorage.setItem('devx_dictation_cleanup', 'names')
    window.EventSource = class { constructor() { this.closed = false } addEventListener(type, callback) { if (type === 'snapshot') setTimeout(() => { if (!this.closed) callback({ data: JSON.stringify(data) }) }, 0) } close() { this.closed = true } }
  }, conversation)
  await page.route('**/api/**', route => {
    const url = new URL(route.request().url())
    let json = {}
    if (url.pathname === '/api/sessions') json = { sessions: [{ name: 'menu-test', display_name: 'Menu test', project_alias: 'devx', branch: 'main', target_type: 'host', status: { priority: 5, color: 'green', badges: [] }, stale: {}, ports: {}, routes: {} }], stale_summary: { total: 1 } }
    if (url.pathname === '/api/asks/pending') json = { requests: [] }
    if (url.pathname === '/api/settings') json = { usage_enabled: false, dictation_enabled: true }
    if (url.pathname === '/api/windows') json = { windows: [{ index: 0, name: 'pi', active: true }] }
    if (url.pathname === '/api/projects') json = { projects: ['devx'] }
    if (url.pathname === '/api/models') json = { models: ['faux/faux-1'], default: 'faux/faux-1' }
    if (url.pathname === '/api/pi-chat') json = { available: true, binding, snapshot: conversation }
    if (url.pathname === '/api/pi-chat/capabilities') json = { ...binding, commands: [] }
    if (url.pathname.includes('artifacts')) json = { artifacts: [] }
    return route.fulfill({ json })
  })
  await page.goto('/')
}

const places = {
  chat: {
    async open(page) {
      await page.getByRole('button', { name: /^Menu test/ }).click()
      return page.getByRole('combobox', { name: 'Message Pi', exact: true })
    },
    plus: 'Add attachment or command', menu: 'Add to message',
  },
  'new-session': {
    async open(page) {
      await page.evaluate(() => window.dispatchEvent(new CustomEvent('devx:newSession')))
      return page.locator('#session-prompt')
    },
    plus: 'Add photos or files', menu: 'Add to prompt',
  },
}

const inside = (inner, outer) => {
  expect(inner.y).toBeGreaterThanOrEqual(outer.y)
  expect(inner.y + inner.height).toBeLessThanOrEqual(outer.y + outer.height)
}

test('pressing text in the menu keeps it, and the backdrop closes only the menu', async ({ page }) => {
  await setup(page)
  const field = await places['new-session'].open(page)
  const dialog = page.getByRole('dialog', { name: 'New session' })
  const menu = page.getByRole('group', { name: 'Add to prompt' })
  await field.fill('Keep this')
  await page.getByRole('button', { name: 'Add photos or files' }).click()
  await menu.getByText('Sends OpenAI names').click()
  await expect(menu).toBeVisible()
  await page.mouse.click(5, 5)
  await expect(menu).toHaveCount(0)
  await expect(field).toHaveValue('Keep this')
  await page.mouse.click(5, 5)
  await expect(dialog).toHaveCount(0)
})

test('Commands takes the keys of its list', async ({ page }) => {
  await setup(page)
  const field = await places.chat.open(page)
  await page.getByRole('button', { name: 'Add attachment or command' }).click()
  await page.getByRole('button', { name: 'Commands', exact: true }).click()
  await expect(field).toBeFocused()
  await expect(page.getByLabel('Pi commands')).toBeVisible()
})

test('a menu that grows stays in view in the dialog', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 })
  await setup(page)
  await places['new-session'].open(page)
  const card = page.getByRole('dialog', { name: 'New session' }).locator('> div')
  const menu = page.getByRole('group', { name: 'Add to prompt' })
  await page.getByRole('button', { name: 'Add photos or files' }).click()
  await menu.getByLabel('Dictation clean up').selectOption('')
  await menu.getByLabel('Dictation clean up').selectOption('rewrite')
  await expect(async () => inside(await menu.boundingBox(), await card.boundingBox())).toPass({ timeout: 3000 })
})

for (const height of [300, 390]) test(`the chat menu is all in reach in a ${height}px high window`, async ({ page }) => {
  await setup(page)
  await places.chat.open(page)
  await page.getByRole('button', { name: 'Add attachment or command' }).click()
  const menu = page.getByRole('group', { name: 'Add to message' })
  await expect(menu).toBeVisible()
  await page.setViewportSize({ width: 844, height }) // turned while open
  const pane = page.locator('.chat-pane')
  await expect(async () => inside(await menu.boundingBox(), await pane.boundingBox())).toPass({ timeout: 3000 })
  await page.screenshot({ path: resolve(dir, `chat-short-${height}.png`) })
  for (const row of [menu.getByRole('button', { name: 'Photo library' }), menu.getByLabel('Dictation clean up')]) {
    await row.scrollIntoViewIfNeeded()
    inside(await row.boundingBox(), await menu.boundingBox())
  }
})

for (const [name, place] of Object.entries(places)) {
  for (const [width, height, touch] of [[320, 568, true], [390, 844, true], [1280, 844, false]]) {
    test.describe(`${name} ${width}`, () => {
      test.use({ viewport: { width, height }, hasTouch: touch, isMobile: touch, deviceScaleFactor: 2 })
      test('the + menu floats, fits and closes', async ({ page }) => {
        await setup(page)
        const field = await place.open(page)
        const plus = page.getByRole('button', { name: place.plus })
        const menu = page.getByRole('group', { name: place.menu })
        await expect(plus).toBeVisible()
        const boxHeight = async () => (await field.locator('..').boundingBox()).height
        const before = await boxHeight()
        await plus.click()
        await expect(menu).toBeVisible()
        await page.screenshot({ path: resolve(dir, `${name}-${width}.png`) })
        // It lies over the page: the prompt box keeps its size.
        expect(await boxHeight()).toBe(before)
        const rect = await menu.boundingBox()
        expect(rect.x).toBeGreaterThanOrEqual(0)
        expect(rect.y).toBeGreaterThanOrEqual(0)
        expect(rect.x + rect.width).toBeLessThanOrEqual(width)
        expect(rect.y + rect.height).toBeLessThanOrEqual(height)
        expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)).toBe(false)
        // One option to a row, all starting at the same edge.
        const rows = await Promise.all((await menu.getByRole('button').all()).map(row => row.boundingBox()))
        expect(rows.length).toBeGreaterThanOrEqual(3)
        expect(new Set(rows.map(row => Math.round(row.x))).size).toBe(1)
        expect(new Set(rows.map(row => Math.round(row.y))).size).toBe(rows.length)
        if (touch) for (const row of rows) expect(row.height).toBeGreaterThanOrEqual(44)

        await page.keyboard.press('Escape')
        await expect(menu).toHaveCount(0)
        await expect(plus).toBeFocused()
        await expect(field).toBeVisible()
        await plus.click()
        await expect(menu).toBeVisible()
        await plus.click()
        await expect(menu).toHaveCount(0)
        await plus.click()
        await field.click({ position: { x: 20, y: 12 } })
        await expect(menu).toHaveCount(0)
      })
    })
  }
}
