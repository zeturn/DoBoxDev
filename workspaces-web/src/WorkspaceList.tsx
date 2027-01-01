import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { ArrowUpRight, Box, Play, Plus, RotateCw, Square, Trash2 } from 'lucide-react'
import { parseWorkspaceApps, WorkspaceShell, type ShellLink } from '@zeturn/watercolor-workspace'
import type { AccountActions } from './AccountMenu'
import { api, workspacePath, type Project } from './api'
import { useText } from './text'
import { Button, EmptyState, ErrorMessage, IconButton, Loading, Menu, Modal, Select, Status, TextField, useConfirm } from './ui'

const product = { id: 'dobox', name: 'Workspaces', icon: Box }
const PlainLink: ShellLink = props => <a {...props} />
const filters: Project['state'][] = ['running', 'stopped', 'starting', 'stopping', 'deleting']

export function WorkspaceList({ account, apps, notice, open }: {
  account: AccountActions
  apps?: unknown
  notice?: ReactNode
  open: (id: string) => void
}) {
  const { t, states, failure } = useText()
  const menuApps = useMemo(() => parseWorkspaceApps(JSON.stringify(apps)), [apps])
  const [projects, setProjects] = useState<Project[]>()
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('')
  const [showForm, setShowForm] = useState(false)
  const [name, setName] = useState('')
  const [creating, setCreating] = useState(false)
  const [busy, setBusy] = useState<string[]>([])
  const [error, setError] = useState<unknown>()
  const [createError, setCreateError] = useState<unknown>()
  const attempted = useRef('')
  const sequence = useRef(0)
  const confirm = useConfirm()

  const refresh = useCallback(async () => {
    const request = ++sequence.current
    try {
      const items = await api<Project[]>('/workspaces')
      if (request === sequence.current) setProjects(items)
    } catch (error) { if (request === sequence.current) setError(error) }
  }, [])

  useEffect(() => {
    void refresh()
    const timer = window.setInterval(refresh, 10_000)
    return () => { clearInterval(timer); ++sequence.current }
  }, [refresh])

  async function create(event: FormEvent) {
    event.preventDefault()
    if (creating || !name.trim()) return
    setCreateError(undefined)
    setCreating(true)
    attempted.current ||= crypto.randomUUID().replaceAll('-', '')
    try {
      const project = await api<Project>('/workspaces', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name.trim(), id: attempted.current }),
      })
      open(project.id)
    } catch (error) { setCreateError(error) }
    finally { setCreating(false) }
  }

  async function action(project: Project, operation: 'open' | 'stop' | 'delete') {
    if (busy.includes(project.id)) return
    if (operation === 'delete' && !await confirm({ title: t.deleteTitle, message: t.deleteMessage.replace('{name}', () => project.name), confirmText: t.delete, cancelText: t.cancel, variant: 'danger' })) return
    if (operation === 'stop' && !await confirm({ title: t.stopTitle, message: t.stopMessage, confirmText: t.stop, cancelText: t.cancel })) return
    setBusy(current => [...current, project.id])
    setError(undefined)
    try {
      await api(workspacePath(project.id, operation === 'delete' ? '' : '/' + operation), { method: operation === 'delete' ? 'DELETE' : 'POST' })
      await refresh()
    } catch (error) { setError(error) }
    finally { setBusy(current => current.filter(id => id !== project.id)) }
  }

  const filtered = projects?.filter(project => (!status || project.state === status) && project.name.toLowerCase().includes(search.trim().toLowerCase()))
  const close = () => { if (!creating) setShowForm(false) }

  const startNew = () => { attempted.current = ''; setName(''); setCreateError(undefined); setShowForm(true) }

  return <WorkspaceShell product={product} link={PlainLink} nav={[{ href: '/', label: t.workspaces, icon: Box, current: true }]} apps={menuApps}
    search={{ label: t.search, value: search, onChange: setSearch }} account={{ name: account.name, onSignOut: account.signOut }}
    primary={<Button tone="primary" size="md" fullWidth icon={Plus} className="ws-new" onClick={startNew}>{t.newWorkspace}</Button>}>
    {notice}
    <header className="ws-page-head">
      <h1>{t.workspaces}</h1>
      <div className="ws-list-tools">
        <Button tone="primary" icon={Plus} className="ws-new-phone" onClick={startNew}>{t.newWorkspace}</Button>
        <Select ariaLabel={t.status} value={status} options={[{ value: '', label: t.allStatuses }, ...filters.map(value => ({ value, label: states[value] }))]} onChange={setStatus} />
        <IconButton icon={RotateCw} label={t.refresh} onClick={() => { setError(undefined); void refresh() }} />
      </div>
    </header>
    {error !== undefined && <ErrorMessage error={failure(error)} clear={() => setError(undefined)} clearLabel={t.dismiss} />}
    {filtered === undefined ? error === undefined && <Loading block label={t.loading} /> : filtered.length ?
      <section className="ws-project-list" aria-label={t.workspaces}>
        <div className="ws-project-labels"><span>{t.name}</span><span>{t.status}</span><span /></div>
        {filtered.map(project => <div className="ws-project-row" key={project.id}>
          <Button tone="ghost" className="ws-project-link" disabled={project.state === 'deleting'} onClick={() => open(project.id)}>
            <span className="ws-project-icon"><Box size={19} strokeWidth={1.7} /></span>
            <span className="ws-truncate" title={project.name}>{project.name}</span><ArrowUpRight size={14} className="ws-project-arrow" />
          </Button>
          <Status state={project.state} label={states[project.state]} />
          <Menu label={t.actionsFor + project.name} items={[
            { key: 'start', label: t.start, icon: <Play size={14} />, disabled: project.state !== 'stopped' || busy.includes(project.id), onSelect: () => void action(project, 'open') },
            { key: 'stop', label: t.stop, icon: <Square size={14} />, disabled: !['running', 'starting'].includes(project.state) || busy.includes(project.id), onSelect: () => void action(project, 'stop') },
            { key: 'delete', label: t.delete, icon: <Trash2 size={14} />, danger: true, disabled: project.state === 'deleting' || busy.includes(project.id), onSelect: () => void action(project, 'delete') },
          ]} />
        </div>)}
      </section>
      : <EmptyState icon={Box} title={projects?.length ? t.noMatch : t.empty} />}
    <Modal open={showForm} onClose={close} title={t.newWorkspace} size="sm" footer={<>
      <Button onClick={close} disabled={creating}>{t.cancel}</Button>
      <Button type="submit" form="ws-create-workspace" tone="primary" disabled={creating || !name.trim()} loading={creating}>{t.create}</Button>
    </>}>
      <form id="ws-create-workspace" onSubmit={create}>
        <TextField label={t.workspaceName} value={name} onChange={setName} required maxLength={60} autoFocus placeholder={t.namePlaceholder} />
        {createError !== undefined && <ErrorMessage error={failure(createError)} />}
      </form>
    </Modal>
  </WorkspaceShell>
}
