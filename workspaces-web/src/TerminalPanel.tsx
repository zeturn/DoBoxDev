import { useEffect, useRef, useState } from 'react'
import { Clipboard, Copy, Eraser, FolderOpen, Plus, RotateCw, Search, X } from 'lucide-react'
import { Terminal, type ITheme } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon, type ISearchOptions } from '@xterm/addon-search'
import { WebLinksAddon } from '@xterm/addon-web-links'
import '@xterm/xterm/css/xterm.css'
import { workspacePath } from './api'
import { basename, parseOSC7, relativeWorkspaceDir } from './paths'
import { Button, EmptyState, IconButton, TextField, useTheme, useToast } from './ui'
import './terminal.css'

export interface TerminalSession { id: number; directory: string }

interface Props {
  id: string
  sessions: TerminalSession[]
  active: number | undefined
  visible: boolean
  select: (id: number) => void
  add: () => void
  remove: (id: number) => void
  reveal: (path: string) => void
  /** A command ended, so files may have changed. */
  commandDone: () => void
  close: () => void
}

const workspaceDirectory = (path: string) => path === '.' ? '/workspace' : '/workspace/' + path

export function TerminalPanel({ id, sessions, active, visible, select, add, remove, reveal, commandDone, close }: Props) {
  const [directories, setDirectories] = useState<Record<number, string>>({})
  return <section className="ws-terminal" aria-label="Workspace terminal">
    <header className="ws-terminal-header">
      <strong>Terminal</strong>
      <div className="ws-terminal-tabs" role="tablist" aria-label="Terminal sessions">
        {sessions.map((session, index) => {
          const directory = directories[session.id] ?? workspaceDirectory(session.directory)
          return <div className="ws-terminal-tab" key={session.id} data-active={active === session.id}>
            <Button tone="ghost" role="tab" id={'ws-terminal-tab-' + session.id} aria-controls={'ws-terminal-session-' + session.id}
              aria-selected={active === session.id} tabIndex={active === session.id ? 0 : -1} title={directory} onClick={() => select(session.id)}
              onKeyDown={event => {
                if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
                event.preventDefault()
                const next = sessions[(index + (event.key === 'ArrowRight' ? 1 : -1) + sessions.length) % sessions.length]
                select(next.id)
                document.getElementById('ws-terminal-tab-' + next.id)?.focus()
              }}><span className="ws-truncate">{directory === '/' ? '/' : basename(directory)}</span></Button>
            <IconButton icon={X} label={'Close terminal ' + (index + 1)} onClick={() => {
              setDirectories(current => Object.fromEntries(Object.entries(current).filter(([key]) => Number(key) !== session.id)))
              remove(session.id)
            }} />
          </div>
        })}
      </div>
      <IconButton icon={Plus} label="New terminal" disabled={sessions.length >= 3} onClick={add} />
      <IconButton icon={X} label="Hide terminal panel" onClick={close} />
    </header>
    {sessions.length === 0 && <EmptyState title="No open terminals" action={<Button onClick={add}>New terminal</Button>} />}
    {sessions.map(session => <div key={session.id} role="tabpanel" id={'ws-terminal-session-' + session.id}
      aria-labelledby={'ws-terminal-tab-' + session.id} className="ws-terminal-slot" hidden={session.id !== active}>
      <TerminalSessionView id={id} initialDir={workspaceDirectory(session.directory)} visible={visible && session.id === active} commandDone={commandDone}
        onDirectory={directory => setDirectories(current => current[session.id] === directory ? current : { ...current, [session.id]: directory })} reveal={reveal} />
    </div>)}
  </section>
}

function readTheme(): ITheme {
  const root = getComputedStyle(document.documentElement)
  const token = (name: string) => root.getPropertyValue('--wc-' + name).trim() || undefined
  return {
    background: token('surface-canvas'), foreground: token('text-primary'), cursor: token('accent'),
    selectionBackground: token('accent-subtle'),
  }
}

function TerminalSessionView({ id, initialDir, visible, onDirectory, commandDone, reveal }: {
  id: string
  initialDir: string
  visible: boolean
  onDirectory: (path: string) => void
  commandDone: () => void
  reveal: (path: string) => void
}) {
  const host = useRef<HTMLDivElement>(null)
  const [attempt, setAttempt] = useState(0)
  const [status, setStatus] = useState('Connecting…')
  const [cwd, setCwd] = useState(initialDir)
  const [find, setFind] = useState(false)
  const [query, setQuery] = useState('')
  const [matchCount, setMatchCount] = useState('')
  const [selection, setSelection] = useState(false)
  const runtime = useRef<{ terminal: Terminal; fit: FitAddon; search: SearchAddon }>(null)
  const socket = useRef<WebSocket>(null)
  const entered = useRef(false)
  const toast = useToast()
  const theme = useTheme()
  const callbacks = useRef({ onDirectory, commandDone, toast })
  callbacks.current = { onDirectory, commandDone, toast }
  const resize = () => {
    const view = runtime.current
    if (!view || !host.current?.clientWidth || !host.current.clientHeight) return
    view.fit.fit()
    if (socket.current?.readyState === WebSocket.OPEN) socket.current.send(JSON.stringify({ cols: view.terminal.cols, rows: view.terminal.rows }))
  }
  const copy = () => {
    const text = runtime.current?.terminal.getSelection()
    if (!text) return
    void navigator.clipboard?.writeText(text).catch(() => callbacks.current.toast('Could not copy to the clipboard.', 'error'))
    if (!navigator.clipboard) callbacks.current.toast('Clipboard access is unavailable.', 'warning')
  }
  const paste = () => {
    if (!navigator.clipboard) { callbacks.current.toast('Clipboard access is unavailable.', 'warning'); return }
    void navigator.clipboard.readText().then(text => {
      runtime.current?.terminal.paste(text)
      runtime.current?.terminal.focus()
    }).catch(() => callbacks.current.toast('Could not read the clipboard.', 'error'))
  }

  useEffect(() => {
    if (!host.current) return
    const element = host.current
    const terminal = new Terminal({
      fontFamily: 'ui-monospace, Consolas, monospace', fontSize: 13, cursorBlink: true,
      scrollback: 3500, theme: readTheme(),
      allowProposedApi: true, // The search highlights need it.
    })
    const fit = new FitAddon()
    const search = new SearchAddon()
    terminal.loadAddon(fit)
    terminal.loadAddon(search)
    terminal.loadAddon(new WebLinksAddon((_event, uri) => {
      try {
        const url = new URL(uri)
        if (url.protocol === 'https:' || url.protocol === 'http:') window.open(url.href, '_blank', 'noopener,noreferrer')
      } catch { /* Ignore malformed terminal links. */ }
    }))
    terminal.open(element)
    runtime.current = { terminal, fit, search }
    const observer = new ResizeObserver(resize)
    observer.observe(element)
    const data = terminal.onData(input => {
      if (input.includes('\r')) entered.current = true
      if (socket.current?.readyState === WebSocket.OPEN) socket.current.send(JSON.stringify({ input }))
    })
    const osc = terminal.parser.registerOscHandler(7, value => {
      const directory = parseOSC7(value)
      if (directory) { setCwd(directory); callbacks.current.onDirectory(directory) }
      // The shell reports its folder with every prompt.
      if (entered.current) { entered.current = false; callbacks.current.commandDone() }
      return true
    })
    const selected = terminal.onSelectionChange(() => setSelection(terminal.hasSelection()))
    const matches = search.onDidChangeResults(result => setMatchCount(result.resultCount ? (result.resultIndex + 1) + '/' + result.resultCount : 'No matches'))
    terminal.attachCustomKeyEventHandler(event => {
      if (event.type !== 'keydown' || !event.ctrlKey || !event.shiftKey || event.altKey) return true
      if (event.code === 'KeyC' && terminal.hasSelection()) { event.preventDefault(); copy(); return false }
      if (event.code === 'KeyV' && navigator.clipboard) { event.preventDefault(); paste(); return false }
      return true
    })
    return () => {
      observer.disconnect()
      data.dispose()
      osc.dispose()
      selected.dispose()
      matches.dispose()
      terminal.dispose()
      runtime.current = null
    }
  }, [])

  useEffect(() => {
    const terminal = runtime.current?.terminal
    if (!terminal) return
    const endpoint = new URL('/api' + workspacePath(id, '/terminal'), location.origin)
    endpoint.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const connection = new WebSocket(endpoint)
    connection.binaryType = 'arraybuffer'
    socket.current = connection
    setStatus('Connecting…')
    let failed = false
    connection.onopen = () => {
      setStatus('Connected')
      resize()
      if (initialDir !== '/workspace') {
        const quoted = "'" + initialDir.replaceAll("'", "'\"'\"'") + "'"
        connection.send(JSON.stringify({ input: 'cd -- ' + quoted + '\r' }))
      }
    }
    connection.onmessage = event => terminal.write(typeof event.data === 'string' ? event.data : new Uint8Array(event.data as ArrayBuffer))
    connection.onerror = () => { failed = true; setStatus('Connection failed. Check the workspace and reconnect.') }
    connection.onclose = () => { if (!failed) setStatus('Disconnected') }
    return () => {
      connection.onopen = null
      connection.onmessage = null
      connection.onerror = null
      connection.onclose = null
      connection.close()
      socket.current = null
    }
  }, [attempt, id, initialDir])

  useEffect(() => { if (runtime.current) runtime.current.terminal.options.theme = readTheme() }, [theme.dark])
  useEffect(() => { if (visible) { const frame = requestAnimationFrame(resize); return () => cancelAnimationFrame(frame) } }, [visible])

  function search(value: string, previous = false) {
    const addon = runtime.current?.search
    if (!addon || !value) { addon?.clearDecorations(); setMatchCount(''); return }
    const colors = readTheme()
    const root = getComputedStyle(document.documentElement)
    const options: ISearchOptions = { decorations: {
      matchBackground: colors.selectionBackground, activeMatchBackground: colors.cursor,
      matchOverviewRuler: colors.cursor ?? root.color, activeMatchColorOverviewRuler: colors.foreground ?? root.color,
    } }
    if (previous) addon.findPrevious(value, options)
    else addon.findNext(value, options)
  }

  const relative = relativeWorkspaceDir(cwd)
  return <>
    <div className="ws-terminal-tools">
      <span className="ws-terminal-cwd ws-truncate" title={cwd}>{cwd}</span>
      <IconButton icon={FolderOpen} label="Show in files" disabled={relative === undefined} onClick={() => relative !== undefined && reveal(relative)} />
      <IconButton icon={Copy} label="Copy selection" disabled={!selection} onClick={copy} />
      <IconButton icon={Clipboard} label="Paste" onClick={paste} />
      <IconButton icon={Eraser} label="Clear terminal" onClick={() => runtime.current?.terminal.clear()} />
      <IconButton icon={Search} label="Find in terminal" aria-pressed={find} onClick={() => {
        if (find) { runtime.current?.search.clearDecorations(); runtime.current?.terminal.focus() }
        setFind(value => !value)
      }} />
      <IconButton icon={RotateCw} label="Reconnect terminal" onClick={() => setAttempt(value => value + 1)} />
    </div>
    {find && <div className="ws-terminal-find">
      <TextField autoFocus value={query} onChange={value => { setQuery(value); search(value) }} aria-label="Find in terminal" placeholder="Find"
        onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); search(query, event.shiftKey) } }} />
      <span role="status">{matchCount}</span><Button onClick={() => search(query, true)}>Prev</Button><Button onClick={() => search(query)}>Next</Button>
    </div>}
    <div className="ws-terminal-host" ref={host} />
    <div className="ws-terminal-status ws-truncate" role="status">{status}</div>
  </>
}
