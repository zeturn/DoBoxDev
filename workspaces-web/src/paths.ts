export function basename(path: string) {
  return path.split('/').at(-1) || '.'
}

export function parentPath(path: string) {
  return path.split('/').slice(0, -1).join('/') || '.'
}

export function joinPath(parent: string, name: string) {
  return parent === '.' ? name : parent + '/' + name
}

export function isWithin(path: string, ancestor: string) {
  return ancestor === '.' || path === ancestor || path.startsWith(ancestor + '/')
}

export function movedPath(path: string, from: string, to: string) {
  return isWithin(path, from) ? to + path.slice(from.length) : path
}

export function ancestors(path: string) {
  const result = ['.']
  const parts = path.split('/')
  for (let index = 1; index < parts.length; index++) result.push(parts.slice(0, index).join('/'))
  return result
}

export function isHiddenPath(path: string) {
  return path.split('/').includes('.dobox')
}

export function validName(name: string, nested = false) {
  return (nested || !name.includes('/')) && name.split('/').every(part =>
    Boolean(part) && part !== '.' && part !== '..' && part !== '.dobox' && !/[\x00-\x1f\\]/.test(part))
}

export function parseOSC7(payload: string): string | undefined {
  const match = /^file:\/\/[^/]*(\/.*)$/.exec(payload)
  if (!match) return
  let path = match[1]
  try { path = decodeURIComponent(path) } catch { /* Some shells report the raw path. */ }
  if (/[\x00-\x1f]/.test(path)) return
  return path.replace(/\/+$/, '') || '/'
}

export function relativeWorkspaceDir(path: string) {
  if (path === '/workspace') return '.'
  if (path.startsWith('/workspace/')) return path.slice('/workspace/'.length)
  return undefined
}
