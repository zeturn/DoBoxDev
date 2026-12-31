export interface Account {
  authenticated: boolean
  name?: string
}

export interface Project {
  id: string
  name: string
  state: 'running' | 'starting' | 'stopped' | 'stopping' | 'deleting'
  reason?: string
  createdAt: string
}

export interface Entry {
  name: string
  dir: boolean
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(`/api${path}`, init)
  if (!response.ok) {
    const body = await response.json().catch(() => ({})) as { error?: string }
    if (response.status === 401) window.dispatchEvent(new Event('workspaces:sign-in'))
    throw new Error(body.error ?? 'The workspace service could not complete the request.')
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}

export function workspacePath(id: string, suffix = '') {
  return `/workspaces/${id}${suffix}`
}

export function filePath(id: string, path: string, list = false) {
  return `${workspacePath(id, list ? '/files' : '/file')}?${new URLSearchParams({ path })}`
}
