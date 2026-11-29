// Production bundle on loopback: registry review is read-only; only approved targets are submitted.
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { preview } from '../node_modules/vite/dist/node/index.js'

const { chromium } = await import(process.env.PLAYWRIGHT_MODULE || 'playwright')
const deferred = () => { let resolve; const promise = new Promise(done => { resolve = done }); return { promise, resolve } }
const digest = digit => `sha256:${digit.repeat(64)}`
const container = (service, proposedDigest, extra = {}) => ({ id: service, name: `alpha-${service}-1`, project: 'alpha', service, image: `ghcr.io/acme/${service}:stable`, state: 'running', health: 'healthy', currentDigest: digest('a'), proposedDigest, updateAvailable: !!proposedDigest, updateStatus: proposedDigest ? 'available' : 'current', ...extra })
const project = (...containers) => ({ name: 'alpha', status: 'healthy', containers })
const cached = project(container('web', digest('b')))
const current = project(container('web', undefined, { updateStatus: 'current' }))
const unknown = project(container('web', undefined, { currentDigest: undefined, updateStatus: 'unknown' }))
const invalidOffer = project(container('web', digest('b'), { currentDigest: undefined, updateStatus: 'unknown' }))
const conflictingReplicas = project(container('web', digest('b')), container('web', digest('c'), { id: 'replica' }))
const rollback = project(container('web', digest('b'), { updateStatus: 'rollback', updateAvailable: false }))
const reviewed = project(container('web', digest('c')), container('web', digest('c'), { id: 'replica', name: 'alpha-web-2' }), container('db', digest('d'), { updateRelation: 'newer' }))
let fixture, browser
const server = await preview({ root: fileURLToPath(new URL('../', import.meta.url)), preview: { host: '127.0.0.1', port: 0 }, plugins: [{ name: 'review-fixture', configurePreviewServer(server) {
  server.middlewares.use('/api', (req, res) => void fixture(req, res).catch(error => { res.writeHead(500).end(String(error)) }))
} }] })
const origin = new URL(server.resolvedUrls.local[0]).origin
try {
  browser = await chromium.launch({ ...(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {}), headless: true })
  for (const width of [1200, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 640 }, serviceWorkers: 'block' })
    page.setDefaultTimeout(5000)
    const errors = [], writes = []
    page.on('pageerror', error => errors.push(error.message))
    let inventory = cached, result = current, reviewStatus = 200, reads = 0, aborted = 0, globalChecks = 0, hold, mismatch = false
    fixture = async (req, res) => {
      const path = new URL(req.originalUrl, origin).pathname
      const json = (value, status = 200) => { if (!res.destroyed) res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(value)) }
      if (req.method === 'POST' && path === '/api/projects/alpha/update-review') {
        reads++
        res.once('close', () => { if (!res.writableEnded) aborted++ })
        const pending = hold, snapshot = result, status = reviewStatus
        if (pending) await pending.promise
        if (!res.destroyed && status === 200) inventory = snapshot
        return json(status === 200 ? { project: snapshot } : { error: 'Fixture registry unavailable' }, status)
      }
      if (req.method === 'POST' && path === '/api/updates/check') { globalChecks++; return res.writeHead(204).end() }
      if (req.method !== 'GET') {
        const chunks = []
        for await (const chunk of req) chunks.push(chunk)
        const body = JSON.parse(Buffer.concat(chunks).toString())
        writes.push({ path, key: req.headers['idempotency-key'], body })
        const updateTargets = mismatch ? body.targets.map(target => ({ ...target, digest: digest('a') })) : [...body.targets].reverse()
        return json({ id: 'confirmed-alpha', project: 'alpha', action: 'update project', state: 'queued', messages: [], updateTargets }, 202)
      }
      return json({
        '/api/auth/status': { setupRequired: false }, '/api/auth/me': { user: { id: 'fixture', username: 'Fixture', role: 'admin' } },
        '/api/projects': { projects: [inventory] }, '/api/monitor': { connected: true, lastChecked: new Date().toISOString(), incidents: [], events: [] },
        '/api/operations': { operations: [] }, '/api/icons': { available: true, icons: [] },
      }[path] ?? {})
    }
    const review = page.getByRole('button', { name: 'Review 1 update', exact: true })
    const dialog = page.getByRole('dialog')
    const confirm = dialog.getByRole('button', { name: 'Confirm & update', exact: true })
    const expectRequest = () => page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === '/api/projects/alpha/update-review')
    const noConfirm = async () => {
      assert.equal(await confirm.count() > 0 && await confirm.isEnabled(), false)
      assert.deepEqual(writes, [])
    }
    try {
      await page.goto(origin)
      await page.getByRole('button', { name: 'Check for updates', exact: true }).click()
      const checkBanner = page.getByRole('status').filter({ hasText: 'Image check complete.' })
      const dismissBanner = checkBanner.getByRole('button', { name: 'Dismiss', exact: true })
      await dismissBanner.waitFor()
      assert.equal(await dismissBanner.textContent(), '×')
      const bannerRect = await checkBanner.boundingBox(), dismissRect = await dismissBanner.boundingBox()
      assert.ok(bannerRect.x + bannerRect.width - dismissRect.x - dismissRect.width < 20, 'Dismiss control sits at the right edge of the banner')
      await dismissBanner.click()
      await checkBanner.waitFor({ state: 'detached' })
      assert.equal(globalChecks, 1)
      hold = deferred()
      await review.click()
      await dialog.getByRole('status').getByText(/checking.*image/i).waitFor()
      assert.equal(await dialog.locator('.notice').count(), 0, 'Dialog results are inline feedback, not dismissible banners')
      await noConfirm()
      assert.equal(await dialog.getByText(digest('b'), { exact: true }).count(), 0)
      hold.resolve(); hold = null
      await dialog.getByRole('status').getByText(/already current/i).waitFor()
      await noConfirm()
      await dialog.getByRole('button', { name: 'Close', exact: true }).click()
      await review.waitFor({ state: 'detached' })

      for (const [status, snapshot, message] of [[200, unknown, /cannot verify/i], [200, invalidOffer, /cannot verify/i], [200, conflictingReplicas, /cannot verify/i], [200, rollback, /rollback detected/i], [404, null, /no longer in the inventory/i]]) {
        inventory = cached
        result = snapshot
        reviewStatus = status
        await page.reload()
        await review.click()
        await dialog.getByText(message).waitFor()
        assert.equal(await dialog.getByText(/already current/i).count(), 0)
        await noConfirm()
        await dialog.getByRole('button', { name: 'Close', exact: true }).click()
      }

      inventory = cached
      reviewStatus = 502
      await page.reload()
      await review.click()
      await dialog.getByRole('alert').getByText(/cannot verify/i).waitFor()
      await noConfirm()
      const retry = dialog.getByRole('button', { name: 'Retry check', exact: true })
      assert.ok(await retry.isEnabled())
      reviewStatus = 200
      result = reviewed
      const beforeRetry = reads
      await retry.click()
      await confirm.waitFor()
      assert.equal(reads, beforeRetry + 1)
      assert.ok(await confirm.isEnabled())
      await dialog.getByText(digest('c'), { exact: true }).waitFor()
      await dialog.getByText(digest('d'), { exact: true }).waitFor()
      await dialog.getByText(/different image/i).first().waitFor()
      await dialog.getByText(/newer image/i).first().waitFor()
      assert.equal(await dialog.getByText(digest('b'), { exact: true }).count(), 0)
      assert.deepEqual(writes, [])
      assert.ok(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth))
      await confirm.evaluate(button => { button.click(); button.click() })
      await dialog.waitFor({ state: 'detached' })
      assert.equal(writes.length, 1)
      assert.equal(writes[0].path, '/api/projects/alpha/update')
      assert.match(writes[0].key, /^[0-9a-f]{32}$/)
      assert.deepEqual(writes[0].body.targets.sort((a, b) => a.service.localeCompare(b.service)), [
        { service: 'db', reference: 'ghcr.io/acme/db:stable', digest: digest('d') },
        { service: 'web', reference: 'ghcr.io/acme/web:stable', digest: digest('c') },
      ])
      await page.getByText('Queued', { exact: true }).waitFor()

      for (const action of ['cancel', 'navigate']) {
        inventory = cached
        await page.reload()
        hold = deferred()
        const request = expectRequest()
        await review.click()
        await request
        if (action === 'cancel') await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
        else await page.evaluate(() => { location.hash = '#service/alpha' })
        await dialog.waitFor({ state: 'detached' })
        await assertEventually(() => aborted === (action === 'cancel' ? 1 : 2))
        hold.resolve(); hold = null
        assert.equal(writes.length, 1)
      }
      mismatch = true
      inventory = cached
      await page.reload()
      await review.click()
      await confirm.click()
      await dialog.getByRole('alert').getByText(/acceptance is unconfirmed.*Check Docker activity/i).waitFor()
      await dialog.getByRole('link', { name: 'Open Docker activity' }).waitFor()
      assert.equal(await confirm.count(), 0)
      assert.equal(await retry.count(), 0)
      await dialog.getByRole('button', { name: 'Close', exact: true }).click()
      assert.equal(await page.getByText('Queued', { exact: true }).count(), 0)
      assert.equal(writes.length, 2, 'A mismatched receipt must not trigger another submission')
      assert.deepEqual(errors, [])
      console.log(`PASS ${width}px: fresh review, read retry, exact approved targets, cancellation and uncertain mismatched receipt without retry`)
    } finally { hold?.resolve(); await page.close() }
  }
} finally { await browser?.close(); await server.close() }

async function assertEventually(predicate) {
  for (let i = 0; i < 100 && !predicate(); i++) await new Promise(resolve => setTimeout(resolve, 25))
  assert.ok(predicate(), 'HTTP fixture observed the cancelled browser request')
}
