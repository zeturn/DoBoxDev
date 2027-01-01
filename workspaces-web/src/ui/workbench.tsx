import { createContext, useCallback, useContext, useRef, useState, type AnchorHTMLAttributes, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { Chip } from '@zeturn/watercolor-react'
import type { Project } from '../api'
import { IconButton } from './Button'
import { Alert } from './feedback'
import { ConfirmDialog } from './overlays'

type Prompt = Omit<Parameters<typeof ConfirmDialog>[0], 'isOpen' | 'onConfirm' | 'onCancel'>
const ConfirmContext = createContext<(prompt: Prompt) => Promise<boolean>>(async () => false)

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [prompt, setPrompt] = useState<Prompt>()
  const pending = useRef<(answer: boolean) => void>(undefined)
  const ask = useCallback((value: Prompt) => {
    if (pending.current) return Promise.resolve(false)
    return new Promise<boolean>(resolve => { pending.current = resolve; setPrompt(value) })
  }, [])
  function settle(answer: boolean) {
    const resolve = pending.current
    pending.current = undefined
    setPrompt(undefined)
    resolve?.(answer)
  }
  return <ConfirmContext.Provider value={ask}>
    {children}
    {prompt && <ConfirmDialog {...prompt} isOpen onCancel={() => settle(false)} onConfirm={() => settle(true)} />}
  </ConfirmContext.Provider>
}

export const useConfirm = () => useContext(ConfirmContext)

export function ErrorMessage({ error, clear, clearLabel = 'Dismiss message' }: { error: string; clear?: () => void; clearLabel?: string }) {
  return error && <Alert severity="error"><div className="ws-error-message">
    <span>{error}</span>{clear && <IconButton icon={X} label={clearLabel} onClick={clear} />}
  </div></Alert>
}

export function Status({ state, label = state[0].toUpperCase() + state.slice(1) }: { state: Project['state']; label?: string }) {
  return <Chip className="ws-state" label={label} variant="outlined" size="sm"
    color={state === 'running' ? 'success' : state === 'stopped' ? 'default' : 'warning'} />
}

export function LinkButton({ className = '', primary, ...props }: AnchorHTMLAttributes<HTMLAnchorElement> & { primary?: boolean }) {
  return <a className={`ws-link-button ${primary ? 'ws-link-primary' : ''} ${className}`} {...props} />
}
