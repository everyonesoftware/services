import assert from 'node:assert/strict'
import test from 'node:test'
import { changeContainerImage } from './api.ts'
import { canChangeImage } from './imageChange.ts'

const body = { source: 'registry', reference: 'ghcr.io/acme/site:stable', runningImageId: `sha256:${'a'.repeat(64)}` }
const receipt = { id: 'compose-1', project: 'site', target: 'a/b', action: 'change image', state: 'queued', messages: [] }

test('image change eligibility uses server capability, not a detected update or repository digest', () => {
  const container = { id: 'abc', image: body.reference, imageId: body.runningImageId, service: 'web', imageChangeAvailable: true, updateAvailable: false }
  assert.equal(canChangeImage({ name: 'site' }, container), true)
  for (const field of ['imageChangeAvailable', 'id', 'service', 'image', 'imageId']) assert.equal(canChangeImage({ name: 'site' }, { ...container, [field]: undefined, updateAvailable: true }), false, field)
  assert.equal(canChangeImage({ name: 'Standalone' }, container), false)
})

test('image change accepts only the exact operation receipt', async () => {
  assert.deepEqual(await changeContainerImage('a/b', 'site', body, 'intent-1', async (url, options) => {
    assert.equal(url, '/api/containers/a%2Fb/image-change')
    assert.equal(options.method, 'POST')
    assert.equal(new Headers(options.headers).get('Idempotency-Key'), 'intent-1')
    assert.deepEqual(JSON.parse(options.body), body)
    return Response.json(receipt, { status: 202 })
  }), receipt)
  for (const [status, payload] of [[200, receipt], [202, { ...receipt, target: 'someone-else' }], [202, { ...receipt, action: 'update project' }], [202, { ...receipt, project: 'other' }], [202, { ...receipt, messages: null }], [503, null]]) {
    await assert.rejects(changeContainerImage('a/b', 'site', body, 'intent-2', async () => Response.json(payload, { status })), /acceptance is unconfirmed.*Docker activity/)
  }
})

test('image change distinguishes a stale rejection from a stalled submission and never resends', async () => {
  const reply = new Response('The container or image changed.', { status: 409 })
  await assert.rejects(changeContainerImage('a/b', 'site', body, 'intent-3', async () => reply), /container or image changed.*new review/)
  let signal, attempts = 0
  await assert.rejects(changeContainerImage('a/b', 'site', body, 'intent-4', async (_url, options) => {
    attempts++
    signal = options.signal
    return new Promise(() => {})
  }, 10), /acceptance is unconfirmed.*Docker activity/)
  assert.equal(signal.aborted, true)
  assert.equal(attempts, 1)
})
