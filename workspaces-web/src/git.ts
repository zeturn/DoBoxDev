import { useEffect, useState } from 'react'
import { api, endpoint } from './api'

export interface GitStatus {
  repo: boolean
  branch: string
  files: { path: string; status: 'M' | 'A' | 'D' | 'R' | '?' }[]
}

export function useGit(id: string, running: boolean, revision: number) {
  const [git, setGit] = useState<GitStatus>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (!running) { setGit(undefined); setError(''); return }
    const controller = new AbortController()
    let pending = false
    async function load() {
      if (pending || document.hidden) return
      pending = true
      try {
        const status = await api<GitStatus>(endpoint(id, '/git'), { signal: controller.signal })
        if (!controller.signal.aborted) { setGit(status); setError('') }
      } catch (error) { if (!controller.signal.aborted) setError((error as Error).message) }
      finally { pending = false }
    }
    void load()
    const interval = window.setInterval(load, 12_000)
    document.addEventListener('visibilitychange', load)
    return () => { controller.abort(); clearInterval(interval); document.removeEventListener('visibilitychange', load) }
  }, [id, revision, running])
  return { git, gitError: error }
}
