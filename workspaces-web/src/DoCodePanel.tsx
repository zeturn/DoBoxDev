import { useEffect, useRef, useState } from 'react'
import { ArrowUpRight, Bot, Check, File, Play, Square, X } from 'lucide-react'
import { api, workspacePath } from './api'
import { DiffView } from './DiffView'
import { readPreference, writePreference } from './session'
import { Alert, Button, ErrorMessage, IconButton, LinkButton, Loading, Select, TextField } from './ui'
import './ai.css'

export interface ModelState {
  state: 'ready' | 'sign_in' | 'connect' | 'no_models' | 'unavailable' | 'disabled'
  models: { id: string; name: string }[]
  connectUrl?: string
}

export interface Task {
  id: string
  instruction: string
  model: string
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'stopped'
  summary: string | null
  error: string | null
  created_at: string
  completed_at: string | null
  changed_files: { path: string; status: 'A' | 'M' | 'D' }[]
  diff?: string
  diff_truncated: boolean
  verified: boolean
  checks?: { command: string; exit_code: number; output: string }[]
}

interface TaskEvent {
  index: number
  type: 'message' | 'read' | 'edit' | 'command' | 'check' | 'error'
  title: string
  detail: string
  exit_code: number | null
  at: string
}

interface Detail { task: Task; events: TaskEvent[] }
export const taskRunning = (task: Task) => task.status === 'queued' || task.status === 'running'

function newID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
}

interface Props {
  id: string
  visible: boolean
  models: ModelState
  checkModels: () => void
  close: () => void
  dirty: boolean
  saving: boolean
  save: () => Promise<boolean>
  openFile: (path: string) => void
  onRunning: (value: boolean) => void
  onFinished: (task: Task) => void
}

export function DoCodePanel({ id, visible, models, checkModels, close, dirty, saving, save, openFile, onRunning, onFinished }: Props) {
  const base = workspacePath(id, '/tasks')
  const [tasks, setTasks] = useState<Task[]>([])
  const [details, setDetails] = useState<Record<string, Detail>>({})
  const [selected, setSelected] = useState('')
  const [instruction, setInstruction] = useState('')
  const [model, setModel] = useState(() => readPreference('ai.model', ''))
  const [historyLoading, setHistoryLoading] = useState(true)
  const [historyVersion, retryHistory] = useState(0)
  const [now, setNow] = useState(Date.now)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [needsSave, setNeedsSave] = useState(false)
  const action = useRef<AbortController | undefined>(undefined)
  const requestID = useRef({ value: newID(), instruction: '', model: '' })
  const callbacks = useRef({ onRunning, onFinished })
  callbacks.current = { onRunning, onFinished }
  const active = tasks.find(taskRunning)
  const activeID = active?.id
  const selection = (tasks.some(task => task.id === selected) ? selected : '') || activeID || tasks[0]?.id
  const current = selection ? details[selection] : undefined
  const tracked = useRef(new Set<string>())
  const elapsed = active ? formatElapsed(now - Date.parse(active.created_at)) : ''
  const chosenModel = models.models.some(item => item.id === model) ? model : models.models[0]?.id ?? ''

  function accept(detail: Detail) {
    setDetails(previous => {
      const old = previous[detail.task.id]
      if (old && !taskRunning(old.task) && taskRunning(detail.task)) return previous
      const events = new Map((old?.events ?? []).map(event => [event.index, event]))
      for (const event of detail.events) events.set(event.index, event)
      return { ...previous, [detail.task.id]: { task: detail.task, events: [...events.values()].sort((a, b) => a.index - b.index) } }
    })
    setTasks(previous => {
      const old = previous.find(task => task.id === detail.task.id)
      if (old && !taskRunning(old) && taskRunning(detail.task)) return previous
      return [detail.task, ...previous.filter(task => task.id !== detail.task.id)]
        .sort((a, b) => b.created_at.localeCompare(a.created_at)).slice(0, 20)
    })
  }

  useEffect(() => {
    const request = new AbortController()
    api<Task[]>(base, { signal: request.signal }).then(items => {
      if (!request.signal.aborted) {
        setHistoryLoading(false)
        setTasks(previous => {
          const merged = new Map(previous.map(task => [task.id, task]))
          for (const task of items) {
            const old = merged.get(task.id)
            if (!old || taskRunning(old) || !taskRunning(task)) merged.set(task.id, task)
          }
          return [...merged.values()].sort((a, b) => b.created_at.localeCompare(a.created_at)).slice(0, 20)
        })
      }
    }).catch(err => { if (!request.signal.aborted) { setHistoryLoading(false); setError(err.message) } })
    return () => request.abort()
  }, [base, visible, historyVersion])

  useEffect(() => {
    for (const task of tasks) {
      if (taskRunning(task)) tracked.current.add(task.id)
      else if (tracked.current.delete(task.id)) callbacks.current.onFinished(task)
    }
  }, [tasks])

  useEffect(() => {
    if (!activeID) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [activeID])

  useEffect(() => {
    callbacks.current.onRunning(Boolean(activeID) || busy)
    return () => callbacks.current.onRunning(false)
  }, [activeID, busy])

  useEffect(() => {
    if (!activeID) return
    const request = new AbortController()
    let timeout: number
    let pending = false
    let after = -1
    const run = async () => {
      if (request.signal.aborted || pending) return
      pending = true
      try {
        const detail = await api<Detail>(`${base}/${activeID}?after=${after}`, { signal: request.signal })
        if (request.signal.aborted) return
        accept(detail)
        for (const event of detail.events) after = Math.max(after, event.index)
        if (!taskRunning(detail.task)) {
          callbacks.current.onFinished(detail.task)
          return
        }
      } catch (err) {
        if (request.signal.aborted) return
        setError((err as Error).message)
      } finally {
        pending = false
      }
      timeout = window.setTimeout(run, document.hidden ? 10000 : 2000)
    }
    const onVisibility = () => {
      window.clearTimeout(timeout)
      timeout = window.setTimeout(run, document.hidden ? 10000 : 0)
    }
    void run()
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      request.abort()
      window.clearTimeout(timeout)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [activeID, base])

  useEffect(() => {
    if (!selection || selection === activeID || !visible) return
    const request = new AbortController()
    api<Detail>(`${base}/${selection}`, { signal: request.signal }).then(detail => {
      if (!request.signal.aborted) accept(detail)
    }).catch(err => { if (!request.signal.aborted) setError(err.message) })
    return () => request.abort()
  }, [selection, activeID, visible, base])

  useEffect(() => () => action.current?.abort(), [])

  async function run(saveFirst = false) {
    const text = instruction.trim()
    if (action.current || saving || !text || !chosenModel || models.state !== 'ready' || activeID) return
    if (dirty && !saveFirst) { setNeedsSave(true); return }
    const request = new AbortController()
    action.current = request
    setBusy(true)
    setError('')
    try {
      if (saveFirst && !await save()) {
        if (!request.signal.aborted) setError('Save your changes before starting the AI task.')
        return
      }
      if (request.signal.aborted) return
      if (requestID.current.instruction !== text || requestID.current.model !== chosenModel) {
        requestID.current = { value: newID(), instruction: text, model: chosenModel }
      }
      const task = await api<Task>(base, {
        method: 'POST', signal: request.signal, headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: requestID.current.value, instruction: text, model: chosenModel }),
      })
      if (request.signal.aborted) return
      accept({ task, events: [] })
      setSelected(task.id)
      writePreference('ai.model', chosenModel)
      setModel(chosenModel)
      if (!taskRunning(task)) callbacks.current.onFinished(task)
      setNeedsSave(false)
      setInstruction('')
      requestID.current = { value: newID(), instruction: '', model: '' }
    } catch (err) {
      if (!request.signal.aborted) setError((err as Error).message)
    } finally {
      if (!request.signal.aborted) { action.current = undefined; setBusy(false) }
    }
  }

  async function stop() {
    if (!activeID || action.current) return
    const request = new AbortController()
    action.current = request
    setBusy(true)
    setError('')
    try {
      const detail = await api<Detail>(`${base}/${activeID}/cancel`, { method: 'POST', signal: request.signal })
      if (!request.signal.aborted) {
        accept(detail)
        if (!taskRunning(detail.task)) callbacks.current.onFinished(detail.task)
      }
    } catch (err) {
      if (!request.signal.aborted) setError((err as Error).message)
    } finally {
      if (!request.signal.aborted) { action.current = undefined; setBusy(false) }
    }
  }

  return <aside className="ws-ai" aria-label="DoCode AI" hidden={!visible} data-idle={!historyLoading && !error && tasks.length === 0 && models.state === "ready" || undefined}>
    <header className="ws-ai-header">
      <Bot size={18} /><h2>DoCode</h2>
      {active && <span className="ws-ai-state" title="Elapsed time">{active.status === 'queued' ? 'Queued' : 'Running'} · {elapsed}</span>}
      <IconButton icon={X} label="Close AI panel" onClick={close} />
    </header>
    {tasks.length > 0 && <div className="ws-ai-history">
      <Select label="Task history" value={selection ?? ''} onChange={setSelected}
        options={tasks.map(task => ({ value: task.id, label: task.instruction.slice(0, 80) + ' · ' + statusLabel(task) }))} />
    </div>}
    <div className="ws-ai-body">
      {error && <><ErrorMessage error={error} clear={() => setError('')} />
        <Button tone="ghost" onClick={() => { setError(''); retryHistory(value => value + 1) }}>Refresh tasks</Button></>}
      {current && <TaskRecord key={current.task.id} detail={current} openFile={openFile} />}
      {!current && (historyLoading || selection) && !error && <Loading block label={selection ? 'Loading task…' : 'Loading tasks…'} />}
      {!tasks.length && !historyLoading && !error && models.state === 'ready' && <div className="ws-ai-examples">
        <h3>Try an instruction</h3>
        {examples.map(example => <Button key={example} icon={ArrowUpRight} tone="ghost" onClick={() => setInstruction(example)}>{example}</Button>)}
      </div>}
    </div>
    <form className="ws-ai-form" onSubmit={event => { event.preventDefault(); void (activeID ? stop() : run()) }}>
      {models.state !== 'ready' && <Alert severity={models.state === 'unavailable' ? 'warning' : 'info'}>
        {models.state === 'sign_in' && <p>Sign in again to use AI.</p>}
        {models.state === 'connect' && <p>Connect your APICred account.</p>}
        {models.state === 'no_models' && <p>No AI models are available.</p>}
        {models.state === 'unavailable' && <p>AI is temporarily unavailable.</p>}
        <div className="ws-ai-controls">
          {models.state === 'sign_in' && <LinkButton href={'/auth/login?return=/workspaces/' + id} target="_blank" rel="noreferrer">Sign in</LinkButton>}
          {models.state === 'connect' && models.connectUrl && <LinkButton href={models.connectUrl} target="_blank" rel="noreferrer">Connect APICred</LinkButton>}
          <Button tone="ghost" onClick={checkModels}>Check again</Button>
        </div>
      </Alert>}
      {models.state === 'ready' && <TextField label="Instruction" value={instruction} maxLength={8000} rows={3} multiline
        disabled={busy || Boolean(activeID)} placeholder="Ask for a change" onChange={setInstruction}
        onKeyDown={event => {
          if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) { event.preventDefault(); void run() }
        }} />}
      <div className="ws-ai-controls">
        {models.state === 'ready' && <Select ariaLabel="AI model" value={chosenModel} disabled={busy || Boolean(activeID)}
          onChange={value => { setModel(value); writePreference('ai.model', value) }}
          options={models.models.map(item => ({ value: item.id, label: item.name }))} />}
        {(models.state === 'ready' || activeID) && <Button tone={activeID ? 'secondary' : 'primary'} type="submit"
          icon={activeID ? Square : Play} loading={busy}
          disabled={busy || (!activeID && (saving || !instruction.trim() || !chosenModel))}>
          {activeID ? 'Stop' : 'Run'}
        </Button>}
      </div>
      {needsSave && dirty && <Alert severity="warning"><div className="ws-ai-controls"><span>Save your changes first.</span>
        <Button tone="ghost" disabled={busy || saving} onClick={() => void run(true)}>Save &amp; run</Button></div></Alert>}
    </form>
  </aside>
}

const examples = [
  'Summarize this project.',
  'Add a test for a missing edge case.',
  'Explain how to run this project.',
  'Review this workspace for bugs.',
]

function statusLabel(task: Task) {
  return ({ queued: 'Queued', running: 'Running', succeeded: 'Finished', failed: 'Failed', stopped: 'Stopped' })[task.status]
}

function formatElapsed(milliseconds: number) {
  const seconds = Number.isFinite(milliseconds) ? Math.max(0, Math.floor(milliseconds / 1000)) : 0
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')
}

function TaskRecord({ detail, openFile }: { detail: Detail; openFile: (path: string) => void }) {
  const { task, events } = detail
  const [diffOpen, setDiffOpen] = useState(false)
  return <article className="ws-ai-recent">
    <p className="ws-ai-instruction ws-ai-message">{task.instruction}</p>
    <p role="status" className="ws-ai-state">
      {task.verified && <Check size={15} />}
      {task.status === 'succeeded' ? (task.verified ? 'Checks passed' : 'Finished without a passing check') : statusLabel(task)}
    </p>
    {events.length > 0 && <ol className="ws-ai-events">{events.filter(event => !isFinishedStart(event, events)).map(event => <li key={event.index}>
      {event.detail ? <details><summary>{eventLabel(event)}{event.exit_code !== null ? ' (exit ' + event.exit_code + ')' : ''}</summary>
        <pre className="ws-ai-log">{event.detail}</pre></details> : <span>{eventLabel(event)}</span>}
    </li>)}</ol>}
    {task.summary && <p className="ws-ai-message">{task.summary}</p>}
    {task.error && <ErrorMessage error={task.error} />}
    {task.changed_files?.length > 0 && <section aria-label="Changed files"><h3>Changed files</h3>
      <div className="ws-ai-changed">{task.changed_files.map(file =>
        <Button key={file.path} tone="ghost" icon={File} title={file.path} onClick={() => openFile(file.path)}>
          <span className="ws-git-letter" data-status={file.status}>{file.status}</span><span className="ws-truncate">{file.path}</span>
        </Button>
      )}</div>
    </section>}
    {task.diff && <details className="ws-ai-patch" onToggle={event => setDiffOpen(event.currentTarget.open)}>
      <summary>Diff{task.diff_truncated ? ' (truncated)' : ''}</summary>{diffOpen && <DiffView diff={task.diff} grouped />}
    </details>}
    {task.checks?.length ? <section aria-label="Checks"><h3>Checks</h3><ul className="ws-ai-checks">
      {task.checks.map((check, index) => <li key={index}><details>
        <summary>{check.command} · exit {check.exit_code}</summary><pre className="ws-ai-log">{check.output}</pre>
      </details></li>)}
    </ul></section> : null}
  </article>
}

// "Running X" is only news until the result of X arrives.
function isFinishedStart(event: TaskEvent, events: TaskEvent[]) {
  return event.type === 'message' && event.title.startsWith('Running ') && events.some(next => next.index > event.index)
}

function eventLabel(event: TaskEvent) {
  const label = { message: '', read: 'Read', edit: 'Edit', command: 'Command', check: 'Check', error: 'Error' }[event.type]
  return label ? label + ' · ' + event.title : event.title
}
