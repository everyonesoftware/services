import { useEffect, useRef, useState } from 'react'
import { reviewProjectUpdate, updateProject } from './api.ts'
import { availableServices, imageUpdateOffered, projectImagesCurrent, reviewedUpdateTargets } from './monitor.ts'
import { PublicationDetails } from './PublicationDetails.tsx'
import type { Operation, Project, ProjectUpdateTarget } from './types.ts'

type Review =
  | { phase: 'checking' | 'missing' }
  | { phase: 'unverified' | 'submission-error'; failure: string }
  | { phase: 'no-offer'; project: Project }
  | { phase: 'ready' | 'submitting'; project: Project; targets: ProjectUpdateTarget[] }

export function UpdateDialog({ project: cached, onClose, onUpdated, onChecked, engineBusy = false, connected = true }: { project: Project; onClose: () => void; onUpdated: (operation: Operation) => void; onChecked?: () => void; engineBusy?: boolean; connected?: boolean }) {
  const { name } = cached
  const dialog = useRef<HTMLDialogElement>(null)
  const origin = useRef<HTMLElement | null>(null)
  const lock = useRef(false)
  const [review, setReview] = useState<Review>({ phase: 'checking' })
  const [attempt, setAttempt] = useState(0)
  const phase = review.phase
  const busy = phase === 'submitting'
  const verified = 'project' in review ? review.project : null
  const services = 'targets' in review ? availableServices(review.project).filter(service => review.targets.some(target => target.service === service.service)) : []
  const rollbacks = [...new Set(verified?.containers.filter(c => c.updateStatus === 'rollback').map(c => c.service || c.name) ?? [])]

  useEffect(() => {
    if (!origin.current && document.activeElement instanceof HTMLElement) origin.current = document.activeElement
    const trigger = origin.current
    if (!dialog.current?.open) dialog.current?.showModal()
    return () => { queueMicrotask(() => {
      if (trigger?.isConnected && trigger.getClientRects().length && !document.querySelector('dialog[open]')) trigger.focus({ preventScroll: true })
    }) }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    // Let a StrictMode setup/cleanup cycle finish before starting a real read.
    queueMicrotask(async () => {
      if (controller.signal.aborted) return
      try {
        const project = await reviewProjectUpdate(name, controller.signal)
        if (controller.signal.aborted) return
        if (!project) setReview({ phase: 'missing' })
        else {
          const targets = reviewedUpdateTargets(project)
          if (!targets) setReview({ phase: 'unverified', failure: 'The registry check did not return one complete image target per service.' })
          else if (!targets.length) setReview({ phase: 'no-offer', project })
          else setReview({ phase: 'ready', project, targets })
        }
        onChecked?.()
      } catch (cause) {
        if (!controller.signal.aborted) {
          setReview({ phase: 'unverified', failure: cause instanceof Error ? cause.message : 'The registry check failed.' })
          onChecked?.()
        }
      }
    })
    return () => controller.abort()
  }, [name, attempt, onChecked])

  const dismiss = () => { if (!lock.current) { dialog.current?.close(); onClose() } }
  const retry = () => { setReview({ phase: 'checking' }); setAttempt(value => value + 1) }
  const current = phase === 'no-offer' && projectImagesCurrent(review.project, cached)
  const noComparison = phase === 'no-offer' && !current && !rollbacks.length
  const run = async () => {
    if (lock.current || review.phase !== 'ready' || !connected) return
    lock.current = true
    setReview({ ...review, phase: 'submitting' })
    // Do not cancel a submitted mutation on navigation: reconcile the receipt if
    // it arrives, but only the original dialog can dismiss its own review.
    try {
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
      const operation = await updateProject(name, review.targets, key)
      onUpdated(operation)
      dialog.current?.close()
      onClose()
    } catch (cause) {
      setReview({ phase: 'submission-error', failure: cause instanceof Error ? cause.message : 'Update acceptance is unconfirmed. Check Docker activity before trying again.' })
      onChecked?.()
    } finally { lock.current = false }
  }
  return <dialog ref={dialog} className="update-dialog project-update-dialog" aria-labelledby="update-title" aria-describedby="update-description" onCancel={event => { event.preventDefault(); dismiss() }}>
    <div className="dialog-header"><span className="eyebrow">COMPOSE GROUP UPDATE</span><h2 id="update-title">Review updates <span>/ {name}</span></h2><p id="update-description">{services.length ? `${services.length} ${services.length === 1 ? 'service' : 'services'} with registry image changes. One group operation.` : 'Check the registry before approving an update.'}</p></div>
    <div className="dialog-scroll">
      {phase === 'checking' && <p className="review-feedback" role="status">Checking registry images…</p>}
      {phase === 'unverified' && <div className="review-feedback danger" role="alert"><strong>Cannot verify updates.</strong><p>{review.failure}</p></div>}
      {phase === 'missing' && <p className="review-feedback" role="status">This update offer is stale. The Compose project is no longer in the inventory.</p>}
      {current && <p className="review-feedback" role="status">The update offer is stale. The project is already current.</p>}
      {noComparison && <p className="review-feedback danger" role="alert">Cannot verify an update for this project. Running images may lack a comparable registry digest.</p>}
      {rollbacks.length > 0 && <p className="review-feedback">Registry rollback detected for {rollbacks.join(', ')}. The older image is not offered as an update.</p>}
      {verified && services.length > 0 && <>
        <div className="update-warning"><strong>Containers will be recreated. Expect downtime.</strong><p>This updates the reviewed services below using the current Compose configuration and environment. Running network-sharing dependents may also be recreated, including this dashboard; intentionally stopped services stay stopped. If the registry target no longer matches the reviewed digest, the update will not proceed.</p></div>
        <div className="review-services">{services.map(service => {
          const containers = verified.containers.filter(container => container.service === service.service)
          const offered = containers.filter(imageUpdateOffered)
          const newer = offered.every(container => container.updateRelation === 'newer')
          return <section className="review-service" key={service.service}><div className="review-service-title"><h3>{service.service}</h3><span>{service.replicas} {service.replicas === 1 ? 'replica' : 'replicas'}</span></div><code className="review-image">{service.image}</code><p>{newer ? 'Newer image available' : 'Different image available'}</p><PublicationDetails containers={offered} /><div className="digest-comparison"><div><span>CURRENT DIGEST</span>{service.currentDigests.map(digest => <code key={digest}>{digest}</code>)}</div><div><span>PROPOSED DIGEST</span>{service.proposedDigests.map(digest => <code key={digest}>{digest}</code>)}</div></div></section>
        })}</div>
        <p className="queue-explanation">Updates run one at a time in an independent worker. Docker state and available updates are re-checked before execution. Once accepted, the queue and recent output survive Services restarts. Follow progress in Docker activity. A Services update briefly disconnects this dashboard; it reconnects without submitting again.</p>
      </>}
      {busy && <p className="review-feedback" role="status">Submitting update…</p>}
      {phase === 'submission-error' && <div className="review-feedback danger" role="alert"><p>{review.failure}</p><a href="#activity">Open Docker activity</a></div>}
    </div>
    <div className="dialog-actions"><span>{busy ? 'Waiting for acceptance' : phase === 'ready' ? !connected ? 'Docker connection is unavailable.' : engineBusy ? 'Docker is busy. This update will wait its turn.' : 'Review the scope before continuing.' : ''}</span><button type="button" className="button secondary" autoFocus onClick={dismiss} disabled={busy}>{phase === 'ready' || phase === 'checking' || busy ? 'Cancel' : 'Close'}</button>{(phase === 'unverified' || noComparison) && <button type="button" className="button primary" onClick={retry}>Retry check</button>}{(phase === 'ready' || busy) && <button type="button" className="button primary" disabled={busy || !connected} onClick={() => void run()}>{busy ? 'Submitting…' : engineBusy ? 'Confirm & queue' : 'Confirm & update'}</button>}</div>
  </dialog>
}
