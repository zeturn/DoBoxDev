import { useEffect } from 'react'

export function workspaceURL(id: string) {
  return id ? '/workspaces/' + id : '/'
}

export function currentWorkspace() {
  return /^\/workspaces\/([a-f0-9]{32})$/.exec(location.pathname)?.[1] ?? ''
}

export function useUnsavedChanges(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = '' }
    window.addEventListener('beforeunload', beforeUnload)
    return () => window.removeEventListener('beforeunload', beforeUnload)
  }, [dirty])
}

export function readPreference<T>(key: string, fallback: T): T {
  try {
    const value = localStorage.getItem('workspaces.' + key)
    return value === null ? fallback : JSON.parse(value) as T
  } catch { return fallback }
}

export function writePreference(key: string, value: unknown) {
  try { localStorage.setItem('workspaces.' + key, JSON.stringify(value)) } catch { /* storage blocked */ }
}
