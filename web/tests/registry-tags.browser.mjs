// Exercise the built frontend against an isolated same-origin registry-tags API fixture.
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { preview } from '../node_modules/vite/dist/node/index.js'

const { chromium } = await import(process.env.PLAYWRIGHT_MODULE || 'playwright')
let apiFixture
const server = await preview({
  root: fileURLToPath(new URL('../', import.meta.url)), preview: { host: '127.0.0.1', port: 0 },
  plugins: [{ name: 'registry-tags-fixture', configurePreviewServer(server) {
    server.middlewares.use('/api', (req, res) => {
      void apiFixture(req, res).catch(error => { res.statusCode = 500; res.end(String(error)) })
    })
  } }],
})
const origin = new URL(server.resolvedUrls.local[0]).origin
const imageId = `sha256:${'a'.repeat(64)}`
const container = { id: 'fixture/id', name: 'alpha-web-1', project: 'alpha', service: 'web', image: 'ghcr.io/acme/web:stable', imageId, localImageId: imageId, currentDigest: imageId, state: 'running', health: 'healthy', imageChangeAvailable: true }
const routePath = '/api/containers/fixture%2Fid/registry-tags'
const checkedAt = '2026-10-01T14:15:16Z'
const launch = process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : process.env.BROWSER_CHANNEL ? { channel: process.env.BROWSER_CHANNEL } : {}
let browser
try {
  browser = await chromium.launch({ ...launch, headless: true })
  for (const viewport of [{ width: 1200, height: 850 }, { width: 390, height: 640 }]) {
    const page = await browser.newPage({ viewport, serviceWorkers: 'block' })
    page.setDefaultTimeout(5000)
    const requests = [], errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.context().addCookies([{ url: origin, name: 'fixture_session', value: 'registry-tags' }])
    let observation = { ...container, registryTags: { tags: ['saved-tag'], complete: true, checkedAt } }, operations = [], reply = { tags: ['stable', 'v1.2.3'], complete: true, checkedAt }, status = 200
    let release
    let hold = new Promise(resolve => { release = resolve })
    let inventoryHold
    let updateChecks = 0
    apiFixture = async (req, res) => {
      const path = new URL(req.originalUrl, origin).pathname
      const send = (json, status = 200) => {
        if (res.destroyed) return
        res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
        res.end(JSON.stringify(json))
      }
      if (req.method === 'POST' && path === '/api/updates/check') {
        updateChecks++
        observation = { ...observation, registryTags: { tags: ['from-all-projects'], complete: true, checkedAt } }
        res.writeHead(204).end()
        return
      }
      if (req.method !== 'GET' || path.endsWith('/registry-tags')) {
        const responseStatus = status, pending = hold
        const json = responseStatus === 200 && requests.length > 0 ? { ...reply, checkedAt: new Date(Date.parse(checkedAt) + requests.length * 1_000).toISOString() } : reply
        const chunks = []
        for await (const chunk of req) chunks.push(chunk)
        requests.push({ path, method: req.method, body: chunks.length ? JSON.parse(Buffer.concat(chunks).toString()) : null, headers: req.headers })
        await pending
        if (!res.destroyed && responseStatus === 200 && observation && path === routePath) observation = { ...observation, registryTags: json }
        return send(json, responseStatus)
      }
      const fixtures = {
        '/api/auth/status': { setupRequired: false },
        '/api/auth/me': { user: { id: 'fixture', username: 'Fixture', role: 'admin' } },
        '/api/projects': { projects: [{ name: 'alpha', status: 'healthy', containers: observation ? [observation] : [] }] },
        '/api/monitor': { connected: true, lastChecked: new Date().toISOString(), incidents: [], events: [] },
        '/api/operations': { operations },
        '/api/icons': { available: true, icons: [] },
        '/api/logs': { entries: [], hasMore: false },
      }
      if (path === '/api/projects' && inventoryHold) await inventoryHold
      send(fixtures[path] ?? {})
    }
    try {
      await page.goto(`${origin}/#service/alpha/alpha-web-1`)
      const panel = page.getByRole('region', { name: 'Image', exact: true })
      await panel.getByRole('button', { name: 'Change image…', exact: true }).waitFor()
      await panel.getByText('saved-tag', { exact: true }).waitFor()
      const runningImage = panel.locator('dt').getByText('Running image', { exact: true }).locator('..')
      assert.ok(await runningImage.getByText('saved-tag', { exact: true }).isVisible(), 'Saved tags appear inside the Running image row')
      assert.deepEqual(await panel.locator('dt').allTextContents(), ['Configured image', 'Running image', 'Update status', 'Image checked'])
      assert.equal(await panel.getByText(imageId, { exact: true }).count(), 1, 'The running digest is displayed only once')
      assert.deepEqual(requests, [], 'Opening the Image panel does not query registry tags')
      const refresh = panel.getByRole('button', { name: 'Refresh registry tags', exact: true })
      await refresh.waitFor()
      await refresh.evaluate(button => { button.click(); button.click() })
      await panel.getByRole('status').getByText('Refreshing registry tags…').waitFor()
      assert.ok(await refresh.isDisabled())
      release()
      await panel.getByText('v1.2.3', { exact: true }).waitFor()
      await panel.getByText('stable', { exact: true }).waitFor()
      assert.equal(await panel.locator(`time[datetime="${checkedAt}"]`).count(), 1, 'Checked time is visible with the result')
      assert.equal(requests.length, 1, 'Duplicate activation sends a single request')
      const [{ method, path, body, headers }] = requests
      assert.deepEqual({ method, path, body }, { method: 'POST', path: routePath, body: { reference: container.image, runningImageId: container.imageId } })
      assert.equal(headers.origin, origin)
      assert.match(headers.cookie, /fixture_session=registry-tags/)
      assert.equal(headers['content-type'], 'application/json')
      assert.ok(await refresh.isEnabled())
      hold = false

      status = 502
      reply = { error: 'Fixture registry unavailable' }
      await refresh.click()
      await panel.getByRole('alert').getByText(/registry is unavailable/i).waitFor()
      await panel.getByText(/showing results from the last successful check/i).waitFor()
      assert.ok(await panel.getByText('v1.2.3', { exact: true }).isVisible())
      assert.equal(await panel.locator(`time[datetime="${checkedAt}"]`).count(), 1)

      const assertStale = async (code, nextObservation, priorResult, afterRefresh) => {
        await priorResult.waitFor()
        status = code
        observation = nextObservation
        let releaseInventory
        inventoryHold = new Promise(resolve => { releaseInventory = resolve })
        const receivedInventory = page.waitForRequest(request => new URL(request.url()).pathname === '/api/projects' && request.method() === 'GET')
        void receivedInventory.catch(() => {}) // The stale-state assertions may fail before the inventory request.
        let navigations = 0
        const countNavigation = frame => { if (frame === page.mainFrame()) navigations++ }
        page.on('framenavigated', countNavigation)
        try {
          await refresh.click()
          const alert = panel.getByRole('alert')
          await alert.waitFor()
          assert.equal(await priorResult.count(), 0, `HTTP ${code} discards the previous result immediately`)
          assert.equal(await panel.locator('time').count(), 0, `HTTP ${code} discards the previous check time`)
          assert.match(await alert.innerText(), /registry tag results are stale/i)
          await receivedInventory
          releaseInventory()
          await afterRefresh.waitFor()
          assert.equal(navigations, 0, `HTTP ${code} refreshes inventory without navigating or reloading`)
        } finally {
          inventoryHold = undefined
          releaseInventory()
          page.off('framenavigated', countNavigation)
        }
      }

      status = 200
      reply = { tags: ['before-conflict'], complete: true, checkedAt }
      await refresh.click()
      const updatedDigest = `sha256:${'d'.repeat(64)}`
      await assertStale(409, { ...container, imageId: updatedDigest }, panel.getByText('before-conflict', { exact: true }), panel.getByText(updatedDigest, { exact: true }))

      status = 200
      reply = { tags: [], complete: false, checkedAt }
      await refresh.click()
      await panel.getByText(/no matching tags found so far/i).waitFor()
      await panel.getByText(/scan was incomplete/i).waitFor()
      assert.equal(await panel.getByText('v1.2.3', { exact: true }).count(), 0)
      assert.equal(await panel.getByRole('alert').count(), 0)

      reply = { tags: ['partial-tag'], complete: false, checkedAt }
      await refresh.click()
      await panel.getByText('partial-tag', { exact: true }).waitFor()
      assert.ok(await panel.getByText(/scan was incomplete/i).isVisible())

      reply = { tags: [], complete: true, checkedAt }
      await refresh.click()
      const noMatches = panel.getByText('No registry tags match the running image’s repository digest.', { exact: true })
      await noMatches.waitFor()
      assert.equal(await panel.getByText(/scan was incomplete/i).count(), 0)

      await assertStale(404, null, noMatches, page.getByRole('heading', { name: 'Container not found', exact: true }))
      status = 200
      observation = container
      await page.reload()
      await refresh.waitFor()
      await refresh.click()
      await noMatches.waitFor()
      status = 422
      await refresh.click()
      await panel.getByRole('alert').getByText(/not supported for this image/i).waitFor()
      assert.equal(await noMatches.count(), 0, 'A definitive lookup error discards the retained empty result')
      status = 200
      await refresh.click()
      await noMatches.waitFor()

      await page.getByRole('tab', { name: 'Logs', exact: true }).click()
      await panel.waitFor({ state: 'detached' })
      await page.getByRole('tab', { name: 'Overview', exact: true }).click()
      await refresh.waitFor()
      await noMatches.waitFor()
      assert.equal(await panel.locator('time').count(), 1, 'The saved check survives leaving Overview')

      reply = { tags: ['never-show'], complete: true, checkedAt }
      const holdNext = () => {
        let releaseResponse
        hold = new Promise(resolve => { releaseResponse = resolve })
        return releaseResponse
      }
      const startHeldRefresh = async () => {
        const sent = page.waitForRequest(request => new URL(request.url()).pathname === routePath)
        await refresh.focus()
        await page.keyboard.press('Enter')
        await sent
        await panel.getByText('Refreshing registry tags…', { exact: true }).waitFor()
      }
      for (const change of ['navigation', 'running image', 'configured image']) {
        const releaseResponse = holdNext()
        try {
          await startHeldRefresh()
          const aborted = page.waitForEvent('requestfailed', { predicate: request => new URL(request.url()).pathname === routePath })
          if (change === 'navigation') {
            await page.getByRole('link', { name: /View service/i }).click()
            await panel.waitFor({ state: 'detached' })
            await page.getByRole('link', { name: /alpha-web-1/i }).click()
          } else {
            observation = change === 'running image' ? { ...observation, registryTags: undefined, imageId: `sha256:${'b'.repeat(64)}` } : { ...observation, registryTags: undefined, image: 'ghcr.io/acme/web:latest' }
            operations = [{ id: change, project: 'alpha', action: 'update', state: 'complete', messages: [] }]
            await panel.getByText(change === 'running image' ? observation.imageId : observation.image, { exact: true }).waitFor()
          }
          assert.match((await aborted).failure().errorText, /aborted/i)
          await refresh.waitFor()
          assert.ok(await refresh.isEnabled())
          assert.equal(await panel.locator('time').count(), change === 'navigation' ? 1 : 0)
          assert.equal(await panel.getByText('never-show', { exact: true }).count(), 0)
        } finally { releaseResponse(); hold = false }
      }
      assert.equal(requests.length, 14, 'No registry request is started by navigation or changing inventory')

      reply = { tags: ['new-observation'], complete: true, checkedAt }
      await refresh.click()
      await panel.getByText('new-observation', { exact: true }).waitFor()
      assert.deepEqual(requests.at(-1).body, { reference: observation.image, runningImageId: observation.imageId })

      for (const unsupported of [{ image: 'docker.io/acme/web:stable' }, { image: `ghcr.io/acme/web@${container.imageId}` }, { imageId: '' }, { imageId: 'sha256:short' }, { state: 'exited' }, { monitorStatus: 'missing' }]) {
        observation = { ...container, ...unsupported }
        await page.reload()
        await panel.waitFor()
        assert.equal(await refresh.count(), 0, 'Unsupported references and unavailable running identities do not offer a refresh')
      }
      observation = container
      await page.reload()
      await refresh.waitFor()
      const newRequestCount = requests.length
      assert.equal(newRequestCount, 15, 'Reloading and viewing unsupported images never calls the registry endpoint')
      await page.goto(`${origin}/#monitor`)
      await page.getByRole('button', { name: 'Check for updates', exact: true }).click()
      await page.getByText('Image check complete.', { exact: true }).waitFor()
      await page.goto(`${origin}/#service/alpha/alpha-web-1`)
      await panel.getByText('from-all-projects', { exact: true }).waitFor()
      await page.reload()
      await panel.getByText('from-all-projects', { exact: true }).waitFor()
      assert.equal(updateChecks, 1)
      assert.equal(requests.length, newRequestCount, 'Global check and reload do not need container refresh requests')
      status = 401
      await refresh.click()
      await panel.waitFor({ state: 'detached' })
      await page.getByRole('button', { name: 'Sign in', exact: true }).waitFor()
      assert.equal(requests.length, newRequestCount + 1, 'Unauthorized refresh revokes the session without retrying')
      assert.deepEqual(errors, [])
      console.log(`PASS registry tags at ${viewport.width}×${viewport.height}: explicit authenticated request, result/error states, cancellation and eligibility`)
    } finally { release(); await page.close() }
  }
} finally { await browser?.close(); await new Promise(resolve => server.httpServer.close(resolve)) }
