import { test, expect } from '@playwright/test'

test('on a phone an ambiguous submit retains the request ID and can be cancelled', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.route('http://127.0.0.1:4173/', async route => {
    const response = await route.fetch()
    await route.fulfill({ response, body: (await response.text()).replace('<html ', '<html data-directory data-dispatch ') })
  })
  const option = { worker: 'mac', project: 'demo', revision: 'a'.repeat(40), agent: 'pi', profile_digest: 'f'.repeat(64) }
  const submissions = []
  const jobs = []
  await page.route('**/api/**', r => {
    const req = r.request()
    const path = new URL(req.url()).pathname
    if (path === '/api/directory') return r.fulfill({ json: { sessions: [] } })
    expect(req.headers()['x-devx-dispatch']).toBe('1')
    if (path === '/api/jobs/options') return r.fulfill({ json: [option] })
    if (path.endsWith('/cancel')) {
      expect(path).toBe('/api/jobs/' + jobs[0].id + '/cancel')
      jobs[0].state = 'cancelled'
      return r.fulfill({ json: jobs[0] })
    }
    expect(path).toBe('/api/jobs')
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      submissions.push(body)
      if (submissions.length === 1) return r.abort()
      jobs.push({ ...option, id: body.id, state: 'queued' })
      return r.fulfill({ json: jobs[0] })
    }
    return r.fulfill({ json: { jobs } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: 'Run on…' }).click()
  await expect(page.getByText(/No recent session/)).toBeVisible()
  await page.getByLabel('First prompt').fill('Run the tests')
  await page.getByText('Queue session').click()
  await page.getByText('Retry submission').click()
  await expect(page.getByText('Queued', { exact: true })).toBeVisible()
  expect(submissions).toHaveLength(2)
  expect(submissions[0]).toEqual(submissions[1])
  expect(submissions[0]).toMatchObject({ ...option, prompt: 'Run the tests', budget_cents: 0, services: 'project' })
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByText('Cancelled')).toBeVisible()
  expect(await page.evaluate(() => document.querySelector('dialog').scrollWidth <= innerWidth)).toBe(true)
})
