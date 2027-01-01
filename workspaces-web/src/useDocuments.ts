import { useEffect, useRef, useState } from 'react'
import { api, APIError, endpoint, filePath, OFFICE_LIMIT, readBytes, storeBytes } from './api'
import { changedSince, deleteTabs, isDirty, nextActive, renameTabs, type DocumentTab, type FileConflict } from './documents'
import { isImage, isOffice } from './fileKinds'
import { isHiddenPath, isWithin } from './paths'
import { useConfirm } from './ui'

const TEXT_LIMIT = 512 * 1024

export function useDocuments(id: string, report: (message: string) => void, changed: () => void, office?: string) {
  const [tabs, setTabs] = useState<DocumentTab[]>([])
  const [active, select] = useState<number>()
  const [saving, setSaving] = useState<ReadonlySet<number>>(() => new Set())
  const current = useRef<DocumentTab[]>([])
  const latest = useRef(new Map<number, number>())
  const serial = useRef(0)
  const reloading = useRef(new Map<number, { sequence: number; change: FileConflict }>())
  const alive = useRef(true)
  const writes = useRef(new Set<number>())
  const structure = useRef(false)
  const frames = useRef(new Map<number, () => Promise<void>>())
  const confirm = useConfirm()

  useEffect(() => {
    alive.current = true
    return () => { alive.current = false; latest.current.clear() }
  }, [])

  function commit(next: DocumentTab[]) {
    if (!alive.current) return
    const previous = current.current
    current.current = next
    setTabs(next)
    select(value => nextActive(next, previous, value))
  }

  function patch(tabID: number, update: Partial<DocumentTab>) {
    commit(current.current.map(tab => tab.id === tabID ? { ...tab, ...update } : tab))
  }

  async function read(path: string, size?: number): Promise<Partial<DocumentTab>> {
    if (isImage(path)) return { kind: 'image' }
    if (office && isOffice(path)) {
      const bytes = size !== undefined && size > OFFICE_LIMIT ? undefined : await readBytes(id, path)
      if (!bytes) return { kind: 'download', message: 'Office opens files up to 32 MB.' }
      if (!bytes.length) return { kind: 'download', message: 'This file is empty.' }
      return { kind: 'office', bytes, edited: false }
    }
    if (size !== undefined && size > TEXT_LIMIT) return { kind: 'download', message: 'Files over 512 KB are available to download.' }
    try {
      const result = await api<{ content: string }>(filePath(id, path))
      if (typeof result.content !== 'string') throw new Error('The workspace returned an invalid file.')
      return { kind: 'text', text: result.content, saved: result.content }
    } catch (error) {
      if (error instanceof APIError && ([413, 415].includes(error.status) || (error.status === 422 && /text files?|utf-8|512 kb|binary|too large/i.test(error.message)))) {
        return { kind: 'download', message: 'The editor opens UTF-8 text files up to 512 KB.' }
      }
      throw error
    }
  }

  async function load(tab: DocumentTab, size?: number) {
    const sequence = ++serial.current
    latest.current.set(tab.id, sequence)
    try {
      const result = await read(tab.path, size)
      if (latest.current.get(tab.id) === sequence) patch(tab.id, { ...result, version: sequence, message: result.message })
    } catch (error) {
      if (latest.current.get(tab.id) === sequence) patch(tab.id, { kind: 'error', message: (error as Error).message })
    }
  }

  function open(path: string, size?: number, line?: number) {
    if (isHiddenPath(path) || !alive.current) return
    let tab = current.current.find(item => item.path === path)
    const jump = line === undefined ? undefined : { line, sequence: ++serial.current }
    if (!tab) {
      tab = { id: ++serial.current, path, kind: 'loading', text: '', saved: '', version: 0, jump }
      commit([...current.current, tab])
      void load(tab, size)
    } else {
      if (jump) patch(tab.id, { jump })
      if (tab.kind === 'error') retry(tab)
    }
    select(tab.id)
  }

  function retry(tab: DocumentTab) {
    patch(tab.id, { kind: 'loading', message: undefined })
    void load(tab)
  }

  function edit(tab: DocumentTab, text: string) {
    const latestTab = current.current.find(item => item.id === tab.id)
    if (latestTab?.version === tab.version && latestTab.text !== text) patch(tab.id, { text })
  }

  function edited(tabID: number, value: boolean) {
    const tab = current.current.find(item => item.id === tabID)
    if (tab?.kind === 'office' && Boolean(tab.edited) !== value) patch(tabID, { edited: value })
  }

  function attach(tabID: number, save?: () => Promise<void>) {
    if (save) frames.current.set(tabID, save)
    else frames.current.delete(tabID)
  }

  function blocked(tab: DocumentTab) {
    if (writes.current.has(tab.id) || structure.current) return 'Wait for the current file operation to finish.'
    if (tab.conflict) return 'Resolve the file conflict before saving.'
    if (reloading.current.has(tab.id)) return 'Wait for the latest file changes to load.'
  }

  /** Writes what Office sends. It throws when nothing was stored, so Office keeps the edits. */
  async function store(tabID: number, bytes: Uint8Array) {
    const tab = current.current.find(item => item.id === tabID)
    if (!tab || !alive.current) throw new Error('This file is closed.')
    const reason = blocked(tab)
    if (reason) throw new Error(reason)
    writes.current.add(tabID)
    setSaving(new Set(writes.current))
    latest.current.delete(tabID)
    try {
      await storeBytes(id, tab.path, bytes, !tab.missing)
      patch(tabID, { bytes, edited: false, missing: false, overwrite: false })
      if (alive.current) changed()
    } finally {
      writes.current.delete(tabID)
      if (alive.current) setSaving(new Set(writes.current))
    }
  }

  async function saveOffice(tab: DocumentTab) {
    const reason = blocked(tab)
    if (reason) { if (isDirty(tab)) report(reason); return false }
    try {
      await frames.current.get(tab.id)?.()
      const next = current.current.find(item => item.id === tab.id)
      if (next?.bytes && !next.edited && isDirty(next)) await store(tab.id, next.bytes)
    } catch (error) {
      if (alive.current) report((error as Error).message)
      return false
    }
    const next = current.current.find(item => item.id === tab.id)
    return next !== undefined && !isDirty(next) && !next.conflict
  }

  async function close(id: number) {
    const original = current.current.find(item => item.id === id)
    if (!original || writes.current.has(id)) return
    if (isDirty(original) && !await confirm({
      title: 'Discard unsaved changes?', message: 'Close “' + original.path + '” and discard your edits?', confirmText: 'Discard', variant: 'danger',
    })) return
    const tab = current.current.find(item => item.id === id)
    if (!tab || changedSince(tab, original) || writes.current.has(id)) return
    latest.current.delete(id)
    reloading.current.delete(id)
    commit(current.current.filter(item => item.id !== id))
  }

  async function save(tabID: number | undefined = active) {
    const tab = current.current.find(item => item.id === tabID)
    if (tab?.kind === 'office') return saveOffice(tab)
    if (!tab || !isDirty(tab)) return true
    const reason = blocked(tab)
    if (reason) { report(reason); return false }
    writes.current.add(tab.id)
    setSaving(new Set(writes.current))
    latest.current.delete(tab.id)
    try {
      await api(filePath(id, tab.path), { method: tab.missing ? 'POST' : 'PUT', body: tab.text })
      if (!alive.current) return false
      patch(tab.id, { saved: tab.text, missing: false, overwrite: false })
      changed()
      const next = current.current.find(item => item.id === tab.id)
      return next?.text === tab.text && !next.conflict
    } catch (error) {
      if (alive.current) report((error as Error).message)
      return false
    } finally {
      writes.current.delete(tab.id)
      if (alive.current) setSaving(new Set(writes.current))
    }
  }

  async function saveAll() {
    for (const tab of current.current.filter(isDirty)) {
      if (!await save(tab.id)) return false
    }
    return !current.current.some(isDirty)
  }

  async function reload(tabID: number, change: FileConflict, discard = false) {
    const original = current.current.find(item => item.id === tabID)
    if (!original) return
    if ((isDirty(original) && !discard) || writes.current.has(tabID)) {
      patch(tabID, { conflict: change })
      return
    }
    const sequence = ++serial.current
    latest.current.set(tabID, sequence)
    reloading.current.set(tabID, { sequence, change })
    try {
      const result = change.deleted ? undefined : await read(original.path)
      if (latest.current.get(tabID) !== sequence) return
      const tab = current.current.find(item => item.id === tabID)
      if (!tab) return
      if (changedSince(tab, original) || writes.current.has(tabID)) { patch(tabID, { conflict: change }); return }
      if (result) patch(tabID, { ...result, version: sequence, missing: false, overwrite: false, conflict: undefined, message: result.message })
      else {
        latest.current.delete(tabID)
        commit(current.current.filter(item => item.id !== tabID))
      }
    } catch (error) {
      if (latest.current.get(tabID) === sequence) {
        patch(tabID, { conflict: change })
        report((error as Error).message)
      }
    } finally {
      if (reloading.current.get(tabID)?.sequence === sequence) reloading.current.delete(tabID)
    }
  }

  function keep(tab: DocumentTab) {
    latest.current.delete(tab.id)
    reloading.current.delete(tab.id)
    patch(tab.id, { missing: tab.conflict?.deleted, overwrite: true, conflict: undefined })
  }

  function externalChanges(files: { path: string; status: string }[]) {
    for (const file of files) {
      const tab = current.current.find(item => item.path === file.path)
      if (tab) void reload(tab.id, { deleted: file.status === 'D' })
    }
  }

  async function mutate(work: () => Promise<void>) {
    if (structure.current || writes.current.size) { report('Wait for the current file operation to finish.'); return false }
    structure.current = true
    try { await work(); return alive.current }
    finally { structure.current = false }
  }

  async function move(from: string, to: string) {
    if (current.current.some(tab => isWithin(tab.path, to) && !isWithin(tab.path, from))) {
      report('Close the open tab at the destination before moving this file.')
      return false
    }
    return mutate(async () => {
      await api(endpoint(id, '/move'), {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ from, to }),
      })
      if (!alive.current) return
      const next = renameTabs(current.current, from, to)
      const affected = next.filter(tab => isWithin(tab.path, to))
      const changes = new Map(affected.flatMap(tab => {
        latest.current.delete(tab.id)
        const pending = reloading.current.get(tab.id)
        reloading.current.delete(tab.id)
        return pending ? [[tab.id, pending.change] as const] : []
      }))
      commit(next)
      for (const tab of affected) {
        const change = changes.get(tab.id) ?? tab.conflict
        if (change) void reload(tab.id, change)
        else if (tab.kind === 'loading') void load(tab)
      }
    })
  }

  async function remove(path: string) {
    let removed = false
    return mutate(async () => {
      const confirmed = new Map(current.current.filter(tab => isWithin(tab.path, path)).map(tab => [tab.id, tab]))
      if ([...confirmed.values()].some(isDirty) && !await confirm({
        title: 'Discard edits to deleted files?', message: 'Unsaved edits to these files will be discarded.', confirmText: 'Delete and discard', variant: 'danger',
      })) return
      await api(filePath(id, path), { method: 'DELETE' })
      removed = true
      const next = deleteTabs(current.current, path, confirmed)
      for (const tab of current.current) {
        if (!isWithin(tab.path, path)) continue
        latest.current.delete(tab.id)
        reloading.current.delete(tab.id)
      }
      commit(next)
    }).then(result => result && removed)
  }

  function clear() {
    latest.current.clear()
    reloading.current.clear()
    commit([])
  }

  return { tabs, active, select, saving, dirty: tabs.some(isDirty), open, retry, edit, edited, attach, store, close, save, saveAll, reload, keep, externalChanges, move, remove, clear }
}

export type Documents = ReturnType<typeof useDocuments>
