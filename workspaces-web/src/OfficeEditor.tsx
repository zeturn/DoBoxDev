import { useEffect, useRef, useState } from 'react'
import { downloadURL } from './api'
import type { DocumentTab } from './documents'
import { basename } from './paths'
import { Alert, LinkButton, Loading, useTheme } from './ui'
import type { Documents } from './useDocuments'
import { mountOffice, type OfficeHandle } from './office-embed.js'

const SLOW_MS = 30_000

/** Opens the file in Office. Its bytes go from this page to the frame and back, not to the Office server. */
export function OfficeEditor({ id, origin, tab, docs }: { id: string; origin: string; tab: DocumentTab; docs: Documents }) {
  const host = useRef<HTMLDivElement>(null)
  const office = useRef<OfficeHandle>(undefined)
  const latest = useRef({ tab, docs })
  latest.current = { tab, docs }
  const theme = useTheme()
  const dark = useRef(theme.dark)
  dark.current = theme.dark
  const [ready, setReady] = useState(false)
  const [problem, setProblem] = useState('')

  useEffect(() => {
    const { id: tabID, path, bytes } = latest.current.tab
    if (!host.current || !bytes) return
    const slow = window.setTimeout(() => setProblem('Office is taking a long time to open.'), SLOW_MS)
    const handle = mountOffice(host.current, {
      origin, mode: 'edit', language: 'en', theme: dark.current ? 'dark' : 'light', header: false,
      file: { name: basename(path), bytes },
      onFileSave: bytes => latest.current.docs.store(tabID, bytes),
      onReady: () => {
        clearTimeout(slow)
        setProblem('')
        setReady(true)
        latest.current.docs.attach(tabID, () => handle.save())
      },
      onState: state => latest.current.docs.edited(tabID, state.dirty),
      onError: error => { clearTimeout(slow); setProblem(error.message || 'Office could not open this file.') },
    })
    office.current = handle
    return () => {
      clearTimeout(slow)
      latest.current.docs.attach(tabID)
      office.current = undefined
      handle.destroy()
    }
  }, [origin])

  useEffect(() => { office.current?.setTheme(theme.dark ? 'dark' : 'light') }, [theme.dark])

  return <div className="ws-office">
    {problem && <Alert severity="warning"><div className="ws-conflict">
      <span>{problem}</span>
      <LinkButton href={downloadURL(id, tab.path)} download>Download</LinkButton>
    </div></Alert>}
    <div ref={host} className="ws-office-frame" />
    {!ready && !problem && <div className="ws-office-loading"><Loading block label="Opening in Office…" /></div>}
  </div>
}
