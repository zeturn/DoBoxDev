import { lazy, useState } from 'react'
import { ChevronRight, FilePlus2, GitBranch, Search, SquarePen, WrapText, X } from 'lucide-react'
import { downloadURL } from './api'
import type { Position } from './CodeEditor'
import { isDirty, type DocumentTab } from './documents'
import { fileIcon } from './fileKinds'
import { languageName } from './languages'
import { basename } from './paths'
import type { Documents } from './useDocuments'
import { OfficeEditor } from './OfficeEditor'
import { Alert, AsyncPanel, Button, EmptyState, ErrorMessage, IconButton, LinkButton, Loading, useTheme } from './ui'
import './editor.css'

const CodeEditor = lazy(() => import('./CodeEditor'))

export function EditorArea({ id, office, docs, branch, wrap, toggleWrap, create, visible = true }: {
  id: string
  office?: string
  docs: Documents
  branch?: string
  wrap: boolean
  toggleWrap: () => void
  create: () => void
  visible?: boolean
}) {
  const tab = docs.tabs.find(item => item.id === docs.active)
  const theme = useTheme()
  const [positions, setPositions] = useState<Record<string, Position>>({})
  const [find, setFind] = useState<{ id: number; count: number }>()
  const position = tab && positions[tab.id + ':' + tab.version]
  return <section className="ws-editor" aria-label="Editor">
    {docs.tabs.length > 0 && <div className="ws-tab-strip" role="tablist" aria-label="Open files">
      {docs.tabs.map((item, index) => {
        const Icon = fileIcon(item.path)
        const active = item.id === docs.active
        return <div key={item.id} className="ws-tab" data-active={active}
          onAuxClick={event => { if (event.button === 1) { event.preventDefault(); void docs.close(item.id) } }}>
          <Button tone="ghost" role="tab" tabIndex={active ? 0 : -1} aria-selected={active} aria-controls={'ws-document-' + item.id}
            id={'ws-tab-' + item.id} title={item.path} icon={Icon} onClick={() => docs.select(item.id)}
            onKeyDown={event => {
              if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
              event.preventDefault()
              const next = event.key === 'Home' ? 0 : event.key === 'End' ? docs.tabs.length - 1 :
                (index + (event.key === 'ArrowRight' ? 1 : -1) + docs.tabs.length) % docs.tabs.length
              const target = docs.tabs[next].id
              docs.select(target)
              document.getElementById('ws-tab-' + target)?.focus()
            }}><span className="ws-truncate">{basename(item.path)}</span></Button>
          {isDirty(item) && <span className="ws-unsaved-dot" title="Unsaved changes" aria-label="Unsaved changes" />}
          <IconButton icon={X} label={'Close ' + item.path} disabled={docs.saving.has(item.id)} onClick={() => void docs.close(item.id)} />
        </div>
      })}
    </div>}
    {tab ? <div className="ws-editor-toolbar">
      <nav className="ws-breadcrumb" aria-label="File path">{tab.path.split('/').map((part, index) => <span key={index} title={part}>
        {index > 0 && <ChevronRight size={12} />}{part}
      </span>)}</nav>
      {tab.kind === 'text' && <>
        <IconButton icon={Search} label="Find and replace" onClick={() => setFind(current => ({ id: tab.id, count: (current?.count ?? 0) + 1 }))} />
        <IconButton icon={WrapText} label="Word wrap" aria-pressed={wrap} onClick={toggleWrap} />
      </>}
    </div> : <div className="ws-editor-empty"><EmptyState icon={SquarePen} title="Open a file to get started"
      action={<Button icon={FilePlus2} onClick={create}>New file</Button>} /></div>}
    {docs.tabs.map(item => <div key={item.id} className="ws-document" role="tabpanel" id={'ws-document-' + item.id}
      aria-labelledby={'ws-tab-' + item.id} hidden={item.id !== docs.active}>
      {item.conflict && <Alert severity="warning"><div className="ws-conflict">
        <span>{item.conflict.deleted ? 'This file was deleted on disk.' : 'This file changed on disk.'}</span>
        <Button tone="ghost" onClick={() => void docs.reload(item.id, item.conflict!, true)}>Reload</Button>
        {(item.kind === 'text' || item.kind === 'office') && <Button tone="ghost" onClick={() => docs.keep(item)}>Keep mine</Button>}
      </div></Alert>}
      {item.kind === 'loading' && <Loading block label="Opening file…" />}
      {item.kind === 'error' && <EmptyState title="Could not open file" description={<ErrorMessage error={item.message ?? ''} />}
        action={<Button onClick={() => docs.retry(item)}>Try again</Button>} />}
      {item.kind === 'download' && <EmptyState title="Preview unavailable" description={item.message}
        action={<LinkButton download href={downloadURL(id, item.path)}>Download</LinkButton>} />}
      {item.kind === 'image' && <ImagePreview key={item.path + ":" + item.version} id={id} tab={item} />}
      {item.kind === 'office' && office && <OfficeEditor key={item.version} id={id} origin={office} tab={item} docs={docs} />}
      {item.kind === 'text' && <AsyncPanel label="Editor">
        <CodeEditor key={item.version} path={item.path} initial={item.text} visible={visible && item.id === docs.active} dark={theme.dark}
          wrap={wrap} jump={item.jump} find={find?.id === item.id ? find.count : undefined} onChange={text => docs.edit(item, text)}
          onPosition={value => setPositions(current => ({ ...current, [item.id + ':' + item.version]: value }))} />
      </AsyncPanel>}
    </div>)}
    <footer className="ws-statusbar">
      <span>{branch && <><GitBranch size={13} /> {branch}</>}</span>
      {tab?.kind === 'text' && <>
        <span>Ln {position?.line ?? 1}, Col {position?.column ?? 1}</span>
        <span>{languageName(tab.path)}</span>
      </>}
      {(tab?.kind === 'text' || tab?.kind === 'office') &&
        <span role="status">{docs.saving.has(tab.id) ? 'Saving…' : isDirty(tab) ? 'Unsaved' : 'Saved'}</span>}
    </footer>
  </section>
}

function ImagePreview({ id, tab }: { id: string; tab: DocumentTab }) {
  const [failed, setFailed] = useState(false)
  const url = downloadURL(id, tab.path)
  return <div className="ws-image-preview">
    {failed ? <p>Could not preview image.</p> : <img src={tab.version ? url + '&v=' + tab.version : url} alt={basename(tab.path)} onError={() => setFailed(true)} />}
    <LinkButton href={url} download>Download</LinkButton>
  </div>
}
