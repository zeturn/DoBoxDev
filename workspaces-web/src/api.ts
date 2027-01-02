export interface Account {
  authenticated: boolean
  name?: string
  /** Where Office runs, when this server has one. */
  office?: string
  objectary?: boolean
  /** For the apps menu. The shell checks it. */
  apps?: unknown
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

async function request(path: string, init?: RequestInit) {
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
  return response
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await request(path, init)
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

export const OFFICE_LIMIT = 32 * 1024 * 1024

/** The file's bytes, or nothing when it is too large to store again. */
export async function readBytes(id: string, path: string) {
  const response = await request(endpoint(id, '/download', { path }))
  if (Number(response.headers.get('Content-Length')) > OFFICE_LIMIT) {
    await response.body?.cancel()
    return undefined
  }
  return new Uint8Array(await response.arrayBuffer())
}

export function storeBytes(id: string, path: string, bytes: Uint8Array, replace: boolean) {
  return api(endpoint(id, '/upload', replace ? { path, replace: '1' } : { path }), { method: 'PUT', body: new Uint8Array(bytes) })
}
