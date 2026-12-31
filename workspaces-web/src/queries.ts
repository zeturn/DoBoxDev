import { useEffect, useRef, useState } from 'react'
import { api } from './api'

export function useQuery<T>(path: string | undefined, delay = 0, revision = 0) {
  const [state, setState] = useState<{ path: string; revision: number; result?: T; error?: string }>()
  const sequence = useRef(0)
  useEffect(() => {
    const request = ++sequence.current
    if (!path) { setState(undefined); return }
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api<T>(path, { signal: controller.signal }).then(result => {
        if (request === sequence.current && !controller.signal.aborted) setState({ path, revision, result })
      }).catch(error => {
        if (request === sequence.current && !controller.signal.aborted) setState({ path, revision, error: error.message })
      })
    }, delay)
    return () => { controller.abort(); clearTimeout(timer) }
  }, [delay, path, revision])
  const current = state?.path === path && state?.revision === revision ? state : undefined
  return { result: current?.result, error: current?.error, loading: Boolean(path) && !current }
}
