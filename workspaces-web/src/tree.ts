import type { Entry } from './api'
import { isWithin, joinPath, movedPath } from './paths.ts'

export interface TreeRow extends Entry {
  path: string
  parent: string
  level: number
  position: number
  siblings: number
}
export type Listings = Record<string, Entry[]>

export function visibleRows(listings: Listings, expanded: ReadonlySet<string>, showHidden: boolean) {
  const rows: TreeRow[] = []
  function visit(parent: string, level: number) {
    const items = (listings[parent] ?? []).filter(entry =>
      entry.name !== '.dobox' && (showHidden || !entry.name.startsWith('.')))
      .sort((a, b) => Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name, undefined, { numeric: true }))
    items.forEach((entry, index) => {
      const path = joinPath(parent, entry.name)
      rows.push({ ...entry, path, parent, level, position: index + 1, siblings: items.length })
      if (entry.dir && expanded.has(path)) visit(path, level + 1)
    })
  }
  visit('.', 1)
  return rows
}

export function moveExpansion(expanded: ReadonlySet<string>, from: string, to: string) {
  return new Set([...expanded].map(path => movedPath(path, from, to)))
}

export function removeExpansion(expanded: ReadonlySet<string>, path: string) {
  return new Set([...expanded].filter(value => !isWithin(value, path)))
}

export function invalidateListings(listings: Listings, roots: string[]) {
  return Object.fromEntries(Object.entries(listings).filter(([path]) => !roots.some(root => isWithin(path, root))))
}
