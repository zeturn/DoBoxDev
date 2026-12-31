import { useRef, useState, type KeyboardEvent } from 'react'
import { Search } from 'lucide-react'
import { endpoint } from './api'
import { fileIcon } from './fileKinds'
import { basename, isHiddenPath, parentPath } from './paths'
import { useQuery } from './queries'
import { Button, ErrorMessage, Loading, Modal, TextField } from './ui'

export type PaletteKind = 'files' | 'commands'
export interface Command { key: string; label: string; hint?: string; run: () => void }

export function Palette({ id, kind, close, openFile, commands }: {
  id: string
  kind: PaletteKind
  close: () => void
  openFile: (path: string) => void
  commands: Command[]
}) {
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState(0)
  const list = useRef<HTMLDivElement>(null)
  const term = query.trim()
  const { result, loading, error } = useQuery<{ paths: string[]; truncated: boolean }>(
    kind === 'files' ? endpoint(id, '/names', { q: term }) : undefined, 150)
  const rows = kind === 'commands' ? commands.filter(command => command.label.toLowerCase().includes(term.toLowerCase())) :
    (result?.paths ?? []).filter(path => !isHiddenPath(path)).map(path => ({
      key: path, label: basename(path), hint: parentPath(path) === '.' ? undefined : parentPath(path), run: () => openFile(path),
    }))
  const active = Math.min(index, rows.length - 1)

  function run(command?: Command) {
    if (!command) return
    close()
    command.run()
  }

  function onKeyDown(event: KeyboardEvent) {
    if (event.key === 'Enter') { event.preventDefault(); run(rows[active]); return }
    if (!rows.length || (event.key !== 'ArrowDown' && event.key !== 'ArrowUp')) return
    event.preventDefault()
    const next = (active + (event.key === 'ArrowDown' ? 1 : -1) + rows.length) % rows.length
    setIndex(next)
    list.current?.children[next]?.scrollIntoView({ block: 'nearest' })
  }

  const label = kind === 'files' ? 'Quick open' : 'Command palette'
  return <Modal open onClose={close} title={label} size="md">
    <div className="ws-palette">
      <TextField value={query} onChange={value => { setQuery(value); setIndex(0) }} autoFocus onKeyDown={onKeyDown}
        aria-label={kind === 'files' ? 'File name' : 'Command'} placeholder={kind === 'files' ? 'Type a file name' : 'Type a command'} startAdornment={<Search size={16} />} />
      {error && <ErrorMessage error={error} />}
      {loading && <Loading block label="Finding files…" />}
      {!loading && !error && !rows.length && <p className="ws-activity-note">No matches</p>}
      <div ref={list} className="ws-palette-results" aria-label={label + ' results'}>
        {rows.map((command, row) => <Button key={command.key} tone="ghost" className="ws-palette-row" icon={kind === 'files' ? fileIcon(command.key) : undefined}
          data-active={row === active} onClick={() => run(command)} title={command.key}>
          <span className="ws-truncate">{command.label}</span>{command.hint && <small className="ws-truncate">{command.hint}</small>}
        </Button>)}
      </div>
      {result?.truncated && <p className="ws-activity-note">More files match. Refine your search.</p>}
    </div>
  </Modal>
}
