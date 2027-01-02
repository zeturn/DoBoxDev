import { lazy, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { ArrowLeft, Bot, Box, FolderTree, Search, SquarePen, Play, Save, Square, SquareTerminal, Trash2 } from 'lucide-react'
import { api, workspacePath, type Project } from './api'
import { AccountMenu, type AccountActions } from './AccountMenu'
import { DoCodePanel, type ModelState, type Task } from './DoCodePanel'
import { activities, SearchPanel, SourceDiff, SourcePanel, type Activity } from './Activities'
import { Palette, type Command, type PaletteKind } from './Palette'
import { EditorArea } from './EditorArea'
import { isDirty } from './documents'
import { FileTree, type TreeRequest } from './FileTree'
import { useGit } from './git'
import { readPreference, useUnsavedChanges, writePreference } from './session'
import { AsyncPanel, Button, EmptyState, ErrorMessage, IconButton, Loading, Menu, Status, useConfirm, useTheme } from './ui'
import { ResizeHandle, usePaneSize } from './ResizeHandle'
import type { TerminalSession } from './TerminalPanel'
import { useDocuments } from './useDocuments'
import './files.css'
import './workspace.css'
import './mobile.css'

type MobilePanel = 'files' | 'editor' | 'terminal' | 'ai'

const TerminalPanel = lazy(() => import('./TerminalPanel').then(module => ({ default: module.TerminalPanel })))

export function Workspace({ id, office, objectary, leave, dirtyChanged, account }: { id: string; office?: string; objectary?: boolean; leave: () => void; dirtyChanged: (value: boolean) => void; account: AccountActions }) {
  const [mobile, setMobile] = useState<MobilePanel>('files')
  const [activity, setActivity] = useState<Activity>('files')
  const [palette, setPalette] = useState<PaletteKind>()
  const [diff, setDiff] = useState<string>()
  const [project, setProject] = useState<Project>()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [terminal, setTerminal] = useState(false)
  const [terminalSessions, setTerminalSessions] = useState<TerminalSession[]>([])
  const [terminalActive, setTerminalActive] = useState<number>()
  const [reveal, setReveal] = useState<TreeRequest>()
  const terminalSequence = useRef(0)
  const sidebar = usePaneSize('sidebar', { min: 170, max: 460, defaultSize: 252 })
  const aiWidth = usePaneSize('ai', { min: 235, max: 650, defaultSize: 340 })
  const terminalHeight = usePaneSize('terminal', { min: 140, max: 630, defaultSize: 250 })
  const [ai, setAI] = useState(false)
  const [models, setModels] = useState<ModelState>()
  const [modelCheck, setModelCheck] = useState(0)
  const [taskActive, setTaskActive] = useState(false)
  const [revision, setRevision] = useState(0)
  const [create, setCreate] = useState<TreeRequest>()
  const [wrap, setWrap] = useState(() => readPreference('wrap', false))
  const finished = useRef(new Set<string>())
  const lifecycleRequest = useRef(0)
  const live = useRef(true)
  const changing = useRef(true)
  const confirm = useConfirm()
  const theme = useTheme()
  const report = useCallback((message: string) => setError(message), [])
  const changed = useCallback(() => setRevision(value => value + 1), [])
  const docs = useDocuments(id, report, changed, office)
  const running = project?.state === 'running'
  const { git, gitError } = useGit(id, running, revision)
  const gitPaths = useMemo(() => new Map(git?.files?.map(file => [file.path, file.status])), [git])
  const path = workspacePath(id)
  const active = docs.tabs.find(tab => tab.id === docs.active)

  useUnsavedChanges(docs.dirty)
  useEffect(() => { dirtyChanged(docs.dirty) }, [dirtyChanged, docs.dirty])
  useEffect(() => () => dirtyChanged(false), [dirtyChanged])

  useEffect(() => {
    live.current = true
    const controller = new AbortController()
    let pending = false
    async function update(open = false) {
      if (!open && (changing.current || pending)) return
      const sequence = ++lifecycleRequest.current
      pending = true
      try {
        const next = await api<Project>(path + (open ? '/open' : ''), { method: open ? 'POST' : 'GET', signal: controller.signal })
        if (!controller.signal.aborted && sequence === lifecycleRequest.current) setProject(next)
      } catch (error) {
        if (!controller.signal.aborted && sequence === lifecycleRequest.current) report((error as Error).message)
      } finally {
        pending = false
        if (!controller.signal.aborted && open) { changing.current = false; setLoading(false) }
      }
    }
    void update(true)
    const poll = window.setInterval(() => void update(), 2400)
    return () => { live.current = false; controller.abort(); clearInterval(poll) }
  }, [path, report])

  useEffect(() => {
    const controller = new AbortController()
    api<ModelState>('/docode', { signal: controller.signal }).then(result => {
      if (!controller.signal.aborted) setModels(result)
    }).catch(() => {
      if (!controller.signal.aborted) setModels({ state: 'unavailable', models: [] })
    })
    return () => controller.abort()
  }, [modelCheck])

  function taskFinished(task: Task) {
    if (finished.current.has(task.id)) return
    finished.current.add(task.id)
    if (task.changed_files?.length) { changed(); docs.externalChanges(task.changed_files) }
  }

  async function lifecycle(action: 'open' | 'stop' | 'delete') {
    if (changing.current) return
    if (action !== 'open' && (action === 'delete' || docs.dirty || taskActive)) {
      const name = action === 'delete' ? 'Delete' : 'Stop'
      const message = [
        action === 'delete' ? 'Permanently delete “' + project?.name + '” and its saved files?' : 'Stop this workspace?',
        docs.dirty ? 'Unsaved edits will be lost.' : '',
        taskActive ? 'The running AI task will stop.' : '',
      ].filter(Boolean).join(' ')
      if (!await confirm({ title: name + ' workspace?', message, confirmText: name, variant: action === 'delete' ? 'danger' : 'default' })) return
    }
    if (!live.current || changing.current) return
    changing.current = true
    ++lifecycleRequest.current
    setBusy(true)
    setError('')
    try {
      if (action === 'open') {
        const next = await api<Project>(path + '/open', { method: 'POST' })
        if (live.current) setProject(next)
      } else if (action === 'stop') {
        await api(path + '/stop', { method: 'POST' })
        if (!live.current) return
        setProject(current => current && { ...current, state: 'stopping' })
        docs.clear()
        setTerminal(false)
        setTerminalSessions([])
        setTerminalActive(undefined)
      } else {
        await api(path, { method: 'DELETE' })
        if (!live.current) return
        dirtyChanged(false)
        leave()
      }
    } catch (error) { if (live.current) report((error as Error).message) }
    finally { changing.current = false; if (live.current) setBusy(false) }
  }

  function newFile() {
    setMobile('files')
    setActivity('files')
    setCreate({ path: '.', sequence: Date.now() })
  }

  function toggleWrap() {
    setWrap(value => { writePreference('wrap', !value); return !value })
  }

  function toggleAI() {
    if (!ai) setModelCheck(value => value + 1)
    setMobile(ai ? 'editor' : 'ai')
    setAI(value => !value)
  }

  function openFile(path: string, size?: number, line?: number) {
    setMobile('editor')
    setDiff(undefined)
    docs.open(path, size, line)
  }

  function addTerminal(directory = '.') {
    setMobile('terminal')
    setTerminal(true)
    if (terminalSessions.length >= 3) { report('Close a terminal before opening another.'); return }
    const session = { id: ++terminalSequence.current, directory }
    setTerminalSessions(current => current.length < 3 ? [...current, session] : current)
    setTerminalActive(session.id)
  }

  function removeTerminal(id: number) {
    const index = terminalSessions.findIndex(session => session.id === id)
    const next = terminalSessions.filter(session => session.id !== id)
    setTerminalSessions(next)
    if (id === terminalActive) setTerminalActive(next[Math.min(index, next.length - 1)]?.id)
  }

  function revealFolder(path: string) {
    setMobile('files')
    setActivity('files')
    setReveal({ path, sequence: Date.now() })
  }

  function toggleTerminal() {
    if (!terminal && terminalSessions.length === 0) addTerminal()
    else {
      setMobile(terminal ? 'editor' : 'terminal')
      setTerminal(value => !value)
    }
  }

  function selectMobile(panel: MobilePanel) {
    if (panel === 'terminal') {
      if (!terminalSessions.length) addTerminal()
      else setTerminal(true)
    }
    if (panel === 'ai' && !ai) { setModelCheck(value => value + 1); setAI(true) }
    setMobile(panel)
  }

  const sizes = {
    '--ws-sidebar-width': sidebar.size + 'px',
    '--ws-ai-width': aiWidth.size + 'px',
    '--ws-terminal-height': terminalHeight.size + 'px',
  } as CSSProperties
  const showAI = Boolean(ai && models && models.state !== 'disabled')
  const commands: Command[] = [
    { key: 'files', label: 'Quick open', hint: 'Ctrl/⌘ P', run: () => setPalette('files') },
    { key: 'terminal', label: 'Toggle terminal', hint: 'Ctrl + backtick', run: toggleTerminal },
    ...(models?.state === 'disabled' ? [] : [{ key: 'ai', label: 'Toggle AI', run: toggleAI }]),
    { key: 'new', label: 'New file', run: newFile },
    { key: 'save', label: 'Save file', hint: 'Ctrl/⌘ S', run: () => void docs.save() },
    { key: 'save-all', label: 'Save all', run: () => void docs.saveAll() },
    { key: 'wrap', label: 'Toggle word wrap', run: toggleWrap },
    { key: 'search', label: 'Search in files', run: () => { setActivity('search'); setMobile('files') } },
    { key: 'source', label: 'Show source control', run: () => { setActivity('source'); setMobile('files') } },
    ...(['light', 'dark', 'system'] as const).map(mode => ({
      key: mode, label: 'Theme: ' + mode[0].toUpperCase() + mode.slice(1), run: () => theme.setMode(mode),
    })),
  ]
  const shortcuts = useRef({ running, palette, save: docs.save, toggleTerminal })
  shortcuts.current = { running, palette, save: docs.save, toggleTerminal }
  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      const current = shortcuts.current
      if (!current.running || event.defaultPrevented || event.isComposing || event.repeat || event.altKey) return
      if (document.querySelector('[role="dialog"]') && !current.palette) return
      const key = event.key.toLowerCase()
      if ((event.metaKey || event.ctrlKey) && key === 'p') {
        event.preventDefault()
        setPalette(event.shiftKey ? 'commands' : 'files')
      } else if (!current.palette && (event.metaKey || event.ctrlKey) && !event.shiftKey && key === 's') {
        event.preventDefault()
        void current.save()
      } else if (!current.palette && event.ctrlKey && !event.metaKey && !event.shiftKey && event.code === 'Backquote') {
        event.preventDefault()
        current.toggleTerminal()
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [])

  const status = project?.state
  const canAI = models?.state !== 'disabled'
  return <main className="ws-workspace">
    <header className="ws-workspace-toolbar" data-state={status}>
      <IconButton icon={ArrowLeft} label="Back to workspaces" onClick={leave} />
      <h1 className="ws-truncate" title={project?.name}>{project?.name ?? 'Workspace'}</h1>
      {status && <Status state={status} />}
      <div className="ws-workspace-actions">
        {running && <IconButton icon={Search} label="Quick open" onClick={() => setPalette('files')} />}
        {running && <IconButton icon={Save} label="Save file" disabled={!active || docs.saving.has(active.id)} onClick={() => void docs.save()} />}
        {running && <Button className="ws-desktop-action" tone="ghost" icon={SquareTerminal} aria-label="Terminal" aria-pressed={terminal} onClick={toggleTerminal}><span>Terminal</span></Button>}
        {running && canAI && <Button className="ws-desktop-action" tone="ghost" icon={Bot} aria-label="AI" aria-pressed={ai} onClick={toggleAI}><span>AI</span></Button>}
        {status === 'stopped' && <Button tone="primary" icon={Play} disabled={busy} onClick={() => void lifecycle('open')}>Start</Button>}
        {project && status !== 'deleting' && <Menu label="Workspace actions" items={[
          { key: 'stop', label: 'Stop workspace', icon: <Square size={14} />, disabled: busy || !running, onSelect: () => void lifecycle('stop') },
          { key: 'delete', label: 'Delete workspace', icon: <Trash2 size={14} />, disabled: busy, danger: true, onSelect: () => void lifecycle('delete') },
        ]} />}
        <AccountMenu {...account} />
      </div>
    </header>
    {error && <div className="ws-workspace-error"><ErrorMessage error={error} clear={() => setError('')} /></div>}
    {running ? <><div className="ws-studio" data-panel={mobile} style={sizes}>
      <nav className="ws-activity-bar" aria-label="Workspace activity">
        {activities.map(item => <IconButton key={item.key} icon={item.icon} iconSize={19} label={item.label}
          aria-pressed={activity === item.key} onClick={() => setActivity(item.key)} />)}
      </nav>
      <aside className="ws-sidebar" aria-label={activities.find(item => item.key === activity)?.label}>
        <div className="ws-sidebar-view" hidden={activity !== 'files'}><FileTree id={id} revision={revision} activePath={active?.path} git={gitPaths} create={create} reveal={reveal}
          openFile={openFile} moveFiles={docs.move} removeFiles={docs.remove} objectary={objectary}
          hasUnsavedFile={path => docs.tabs.some(tab => tab.path === path && (isDirty(tab) || docs.saving.has(tab.id)))}
          onFolderChange={(directory, deleted, files) => {
            changed()
            if (files) docs.externalChanges(files)
            if (deleted) {
              docs.externalChanges(docs.tabs.filter(tab => tab.path.startsWith(directory + '/')).map(tab => ({ path: tab.path, status: 'D' })))
            }
          }}
          changed={changed} report={report} openTerminal={addTerminal}
          uploaded={path => docs.externalChanges([{ path, status: "M" }])} /></div>
        <div className="ws-sidebar-view" hidden={activity !== 'search'}><SearchPanel id={id} visible={activity === 'search'} open={(file, line) => openFile(file, undefined, line)} /></div>
        {activity === 'source' && <SourcePanel git={git} error={gitError} refresh={changed} open={file => { setDiff(file); setMobile('editor') }} />}
      </aside>
      <ResizeHandle label="Resize sidebar" pane={sidebar} axis="x" direction={1} />
      <div className="ws-center">
        <div className="ws-editor-slot" hidden={Boolean(diff)}>
          <EditorArea id={id} office={office} docs={docs} branch={git?.branch} wrap={wrap} toggleWrap={toggleWrap} create={newFile} visible={!diff} />
        </div>
        {diff && <SourceDiff id={id} file={diff} revision={revision} close={() => setDiff(undefined)} open={() => openFile(diff)} />}
        {terminal && <ResizeHandle label="Resize terminal" pane={terminalHeight} axis="y" direction={-1} />}
        {(terminal || terminalSequence.current > 0) && <div className="ws-terminal-pane" hidden={!terminal}>
          <AsyncPanel label="Terminal">
            <TerminalPanel id={id} sessions={terminalSessions} active={terminalActive} visible={terminal}
              select={setTerminalActive} add={() => addTerminal()} remove={removeTerminal} reveal={revealFolder} commandDone={changed} close={() => { setTerminal(false); setMobile('editor') }} />
          </AsyncPanel>
        </div>}
      </div>
      {showAI && <ResizeHandle label="Resize AI panel" pane={aiWidth} axis="x" direction={-1} />}
      {models && canAI && <div className="ws-ai-slot" hidden={!showAI}>
        <DoCodePanel id={id} visible={showAI} models={models} checkModels={() => setModelCheck(value => value + 1)}
          close={() => { setAI(false); setMobile('editor') }} dirty={docs.dirty} saving={docs.saving.size > 0} save={docs.saveAll}
          openFile={openFile} onRunning={setTaskActive} onFinished={taskFinished}
          onFolderSync={files => { changed(); docs.externalChanges(files) }} />
      </div>}
    </div><nav className="ws-mobile-nav" aria-label="Workspace panels">
      <Button tone="ghost" icon={FolderTree} aria-pressed={mobile === 'files'} onClick={() => selectMobile('files')}>Files</Button>
      <Button tone="ghost" icon={SquarePen} aria-pressed={mobile === 'editor'} onClick={() => selectMobile('editor')}>Editor</Button>
      <Button tone="ghost" icon={SquareTerminal} aria-pressed={mobile === 'terminal'} onClick={() => selectMobile('terminal')}>Terminal</Button>
      {canAI && <Button tone="ghost" icon={Bot} aria-pressed={mobile === 'ai'} onClick={() => selectMobile('ai')}>AI</Button>}
    </nav></> : <div className="ws-wait">
      {loading ? <Loading block label="Opening workspace…" /> : <EmptyState icon={Box}
        title={status === 'stopped' ? 'Workspace stopped' : status === 'starting' ? 'Starting workspace…' : status === 'stopping' ? 'Stopping workspace…' : status === 'deleting' ? 'Deleting workspace…' : 'Workspace unavailable'}
        description={project?.reason} action={!status ? <Button onClick={() => void lifecycle('open')}>Try again</Button> : undefined} />}
    </div>}
    {palette && <Palette key={palette} id={id} kind={palette} close={() => setPalette(undefined)} openFile={openFile} commands={commands} />}
  </main>
}
