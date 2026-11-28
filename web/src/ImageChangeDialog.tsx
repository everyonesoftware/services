import { useLayoutEffect, useRef, useState } from 'react'
import { changeContainerImage } from './api.ts'
import type { Container, ImageChangeRequest, Operation } from './types.ts'
import type { ImageChangeTarget } from './imageChange.ts'
import './ImageChangeDialog.css'

export function ImageChangeDialog({ target, current, connected, onClose, onPending, onAccepted, onFailed }: {
  target: ImageChangeTarget; current?: Container; connected: boolean; onClose: () => void; onPending: (value: boolean) => void; onAccepted: (operation: Operation) => void; onFailed: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  const submitting = useRef(false)
  const [busy, setBusy] = useState(false)
  const [source, setSource] = useState<ImageChangeRequest['source']>('registry')
  const [failure, setFailure] = useState('')
  const local = source === 'local'
  const localAlreadyRunning = target.localImageId === target.runningImageId
  const reviewedLocal = !localAlreadyRunning && target.localImageId ? target.localImageId : undefined
  const valid = connected && current?.imageChangeAvailable === true && current.id === target.id && current.service === target.service && current.image === target.reference && current.imageId === target.runningImageId && (!local || (!!reviewedLocal && current.localImageId === reviewedLocal))

  useLayoutEffect(() => {
    const element = dialog.current!
    element.showModal()
    cancel.current?.focus()
    return () => {
      element.close()
      if (target.trigger.isConnected && target.trigger.getClientRects().length && !document.querySelector('dialog[open]') && (document.activeElement === document.body || document.activeElement === target.trigger)) target.trigger.focus({ preventScroll: true })
    }
  }, [target])

  const dismiss = () => { if (!submitting.current) onClose() }
  const confirm = async () => {
    if (!valid || submitting.current || failure) return
    const body = { reference: target.reference, runningImageId: target.runningImageId }
    const request: ImageChangeRequest | undefined = source === 'registry' ? { ...body, source } : reviewedLocal ? { ...body, source, localImageId: reviewedLocal } : undefined
    if (!request) return
    submitting.current = true
    setBusy(true)
    onPending(true)
    try {
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
      const operation = await changeContainerImage(target.id, target.project, request, key)
      onAccepted(operation)
      onClose()
    } catch (cause) {
      setFailure(cause instanceof Error ? cause.message : 'Image change acceptance is unconfirmed. Check Docker activity before trying again.')
      onFailed()
    } finally {
      submitting.current = false
      onPending(false)
      setBusy(false)
    }
  }

  return <dialog ref={dialog} className="update-dialog image-change-dialog" aria-labelledby="image-change-title" aria-describedby="image-change-warning" onCancel={event => { event.preventDefault(); dismiss() }}>
    <div className="dialog-header"><span className="eyebrow">COMPOSE SERVICE · {target.project} / {target.service}</span><h2 id="image-change-title">Review image change</h2><p><code>{target.reference}</code></p></div>
    <div className="dialog-scroll">
      <fieldset className="image-source-options" disabled={busy || !!failure}>
        <legend>Choose source</legend>
        <label><input type="radio" name="image-source" checked={!local} onChange={() => setSource('registry')} /><span><strong>Latest from the registry</strong><small>Resolve the configured tag as-is and pull the resolved image if needed. If it matches the running image, nothing restarts.</small></span></label>
        <label><input type="radio" name="image-source" checked={local} disabled={!reviewedLocal} onChange={() => setSource('local')} /><span><strong>Image already on disk</strong><small>{reviewedLocal ? <><code>{reviewedLocal}</code> · No registry pull</> : localAlreadyRunning ? 'The local copy is already running.' : 'No local copy of the configured tag was reported.'}</small></span></label>
      </fieldset>
      <div className="update-warning" id="image-change-warning"><strong>Expect an interruption if the image changes.</strong><p>Only this Compose service is in scope. Services won’t recreate the container if another running container shares its network, process, or IPC namespace, or if the reviewed scope has changed. Mounted data is kept.</p></div>
      {busy ? <p className="notice" role="status">Submitting image change…</p> : failure ? <div className="notice danger" role="alert"><p>{failure}</p><a href="#activity">Open Docker activity</a></div> : !valid && <p className="notice danger" role="alert">The reviewed image or service can no longer be confirmed. Close this dialog and review the current details.</p>}
    </div>
    <div className="dialog-actions"><button ref={cancel} type="button" className="button secondary" onClick={dismiss} disabled={busy}>{failure || !valid ? 'Close' : 'Cancel'}</button>{!failure && <button type="button" className="button primary" disabled={busy || !valid} onClick={() => void confirm()}>{busy ? 'Submitting…' : local ? 'Confirm & switch' : 'Confirm & update'}</button>}</div>
  </dialog>
}
