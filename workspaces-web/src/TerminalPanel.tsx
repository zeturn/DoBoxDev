import { useEffect, useRef, useState } from 'react'
import { RotateCw, X } from 'lucide-react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { workspacePath } from './api'

export function TerminalPanel({ id, close }: { id: string; close: () => void }) {
  const host = useRef<HTMLDivElement>(null)
  const [attempt, setAttempt] = useState(0)
  const [status, setStatus] = useState('Connecting…')

  useEffect(() => {
    if (!host.current) return
    const element = host.current
    const terminal = new Terminal({
      fontFamily: 'ui-monospace, Consolas, monospace', fontSize: 13, cursorBlink: true,
      convertEol: false, scrollback: 3500, screenReaderMode: true,
      theme: { background: '#1b241f', foreground: '#e7f1e9', cursor: '#bfd9c5', selectionBackground: '#45634e' },
    })
    const fit = new FitAddon()
    terminal.loadAddon(fit)
    terminal.open(element)
    const endpoint = new URL(`/api${workspacePath(id, '/terminal')}`, window.location.origin)
    endpoint.protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const socket = new WebSocket(endpoint)
    socket.binaryType = 'arraybuffer'

    const send = (message: object) => {
      if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(message))
    }
    const resize = () => {
      if (element.clientWidth === 0 || element.clientHeight === 0) return
      fit.fit()
      send({ cols: terminal.cols, rows: terminal.rows })
    }
    const observer = new ResizeObserver(resize)
    observer.observe(element)
    const data = terminal.onData(input => send({ input }))

    socket.onopen = () => { setStatus('Connected'); resize(); terminal.focus() }
    socket.onmessage = event => terminal.write(new Uint8Array(event.data as ArrayBuffer))
    socket.onerror = () => setStatus('Terminal unavailable')
    socket.onclose = () => setStatus('Disconnected')

    return () => {
      socket.onopen = null
      socket.onmessage = null
      socket.onerror = null
      socket.onclose = null
      socket.close()
      observer.disconnect()
      data.dispose()
      terminal.dispose()
    }
  }, [id, attempt])

  return <section className="terminal-panel" aria-label="Workspace terminal">
    <div className="terminal-header">
      <strong>Terminal</strong><span role="status">{status}</span>
      <button type="button" className="icon-button terminal-action" title="Reconnect terminal" aria-label="Reconnect terminal" onClick={() => { setStatus('Connecting…'); setAttempt(value => value + 1) }}><RotateCw size={15} /></button>
      <button type="button" className="icon-button" title="Close terminal" aria-label="Close terminal" onClick={close}><X size={17} /></button>
    </div>
    <div className="terminal-body" ref={host} />
  </section>
}
