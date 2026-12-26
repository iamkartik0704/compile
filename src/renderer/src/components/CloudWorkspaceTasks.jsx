import { useEffect, useState } from 'react'
import { WorkspaceTaskReview } from './WorkspaceTask'
import { cloudKeyProviders, cloudWorkspace, localCloudTask, saveLocalCloudTask } from '../services/cloudWorkspace'
import { supabase } from '../lib/supabase'

const STATUS = {
  queued: 'Waiting for the cloud worker',
  running: 'Running in the background',
  'waiting-for-ai': 'Waiting for an AI slot',
  ready: 'Ready to review',
  failed: 'Task failed',
  canceling: 'Canceling',
  canceled: 'Canceled',
}
const active = status => ['queued', 'running', 'waiting-for-ai', 'canceling'].includes(status)

export default function CloudWorkspaceTasks({ projectRoot, initialId, onReview, onClose }) {
  const [jobs, setJobs] = useState([])
  const [selected, setSelected] = useState(initialId)
  const [job, setJob] = useState(null)
  const [error, setError] = useState('')
  const [waiting, setWaiting] = useState(true)
  const [refresh, setRefresh] = useState(0)
  const [reviewed, setReviewed] = useState({})
  const [canceling, setCanceling] = useState(false)

  useEffect(() => {
    let account
    const { data: { subscription } } = supabase.auth.onAuthStateChange((_event, session) => {
      const next = session?.user?.id ?? null
      if (account !== undefined && account !== next) {
        setJobs([])
        setJob(null)
        setSelected('')
        setRefresh(value => value + 1)
      }
      account = next
    })
    return () => subscription.unsubscribe()
  }, [])

  useEffect(() => {
    let stopped = false
    let timer
    const read = async () => {
      try {
        const { jobs: list = [] } = await cloudWorkspace('list')
        const id = list.some(item => item.id === selected) ? selected : list[0]?.id
        const detail = id ? (await cloudWorkspace('get', { id })).job : null
        if (stopped) return
        setJobs(list)
        setJob(detail)
        setReviewed(detail ? localCloudTask(detail.id).reviewed ?? {} : {})
        setError('')
        if (list.some(item => active(item.status)) || active(detail?.status)) timer = setTimeout(read, 5000)
      } catch (err) {
        if (!stopped) {
          setJobs([])
          setJob(null)
          setError(err.message)
        }
      } finally {
        if (!stopped) setWaiting(false)
      }
    }
    void read()
    return () => { stopped = true; clearTimeout(timer) }
  }, [selected, refresh])

  const cancel = async () => {
    setCanceling(true)
    try {
      await cloudWorkspace('cancel', { id: job.id })
      setRefresh(value => value + 1)
    } catch (err) {
      setError(err.message)
    } finally {
      setCanceling(false)
    }
  }

  const local = job ? localCloudTask(job.id) : {}
  const canReview = Boolean(projectRoot) && local.workspace === projectRoot
  const review = async (edit, apply) => {
    if (apply) await onReview(local.workspace, edit)
    const next = { ...(localCloudTask(job.id).reviewed ?? {}), [edit.path]: apply ? 'applied' : 'rejected' }
    saveLocalCloudTask(job.id, { ...local, reviewed: next })
    setReviewed(next)
  }

  return (
    <section className="workspace-task-result cloud-workspace-tasks" aria-label="Cloud workspace tasks">
      <header className="workspace-review-heading">
        <strong>Cloud tasks</strong>
        <div className="cloud-task-actions">
          <button type="button" onClick={() => setRefresh(value => value + 1)}>Refresh</button>
          <button type="button" onClick={onClose}>Close</button>
        </div>
      </header>
      {waiting && <small role="status">Loading your tasks…</small>}
      {error && <small role="alert">{error}</small>}
      {!waiting && !error && jobs.length === 0 && <small>No recent cloud tasks.</small>}
      {jobs.length > 0 && (
        <label className="cloud-task-select">
          Task
          <select value={(jobs.some(item => item.id === selected) ? selected : job?.id) ?? ''} onChange={event => {
            setJob(null)
            setSelected(event.target.value)
          }}>
            {jobs.map(item => <option key={item.id} value={item.id}>{item.label} · {item.task.slice(0, 62)}</option>)}
          </select>
        </label>
      )}
      {job && (
        <>
          <div className="workspace-review-heading">
            <strong role="status">{STATUS[job.status]}</strong>
            {active(job.status) && job.status !== 'canceling' && (
              <button type="button" onClick={cancel} disabled={canceling}>Cancel task</button>
            )}
          </div>
          {Object.hasOwn(cloudKeyProviders, job.funding) && (
            <small>{cloudKeyProviders[job.funding].model} via {cloudKeyProviders[job.funding].name} · Compile cloud day pass</small>
          )}
          {job.error && <small role="status">{job.error}</small>}
          {job.result && <WorkspaceTaskReview
            task={{ ...job.result, edits: job.result.edits?.map(edit => ({ ...edit, status: reviewed[edit.path] })) }}
            summary={job.result.summary} canApply={canReview}
            onApply={edit => review(edit, true)} onReject={edit => review(edit, false)}
          />}
          {active(job.status) && job.steps?.length > 0 && (
            <WorkspaceTaskReview task={{ running: job.status === 'running', steps: job.steps }} />
          )}
        </>
      )}
    </section>
  )
}
