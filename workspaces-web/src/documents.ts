import { isWithin, movedPath } from './paths.ts'

export interface FileConflict { deleted: boolean }
export interface DocumentTab {
  id: number
  path: string
  kind: 'loading' | 'text' | 'image' | 'office' | 'download' | 'error'
  text: string
  saved: string
  version: number
  /** An Office file as it was last read or stored. Its edits stay in the Office frame. */
  bytes?: Uint8Array
  edited?: boolean
  message?: string
  missing?: boolean
  overwrite?: boolean
  conflict?: FileConflict
  jump?: { line: number; sequence: number }
}

export function isDirty(tab: DocumentTab) {
  if (tab.kind === 'office') return Boolean(tab.edited || tab.missing || tab.overwrite)
  return tab.kind === 'text' && (tab.text !== tab.saved || Boolean(tab.missing || tab.overwrite))
}

export function changedSince(tab: DocumentTab, original: DocumentTab) {
  return tab.text !== original.text || Boolean(tab.edited) !== Boolean(original.edited)
}

export function renameTabs(tabs: DocumentTab[], from: string, to: string) {
  return tabs.map(tab => isWithin(tab.path, from) ? { ...tab, path: movedPath(tab.path, from, to) } : tab)
}

export function deleteTabs(tabs: DocumentTab[], path: string, confirmed: ReadonlyMap<number, DocumentTab>) {
  return tabs.flatMap(tab => {
    if (!isWithin(tab.path, path)) return [tab]
    const original = confirmed.get(tab.id)
    if (isDirty(tab) && (!original || changedSince(tab, original) || original.version !== tab.version)) {
      return [{ ...tab, missing: true, overwrite: false, conflict: undefined }]
    }
    return []
  })
}

export function nextActive(tabs: DocumentTab[], previous: DocumentTab[], active?: number) {
  if (tabs.some(tab => tab.id === active)) return active
  const index = previous.findIndex(tab => tab.id === active)
  return tabs[Math.min(Math.max(index, 0), tabs.length - 1)]?.id
}
