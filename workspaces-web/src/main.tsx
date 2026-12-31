import { createRoot } from 'react-dom/client'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ArrowLeft, ArrowRight, Box, ChevronRight, Code2, File, FilePlus2, Folder, LogOut, Pause, Play, Plus, RotateCw, Save, SquareTerminal, Trash2, X } from 'lucide-react'
import { api, filePath, workspacePath, type Account, type Entry, type Project } from './api'
import { CodeEditor } from './CodeEditor'
import { TerminalPanel } from './TerminalPanel'
import './styles.css'

function currentWorkspace() {
  return /^\/workspaces\/([a-f0-9]{32})$/.exec(window.location.pathname)?.[1] ?? ''
}

function Status({ state }: { state: Project['state'] }) {
  return <span className={`state state-${state}`}>{state}</span>
}

function ErrorMessage({ error, clear }: { error: string; clear: () => void }) {
  return error ? <div className="error" role="alert">
    <span>{error}</span>
    <button className="icon-button" aria-label="Dismiss message" onClick={clear}><X size={16} /></button>
  </div> : null
}

function Header({ account, leave, logout }: { account?: Account; leave: () => void; logout: () => void }) {
  return <header className="app-header">
    <button type="button" className="brand" onClick={leave} aria-label="HollowData workspace list">
      <span className="brand-mark"><Box size={19} strokeWidth={1.7} /></span>
      <span>HollowData</span>
    </button>
    <span className="brand-section">Workspaces</span>
    {account?.authenticated && <div className="app-account">
      <span className="account-name" title={account.name}>{account.name}</span>
      <button type="button" className="icon-button" aria-label="Sign out" title="Sign out" onClick={logout}><LogOut size={17} /></button>
    </div>}
  </header>
}

function useUnsavedChanges(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = '' }
    window.addEventListener('beforeunload', beforeUnload)
    return () => window.removeEventListener('beforeunload', beforeUnload)
  }, [dirty])
}

function WorkspaceList({ open }: { open: (id: string) => void }) {
  const [projects, setProjects] = useState<Project[]>()
  const [showForm, setShowForm] = useState(false)
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const attempted = useRef('')

  useEffect(() => {
    const refresh = () => api<Project[]>('/workspaces').then(setProjects).catch(err => setError(err.message))
    void refresh()
    const update = window.setInterval(refresh, 15000)
    return () => window.clearInterval(update)
  }, [])

  async function create(event: FormEvent) {
    event.preventDefault()
    if (busy || !name.trim()) return
    setError('')
    setBusy(true)
    attempted.current ||= crypto.randomUUID().replaceAll('-', '')
    try {
      const project = await api<Project>('/workspaces', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name, id: attempted.current }),
      })
      open(project.id)
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return <main className="home">
    <div className="page-heading">
      <div><h1>Your workspaces</h1><p>Open an existing project or start with an empty workspace.</p></div>
      <button className="button primary" type="button" onClick={() => setShowForm(true)}><Plus size={17} /> New workspace</button>
    </div>
    <ErrorMessage error={error} clear={() => setError('')} />
    {showForm && <form className="create-form" onSubmit={create}>
      <label htmlFor="workspace-name">Workspace name</label>
      <div className="input-row">
        <input id="workspace-name" autoFocus required maxLength={60} placeholder="My project" value={name} onChange={event => setName(event.target.value)} />
        <button className="button primary" disabled={busy || !name.trim()} type="submit">{busy ? 'Creating…' : 'Create workspace'}</button>
        <button className="button quiet" disabled={busy} type="button" onClick={() => setShowForm(false)}>Cancel</button>
      </div>
    </form>}
    {projects === undefined ? <p className="loading" role="status">Loading workspaces…</p> : projects.length > 0 ?
      <ul className="project-list">{projects.map(project => <li key={project.id}>
        <button className="project-link" type="button" disabled={project.state === 'deleting'} onClick={() => open(project.id)}>
          <span className="project-icon"><Box size={20} strokeWidth={1.6} /></span>
          <span className="project-name">{project.name}</span><Status state={project.state} /><ArrowRight size={17} className="project-arrow" />
        </button>
      </li>)}</ul> : <div className="empty-workspaces">
        <span className="empty-icon"><Box size={28} strokeWidth={1.5} /></span>
        <h2>No workspaces yet</h2>
        <p>Your projects and saved files will appear here.</p>
      </div>}
  </main>
}

interface Document {
  path: string
  text: string
  saved: string
  version: number
}

function Workspace({ id, leave, dirtyChanged }: { id: string; leave: () => void; dirtyChanged: (value: boolean) => void }) {
  const [project, setProject] = useState<Project>()
  const [projectLoading, setProjectLoading] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [dir, setDir] = useState('.')
  const [entries, setEntries] = useState<Entry[]>([])
  const [file, setFile] = useState<Document>()
  const [fileName, setFileName] = useState('')
  const [creatingFile, setCreatingFile] = useState(false)
  const [saving, setSaving] = useState(false)
  const [terminal, setTerminal] = useState(false)
  const fileRequest = useRef(0)
  const alive = useRef(true)
  const dirty = file !== undefined && file.text !== file.saved
  useUnsavedChanges(dirty)
  useEffect(() => { dirtyChanged(dirty); return () => dirtyChanged(false) }, [dirty, dirtyChanged])

  useEffect(() => {
    alive.current = true
    let openInProgress = false
    const poll = async () => {
      if (openInProgress) return
      try {
        const next = await api<Project>(workspacePath(id))
        if (alive.current) setProject(next)
      } catch (err) {
        if (alive.current) setError((err as Error).message)
      } finally {
        if (alive.current) setProjectLoading(false)
      }
    }
    openInProgress = true
    api<Project>(workspacePath(id, '/open'), { method: 'POST' }).then(next => {
      if (alive.current) setProject(next)
    }).catch(err => {
      if (alive.current) setError(err.message)
    }).finally(() => {
      openInProgress = false
      if (alive.current) setProjectLoading(false)
    })
    const timer = window.setInterval(poll, 2400)
    return () => { alive.current = false; clearInterval(timer) }
  }, [id])

  async function refresh(folder = dir) {
    const listing = await api<{ entries: Entry[] }>(filePath(id, folder, true))
    return listing.entries
  }

  useEffect(() => {
    if (project?.state !== 'running') return
    let mounted = true
    refresh(dir).then(items => { if (mounted) setEntries(items) }).catch(err => { if (mounted) setError(err.message) })
    return () => { mounted = false }
  }, [dir, id, project?.state])

  const allowDiscard = () => !dirty || window.confirm('Discard unsaved changes?')
  const join = (name: string) => dir === '.' ? name : `${dir}/${name}`

  async function loadFile(path: string, discard = false) {
    if (path === file?.path || (!discard && !allowDiscard())) return
    const request = ++fileRequest.current
    setError('')
    try {
      const result = await api<{ content: string }>(filePath(id, path))
      if (request === fileRequest.current) setFile({ path, text: result.content, saved: result.content, version: request })
    } catch (err) {
      if (request === fileRequest.current) setError((err as Error).message)
    }
  }

  async function createFile(event: FormEvent) {
    event.preventDefault()
    const name = fileName.trim()
    if (!name || !allowDiscard()) return
    const path = join(name)
    setBusy(true)
    try {
      await api(filePath(id, path), { method: 'POST', body: '' })
      setCreatingFile(false)
      setFileName('')
      await loadFile(path, true)
      setEntries(await refresh())
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function saveFile() {
    if (!file || !dirty || saving) return
    setSaving(true)
    setError('')
    try {
      await api(filePath(id, file.path), { method: 'PUT', body: file.text })
      setFile(current => current?.version === file.version ? { ...current, saved: file.text } : current)
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setSaving(false)
    }
  }

  async function lifecycle(action: 'open' | 'stop' | 'delete') {
    if (busy || (action !== 'open' && !allowDiscard())) return
    if (action === 'delete' && !window.confirm(`Permanently delete “${project?.name}” and its saved files?`)) return
    setBusy(true)
    setError('')
    try {
      if (action === 'open') {
        setProject(await api<Project>(workspacePath(id, '/open'), { method: 'POST' }))
      } else if (action === 'stop') {
        await api(workspacePath(id, '/stop'), { method: 'POST' })
        ++fileRequest.current
        setProject(current => current && { ...current, state: 'stopping' })
        setFile(undefined)
        setTerminal(false)
      } else {
        await api(workspacePath(id), { method: 'DELETE' })
        dirtyChanged(false)
        leave()
      }
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const running = project?.state === 'running'
  const name = project?.name ?? 'Workspace'
  const status = project?.state
  return <main className="workspace">
    <div className="workspace-toolbar">
      <button type="button" className="icon-button" aria-label="Back to workspaces" title="Back to workspaces" onClick={leave}><ArrowLeft size={19} /></button>
      <span className="toolbar-divider" />
      <h1 title={name}>{name}</h1>
      {status && <Status state={status} />}
      <div className="workspace-actions">
        {running && <button className={`button ${terminal ? 'selected' : 'quiet'}`} aria-pressed={terminal} type="button" onClick={() => setTerminal(value => !value)}><SquareTerminal size={17} /><span>Terminal</span></button>}
        {running && <button className="button quiet" disabled={busy} type="button" onClick={() => void lifecycle('stop')}><Pause size={16} /><span>Stop</span></button>}
        {status === 'stopped' && <button className="button primary" disabled={busy} type="button" onClick={() => void lifecycle('open')}><Play size={16} /><span>Start</span></button>}
        {project && status !== 'deleting' && <button className="icon-button danger" disabled={busy} aria-label="Delete workspace" title="Delete workspace" type="button" onClick={() => void lifecycle('delete')}><Trash2 size={17} /></button>}
      </div>
    </div>
    <ErrorMessage error={error} clear={() => setError('')} />
    {running ? <div className="studio">
      <aside className="files" aria-label="Files">
        <div className="files-heading"><h2>Files</h2>
          <button type="button" className="icon-button" title="Refresh files" aria-label="Refresh files" onClick={() => void refresh().then(setEntries).catch(err => setError(err.message))}><RotateCw size={15} /></button>
          <button type="button" className="icon-button" title="New file" aria-label="New file" onClick={() => setCreatingFile(value => !value)}><FilePlus2 size={17} /></button>
        </div>
        <div className="file-location">
          <button className="icon-button" type="button" title="Parent folder" aria-label="Parent folder" disabled={dir === '.'} onClick={() => setDir(dir.split('/').slice(0, -1).join('/') || '.')}><ArrowLeft size={14} /></button>
          <span title={dir === '.' ? '/workspace' : `/workspace/${dir}`}>{dir === '.' ? '/workspace' : `/workspace/${dir}`}</span>
        </div>
        {creatingFile && <form className="file-form" onSubmit={createFile}>
          <label htmlFor="file-name">File name</label>
          <input id="file-name" autoFocus required placeholder="src/main.py" maxLength={1024} value={fileName} onChange={event => setFileName(event.target.value)} />
          <button className="button primary" type="submit" disabled={busy}>Create file</button>
        </form>}
        <ul className="file-list">{entries.map(entry => <li key={entry.name}>
          <button type="button" className={file?.path === join(entry.name) ? 'active-file' : ''} onClick={() => entry.dir ? setDir(join(entry.name)) : void loadFile(join(entry.name))}>
            {entry.dir ? <Folder size={16} /> : <File size={16} />}<span title={entry.name}>{entry.name}</span>{entry.dir && <ChevronRight className="folder-chevron" size={13} />}
          </button>
        </li>)}</ul>
        {!entries.length && !creatingFile && <button type="button" className="empty-folder" onClick={() => setCreatingFile(true)}><Plus size={15} /> New file</button>}
      </aside>
      <section className={`work-area ${terminal ? 'with-terminal' : ''}`} aria-label="Editor and terminal">
        {file ? <div className="editor-panel">
          <div className="editor-header">
            <span title={file.path}><File size={15} />{file.path}</span>
            <span className="save-state" role="status">{saving ? 'Saving…' : dirty ? 'Unsaved' : 'Saved'}</span>
            <button className="button quiet" type="button" disabled={!dirty || saving} onClick={() => void saveFile()}><Save size={15} /> Save</button>
          </div>
          <CodeEditor key={file.version} path={file.path} initial={file.saved} onChange={text => setFile(current => current && { ...current, text })} onSave={() => void saveFile()} />
        </div> : <div className="editor-placeholder"><Code2 size={40} strokeWidth={1.3} /><h2>Open a file to start editing</h2><button type="button" className="button" onClick={() => setCreatingFile(true)}><FilePlus2 size={16} /> New file</button></div>}
        {terminal && <TerminalPanel id={id} close={() => setTerminal(false)} />}
      </section>
    </div> : <div className="workspace-wait" role="status">
      <span className="empty-icon"><Box size={28} strokeWidth={1.5} /></span>
      <h2>{projectLoading ? 'Opening workspace…' : status === 'stopped' ? 'Workspace stopped' : status === 'stopping' ? 'Stopping workspace…' : status === 'starting' ? 'Starting workspace…' : 'Workspace unavailable'}</h2>
      <p>{project?.reason ?? (status === 'stopped' ? 'Start this workspace to continue with your saved files.' : status === 'starting' ? 'The editor will open when the sandbox is ready.' : '')}</p>
    </div>}
  </main>
}

function App() {
  const [account, setAccount] = useState<Account>()
  const [selected, setSelected] = useState(currentWorkspace)
  const [error, setError] = useState('')
  const dirty = useRef(false)
  const markDirty = useRef((value: boolean) => { dirty.current = value }).current

  useEffect(() => {
    const reauth = () => setAccount({ authenticated: false })
    const onPop = () => {
      if (dirty.current && !window.confirm('Discard unsaved changes?')) {
        window.history.pushState({}, '', workspacePath(selected))
        return
      }
      setSelected(currentWorkspace())
    }
    window.addEventListener('popstate', onPop)
    window.addEventListener('workspaces:sign-in', reauth)
    return () => {
      window.removeEventListener('popstate', onPop)
      window.removeEventListener('workspaces:sign-in', reauth)
    }
  }, [selected])

  useEffect(() => {
    api<Account>('/account').then(setAccount).catch(err => setError(err.message))
  }, [])

  function navigate(id: string) {
    if (id === selected || (dirty.current && !window.confirm('Discard unsaved changes?'))) return
    window.history.pushState({}, '', id ? workspacePath(id) : '/')
    setSelected(id)
  }

  async function signOut() {
    if (dirty.current && !window.confirm('Sign out and discard unsaved changes?')) return
    try {
      await api('/logout', { method: 'POST' })
      setAccount({ authenticated: false })
    } catch (err) {
      setError((err as Error).message)
    }
  }

  return <>
    <Header account={account} leave={() => navigate('')} logout={() => void signOut()} />
    <ErrorMessage error={error} clear={() => setError('')} />
    {account === undefined ? <p className="loading" role="status">Loading…</p> : !account.authenticated ?
      <main className="login">
        <div className="login-card">
          <span className="empty-icon"><Box size={30} strokeWidth={1.5} /></span>
          <h1>Workspaces</h1>
          <p>Write and run code in your own DoBox workspace.</p>
          {new URLSearchParams(window.location.search).has('login') && <p className="login-error" role="alert">Sign-in did not finish. Try again.</p>}
          <a className="button primary login-button" href={`/auth/login?${new URLSearchParams({ return: selected ? workspacePath(selected) : '/' })}`}>Continue with BasaltPass <ArrowRight size={17} /></a>
        </div>
      </main> : selected ? <Workspace key={selected} id={selected} leave={() => navigate('')} dirtyChanged={markDirty} /> : <WorkspaceList open={navigate} />}
  </>
}

createRoot(document.getElementById('root')!).render(<App />)
