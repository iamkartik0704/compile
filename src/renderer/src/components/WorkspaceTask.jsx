import { useId, useMemo, useState } from 'react'
import { structuredPatch } from 'diff'
import CloudBYOKOptions from './CloudBYOKOptions'
import { cloudBYOKDirectEnabled } from '../services/cloudWorkspace'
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

const STATUSES = {
  passed: 'Passed',
  failed: 'Failed',
  error: 'Could not verify',
  'not-run': 'Unverified'
}

export function WorkspaceTaskOptions({
  value, onChange, disabled, onClose, cloudAvailable, cloudBYOKAvailable, byokKeyInput, cloudAccount, onPassChange,
}) {
  const execution = value.execution ?? 'local'
  const cloud = execution !== 'local'
  return (
    <div className="workspace-task-settings">
      <details className="workspace-task-config">
        <summary>
          <span>Workspace task</span>
          <small>{cloud ? 'Cloud · Node.js' : RUNNERS[value.runner]} · {value.projectDir.trim() || 'Repository root'}</small>
        </summary>
        <fieldset className="workspace-task-options" aria-label="Workspace task settings" disabled={disabled}>
          <label>
            Test runner
            <select value={cloud ? 'node' : value.runner} disabled={cloud}
              onChange={(event) => onChange({ ...value, runner: event.target.value })}>
              {Object.entries(RUNNERS).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
            </select>
          </label>
          <label>
            Test directory
            <input value={value.projectDir} onChange={(event) => onChange({ ...value, projectDir: event.target.value })}
              placeholder="." spellCheck={false} />
          </label>
          {cloudAvailable && (
            <label className="workspace-execution-option">
              Execution
              <select value={execution} onChange={event => onChange({
                ...value, execution: event.target.value, byokConsent: false,
              })}>
                <option value="local">On this device</option>
                <option value="hosted">Run in background · Compile AI</option>
                {cloudBYOKAvailable && <option value="byok">
                  Run in background · {cloudBYOKDirectEnabled ? 'Personal API key' : 'OpenRouter key'}
                </option>}
              </select>
            </label>
          )}
          <small>{cloud
            ? 'Uploads up to 4 MiB of saved workspace files for cloud tests. The model provider receives excerpts and test output. Results are kept for up to 24 hours.'
            : 'Tests use local Docker. The selected AI provider receives excerpts from saved files and test output.'}</small>
          {execution === 'byok' && (cloudAccount ? (
            <CloudBYOKOptions key={cloudAccount} account={cloudAccount}
              keyInput={byokKeyInput} disabled={disabled} onPassChange={onPassChange}
              provider={value.byokProvider ?? 'openrouter'} onProvider={byokProvider => {
                if (byokKeyInput.current) byokKeyInput.current.value = ''
                onChange({ ...value, byokProvider, byokConsent: false })
              }}
              consent={value.byokConsent} onConsent={byokConsent => onChange({ ...value, byokConsent })} />
          ) : <small>Sign in to use a cloud day pass.</small>)}
        </fieldset>
      </details>
      <button className="workspace-task-exit" type="button" onClick={onClose} disabled={disabled} aria-label="Exit workspace task">×</button>
    </div>
  )
}

function Verification({ title, check }) {
  const unit = check.runner === 'node' ? 'file' : 'test'
  return (
    <div className="workspace-verification" data-status={check.status}>
      <span className="workspace-task-muted">{title}</span>
      <strong>{STATUSES[check.status]}</strong>
      <small>
        {check.executed > 0 && `${check.executed} ${unit}${check.executed === 1 ? '' : 's'} ran · ${check.failed} failed · `}
        {RUNNERS[check.runner]}
      </small>
      {check.details?.length > 0 && (
        <details><summary>Test details</summary><pre tabIndex={0}>{check.details.join('\n\n')}</pre></details>
      )}
    </div>
  )
}

function DiffHunk({ hunk }) {
  let before = hunk.oldStart
  let after = hunk.newStart
  const oldStart = hunk.oldLines ? before : before - 1
  const newStart = hunk.newLines ? after : after - 1
  return (
    <tbody>
      <tr className="workspace-diff-range"><td colSpan={4}>@@ -{oldStart},{hunk.oldLines} +{newStart},{hunk.newLines} @@</td></tr>
      {hunk.lines.map((line, index) => {
        const mark = line[0]
        if (mark === '\\') {
          return <tr key={index} className="workspace-diff-range"><td colSpan={4}>{line.slice(2)}</td></tr>
        }
        const oldNumber = mark === '+' ? '' : before++
        const newNumber = mark === '-' ? '' : after++
        return (
          <tr key={index} data-change={mark === '+' ? 'added' : mark === '-' ? 'removed' : undefined}>
            <td aria-hidden="true" className="workspace-diff-number">{oldNumber}</td>
            <td aria-hidden="true" className="workspace-diff-number">{newNumber}</td>
            <td className="workspace-diff-mark">{mark}</td>
            <td><code>{line.slice(1)}</code></td>
          </tr>
        )
      })}
    </tbody>
  )
}

function EditDiff({ edit }) {
  const patch = useMemo(() => structuredPatch(edit.path, edit.path, edit.before, edit.after,
    undefined, undefined, { context: 3, timeout: 150 }), [edit.path, edit.before, edit.after])
  const rows = patch?.hunks.reduce((total, hunk) => total + hunk.lines.length, 0)
  if (!rows || rows > 1000) {
    return (
      <div className="workspace-diff-fallback">
        <strong>Before</strong><pre tabIndex={0}>{edit.before}</pre>
        <strong>After</strong><pre tabIndex={0}>{edit.after}</pre>
      </div>
    )
  }

  return (
    <div className="workspace-diff" role="region" aria-label={`Diff for ${edit.path}`} tabIndex={0}>
      <table aria-label="Line changes">
        <colgroup><col /><col /><col className="workspace-diff-sign-column" /><col /></colgroup>
        {patch.hunks.map((hunk) => <DiffHunk key={hunk.oldStart} hunk={hunk} />)}
      </table>
    </div>
  )
}

function EditReview({ edit, onApply, onReject, canApply, initiallyOpen }) {
  const [open, setOpen] = useState(initiallyOpen)
  const [applying, setApplying] = useState(false)
  const [error, setError] = useState('')
  const diffId = useId()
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
    <article className="workspace-edit">
      <button className="workspace-edit-file" type="button" aria-expanded={open} aria-controls={diffId}
        onClick={() => setOpen(!open)}>
        <span>{edit.path}</span>
        <small>{edit.status === 'applied' ? 'Applied' : edit.status === 'rejected' ? 'Rejected' : edit.new ? 'New file' : 'Modified'}</small>
      </button>
      <div id={diffId} hidden={!open}>
        {open && <EditDiff edit={edit} />}
        {error && <small className="workspace-edit-error" role="alert">{error}</small>}
        {!edit.status && (
          <div className="workspace-edit-actions">
            <button type="button" onClick={() => onReject(edit)} disabled={applying}>Reject</button>
            <button className="workspace-edit-apply" type="button" onClick={apply} disabled={!canApply || applying}>
              {applying ? 'Applying…' : 'Apply edit'}
            </button>
          </div>
        )}
      </div>
    </article>
  )
}

export function WorkspaceTaskReview({ task, summary, canApply, onApply, onReject }) {
  if (!task) return summary ? <p className="workspace-task-summary">{summary}</p> : null
  const lastStep = task.steps?.at(-1)
  const edits = task.edits ?? []
  const pending = edits.filter(edit => !edit.status).length

  return (
    <section className="workspace-task-result" aria-label="Workspace task results">
      <header className="workspace-review-heading">
        <strong>Workspace task</strong>
        {edits.length > 0 && <small>{pending > 0 ? `${pending} to review` : 'Review complete'}</small>}
      </header>
      {task.running && <strong className="workspace-task-progress" role="status">{lastStep ? TOOLS[lastStep.tool] : 'Starting workspace task'}{lastStep?.target ? ` · ${lastStep.target}` : ''}…</strong>}
      {task.notice && <small role="status">{task.notice}</small>}
      {task.verification && (
        <div className="workspace-checks" aria-label="Verification">
          {edits.length > 0 && task.baseline && <Verification title="Baseline tests" check={task.baseline} />}
          <Verification title={edits.length ? 'Proposed snapshot tests' : 'Workspace snapshot tests'} check={task.verification} />
        </div>
      )}
      {edits.length > 0 && (
        <div className="workspace-edit-list" aria-label="Proposed edits">
          {!canApply && pending > 0 && <small>Reopen this task’s workspace to apply its edits.</small>}
          {edits.map(edit => <EditReview key={edit.path} edit={edit} canApply={canApply}
            initiallyOpen={edits.length === 1} onApply={onApply} onReject={onReject} />)}
        </div>
      )}
      {task.steps?.length > 0 && (
        <details className="workspace-task-detail">
          <summary>Task activity · {task.steps.length}</summary>
          <ol>{task.steps.map(({ tool, target }, index) => <li key={index}>{TOOLS[tool]}{target ? ` · ${target}` : ''}</li>)}</ol>
        </details>
      )}
      {summary && (task.verification ? (
        <details className="workspace-task-detail">
          <summary>Agent summary</summary>
          <p className="workspace-task-summary">{summary}</p>
        </details>
      ) : <p className="workspace-task-summary">{summary}</p>)}
    </section>
  )
}
