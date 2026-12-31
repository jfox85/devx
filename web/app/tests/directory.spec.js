import { test, expect } from '@playwright/test'

const id = 'si_' + 'a'.repeat(24)
const local = { name: 'shared', project_alias: 'demo', instance_id: id, branch: 'main', target_type: 'host',
  ports: {}, routes: {}, stale: {}, status: { priority: 5, color: 'green', badges: [] } }
const row = worker => ({ worker, name: 'shared', session_id: id, id: worker + '~' + id, state: 'idle', project: 'demo',
  branch: 'feature/remote', online: true, origin: 'https://' + worker + '.example', last_seen: new Date().toISOString() })

async function mockWorker(page, settings) {
  await page.addInitScript(() => localStorage.setItem('devx_authed', '1'))
  await page.route('**/api/**', r => r.fulfill({ json: {} }))
  await page.route('**/api/windows?*', r => r.fulfill({ json: { windows: [] } }))
  await page.route('**/api/sessions', r => r.fulfill({ json: { sessions: [local] } }))
  await page.route('**/api/settings', r => r.fulfill({ json: settings }))
  await page.route('**/api/asks/pending', r => r.fulfill({ json: { requests: [] } }))
  await page.route('**/api/events', r => r.abort())
}

test('mobile location selection combines with search and never sends remote actions locally', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockWorker(page, { worker_id: 'mac', directory_enabled: true })
  const writes = []
  page.on('request', req => {
    if (req.method() !== 'GET' && req.url().includes('/api/')) writes.push(req.url())
  })
  await page.route('**/api/directory?*', r => r.fulfill({ json: r.request().url().includes('cursor=')
    ? { sessions: [row('vm')] } : { sessions: [row('mac')], next_cursor: row('mac').id } }))
  await page.goto('/')
  const filter = page.getByLabel('Filter by location')
  await expect(filter).toBeVisible()
  await expect(page.getByRole('listitem').filter({ hasText: 'shared' })).toHaveCount(2)
  await filter.selectOption('vm')
  await expect(page.getByRole('listitem').filter({ hasText: 'shared' })).toHaveCount(1)
  const remote = page.getByRole('button', { name: 'Open shared on vm, idle' })
  await expect(remote).toBeEnabled()
  await page.getByRole('button', { name: 'Projects', exact: true }).click()
  const search = page.getByLabel('filter sessions')
  await search.fill('main')
  await expect(remote).toHaveCount(0)
  await search.fill('feature/remote')
  await expect(remote).toBeVisible()
  await search.press('ArrowDown')
  await search.blur()
  await page.keyboard.press('Shift+p')
  await expect(page.getByLabel('delete shared')).toHaveCount(0)
  await filter.selectOption('mac')
  await expect(remote).toHaveCount(0)
  await search.fill('')
  await expect(page.getByLabel('delete shared', { exact: false })).toBeVisible()
  expect(writes).toEqual([])
  await filter.selectOption('vm')
  await page.route('https://vm.example/**', r => r.fulfill({ body: 'worker' }))
  await remote.click()
  await expect(page).toHaveURL('https://vm.example/#session=vm~' + id)
})

test('manager reuses the list without local APIs or controls and follows sleep and wake', async ({ page }) => {
  await page.route('http://127.0.0.1:4173/', async route => {
    const response = await route.fetch()
    await route.fulfill({ response, body: (await response.text()).replace('<html ', '<html data-directory ') })
  })
  const localCalls = []
  let online = false
  await page.route('**/api/**', r => {
    if (!r.request().url().includes('/api/directory?')) localCalls.push(r.request().url())
    return r.fulfill({ json: { sessions: [{ ...row('mac'), online }] } })
  })
  await page.goto('/')
  await expect(page.getByRole('button', { name: 'shared on mac, offline' })).toBeDisabled()
  await expect(page.getByLabel('New session')).toHaveCount(0)
  await page.keyboard.press('Control+Shift+c')
  online = true
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await expect(page.getByRole('button', { name: 'Open shared on mac, idle' })).toBeEnabled()
  await expect(page.getByRole('listitem').filter({ hasText: 'shared' })).toHaveCount(1)
  expect(localCalls).toEqual([])
})

test('offline Boat sessions can be removed one at a time or together', async ({ page }) => {
  await mockWorker(page, { worker_id: 'mac', directory_enabled: true })
  const vms = ['a', 'b', 'c'].map(c => 'Boat-' + c.repeat(24))
  const offline = [...vms, 'Boat'].map(worker => ({ ...row(worker), name: 'old-' + worker.slice(0, 6), online: false }))
  const laptop = { ...row('laptop'), online: false }
  let rows = [...offline, laptop, row('vm')]
  let status = 200
  let removeStatus = 204
  const removed = []
  await page.route('**/api/directory?*', r => status === 200 ? r.fulfill({ json: { sessions: rows } }) : r.fulfill({ status }))
  await page.route('**/api/directory/remove', r => {
    if (removeStatus !== 204) return r.fulfill({ status: removeStatus, json: { error: 'disk full' } })
    const { sessions } = r.request().postDataJSON()
    removed.push(sessions)
    rows = rows.filter(item => !(item.id in sessions))
    return r.fulfill({ status: 204 })
  })
  const poll = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  const bulk = page.getByRole('button', { name: 'Remove from list' })
  await page.goto('/')
  await expect(page.getByText('4 offline on Boat')).toBeVisible()
  await expect(page.getByLabel('remove shared on vm')).toHaveCount(0)
  await expect(page.getByLabel('remove shared on laptop')).toBeVisible()

  // Both clicks land on the same spot, so arming must not move the button.
  const box = await page.getByLabel('remove old-Boat-a on ' + vms[0]).boundingBox()
  const spot = [box.x + box.width / 2, box.y + box.height / 2]
  await page.mouse.click(...spot)
  await expect(page.getByLabel('confirm remove old-Boat-a on ' + vms[0])).toBeVisible()
  expect(removed).toEqual([])
  await page.mouse.click(...spot)
  await expect(page.getByText('3 offline on Boat')).toBeVisible()
  expect(removed).toEqual([{ [offline[0].id]: offline[0].last_seen }])
  await expect(page.locator('[data-remove-remote]:focus')).toHaveCount(1)

  // Holding Enter arms the button but never confirms.
  await page.getByLabel('remove old-Boat-b on ' + vms[1]).focus()
  await page.keyboard.down('Enter')
  await page.keyboard.down('Enter')
  await page.keyboard.down('Enter')
  await page.keyboard.up('Enter')
  const armed = page.getByLabel('confirm remove old-Boat-b on ' + vms[1])
  await expect(armed).toBeVisible()
  expect(removed).toHaveLength(1)
  // A new report from the worker cancels the confirmation.
  rows = rows.map(item => item.id === offline[1].id ? { ...item, last_seen: new Date(Date.now() + 500).toISOString() } : item)
  await poll()
  await expect(armed).toHaveCount(0)

  // A resumed VM returns at once.
  rows = [{ ...offline[0], online: true, last_seen: new Date(Date.now() + 1000).toISOString() }, ...rows]
  await poll()
  await expect(page.getByRole('button', { name: 'Open old-Boat-a on ' + vms[0] + ', idle' })).toBeVisible()

  // An outage makes every row look offline. None of them may be removed.
  status = 502
  await poll()
  await expect(page.getByText(/Directory unavailable/)).toBeVisible()
  await expect(bulk).toHaveCount(0)
  await expect(page.locator('[data-remove-remote]')).toHaveCount(0)
  status = 200
  await poll()

  // A search hides rows, so the group action is not offered.
  await page.getByLabel('filter sessions').fill('old')
  await expect(bulk).toHaveCount(0)
  await page.getByLabel('filter sessions').fill('')

  removeStatus = 500
  await bulk.click()
  await page.getByRole('button', { name: 'Confirm remove 3' }).click()
  await expect(page.getByRole('alert')).toBeVisible()
  await expect(page.getByText('3 offline on Boat')).toBeVisible()
  removeStatus = 204

  // A session that goes offline between the clicks was never confirmed.
  await bulk.click()
  rows = rows.map(item => item.id === offline[0].id ? { ...item, online: false } : item)
  await poll()
  await expect(page.getByText('4 offline on Boat')).toBeVisible()
  await page.getByRole('button', { name: 'Confirm remove 3' }).click()
  await expect(page.getByText('1 offline on Boat')).toBeVisible()
  await expect(page.getByText('Removed 3 offline Boat sessions from this list')).toBeAttached()
  await expect(bulk).toBeFocused()
  expect(Object.keys(removed[1]).sort()).toEqual(offline.slice(1).map(item => item.id).sort())
  await expect(page.getByLabel('remove shared on laptop')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open shared on vm, idle' })).toBeVisible()
})

test('a manager outage leaves the local list usable and rejects recycled links', async ({ page }) => {
  await mockWorker(page, { worker_id: 'mac', directory_enabled: true })
  await page.route('**/api/directory?*', r => r.fulfill({ status: 502 }))
  await page.goto('/#session=mac~si_' + 'b'.repeat(24))
  await expect(page.getByText(/Directory unavailable/)).toBeVisible()
  await expect(page.getByText(/no longer available on this worker/)).toBeVisible()
  await expect(page.getByLabel('delete shared', { exact: false })).toBeVisible()
})

test('a valid link opens the current instance on its worker and shows the phone header', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockWorker(page, { worker_id: 'mac' })
  await page.route(/^https?:\/\/[^/]+\/terminal\//, r => r.fulfill({ contentType: 'text/html', body: '<html>terminal</html>' }))
  await page.goto('/#session=mac~' + id)
  const header = page.getByRole('group', { name: 'Session header' })
  await expect(header.getByText('mac', { exact: true })).toBeVisible()
  await expect(header.getByLabel('Rename shared')).toBeVisible()
  await expect(page).toHaveURL('http://127.0.0.1:4173/')
})

test('standalone Web never polls the directory or shows a location filter', async ({ page }) => {
  const calls = []
  await mockWorker(page, {})
  await page.route('**/api/directory**', r => {
    calls.push(r.request().url())
    return r.abort()
  })
  await page.goto('/')
  await expect(page.getByLabel('delete shared')).toBeVisible()
  await expect(page.getByLabel('Filter by location')).toHaveCount(0)
  expect(calls).toEqual([])
})
