import React from 'react'
import './ciReplayAttachment.css'

export function CIReplayAttachment({ attachment, disabled, onChange, onRemove }) {
  const { report } = attachment
  return (
    <div className="ci-replay-attachment">
      <details open={report.needsImage || undefined}>
        <summary>
          <strong>CI replay</strong>
          <span className="ci-replay-selection" title={attachment.selection}>{attachment.selection}</span>
          {attachment.includeOutput && <small>Excerpts on</small>}
        </summary>
        <fieldset className="ci-replay-options" aria-label="CI replay settings" disabled={disabled}>
          <small>{report.runner} · commit <code title={report.commit}>{report.commit.slice(0, 8)}</code></small>
          {report.failures.length > 1 && (
            <label>
              Failed test
              <select value={attachment.selection} onChange={(event) => onChange({ selection: event.target.value })}>
                {report.failures.map(({ name }) => <option key={name} value={name}>{name}</option>)}
              </select>
            </label>
          )}
          {report.needsImage && (
            <label>
              Trusted custom image
              <input
                value={attachment.image}
                onChange={(event) => onChange({ image: event.target.value.trim() })}
                placeholder="registry/image@sha256:…"
                spellCheck={false}
              />
              <small>Enter the digest you trust for this project. The replay checks it against the bundle.</small>
            </label>
          )}
          <label className="ci-replay-check">
            <input type="checkbox" checked={attachment.includeOutput}
              onChange={(event) => onChange({ includeOutput: event.target.checked })} />
            Share diagnostic excerpts with the AI provider
          </label>
        </fieldset>
      </details>
      <button className="ci-replay-remove" type="button" onClick={onRemove} disabled={disabled} aria-label="Remove CI replay">×</button>
    </div>
  )
}

export function CIReplayTrace({ trace }) {
  if (!trace) return null
  return (
    <div className="ci-replay-trace" role="status">
      <strong>{trace.label}</strong>
      <span>{trace.test}</span>
    </div>
  )
}
