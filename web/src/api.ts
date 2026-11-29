import type { Icon, IconList, IconTarget, ImageChangeRequest, Operation, Project, ProjectUpdateTarget, RegistryTagsResult, ResolutionDecision, UpdateEvent } from './types.ts'

async function resolutionRequest<T>(path: string, body: unknown, read: (response: Response) => Promise<T>, fetcher: typeof fetch, timeoutMs: number): Promise<T> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      reject(new Error('Request timed out; the outcome is unconfirmed. Refresh monitoring before retrying.'))
      controller.abort()
    }, timeoutMs)
  })
  const request = async () => {
    const response = await fetcher(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: controller.signal })
    if (!response.ok) throw new Error((await response.text()).trim() || `Resolution request failed (${response.status})`)
    return await read(response)
  }
  try { return await Promise.race([request(), timeout]) }
  finally { clearTimeout(timer) }
}

export function resolveIncidents(decisions: ResolutionDecision[], fetcher: typeof fetch = fetch, timeoutMs = 15_000): Promise<{ undoToken: string }> {
  return resolutionRequest('/api/monitor/resolve', { decisions }, async response => {
    const result = await response.json() as { undoToken: string }
    if (!result || typeof result.undoToken !== 'string' || !result.undoToken) throw new Error('Missing Undo token; the outcome is unconfirmed. Refresh monitoring before retrying.')
    return result
  }, fetcher, timeoutMs)
}

export function undoResolution(token: string, fetcher: typeof fetch = fetch, timeoutMs = 15_000): Promise<void> {
  return resolutionRequest('/api/monitor/undo', { token }, async () => {}, fetcher, timeoutMs)
}

async function iconRequest<T>(url: string, options: RequestInit, fetcher: typeof fetch, timeoutMs: number): Promise<T> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      reject(new Error(options.method === 'GET' ? 'Icon request timed out.' : 'Icon request timed out; the outcome is unconfirmed. Refresh before retrying.'))
      controller.abort()
    }, timeoutMs)
  })
  const request = async () => {
    const response = await fetcher(url, { ...options, signal: controller.signal })
    if (!response.ok) throw new Error((await response.text()).trim() || `Icon request failed (${response.status})`)
    return response.status === 204 ? undefined as T : await response.json() as T
  }
  try { return await Promise.race([request(), timeout]) }
  finally { clearTimeout(timer) }
}

export function getIcons(fetcher: typeof fetch = fetch, timeoutMs = 12_000): Promise<IconList> {
  return iconRequest('/api/icons', { method: 'GET', cache: 'no-store' }, fetcher, timeoutMs)
}

export function saveIcon(target: IconTarget, url: string, fetcher: typeof fetch = fetch, timeoutMs = 30_000): Promise<Icon> {
  return iconRequest('/api/icons', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ kind: target.kind, key: target.key, url }) }, fetcher, timeoutMs)
}

export function uploadIcon(target: IconTarget, file: File, fetcher: typeof fetch = fetch, timeoutMs = 30_000): Promise<Icon> {
  return iconRequest(`/api/icons/upload?kind=${encodeURIComponent(target.kind)}&key=${encodeURIComponent(target.key)}`, { method: 'PUT', headers: { 'Content-Type': file.type || 'application/octet-stream' }, body: file }, fetcher, timeoutMs)
}

export function deleteIcon(target: IconTarget, fetcher: typeof fetch = fetch, timeoutMs = 12_000): Promise<void> {
  return iconRequest(`/api/icons?kind=${encodeURIComponent(target.kind)}&key=${encodeURIComponent(target.key)}`, { method: 'DELETE' }, fetcher, timeoutMs)
}

export async function checkForUpdates(fetcher: typeof fetch = fetch): Promise<void> {
  const response = await fetcher('/api/updates/check', { method: 'POST' })
  if (!response.ok) throw new Error((await response.text()).trim() || `Image check failed (${response.status})`)
}

export async function acknowledgeOperation(id: string, fetcher: typeof fetch = fetch): Promise<void> {
  const response = await fetcher(`/api/operations/${encodeURIComponent(id)}/acknowledge`, { method: 'POST', signal: AbortSignal.timeout(15_000) })
  if (!response.ok) throw new Error((await response.text()).trim() || `Acknowledgement failed (${response.status})`)
}

export class RegistryTagsError extends Error {
  readonly kind: 'stale' | 'transient'

  constructor(message: string, kind: 'stale' | 'transient') {
    super(message)
    this.kind = kind
  }
}

export async function refreshRegistryTags(id: string, reference: string, runningImageId: string, signal: AbortSignal): Promise<RegistryTagsResult> {
  const timeout = AbortSignal.timeout(35_000)
  // AuthGate wraps browser fetch so a same-origin API 401 still revokes the session.
  const response = await fetch(`/api/containers/${encodeURIComponent(id)}/registry-tags`, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ reference, runningImageId }), signal: AbortSignal.any([signal, timeout]),
  }).catch(() => {
    throw new RegistryTagsError(timeout.aborted ? 'The registry tag check timed out. Try refreshing again.' : 'Registry tags could not be refreshed. Check your connection and try again.', 'transient')
  })
  if (response.status === 409) throw new RegistryTagsError('Registry tag results are stale: the running container or its image details changed.', 'stale')
  if (response.status === 404) throw new RegistryTagsError('Registry tag results are stale: the container was not found.', 'stale')
  if (response.status === 422) throw new Error('Registry tag lookup is not supported for this image or its running repository digest is unavailable.')
  if (response.status === 502) throw new RegistryTagsError('The registry is unavailable or the repository is not public. Only public GHCR repositories are supported.', 'transient')
  if (response.status === 408 || response.status === 429 || response.status >= 500) throw new RegistryTagsError(`Registry tags could not be refreshed (${response.status}).`, 'transient')
  if (!response.ok) throw new Error(`Registry tags could not be refreshed (${response.status}).`)
  const result = await response.json().catch(() => null) as RegistryTagsResult | null
  if (!result || !Array.isArray(result.tags) || !result.tags.every(tag => typeof tag === 'string' && /^[\w][\w.-]{0,127}$/.test(tag)) ||
    typeof result.complete !== 'boolean' || typeof result.checkedAt !== 'string' || !Number.isFinite(Date.parse(result.checkedAt))) {
    throw new Error('The registry tag response was invalid.')
  }
  return result
}

export async function reviewProjectUpdate(name: string, signal: AbortSignal): Promise<Project | null> {
  const timeout = AbortSignal.timeout(125_000)
  const response = await fetch(`/api/projects/${encodeURIComponent(name)}/update-review`, {
    method: 'POST', cache: 'no-store', signal: AbortSignal.any([signal, timeout]),
  }).catch(cause => { throw timeout.aborted ? new Error('The registry check timed out.') : cause })
  if (response.status === 404) return null
  if (!response.ok) throw new Error((await response.text()).trim() || `Registry check failed (${response.status}).`)
  const { project } = await response.json() as { project?: Project }
  if (project?.name !== name || !Array.isArray(project.containers)) throw new Error('Invalid project review response.')
  return project
}

function matchesUpdateTargets(received: Operation['updateTargets'], approved: ProjectUpdateTarget[]): boolean {
  if (!Array.isArray(received) || !approved.length || received.length !== approved.length) return false
  const remaining = new Map(approved.map(target => [target.service, target]))
  return remaining.size === approved.length && received.every(target => {
    const expected = remaining.get(target?.service)
    return !!expected && target.reference === expected.reference && target.digest === expected.digest && remaining.delete(target.service)
  })
}

export async function updateProject(name: string, targets: ProjectUpdateTarget[], key: string, fetcher: typeof fetch = fetch, timeoutMs = 12_000): Promise<Operation> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      reject(new Error('Submission timed out; acceptance is unconfirmed. Check Docker activity before retrying. The server may still be working.'))
      controller.abort()
    }, timeoutMs)
  })
  const operation = async () => {
    const response = await fetcher(`/api/projects/${encodeURIComponent(name)}/update`, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ targets }), signal: controller.signal,
    })
    if (response.status >= 400 && response.status < 500 && response.status !== 408) return { rejection: (await response.text()).trim() || `Update rejected (${response.status}).` } as const
    const receipt = response.status === 202 ? await response.json() as Operation : null
    if (!receipt?.id || typeof receipt.id !== 'string' || receipt.project !== name || receipt.action !== 'update project' || !['queued', 'running', 'complete', 'error'].includes(receipt.state) || !Array.isArray(receipt.messages) || !receipt.messages.every(message => typeof message === 'string') || !matchesUpdateTargets(receipt.updateTargets, targets)) throw new Error('Invalid operation received; acceptance is unconfirmed.')
    return { receipt } as const
  }
  let result: Awaited<ReturnType<typeof operation>>
  try { result = await Promise.race([operation(), timeout]) }
  catch (cause) { throw new Error(`${cause instanceof Error && cause.message.includes('timed out') ? 'Submission timed out; acceptance is unconfirmed.' : 'Update acceptance is unconfirmed.'} Check Docker activity before trying again.`) }
  finally { clearTimeout(timer) }
  if (result.rejection !== undefined) throw new Error(`${result.rejection} Open a new review before trying again.`)
  return result.receipt
}

export async function changeContainerImage(id: string, project: string, body: ImageChangeRequest, key: string, fetcher: typeof fetch = fetch, timeoutMs = 12_000): Promise<Operation> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const uncertain = 'Image change acceptance is unconfirmed. Check Docker activity before trying again.'
  const timeout = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => { reject(new Error(uncertain)); controller.abort() }, timeoutMs)
  })
  const submit = async () => {
    const response = await fetcher(`/api/containers/${encodeURIComponent(id)}/image-change`, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(body), signal: controller.signal,
    })
    if (response.status >= 400 && response.status < 500 && response.status !== 408) {
      return { rejection: (await response.text()).trim() || `Image change rejected (${response.status}).` } as const
    }
    const receipt = response.status === 202 ? await response.json() as Operation : null
    if (!receipt?.id || typeof receipt.id !== 'string' || receipt.project !== project || receipt.target !== id || receipt.action !== 'change image' || !['queued', 'running', 'complete', 'error'].includes(receipt.state) || !Array.isArray(receipt.messages) || !receipt.messages.every(message => typeof message === 'string')) throw new Error(uncertain)
    return { receipt } as const
  }
  let result: Awaited<ReturnType<typeof submit>>
  try { result = await Promise.race([submit(), timeout]) }
  catch { throw new Error(uncertain) }
  finally { clearTimeout(timer) }
  if (result.rejection !== undefined) throw new Error(`${result.rejection} Open a new review before trying again.`)
  return result.receipt
}

export async function consumeUpdateStream(response: Response, onEvent: (event: UpdateEvent) => void, signal?: AbortSignal): Promise<void> {
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`)
  const reader = response.body?.getReader()
  if (!reader) throw new Error('Progress stream unavailable')
  const abort = () => { void reader.cancel().catch(() => {}) }
  signal?.addEventListener('abort', abort, { once: true })
  if (signal?.aborted) abort()
  const decoder = new TextDecoder()
  let buffer = ''
  let complete = false
  const accept = (line: string) => {
    if (!line.trim()) return
    let event: UpdateEvent
    try { event = JSON.parse(line) as UpdateEvent } catch { throw new Error('Invalid update event received') }
    if (!event || !['accepted', 'progress', 'complete', 'error'].includes(event.type) || typeof event.message !== 'string') throw new Error('Invalid update event received')
    onEvent(event)
    if (event.type === 'error') throw new Error(event.message || 'Update failed')
    if (event.type === 'complete') complete = true
  }
  try {
    while (true) {
      const { value, done } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      const lines = buffer.split('\n')
      buffer = lines.pop() || ''
      lines.forEach(accept)
      if (done) { accept(buffer); break }
    }
    if (!complete) throw new Error('Update stream ended before completion. Verify the service state before retrying.')
  } finally { signal?.removeEventListener('abort', abort); reader.releaseLock() }
}
