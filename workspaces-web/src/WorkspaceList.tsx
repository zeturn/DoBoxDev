import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { ArrowUpRight, Box, Play, Plus, RotateCw, Search, Square, Trash2 } from 'lucide-react'
import { api, workspacePath, type Project } from './api'
import { Button, EmptyState, ErrorMessage, IconButton, Loading, Menu, Modal, Page, Select, Status, TextField, useConfirm } from './ui'

const states = [
  { value: '', label: 'All statuses' }, { value: 'running', label: 'Running' }, { value: 'stopped', label: 'Stopped' },
  { value: 'starting', label: 'Starting' }, { value: 'stopping', label: 'Stopping' }, { value: 'deleting', label: 'Deleting' },
]

export function WorkspaceList({ open }: { open: (id: string) => void }) {
  const [projects, setProjects] = useState<Project[]>()
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('')
  const [showForm, setShowForm] = useState(false)
  const [name, setName] = useState('')
  const [creating, setCreating] = useState(false)
  const [busy, setBusy] = useState<string[]>([])
  const [error, setError] = useState('')
  const [createError, setCreateError] = useState('')
  const attempted = useRef('')
  const sequence = useRef(0)
  const confirm = useConfirm()

  const refresh = useCallback(async () => {
    const request = ++sequence.current
    try {
      const items = await api<Project[]>('/workspaces')
      if (request === sequence.current) setProjects(items)
    } catch (error) { if (request === sequence.current) setError((error as Error).message) }
  }, [])

  useEffect(() => {
    void refresh()
    const timer = window.setInterval(refresh, 10_000)
    return () => { clearInterval(timer); ++sequence.current }
  }, [refresh])

  async function create(event: FormEvent) {
    event.preventDefault()
    if (creating || !name.trim()) return
    setCreateError('')
    setCreating(true)
    attempted.current ||= crypto.randomUUID().replaceAll('-', '')
    try {
      const project = await api<Project>('/workspaces', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name.trim(), id: attempted.current }),
      })
      open(project.id)
    } catch (error) { setCreateError((error as Error).message) }
    finally { setCreating(false) }
  }

  async function action(project: Project, operation: 'open' | 'stop' | 'delete') {
    if (busy.includes(project.id)) return
    if (operation === 'delete' && !await confirm({ title: 'Delete workspace?', message: 'Permanently delete “' + project.name + '” and its saved files?', confirmText: 'Delete', variant: 'danger' })) return
    if (operation === 'stop' && !await confirm({ title: 'Stop workspace?', message: 'Running processes and AI tasks will stop.', confirmText: 'Stop' })) return
    setBusy(current => [...current, project.id])
    setError('')
    try {
      await api(workspacePath(project.id, operation === 'delete' ? '' : '/' + operation), { method: operation === 'delete' ? 'DELETE' : 'POST' })
      await refresh()
    } catch (error) { setError((error as Error).message) }
    finally { setBusy(current => current.filter(id => id !== project.id)) }
  }

  const filtered = projects?.filter(project => (!status || project.state === status) && project.name.toLowerCase().includes(search.trim().toLowerCase()))
  const close = () => { if (!creating) setShowForm(false) }

  return <main className="ws-home"><Page title="Workspaces" actions={
    <Button tone="primary" icon={Plus} onClick={() => { attempted.current = ''; setName(''); setCreateError(''); setShowForm(true) }}>New workspace</Button>
  }>
    <div className="ws-list-tools">
      <TextField value={search} onChange={setSearch} aria-label="Search workspaces" placeholder="Search workspaces" startAdornment={<Search size={16} />} />
      <Select ariaLabel="Workspace status" value={status} options={states} onChange={setStatus} />
      <IconButton icon={RotateCw} label="Refresh workspaces" onClick={() => { setError(''); void refresh() }} />
    </div>
    <ErrorMessage error={error} clear={() => setError('')} />
    {filtered === undefined ? !error && <Loading block label="Loading workspaces…" /> : filtered.length ?
      <section className="ws-project-list" aria-label="Workspaces">
        <div className="ws-project-labels"><span>Name</span><span>Status</span><span /></div>
        {filtered.map(project => <div className="ws-project-row" key={project.id}>
          <Button tone="ghost" className="ws-project-link" disabled={project.state === 'deleting'} onClick={() => open(project.id)}>
            <span className="ws-project-icon"><Box size={19} strokeWidth={1.7} /></span>
            <span className="ws-truncate" title={project.name}>{project.name}</span><ArrowUpRight size={14} className="ws-project-arrow" />
          </Button>
          <Status state={project.state} />
          <Menu label={'Actions for ' + project.name} items={[
            { key: 'start', label: 'Start', icon: <Play size={14} />, disabled: project.state !== 'stopped' || busy.includes(project.id), onSelect: () => void action(project, 'open') },
            { key: 'stop', label: 'Stop', icon: <Square size={14} />, disabled: !['running', 'starting'].includes(project.state) || busy.includes(project.id), onSelect: () => void action(project, 'stop') },
            { key: 'delete', label: 'Delete', icon: <Trash2 size={14} />, danger: true, disabled: project.state === 'deleting' || busy.includes(project.id), onSelect: () => void action(project, 'delete') },
          ]} />
        </div>)}
      </section>
      : <EmptyState icon={Box} title={projects?.length ? 'No matching workspaces' : 'No workspaces yet'} />}
    <Modal open={showForm} onClose={close} title="New workspace" size="sm" footer={<>
      <Button onClick={close} disabled={creating}>Cancel</Button>
      <Button type="submit" form="ws-create-workspace" tone="primary" disabled={creating || !name.trim()} loading={creating}>Create workspace</Button>
    </>}>
      <form id="ws-create-workspace" onSubmit={create}>
        <TextField label="Workspace name" value={name} onChange={setName} required maxLength={60} autoFocus placeholder="My project" />
        <ErrorMessage error={createError} />
      </form>
    </Modal>
  </Page></main>
}
