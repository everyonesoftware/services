// Exercise the real frontend against an isolated image-change API fixture.
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from '../node_modules/vite/dist/node/index.js'

const { chromium } = await import(process.env.PLAYWRIGHT_MODULE || 'playwright')
const server = await createServer({ root: fileURLToPath(new URL('../', import.meta.url)), server: { host: '127.0.0.1', port: 0, hmr: false } })
await server.listen()
const browser = await chromium.launch({ ...(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : { channel: process.env.BROWSER_CHANNEL || 'msedge' }), headless: true })
const running = `sha256:${'a'.repeat(64)}`
const local = `sha256:${'b'.repeat(64)}`
const image = 'ghcr.io/acme/web:stable'
const baseContainer = { id: 'abc', name: 'alpha-web-1', project: 'alpha', service: 'web', image, imageId: running, localImageId: local, imageChangeAvailable: true, state: 'running', health: 'healthy', updateAvailable: false, updateStatus: 'unknown' }

async function exercise(viewport) {
  const page = await browser.newPage({ viewport, serviceWorkers: 'block' })
  page.setDefaultTimeout(5000)
  const errors = [], writes = []
  let container = { ...baseContainer }, operations = [], projectReads = 0
  let reply = 'accepted', release
  const held = new Promise(resolve => { release = resolve })
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/**', async route => {
    const request = route.request(), path = new URL(request.url()).pathname
    if (request.method() !== 'GET') {
      writes.push({ method: request.method(), path, key: request.headers()['idempotency-key'], body: request.postDataJSON() })
      if (reply === 'lost') return route.abort('failed')
      if (reply === 'stale') return route.fulfill({ status: 409, body: 'Image or Compose scope changed.' })
      await held
      return route.fulfill({ status: 202, json: { id: 'image-op', project: 'alpha', target: 'abc', action: 'change image', state: 'queued', messages: [] } })
    }
    const fixtures = {
      '/api/auth/status': { setupRequired: false },
      '/api/auth/me': { user: { id: 'fixture', username: 'Fixture', role: 'admin' } },
      '/api/projects': { projects: [{ name: 'alpha', status: 'healthy', containers: [container] }] },
      '/api/monitor': { connected: true, lastChecked: new Date().toISOString(), incidents: [], events: [] },
      '/api/operations': { operations },
      '/api/icons': { available: true, icons: [] },
    }
    if (path === '/api/projects') projectReads++
    return route.fulfill({ json: fixtures[path] ?? {} })
  })
  const review = page.getByRole('button', { name: 'Change image…', exact: true })
  const dialog = page.getByRole('dialog', { name: 'Review image change' })
  const cancel = dialog.getByRole('button', { name: 'Cancel', exact: true })
  const registryChoice = dialog.getByRole('radio', { name: /from the registry/i })
  const localChoice = dialog.getByRole('radio', { name: /already on disk/i })
  const go = () => page.goto(`${server.resolvedUrls.local[0]}#service/alpha/alpha-web-1`)
  const active = locator => locator.evaluate(element => element === document.activeElement)
  try {
    await go()
    await page.getByRole('heading', { name: container.name, exact: true }).waitFor()
    const panel = page.getByRole('region', { name: 'Image', exact: true })
    assert.match(await panel.innerText(), /Configured image/)
    assert.match(await panel.innerText(), /Running image/)
    assert.ok((await panel.innerText()).includes(running))
    assert.equal(await panel.getByText(local, { exact: true }).count(), 0, 'The local image ID stays in source review, not the Image facts')
    assert.match(await panel.innerText(), /registry comparison.*unknown/i)
    await review.click()
    assert.equal(await registryChoice.isChecked(), true)
    assert.ok(await active(cancel))
    assert.match(await dialog.innerText(), /alpha.*web/s)
    assert.match(await dialog.innerText(), /interruption/i)
    assert.match(await dialog.innerText(), /mounted data/i)
    await localChoice.check()
    assert.ok((await dialog.innerText()).includes(local))
    assert.match(await dialog.innerText(), /no registry pull/i)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
    assert.ok(await active(review))
    await review.click()
    assert.equal(await registryChoice.isChecked(), true, 'A fresh review defaults to registry')
    await cancel.click()
    await dialog.waitFor({ state: 'detached' })
    assert.ok(await active(review))
    assert.deepEqual(writes, [])

    await review.click()
    const source = viewport.width < 600 ? 'local' : 'registry'
    if (source === 'local') await localChoice.check()
    const confirm = dialog.getByRole('button', { name: source === 'local' ? 'Confirm & switch' : 'Confirm & update', exact: true })
    await confirm.evaluate(button => { button.click(); button.click() })
    await dialog.getByRole('status').getByText(/submitting/i).waitFor()
    await page.keyboard.press('Escape')
    assert.equal(await dialog.isVisible(), true)
    const box = await dialog.boundingBox()
    assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width && box.y + box.height <= viewport.height)
    const readsBefore = projectReads
    release()
    await dialog.waitFor({ state: 'detached' })
    assert.equal(writes.length, 1)
    assert.deepEqual({ method: writes[0].method, path: writes[0].path, body: writes[0].body }, { method: 'POST', path: '/api/containers/abc/image-change', body: { source, reference: image, runningImageId: running, ...(source === 'local' ? { localImageId: local } : {}) } })
    assert.ok(writes[0].key)
    await page.getByText(/image change accepted/i).waitFor()
    await page.getByRole('link', { name: 'Open Docker activity', exact: true }).click()
    await page.getByText('change image', { exact: true }).waitFor()
    assert.ok(projectReads > readsBefore, 'Acceptance refreshes the inventory')

    reply = 'stale'
    container = { ...baseContainer, localImageId: viewport.width < 600 ? running : undefined }
    operations = [{ id: 'image-op', project: 'alpha', action: 'change image', state: 'complete', messages: [] }]
    await go()
    await page.reload()
    await review.click()
    assert.equal(await localChoice.isDisabled(), true)
    assert.match(await localChoice.evaluate(input => input.parentElement.innerText), viewport.width < 600 ? /already running/i : /no local copy/i)
    await dialog.getByRole('button', { name: 'Confirm & update', exact: true }).click()
    const rejected = dialog.getByRole('alert')
    await rejected.getByText(/scope changed/i).waitFor()
    assert.equal(await dialog.getByRole('button', { name: 'Confirm & update', exact: true }).count(), 0)
    await dialog.getByRole('button', { name: 'Close', exact: true }).click()

    reply = 'lost'
    await review.click()
    await dialog.getByRole('button', { name: 'Confirm & update', exact: true }).click()
    await dialog.getByRole('alert').getByText(/acceptance.*unconfirmed/i).waitFor()
    await dialog.getByRole('link', { name: 'Open Docker activity', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
    assert.equal(new URL(page.url()).hash, '#activity')
    assert.equal(writes.length, 3, 'Lost acceptance never resubmits')
    assert.equal(new Set(writes.map(write => write.key)).size, 3, 'Each explicitly confirmed review has its own intent key')

    container = { ...baseContainer, imageChangeAvailable: false, updateAvailable: true, currentDigest: 'sha256:old', proposedDigest: 'sha256:new' }
    await go()
    await page.reload()
    await page.getByRole('button', { name: 'Review 1 update', exact: true }).waitFor()
    assert.equal(await review.count(), 0, 'No action without server capability; group updates are unchanged')
    assert.deepEqual(errors, [])
    console.log(`PASS Choose source at ${viewport.width}×${viewport.height}: ${source} payload, focus, stale review, uncertain acceptance and capability`)
  } finally { release(); await page.close() }
}

try {
  await exercise({ width: 1200, height: 850 })
  await exercise({ width: 390, height: 640 })
} finally { await browser.close(); await server.close() }
