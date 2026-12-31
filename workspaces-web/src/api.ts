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
  size?: number
  modified?: string
}

export class APIError extends Error {
  constructor(public status: number, message: string) { super(message) }
}

const messages: Record<number, string> = {
  0: 'Could not reach the workspace service. Check your connection and try again.',
  401: 'Your session expired. Sign in to continue.',
  429: 'Too many requests. Wait a moment and try again.',
  503: 'The workspace service is temporarily unavailable. Try again shortly.',
}

export async function responseError(response: Response) {
  const body = await response.json().catch(() => ({})) as { error?: string } | null
  return new APIError(response.status, body?.error || messages[response.status] || 'The workspace service could not complete the request.')
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  let response: Response
  try {
    response = await fetch('/api' + path, init)
  } catch (error) {
    if (init?.signal?.aborted) throw error
    throw new APIError(0, messages[0])
  }
  if (!response.ok) {
    const error = await responseError(response)
    if (response.status === 401 && !init?.signal?.aborted) window.dispatchEvent(new CustomEvent('workspaces:sign-in', { detail: error.message }))
    throw error
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}

export function workspacePath(id: string, suffix = '') {
  return '/workspaces/' + id + suffix
}

export function endpoint(id: string, suffix: string, params?: Record<string, string>) {
  return workspacePath(id, suffix) + (params ? '?' + new URLSearchParams(params) : '')
}

export function filePath(id: string, path: string, list = false) {
  return endpoint(id, list ? '/files' : '/file', { path })
}

export function downloadURL(id: string, path: string) {
  return '/api' + endpoint(id, '/download', { path })
}
