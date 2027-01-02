import { useEffect, useRef, useState } from 'react'
import { ArrowLeft, ChevronRight, Folder, Link2, RefreshCw, Unlink } from 'lucide-react'
import { APIError, api, workspacePath } from './api'
import { Button, ErrorMessage, IconButton, Loading, Modal, useConfirm, useToast } from './ui'

export type FolderFileChange = { path: string; status: string }

interface Connection {
  id: string
  name: string
  directory: string
  last_sync?: string
  local_changes: string[] | null
  changed_files?: FolderFileChange[]
}

interface ObjectaryNode { nodeId: string; name: string }
interface ObjectaryPage { items: ObjectaryNode[]; total: number; page: number; pageSize: number }

const root = { nodeId: 'root', name: 'Objectary' }
const folderPath = (folder: Connection) => 'objectary/' + folder.directory
const json = (body: object) => ({ method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })

export function useObjectaryFolders(id: string, enabled: boolean, revision: number,
  onFolderChange: (directory: string, deleted?: boolean, changes?: FolderFileChange[]) => void, report: (message: string) => void) {
  const base = workspacePath(id, '/folders')
  const [folders, setFolders] = useState<Connection[]>([])
  const [busy, setBusy] = useState(false)
  const action = useRef<AbortController>(null)
  const confirm = useConfirm()
  const toast = useToast()
  useEffect(() => () => action.current?.abort(), [])

  useEffect(() => {
    if (!enabled) return
    const request = new AbortController()
    api<{ folders: Connection[] }>(base, { signal: request.signal }).then(result => {
      if (!request.signal.aborted) setFolders(result.folders)
    }).catch(error => { if (!request.signal.aborted) report((error as Error).message) })
    return () => request.abort()
  }, [base, enabled, report, revision])

  async function change<T>(work: (signal: AbortSignal) => Promise<T>) {
    if (action.current) return
    const request = new AbortController()
    action.current = request
    setBusy(true)
    try {
      const value = await work(request.signal)
      if (!request.signal.aborted) return value
    } finally {
      if (!request.signal.aborted) {
        action.current = null
        setBusy(false)
      }
    }
  }

  async function connect(node: string, parent?: string) {
    const folder = await change(signal => api<Connection>(base, { ...json({ node_id: node, parent_id: parent }), signal }))
    if (folder) {
      setFolders(current => [...current.filter(item => item.id !== folder.id), folder])
      onFolderChange(folderPath(folder), false, folder.changed_files)
      return true
    }
    return false
  }

  async function refresh(folder: Connection) {
    try {
      const current = await change(signal => api<Connection>(base + '/' + folder.id + '/refresh', { method: 'POST', signal }))
      if (current) {
        setFolders(previous => previous.map(item => item.id === folder.id ? current : item))
        onFolderChange(folderPath(folder), false, current.changed_files)
      }
    } catch (error) {
      report((error as Error).message)
      onFolderChange(folderPath(folder))
    }
  }

  async function disconnect(folder: Connection) {
    if (!await confirm({ title: 'Disconnect Objectary folder?',
      message: 'Remove the local copy of “' + folder.name + '”? The files in Objectary will remain.',
      confirmText: 'Disconnect', variant: 'danger' })) return
    const remove = (discard: boolean) => change(async signal => {
      await api(base + '/' + folder.id + (discard ? '?discard_changes=true' : ''), { method: 'DELETE', signal })
      return true
    })
    try {
      let removed: boolean | undefined
      try { removed = await remove(false) }
      catch (error) {
        if (!(error instanceof APIError) || error.status !== 409 || !error.message.includes('Confirm discard')) throw error
        if (!await confirm({ title: 'Discard local changes?',
          message: 'Local changes in “' + folder.name + '” will be permanently deleted. The files in Objectary will remain.',
          confirmText: 'Discard and disconnect', variant: 'danger' })) return
        removed = await remove(true)
      }
      if (removed) {
        setFolders(current => current.filter(item => item.id !== folder.id))
        onFolderChange(folderPath(folder), true)
      }
    } catch (error) { report((error as Error).message) }
  }

  function changedFile(path: string) {
    if (!enabled) return undefined
    return folders.find(folder => {
      const prefix = folderPath(folder) + '/'
      return path.startsWith(prefix) && folder.local_changes?.includes(path.slice(prefix.length))
    })
  }

  async function save(path: string) {
    const folder = changedFile(path)
    if (!folder || !await confirm({ title: 'Save to Objectary?',
      message: 'Save the workspace copy of “' + path.slice(folderPath(folder).length + 1) + '” to “' + folder.name + '” in Objectary?',
      confirmText: 'Save to Objectary' })) return
    try {
      const saved = await change(signal => api<object>(base + '/' + folder.id + '/save', { ...json({ path }), signal }))
      if (saved) {
        toast('Saved to Objectary')
        onFolderChange(folderPath(folder))
      }
    } catch (error) { report((error as Error).message) }
  }

  return { folders, busy, connect, refresh, disconnect, changedFile, save, onFolderChange }
}

type FolderActions = ReturnType<typeof useObjectaryFolders>

export function ObjectaryFolders({ actions }: { actions: FolderActions }) {
  const [picker, setPicker] = useState(false)
  return <section className="ws-objectary" aria-label="Objectary folders">
    <Button tone="ghost" icon={Link2} disabled={actions.busy || actions.folders.length >= 5} onClick={() => setPicker(true)}>
      Connect Objectary folder
    </Button>
    {actions.folders.length > 0 && <ul className="ws-objectary-connections">
      {actions.folders.map(folder => <li key={folder.id}>
        <div className="ws-objectary-label">
          <strong className="ws-truncate" title={folderPath(folder)}>{folder.name}</strong>
          <small>{folder.last_sync ? 'Synced ' + new Date(folder.last_sync).toLocaleString() : 'Waiting for first sync'}</small>
        </div>
        <IconButton icon={RefreshCw} label={'Refresh ' + folder.name} disabled={actions.busy} onClick={() => void actions.refresh(folder)} />
        <IconButton icon={Unlink} label={'Disconnect ' + folder.name} disabled={actions.busy} onClick={() => void actions.disconnect(folder)} />
      </li>)}
    </ul>}
    {picker && <FolderPicker actions={actions} close={() => setPicker(false)} />}
  </section>
}

function FolderPicker({ actions, close }: { actions: FolderActions; close: () => void }) {
  const [trail, setTrail] = useState<ObjectaryNode[]>([root])
  const [items, setItems] = useState<ObjectaryNode[]>([])
  const [currentPage, setCurrentPage] = useState(0)
  const [nextPage, setNextPage] = useState(1)
  const [more, setMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const current = trail[trail.length - 1]

  useEffect(() => {
    const request = new AbortController()
    setLoading(true)
    setError('')
    api<ObjectaryPage>('/objectary/nodes/' + encodeURIComponent(current.nodeId) + '/children?page=' + nextPage, { signal: request.signal })
      .then(page => {
        if (request.signal.aborted) return
        setItems(previous => nextPage === 1 ? page.items : [...previous, ...page.items])
        setCurrentPage(nextPage)
        setMore(page.page * page.pageSize < page.total)
      }).catch(error => { if (!request.signal.aborted) setError((error as Error).message) })
      .finally(() => { if (!request.signal.aborted) setLoading(false) })
    return () => request.abort()
  }, [current.nodeId, nextPage, retry])

  function browse(next: ObjectaryNode[]) {
    setItems([])
    setMore(false)
    setCurrentPage(0)
    setNextPage(1)
    setLoading(true)
    setTrail(next)
  }

  async function connect() {
    setError('')
    try {
      if (await actions.connect(current.nodeId, trail.at(-2)?.nodeId)) close()
    } catch (error) {
      setError((error as Error).message)
      actions.onFolderChange('objectary')
    }
  }

  return <Modal open title="Connect Objectary folder" size="md" onClose={() => { if (!actions.busy) close() }} footer={<div className="ws-objectary-footer">
    <Button disabled={actions.busy} onClick={close}>Cancel</Button>
    <Button tone="primary" disabled={actions.busy || loading || currentPage === 0} onClick={() => void connect()}>Connect this folder</Button>
  </div>}>
    <div className="ws-objectary-browse">
      <div className="ws-objectary-location">
        {trail.length > 1 && <IconButton icon={ArrowLeft} label="Parent folder" disabled={actions.busy} onClick={() => browse(trail.slice(0, -1))} />}
        <span>{trail.map(node => node.name).join(' / ')}</span>
      </div>
      {error && <ErrorMessage error={error} clear={() => setError('')} />}
      {items.map(node => <Button key={node.nodeId} className="ws-objectary-node" icon={Folder} tone="ghost" disabled={actions.busy}
        onClick={() => browse([...trail, node])}><span>{node.name}</span><ChevronRight size={16} /></Button>)}
      {loading && <Loading block label="Loading folders…" />}
      {actions.busy && <Loading block label="Connecting folder…" />}
      {!loading && !error && !items.length && !more && <p>No subfolders</p>}
      {!loading && error && currentPage !== nextPage && <Button onClick={() => setRetry(value => value + 1)}>Retry</Button>}
      {!loading && more && currentPage === nextPage && <Button disabled={actions.busy} onClick={() => setNextPage(value => value + 1)}>More folders</Button>}
    </div>
  </Modal>
}
