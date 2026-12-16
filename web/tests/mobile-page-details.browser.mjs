// Real React pages with isolated browser-only APIs; no live provider writes.
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import { createServer } from '../node_modules/vite/dist/node/index.js'
const { chromium } = await import(process.env.PLAYWRIGHT_MODULE || 'playwright')
const server = await createServer({ root: fileURLToPath(new URL('../', import.meta.url)), server: { host: '127.0.0.1', port: 0, hmr: false } })
await server.listen()
const browser = await chromium.launch({ ...(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : { channel: process.env.BROWSER_CHANNEL || 'msedge' }), headless: true })
const failures = []
const capture = async (page, name) => {
  if (!process.env.MOBILE_DETAILS_SCREENSHOT_DIR) return
  await mkdir(process.env.MOBILE_DETAILS_SCREENSHOT_DIR, { recursive: true })
  await page.screenshot({ path: join(process.env.MOBILE_DETAILS_SCREENSHOT_DIR, `${name}.png`) })
}
const sizes = [{ width: 390, height: 844 }, { width: 320, height: 640 }, { width: 390, height: 600 }, { width: 320, height: 560 }]
const font = async (locator, size) => {
  for (const item of await locator.all()) assert.equal(await item.evaluate(el => getComputedStyle(el).fontSize), `${size}px`, `${await item.textContent()} typography`)
  assert.ok(await locator.count(), 'Typography assertion matched real content')
}
const target = async locator => {
  for (const item of await locator.all()) assert.ok((await item.boundingBox()).height >= 48, `${await item.textContent()} has a 48px target`)
}
const fits = async page => {
  const geometry = await page.evaluate(() => {
    const content = document.querySelector('.app-content')
    return { docX: document.documentElement.scrollWidth - innerWidth, docY: document.documentElement.scrollHeight - innerHeight, contentX: content.scrollWidth - content.clientWidth }
  })
  for (const [key, value] of Object.entries(geometry)) assert.ok(value <= 1, `${key}: ${value}`)
}
async function fixture(viewport, hash) {
  const context = await browser.newContext({ viewport, locale: 'en-US', timezoneId: 'America/Los_Angeles' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const errors = [], writes = []
  page.on('pageerror', error => errors.push(error.message))
  const operation = { id: 'running', project: 'monitor-with-a-long-project-name', action: 'update project', state: 'running', phase: 'pulling', queuedAt: '2026-11-12T07:58:12Z', startedAt: '2026-11-12T07:59:12Z', messages: ['a24c9d02 Downloading 64 MB / 100 MB', 'Browser fixture output retained'] }
  await context.route('**/api/**', async route => {
    const req = route.request(), path = new URL(req.url()).pathname
    if (req.method() !== 'GET') writes.push(`${req.method()} ${path}`)
    if (path === '/api/auth/status') return route.fulfill({ json: { setupRequired: false } })
    if (path === '/api/auth/me') return route.fulfill({ json: { user: { id: 'fixture-admin', username: 'Browser fixture', role: 'admin' } } })
    if (path === '/api/operations') return route.fulfill({ json: { operations: [operation] } })
    if (path === '/api/monitor') return route.fulfill({ json: { connected: true, lastChecked: new Date().toISOString(), incidents: [], events: [{ id: 'healthy', project: 'monitor-with-a-long-project-name', name: 'monitor-web-1', kind: 'healthy', message: 'Recovered after a health check; all meaningful event details remain readable.', time: '2026-11-12T08:00:19Z' }] } })
    if (path === '/api/projects') return route.fulfill({ json: { projects: [] } })
    if (path === '/api/icons') return route.fulfill({ json: { available: false, icons: [] } })
    throw new Error(`Unexpected fixture request ${req.method()} ${path}`)
  })
  await page.goto(`${server.resolvedUrls.local[0]}#${hash}`)
  return { context, page, errors, writes }
}
async function activity(viewport) {
  const { context, page, errors, writes } = await fixture(viewport, 'activity')
  try {
    await page.locator('.activity-feed .operation-identity strong').waitFor()
    await font(page.locator('.activity-feed .operation-identity strong,.activity-event-identity strong'), 18)
    await font(page.locator('.activity-event-identity p'), 16)
    await font(page.locator('.activity-feed .operation-identity > span,.activity-event-identity > span,.activity-duration small,.activity-clock,.activity-date'), 14)
    for (const row of await page.locator('.activity-feed summary,.activity-event').all()) {
      const g = await row.evaluate(el => {
        const bounds = selector => { const r = el.querySelector(selector).getBoundingClientRect(); return { x: r.x, y: r.y, right: r.right, bottom: r.bottom } }
        return { identity: bounds('.operation-identity,.activity-event-identity'), status: bounds('.status-badge,.activity-event-kind'), duration: bounds('.activity-duration'), time: bounds('.activity-clock'), date: bounds('.activity-date'), stamp: el.querySelector('time').textContent }
      })
      assert.ok(g.identity.bottom <= g.status.y + 1, 'Full-width identity precedes status')
      assert.ok(g.identity.bottom <= g.duration.y + 1, 'Duration follows identity')
      assert.ok(g.identity.x < g.status.right, 'Identity is not squeezed into a status-side column')
      assert.ok(Math.abs(g.time.y - g.date.y) < 1 && g.time.right < g.date.x, 'Time/date inline')
      assert.match(g.stamp, /\d{2}:\d{2}:\d{2} [AP]M · 2026-11-12|\d{2}:\d{2}:\d{2} [AP]M · 2026-11-11/)
    }
    assert.ok(await page.locator('.activity-event-kind i').isVisible())
    await capture(page, `activity-${viewport.width}x${viewport.height}`)
    await page.locator('.activity-feed summary').click()
    await font(page.locator('.activity-feed .operation-latest,.activity-feed .output-heading h3,.activity-feed .output-controls label'), 16)
    await font(page.locator('.activity-feed .operation-terminal,.activity-feed .operation-timestamps'), 14)
    await target(page.locator('.activity-feed .output-controls label'))
    await page.getByLabel('Show raw output', { exact: true }).check()
    await page.getByLabel('Follow output', { exact: true }).uncheck()
    assert.match(await page.locator('.operation-terminal').textContent(), /Browser fixture output retained/)
    await fits(page)
    await page.getByRole('searchbox', { name: 'Search activity' }).fill('Recovered')
    assert.equal(await page.locator('.activity-event').count(), 1)
    assert.equal(await page.locator('.activity-feed .operation-row').count(), 0)
    assert.deepEqual(writes, []); assert.deepEqual(errors, [])
  } finally { await context.close() }
}
try {
  if (!process.env.MOBILE_DETAILS_CASE || process.env.MOBILE_DETAILS_CASE === 'activity') for (const viewport of sizes) {
    try { await activity(viewport); console.log(`PASS mobile Activity ${viewport.width}x${viewport.height}`) }
    catch (error) { failures.push(`Activity ${viewport.width}x${viewport.height}: ${error.stack}`) }
  }
  assert.deepEqual(failures, [])
} finally { await browser.close(); await server.close() }