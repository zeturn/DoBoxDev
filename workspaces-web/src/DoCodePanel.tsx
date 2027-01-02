import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowLeft, ArrowUpRight, Bot, MessageSquarePlus, Play, Square, X } from 'lucide-react'
import { api, workspacePath } from './api'
import { readPreference, writePreference } from './session'
import { Alert, Button, ErrorMessage, IconButton, LinkButton, Loading, Select, TextField } from './ui'
import { ChatList } from './ChatList'
import { TaskRecord } from './TaskRecord'
import type { Chat, TaskEvent } from './taskView'
import './ai.css'

export interface ModelState {
  state: 'ready' | 'sign_in' | 'connect' | 'no_models' | 'unavailable' | 'disabled'
  models: { id: string; name: string }[]
  connectUrl?: string
}

export interface Task {
  folders_notice?: string
  folders_changed_files?: { path: string; status: string }[]
  id: string
  chat_id: string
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
  onFolderSync: (files: { path: string; status: string }[]) => void
}

export function DoCodePanel({ id, visible, models, checkModels, close, dirty, saving, save, openFile, onRunning, onFinished, onFolderSync }: Props) {
  const base = workspacePath(id, '/tasks')
  const [tasks, setTasks] = useState<Task[]>([])
  const [details, setDetails] = useState<Record<string, Detail>>({})
  const [chats, setChats] = useState<Chat[]>([])
  // undefined: the list of chats. '': a new chat.
  const [chat, setChat] = useState<string>()
  const [chatLoading, setChatLoading] = useState(false)
  const [instruction, setInstruction] = useState('')
  const [model, setModel] = useState(() => readPreference('ai.model', ''))
  const [historyLoading, setHistoryLoading] = useState(true)
  const [historyVersion, retryHistory] = useState(0)
  const [now, setNow] = useState(Date.now)
  const [error, setError] = useState('')
  const [foldersNotice, setFoldersNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [needsSave, setNeedsSave] = useState(false)
  const action = useRef<AbortController | undefined>(undefined)
  const requestID = useRef({ value: newID(), instruction: '', model: '', chat: '' })
  const body = useRef<HTMLDivElement>(null)
  const atEnd = useRef(true)
  const failed = useRef(new Set<string>())
  const started = useRef(false)
  const callbacks = useRef({ onRunning, onFinished, onFolderSync })
  callbacks.current = { onRunning, onFinished, onFolderSync }
  const active = tasks.find(taskRunning)
  const activeID = active?.id
  const turns = chat ? tasks.filter(task => task.chat_id === chat).reverse() : []
  const elsewhere = active && active.chat_id !== chat ? active : undefined
  const title = turns[0]?.instruction ?? chats.find(item => item.id === chat)?.title ?? 'New chat'
  // The newest turn whose steps are not here yet. They load one after the other.
  const missing = visible ? [...turns].reverse().find(task => task.id !== activeID && !failed.current.has(task.id)
    && (!details[task.id] || (taskRunning(details[task.id].task) && !taskRunning(task))))?.id : undefined
  const tracked = useRef(new Set<string>())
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
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
    })
  }

  function acceptList(items: Task[]) {
    setTasks(previous => {
      const merged = new Map(previous.map(task => [task.id, task]))
      for (const task of items) {
        const old = merged.get(task.id)
        if (!old || taskRunning(old) || !taskRunning(task)) merged.set(task.id, task)
      }
      return [...merged.values()].sort((a, b) => b.created_at.localeCompare(a.created_at))
    })
  }

  function openChat(id: string | undefined) {
    setChat(id)
    setError('')
    setNeedsSave(false)
    failed.current.clear()
    atEnd.current = true
  }

  useEffect(() => {
    const request = new AbortController()
    Promise.all([api<Task[]>(base, { signal: request.signal }), api<Chat[]>(workspacePath(id, '/chats'), { signal: request.signal })]).then(([items, list]) => {
      if (request.signal.aborted) return
      setHistoryLoading(false)
      acceptList(items)
      setChats(list)
      const running = items.find(taskRunning)
      if (!started.current && running) setChat(running.chat_id)
      started.current = true
    }).catch(err => { if (!request.signal.aborted) { setHistoryLoading(false); setError(err.message) } })
    return () => request.abort()
  }, [base, id, visible, historyVersion, activeID])

  useEffect(() => {
    if (!chat) { setChatLoading(false); return }
    const request = new AbortController()
    setChatLoading(true)
    api<Task[]>(base + '?chat=' + chat, { signal: request.signal }).then(items => {
      if (!request.signal.aborted) { acceptList(items); setChatLoading(false) }
    }).catch(err => { if (!request.signal.aborted) { setChatLoading(false); setError(err.message) } })
    return () => request.abort()
  }, [base, chat, historyVersion])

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
    if (!missing) return
    const request = new AbortController()
    api<Detail>(`${base}/${missing}`, { signal: request.signal }).then(detail => {
      if (!request.signal.aborted) accept(detail)
    }).catch(err => { if (!request.signal.aborted) { failed.current.add(missing); setError(err.message) } })
    return () => request.abort()
  }, [missing, base])

  // Follow the newest text unless the user scrolled up.
  useLayoutEffect(() => {
    if (chat && atEnd.current && body.current) body.current.scrollTop = body.current.scrollHeight
  }, [chat, tasks, details, visible])

  useEffect(() => () => action.current?.abort(), [])

  async function run(saveFirst = false) {
    const text = instruction.trim()
    if (action.current || saving || !text || !chosenModel || models.state !== 'ready' || activeID) return
    if (dirty && !saveFirst) { setNeedsSave(true); return }
    const request = new AbortController()
    action.current = request
    setBusy(true)
    setError('')
    setFoldersNotice('')
    try {
      if (saveFirst && !await save()) {
        if (!request.signal.aborted) setError('Save your changes before starting the AI task.')
        return
      }
      if (request.signal.aborted) return
      const target = chat ?? ''
      if (requestID.current.instruction !== text || requestID.current.model !== chosenModel || requestID.current.chat !== target) {
        requestID.current = { value: newID(), instruction: text, model: chosenModel, chat: target }
      }
      const task = await api<Task>(base, {
        method: 'POST', signal: request.signal, headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: requestID.current.value, instruction: text, model: chosenModel, ...(chat ? { chat_id: chat } : {}) }),
      })
      if (request.signal.aborted) return
      setFoldersNotice(task.folders_notice ?? '')
      if (task.folders_changed_files?.length) callbacks.current.onFolderSync(task.folders_changed_files)
      accept({ task, events: [] })
      atEnd.current = true
      setChat(task.chat_id)
      writePreference('ai.model', chosenModel)
      setModel(chosenModel)
      if (!taskRunning(task)) callbacks.current.onFinished(task)
      setNeedsSave(false)
      setInstruction('')
      requestID.current = { value: newID(), instruction: '', model: '', chat: '' }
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

  const empty = !historyLoading && !error && (chat === '' || (chat === undefined && chats.length === 0)) && models.state === 'ready'
  const placeholder = chat ? 'Ask for a follow-up' : 'Ask for a change'
  return <aside className="ws-ai" aria-label="DoCode AI" hidden={!visible} data-idle={empty || undefined}>
    <header className="ws-ai-header">
      {chat === undefined ? <><Bot size={18} /><h2>Chats</h2></> : <>
        <IconButton icon={ArrowLeft} label="All chats" onClick={() => openChat(undefined)} />
        <h2 className="ws-truncate" title={title}>{title}</h2></>}
      {chat !== '' && <IconButton icon={MessageSquarePlus} label="New chat" onClick={() => openChat('')} />}
      <IconButton icon={X} label="Close AI panel" onClick={close} />
    </header>
    <div className="ws-ai-body" ref={body} onScroll={event => {
      const box = event.currentTarget
      atEnd.current = box.scrollHeight - box.scrollTop - box.clientHeight < 60
    }}>
      {foldersNotice && <ErrorMessage error={foldersNotice} clear={() => setFoldersNotice('')} />}
      {error && <><ErrorMessage error={error} clear={() => setError('')} />
        <Button tone="ghost" onClick={() => { setError(''); failed.current.clear(); retryHistory(value => value + 1) }}>Refresh chats</Button></>}
      {chat === undefined && chats.length > 0 && <ChatList chats={chats} open={openChat} />}
      {turns.map((task, index) => <TaskRecord key={task.id} task={!details[task.id] || (taskRunning(details[task.id].task) && !taskRunning(task)) ? task : details[task.id].task}
        events={details[task.id]?.events ?? []} now={now} latest={index === turns.length - 1} openFile={openFile} />)}
      {((historyLoading && !chats.length) || (chat && chatLoading && !turns.length)) && !error && <Loading block label="Loading chats…" />}
      {empty && <div className="ws-ai-examples">
        <h3>Try an instruction</h3>
        {examples.map(example => <Button key={example} icon={ArrowUpRight} tone="ghost" onClick={() => setInstruction(example)}>{example}</Button>)}
      </div>}
    </div>
    <form className="ws-ai-form" onSubmit={event => { event.preventDefault(); void (activeID && !elsewhere ? stop() : run()) }}>
      {elsewhere && <div className="ws-ai-elsewhere"><span>AI is working in another chat.</span>
        <Button tone="ghost" onClick={() => openChat(elsewhere.chat_id)}>Open it</Button></div>}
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
      {models.state === 'ready' && <TextField aria-label="Instruction" value={instruction} maxLength={8000} rows={3} multiline
        disabled={busy || Boolean(activeID)} placeholder={placeholder} onChange={setInstruction}
        onKeyDown={event => {
          if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) { event.preventDefault(); void run() }
        }} />}
      <div className="ws-ai-controls">
        {models.state === 'ready' && <Select ariaLabel="AI model" value={chosenModel} disabled={busy || Boolean(activeID)}
          onChange={value => { setModel(value); writePreference('ai.model', value) }}
          options={models.models.map(item => ({ value: item.id, label: item.name }))} />}
        {(models.state === 'ready' || activeID) && <Button tone={activeID && !elsewhere ? 'secondary' : 'primary'} type="submit"
          icon={activeID && !elsewhere ? Square : Play} loading={busy}
          disabled={busy || Boolean(elsewhere) || (!activeID && (saving || !instruction.trim() || !chosenModel))}>
          {activeID && !elsewhere ? 'Stop' : 'Run'}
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
