import React, { useMemo, useState } from 'react'
import { createTwoFilesPatch } from 'diff'
import './workspaceTask.css'

const RUNNERS = {
  auto: 'Auto-detect',
  ctest: 'C/C++ (CTest)',
  go: 'Go',
  node: 'Node.js',
  python: 'Python unittest',
  rust: 'Rust library tests',
  none: 'Skip tests'
}

const TOOLS = {
  snapshot: 'Capturing workspace',
  search: 'Searching',
  read: 'Reading',
  edit: 'Staging edit',
  test: 'Running container tests'
}

export function WorkspaceTaskOptions({ value, onChange, disabled, onClose }) {
  return (
    <fieldset className="workspace-task" disabled={disabled}>
      <div className="workspace-task-heading">
        <strong>Workspace task</strong>
        <button type="button" onClick={onClose} aria-label="Close workspace task options">×</button>
      </div>
      <div className="workspace-task-options">
        <label>
          Test runner
          <select value={value.runner} onChange={(event) => onChange({ ...value, runner: event.target.value })}>
            {Object.entries(RUNNERS).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
          </select>
        </label>
        <label>
          Test directory
          <input value={value.projectDir} onChange={(event) => onChange({ ...value, projectDir: event.target.value })}
            placeholder="." spellCheck={false} />
        </label>
      </div>
      <small>Use a Git repo you trust. The AI provider receives excerpts from saved files and test output. Tests use local Docker.</small>
    </fieldset>
  )
}

function Verification({ title, check }) {
  if (!check) return null
  const status = {
    passed: 'Passed',
    failed: 'Failed',
    error: 'Could not verify',
    'not-run': 'Unverified'
  }[check.status]
  return (
    <div className="workspace-verification" data-status={check.status}>
      <strong>{title} · {status}</strong>
      {check.executed > 0 && <span>{check.executed} ran · {check.failed} failed · {RUNNERS[check.runner]}</span>}
      {check.details?.length > 0 && (
        <details><summary>Test details</summary><pre>{check.details.join('\n\n')}</pre></details>
      )}
    </div>
  )
}

function EditReview({ edit, onApply, onReject, canApply }) {
  const [open, setOpen] = useState(false)
  const [applying, setApplying] = useState(false)
  const [error, setError] = useState('')
  const patch = useMemo(() => open && createTwoFilesPatch(
    edit.new ? '/dev/null' : edit.path, edit.path, edit.before, edit.after,
    undefined, undefined, { context: 3, timeout: 150 }
  ), [open, edit])
  const apply = async () => {
    setApplying(true)
    setError('')
    try {
      await onApply(edit)
    } catch (err) {
      setError(err.message || String(err))
    } finally {
      setApplying(false)
    }
  }
  return (
    <div className="workspace-edit">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}>{edit.path}{edit.new ? ' (new)' : ''}</button>
      {edit.status ? <small>{edit.status === 'applied' ? 'Applied' : 'Rejected'}</small> : (
        open && (
          <>
            {patch ? <pre aria-label={`Diff for ${edit.path}`}>{patch}</pre> : (
              <>
                <small>Before</small><pre>{edit.before}</pre>
                <small>After</small><pre>{edit.after}</pre>
              </>
            )}
            {error && <small role="alert">{error}</small>}
            <div className="workspace-edit-actions">
              <button type="button" onClick={() => onReject(edit)} disabled={applying}>Reject</button>
              <button type="button" onClick={apply} disabled={!canApply || applying}>{applying ? 'Applying…' : 'Apply edit'}</button>
            </div>
          </>
        )
      )}
    </div>
  )
}

export function WorkspaceTaskReview({ task, canApply, onApply, onReject }) {
  if (!task) return null
  const lastStep = task.steps?.at(-1)
  return (
    <section className="workspace-task workspace-task-result" aria-label="Workspace task results">
      {task.running && <strong role="status">{lastStep ? TOOLS[lastStep.tool] : 'Starting workspace task'}{lastStep?.target ? ` · ${lastStep.target}` : ''}…</strong>}
      {task.notice && <small role="status">{task.notice}</small>}
      {task.steps?.length > 0 && (
        <details>
          <summary>Task activity · {task.steps.length}</summary>
          <ol>{task.steps.map(({ tool, target }, index) => <li key={index}>{TOOLS[tool]}{target ? ` · ${target}` : ''}</li>)}</ol>
        </details>
      )}
      {task.edits?.length > 0 && <Verification title="Baseline tests" check={task.baseline} />}
      <Verification title={task.edits?.length ? 'Proposed snapshot tests' : 'Workspace snapshot tests'} check={task.verification} />
      {task.edits?.length > 0 && (
        <>
          <strong>Review proposed edits</strong>
          {!canApply && <small>Reopen this task’s workspace to apply its edits.</small>}
          {task.edits.map(edit => <EditReview key={edit.path} edit={edit} canApply={canApply} onApply={onApply} onReject={onReject} />)}
        </>
      )}
    </section>
  )
}
