import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent } from 'react'
import { createPortal } from 'react-dom'
import { ChevronRight, ChevronsUp, Clipboard, Download, Ellipsis, Eye, EyeOff, FilePlus2, FolderPlus, Link2, Pencil, RefreshCw, SquareTerminal, Trash2, Upload } from 'lucide-react'
import { APIError, api, downloadURL, endpoint, filePath } from './api'
import { fileIcon } from './fileKinds'
import { ObjectaryFolders, useObjectaryFolders, type FolderFileChange } from './ObjectaryFolders'
import { ancestors, basename, isHiddenPath, isWithin, joinPath, movedPath, parentPath, validName } from './paths'
import { readPreference, writePreference } from './session'
import { invalidateListings, moveExpansion, removeExpansion, visibleRows, type Listings, type TreeRow } from './tree'
import { Button, IconButton, LinkButton, Loading, TextField, useConfirm, useToast } from './ui'

const moveType = 'application/x-workspace-path'

export interface TreeRequest { path: string; sequence: number }
type Edit = { action: 'file' | 'folder' | 'rename'; target: string }
type Context = { row?: TreeRow; x: number; y: number; trigger: HTMLElement }

interface Props {
  id: string
  revision: number
  activePath?: string
  git?: ReadonlyMap<string, string>
  reveal?: TreeRequest
  create?: TreeRequest
  openFile: (path: string, size?: number) => void
  openTerminal: (path: string) => void
  moveFiles: (from: string, to: string) => Promise<boolean>
  removeFiles: (path: string) => Promise<boolean>
  uploaded: (path: string) => void
  changed: () => void
  report: (message: string) => void
  objectary?: boolean
  hasUnsavedFile: (path: string) => boolean
  onFolderChange: (directory: string, deleted?: boolean, changes?: FolderFileChange[]) => void
}

export function FileTree({ id, revision, activePath, git, reveal, create, openFile, openTerminal, moveFiles, removeFiles, uploaded, changed, report, objectary, hasUnsavedFile, onFolderChange }: Props) {
  const [expanded, setExpanded] = useState(() => new Set(readPreference<string[]>('expanded.' + id, [])))
  const [showHidden, setShowHidden] = useState(() => readPreference('showHidden', true))
  const [listings, setListings] = useState<Listings>({})
  const [failed, setFailed] = useState<Set<string>>(() => new Set())
  const [focused, setFocused] = useState('')
  const [edit, setEdit] = useState<Edit>()
  const [name, setName] = useState('')
  const [context, setContext] = useState<Context>()
  const [dragTarget, setDragTarget] = useState<string>()
  const [uploadStatus, setUploadStatus] = useState('')
  const [mutating, setMutating] = useState(false)
  const requestID = useRef(0)
  const pending = useRef(new Map<string, number>())
  const live = useRef(true)
  const operation = useRef(false)
  const editable = useRef<HTMLInputElement>(null)
  const tree = useRef<HTMLDivElement>(null)
  const uploadInput = useRef<HTMLInputElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const revealed = useRef<number>(undefined)
  const queuedFocus = useRef<string>(undefined)
  const confirm = useConfirm()
  const toast = useToast()
  const objectaryFolders = useObjectaryFolders(id, Boolean(objectary), revision, onFolderChange, report)
  const rows = useMemo(() => visibleRows(listings, expanded, showHidden), [listings, expanded, showHidden])
  const active = rows.some(row => row.path === focused) ? focused : rows[0]?.path
  const visibleFolders = rows.filter(row => row.dir && expanded.has(row.path))
  const refreshFolders = useRef<string[]>([])
  refreshFolders.current = visibleFolders.map(row => row.path)

  useEffect(() => { writePreference('expanded.' + id, [...expanded]) }, [expanded, id])
  useEffect(() => { writePreference('showHidden', showHidden) }, [showHidden])
  useEffect(() => {
    live.current = true
    const requests = pending.current
    return () => { live.current = false; requests.clear() }
  }, [])

  const load = useCallback(async (path: string) => {
    if (pending.current.has(path)) return
    const sequence = ++requestID.current
    pending.current.set(path, sequence)
    try {
      const result = await api<{ entries: Listings[string] }>(filePath(id, path, true))
      if (pending.current.get(path) === sequence) setListings(current => ({ ...current, [path]: result.entries }))
    } catch (error) {
      if (pending.current.get(path) === sequence) {
        setFailed(current => new Set(current).add(path))
        report((error as Error).message)
      }
    } finally {
      if (pending.current.get(path) === sequence) pending.current.delete(path)
    }
  }, [id, report])

  useEffect(() => {
    pending.current.clear()
    setFailed(new Set())
    void load('.')
    for (const path of refreshFolders.current) void load(path)
  }, [load, revision])

  useEffect(() => {
    for (const row of visibleFolders) {
      if (!Object.hasOwn(listings, row.path) && !failed.has(row.path)) void load(row.path)
    }
  }, [failed, listings, load, visibleFolders])

  function focus(path: string) {
    setFocused(path)
    const element = rowElement(path)
    element?.focus()
    element?.scrollIntoView({ block: 'nearest' })
  }

  function rowElement(path: string) {
    return [...(tree.current?.querySelectorAll<HTMLElement>('[data-path]') ?? [])].find(node => node.dataset.path === path)
  }

  useEffect(() => {
    const path = queuedFocus.current
    if (!path) return
    const target = path === '.' ? tree.current : rowElement(path)
    if (!target) return
    queuedFocus.current = undefined
    target.focus()
  }, [listings])

  useEffect(() => {
    if (!reveal || isHiddenPath(reveal.path)) return
    if (reveal.path.split('/').some(part => part.startsWith('.') && part !== '.')) setShowHidden(true)
    setExpanded(current => new Set([...current, ...ancestors(reveal.path), reveal.path]))
    setFocused(reveal.path)
  }, [reveal])

  useEffect(() => {
    if (!reveal || revealed.current === reveal.sequence) return
    const target = reveal.path === '.' ? tree.current : rowElement(reveal.path)
    if (!target) return
    revealed.current = reveal.sequence
    target.focus()
    target.scrollIntoView({ block: 'nearest' })
  }, [listings, reveal])

  useEffect(() => {
    if (create) { setEdit({ action: 'file', target: create.path }); setName('') }
  }, [create])

  useEffect(() => {
    if (!edit) return
    editable.current?.focus()
    editable.current?.select()
  }, [edit])

  useEffect(() => {
    if (!context) return
    const element = menu.current
    element?.querySelector<HTMLElement>('[role="menuitem"]')?.focus()
    const dismiss = (event: PointerEvent) => { if (!element?.contains(event.target as Node)) setContext(undefined) }
    document.addEventListener('pointerdown', dismiss)
    return () => document.removeEventListener('pointerdown', dismiss)
  }, [context])

  function toggle(path: string) {
    if (failed.has(path)) setFailed(current => new Set([...current].filter(value => value !== path)))
    setExpanded(current => {
      const next = new Set(current)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })
  }

  function startEdit(action: Edit['action'], row?: TreeRow) {
    const target = action === 'rename' ? row!.path : row?.dir ? row.path : row?.parent ?? '.'
    if (action !== 'rename' && target !== '.') setExpanded(current => new Set(current).add(target))
    setEdit({ action, target })
    setName(action === 'rename' ? basename(target) : '')
  }

  async function mutate(work: () => Promise<void>) {
    if (operation.current) return
    operation.current = true
    setMutating(true)
    try { await work() }
    catch (error) { if (live.current) report((error as Error).message) }
    finally {
      operation.current = false
      if (live.current) setMutating(false)
    }
  }

  async function move(from: string, to: string) {
    if (from === to) return true
    if (isWithin(to, from)) { report('A folder cannot be moved inside itself.'); return false }
    if (!await moveFiles(from, to)) return false
    setExpanded(current => moveExpansion(current, from, to).add(parentPath(to)))
    setListings(current => invalidateListings(current, [from, to]))
    if (focused === from) queuedFocus.current = to
    setFocused(current => movedPath(current, from, to))
    changed()
    return true
  }

  function submit() {
    if (!edit || !name.trim()) return
    const value = name.trim()
    if (!validName(value, edit.action === 'file')) { report('Enter a valid name inside the workspace.'); return }
    void mutate(async () => {
      if (edit.action === 'rename') {
        if (!await move(edit.target, joinPath(parentPath(edit.target), value))) return
      } else {
        const path = joinPath(edit.target, value)
        await api(edit.action === 'folder' ? endpoint(id, '/folder', { path }) : filePath(id, path),
          { method: 'POST', body: edit.action === 'file' ? '' : undefined })
        if (!live.current) return
        setExpanded(current => new Set([...current, ...ancestors(path)]))
        setFocused(path)
        changed()
        if (edit.action === 'file') openFile(path, 0)
      }
      setEdit(undefined)
    })
  }

  function remove(row: TreeRow) {
    void mutate(async () => {
      if (!await confirm({ title: row.dir ? 'Delete folder?' : 'Delete file?', message: 'Permanently delete “' + row.path + '”' + (row.dir ? ' and everything inside it?' : '?'), confirmText: 'Delete', variant: 'danger' })) return
      if (!live.current || !await removeFiles(row.path)) return
      setExpanded(current => removeExpansion(current, row.path))
      setListings(current => invalidateListings(current, [row.path]))
      const target = row.parent === '.' ? rows.find(item => !isWithin(item.path, row.path))?.path ?? '.' : row.parent
      queuedFocus.current = target
      setFocused(target)
      changed()
    })
  }

  function upload(files: File[], folder: string) {
    void mutate(async () => {
      let complete = 0
      try {
        for (const [index, file] of files.entries()) {
          if (!live.current) return
          if (!validName(file.name)) { report('Cannot upload “' + file.name + '”.'); continue }
          if (file.size > 32 * 1024 * 1024) { report('“' + file.name + '” exceeds 32 MB.'); continue }
          const path = joinPath(folder, file.name)
          setUploadStatus('Uploading ' + (index + 1) + '/' + files.length + ' · ' + file.name)
          const send = (replace: boolean) => api(endpoint(id, '/upload', replace ? { path, replace: '1' } : { path }), { method: 'PUT', body: file })
          try { await send(false) }
          catch (error) {
            if (!(error instanceof APIError) || error.status !== 422 || !/already exist/i.test(error.message)) throw error
            if (!await confirm({ title: 'Replace file?', message: 'Replace “' + path + '” on disk?', confirmText: 'Replace', variant: 'danger' })) continue
            if (!live.current) return
            await send(true)
          }
          complete++
          if (live.current) uploaded(path)
        }
      } finally {
        if (live.current) {
          setUploadStatus(complete ? 'Uploaded ' + complete + (complete === 1 ? ' file' : ' files') : 'No files uploaded')
          if (complete) { if (folder !== '.') setExpanded(current => new Set(current).add(folder)); changed() }
        }
      }
    })
  }

  function drop(event: DragEvent, folder: string) {
    event.preventDefault()
    event.stopPropagation()
    setDragTarget(undefined)
    const files = Array.from(event.dataTransfer.files)
    if (files.length) { upload(files, folder); return }
    const from = event.dataTransfer.getData(moveType)
    if (from) void mutate(async () => { await move(from, joinPath(folder, basename(from))) })
  }

  function dragOver(event: DragEvent, folder: string) {
    if (!event.dataTransfer.types.some(type => type === moveType || type === 'Files')) return
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = event.dataTransfer.types.includes('Files') ? 'copy' : 'move'
    setDragTarget(folder)
  }

  function showMenu(event: MouseEvent<HTMLElement>, row?: TreeRow, anchored = false) {
    event.preventDefault()
    event.stopPropagation()
    const trigger = event.currentTarget
    const anchor = trigger.getBoundingClientRect()
    setContext({ row, trigger, x: anchored ? anchor.right - 192 : event.clientX, y: anchored ? anchor.bottom : event.clientY })
  }

  function treeKey(event: KeyboardEvent<HTMLDivElement>, row: TreeRow, index: number) {
    if (event.target !== event.currentTarget) return
    switch (event.key) {
      case 'ArrowDown': if (rows[index + 1]) focus(rows[index + 1].path); break
      case 'ArrowUp': if (rows[index - 1]) focus(rows[index - 1].path); break
      case 'Home': focus(rows[0].path); break
      case 'End': focus(rows[rows.length - 1].path); break
      case 'ArrowLeft': if (row.dir && expanded.has(row.path)) toggle(row.path); else if (row.parent !== '.') focus(row.parent); break
      case 'ArrowRight': if (row.dir && !expanded.has(row.path)) toggle(row.path); else if (rows[index + 1]?.parent === row.path) focus(rows[index + 1].path); break
      case ' ': case 'Enter': if (row.dir) toggle(row.path); else openFile(row.path, row.size); break
      case 'F2': startEdit('rename', row); break
      case 'Delete': remove(row); break
      case 'ContextMenu': {
        const rect = event.currentTarget.getBoundingClientRect()
        setContext({ row, trigger: event.currentTarget, x: rect.left + 28, y: rect.bottom }); break
      }
      case 'F10': {
        if (!event.shiftKey) return
        const rect = event.currentTarget.getBoundingClientRect()
        setContext({ row, trigger: event.currentTarget, x: rect.left + 28, y: rect.bottom }); break
      }
      default: return
    }
    event.preventDefault()
  }

  const closeMenu = (restore: boolean) => { if (restore) context?.trigger.focus(); setContext(undefined) }
  const row = context?.row
  const canSaveToObjectary = row && !row.dir && objectaryFolders.changedFile(row.path)
  const actions = [
    { label: 'New file', icon: FilePlus2, run: () => startEdit('file', row) },
    { label: 'New folder', icon: FolderPlus, run: () => startEdit('folder', row) },
    ...(row ? [{ label: 'Rename', icon: Pencil, run: () => startEdit('rename', row) }] : []),
    ...(row && canSaveToObjectary ? [
      { label: 'Save to Objectary', icon: Link2, run: () => {
        if (hasUnsavedFile(row.path)) {
          report('Save the file in the workspace before saving it to Objectary.')
          return
        }
        void objectaryFolders.save(row.path)
      } },
    ] : []),
    { label: 'Copy path', icon: Clipboard, run: () => void navigator.clipboard.writeText(row?.path ?? '.').then(() => toast('Path copied')).catch(() => report('Could not copy the path.')) },
    { label: 'Open terminal here', icon: SquareTerminal, run: () => openTerminal(row?.dir ? row.path : row?.parent ?? '.') },
  ]
  const form = edit && <form className="ws-tree-edit" onClick={event => event.stopPropagation()} onSubmit={event => { event.preventDefault(); submit() }}
    onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); setEdit(undefined); focus(edit.target) } }}>
    <TextField value={name} onChange={setName} inputRef={editable} autoFocus
      aria-label={edit.action === 'rename' ? 'New name' : edit.action === 'file' ? 'File name' : 'Folder name'} placeholder={edit.action === 'folder' ? 'Folder name' : 'File name'} />
    <Button tone="primary" type="submit" disabled={mutating || !name.trim()}>{edit.action === 'rename' ? 'Rename' : 'Create'}</Button>
    <Button tone="ghost" onClick={() => setEdit(undefined)}>Cancel</Button>
  </form>

  return <div className="ws-file-panel">
    <header className="ws-pane-heading">
      <h2>Files</h2>
      <IconButton icon={FilePlus2} label="New file" onClick={() => startEdit('file')} />
      <IconButton icon={FolderPlus} label="New folder" onClick={() => startEdit('folder')} />
      <IconButton icon={Upload} label="Upload files" disabled={mutating} onClick={() => uploadInput.current?.click()} />
      <input ref={uploadInput} type="file" multiple hidden onChange={event => { upload(Array.from(event.target.files ?? []), '.'); event.target.value = '' }} />
      <IconButton icon={RefreshCw} label="Refresh files" onClick={changed} />
      <IconButton icon={ChevronsUp} label="Collapse all" onClick={() => setExpanded(new Set())} />
      <IconButton icon={showHidden ? Eye : EyeOff} label="Show hidden files" aria-pressed={showHidden} onClick={() => setShowHidden(value => !value)} />
    </header>
    {objectary && <ObjectaryFolders actions={objectaryFolders} />}
    {edit && edit.action !== 'rename' && form}
    <div ref={tree} role="tree" aria-label="Workspace files" tabIndex={rows.length ? -1 : 0} className="ws-tree"
      data-drop={dragTarget === '.' || undefined} onContextMenu={event => showMenu(event)}
      onDragOver={event => dragOver(event, '.')} onDrop={event => drop(event, '.')} onDragLeave={event => {
        if (!event.currentTarget.contains(event.relatedTarget as Node)) setDragTarget(undefined)
      }}>
      {listings['.'] === undefined && !failed.has('.') && <Loading block label="Loading files…" />}
      {listings['.'] && !rows.length && <div className="ws-tree-empty">No files</div>}
      {rows.map((item, index) => {
        const open = expanded.has(item.path)
        const Icon = fileIcon(item.path, item.dir, open)
        const status = git?.get(item.path)
        const title = item.path + (item.size === undefined ? '' : ' · ' + item.size.toLocaleString() + ' bytes')
        return <div key={item.path} role="treeitem" data-path={item.path} tabIndex={item.path === active ? 0 : -1}
          aria-label={item.name} aria-level={item.level} aria-posinset={item.position} aria-setsize={item.siblings}
          aria-expanded={item.dir ? open : undefined} aria-busy={item.dir && open && !Object.hasOwn(listings, item.path) && !failed.has(item.path) || undefined} aria-selected={item.path === (activePath ?? focused)}
          className="ws-tree-row" data-drop={dragTarget === item.path || undefined} title={title}
          style={{ paddingInlineStart: 5 + (item.level - 1) * 14 }} draggable={edit?.target !== item.path}
          onFocus={() => setFocused(item.path)} onKeyDown={event => treeKey(event, item, index)}
          onClick={() => { focus(item.path); if (item.dir) toggle(item.path); else openFile(item.path, item.size) }}
          onContextMenu={event => showMenu(event, item)}
          onDragStart={event => { event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData(moveType, item.path) }}
          onDragEnd={() => setDragTarget(undefined)}
          onDragOver={event => dragOver(event, item.dir ? item.path : item.parent)} onDrop={event => drop(event, item.dir ? item.path : item.parent)}>
          {item.dir ? <ChevronRight className="ws-tree-chevron" data-expanded={open} size={13} /> : <span className="ws-tree-indent" />}
          <Icon size={16} className="ws-file-icon" data-folder={item.dir} />
          {edit?.action === 'rename' && edit.target === item.path ? form : <>
            <span className="ws-truncate ws-tree-name">{item.name}</span>
            {status && <span className="ws-git-letter" data-status={status} title={'Git status: ' + status}>{status}</span>}
            <IconButton className="ws-row-menu" icon={Ellipsis} label={'Actions for ' + item.name} tabIndex={-1}
              aria-haspopup="menu" onClick={event => showMenu(event, item, true)} />
          </>}
        </div>
      })}
    </div>
    {uploadStatus && <div className="ws-upload-status ws-truncate" role="status">{uploadStatus}</div>}
    {context && createPortal(<div className="ws-context-menu" role="menu" aria-label="File actions" ref={menu}
      style={{ left: Math.max(4, Math.min(context.x, innerWidth - 204)), top: Math.max(4, Math.min(context.y, innerHeight - (row ? (canSaveToObjectary ? 328 : 294) : 205))) }}
      onKeyDown={event => {
        if (event.key === 'Escape' || event.key === 'Tab') { event.preventDefault(); closeMenu(true) }
        if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
        event.preventDefault()
        const items = Array.from(menu.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])
        const index = items.indexOf(document.activeElement as HTMLElement)
        items[(index + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]?.focus()
      }}>
      {actions.map(({ label, icon, run }) => <Button key={label} role="menuitem" tone="ghost" icon={icon} onClick={() => { closeMenu(true); run() }}>{label}</Button>)}
      <LinkButton role="menuitem" href={downloadURL(id, row?.path ?? '.')} download onClick={() => closeMenu(true)}><Download size={16} /> Download</LinkButton>
      {row && <Button role="menuitem" tone="ghost" icon={Trash2} className="ws-danger-text" onClick={() => { closeMenu(true); remove(row) }}>Delete</Button>}
    </div>, document.body)}
  </div>
}
