import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Download } from 'lucide-react'
import viewerTemplate from '../../../replay.html?raw'
import { embedReplay, serializeReplay } from './replayData.mjs'
import './replayExport.css'

export function ReplayExportDialog({ replay, onClose }) {
  const dialog = useRef(null)
  const saving = useRef(false)
  const [expected, setExpected] = useState('')
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [review, setReview] = useState(false)
  const { json, serializationError } = useMemo(() => {
    try {
      return { json: serializeReplay(replay, expected) }
    } catch (failure) {
      return { serializationError: failure.message }
    }
  }, [replay, expected])

  useEffect(() => {
    const element = dialog.current
    element.showModal()
    return () => element.close()
  }, [])

  async function save(format) {
    if (saving.current || !json) return
    saving.current = true
    setBusy(true)
    setError('')
    setStatus('')
    try {
      const content = format === 'html' ? embedReplay(viewerTemplate, json) : json
      const path = await window.api.exportCppReplay(format, content)
      if (path) {
        const filename = path.split(/[\\/]/).pop()
        setStatus(`Saved ${filename}. ${format === 'html' ? 'Open it in any browser or send the HTML file.' : 'Open it in the replay viewer or send the JSON file.'}`)
      }
    } catch (failure) {
      setError(failure.message || String(failure))
    } finally {
      saving.current = false
      setBusy(false)
    }
  }

  return (
    <dialog
      ref={dialog}
      className="dsa-replay-dialog"
      aria-labelledby="dsa-replay-title"
      onCancel={(event) => {
        event.preventDefault()
        if (!saving.current) onClose()
      }}
    >
      <h2 id="dsa-replay-title">Export C++ replay</h2>
      <p>{replay.frames.length} recorded steps{replay.truncated ? ' · Partial trace' : ''}. The HTML file opens offline and plays back recorded steps.</p>
      <label htmlFor="replay-expected">Expected output <span>(optional)</span></label>
      <textarea
        id="replay-expected"
        value={expected}
        maxLength={4096}
        rows={3}
        disabled={busy}
        onChange={(event) => setExpected(event.target.value)}
      />
      <details onToggle={(event) => setReview(event.currentTarget.open)}>
        <summary>Review what you’re sharing</summary>
        <p>The export includes the original source, input, recorded values, program output and diagnostics. Check for personal data or secrets before sharing.</p>
        {review && json && <pre aria-label="Replay export contents">{json}</pre>}
      </details>
      {(serializationError || error) && <p className="dsa-replay-error" role="alert">{serializationError || error}</p>}
      {status && <p role="status">{status}</p>}
      <div className="dsa-replay-actions">
        <button type="button" disabled={busy} onClick={onClose}>Close</button>
        <button type="button" disabled={busy || !json} onClick={() => save('json')}>Export JSON</button>
        <button type="button" className="dsa-replay-primary" disabled={busy || !json} onClick={() => save('html')}>
          <Download size={14} aria-hidden="true" /> Export browser replay
        </button>
      </div>
    </dialog>
  )
}
