import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowRight, Box } from 'lucide-react'
import { AccountMenu } from './AccountMenu'
import { api, type Account } from './api'
import { currentWorkspace, workspaceURL } from './session'
import { Button, ErrorMessage, LinkButton, Loading, useConfirm } from './ui'
import { Workspace } from './Workspace'
import { WorkspaceList } from './WorkspaceList'

export function App() {
  const [account, setAccount] = useState<Account>()
  const [selected, setSelected] = useState(currentWorkspace)
  const [error, setError] = useState('')
  const [expired, setExpired] = useState(false)
  const [check, setCheck] = useState(0)
  const dirty = useRef(false)
  const markDirty = useCallback((value: boolean) => { dirty.current = value }, [])
  const confirm = useConfirm()
  const allowLeave = useCallback((title = 'Discard unsaved changes?') => !dirty.current || confirm({
    title, message: 'Your edits will be lost.', confirmText: 'Discard', variant: 'danger',
  }), [confirm])

  useEffect(() => {
    const reauth = (event: Event) => {
      setError((event as CustomEvent<string>).detail || 'Your session expired. Sign in to continue.')
      if (dirty.current) setExpired(true)
      else setAccount({ authenticated: false })
    }
    async function onPop() {
      const target = currentWorkspace()
      if (target === selected) return
      if (dirty.current) {
        history.pushState({}, '', workspaceURL(selected))
        if (!(await allowLeave())) return
        history.replaceState({}, '', workspaceURL(target))
      }
      setSelected(target)
    }
    window.addEventListener('popstate', onPop)
    window.addEventListener('workspaces:sign-in', reauth)
    return () => {
      window.removeEventListener('popstate', onPop)
      window.removeEventListener('workspaces:sign-in', reauth)
    }
  }, [allowLeave, selected])

  useEffect(() => {
    const controller = new AbortController()
    api<Account>('/account', { signal: controller.signal }).then(value => {
      if (!controller.signal.aborted) { setAccount(value); setExpired(false) }
    }).catch(error => { if (!controller.signal.aborted) setError(error.message) })
    return () => controller.abort()
  }, [check])

  async function navigate(id: string, force = false) {
    if (id === selected || (!force && !(await allowLeave()))) return
    history.pushState({}, '', workspaceURL(id))
    setSelected(id)
  }

  async function signOut() {
    if (!(await allowLeave('Sign out and discard changes?'))) return
    try {
      await api('/logout', { method: 'POST' })
      setExpired(false)
      setAccount({ authenticated: false })
    } catch (error) { setError((error as Error).message) }
  }

  const login = '/auth/login?' + new URLSearchParams({ return: workspaceURL(selected) })
  const profile = { name: account?.name || 'Account', signOut: () => void signOut() }
  return <div className="ws-app">
    {!(selected && account?.authenticated) && <header className="ws-header">
      <Button tone="ghost" className="ws-brand" onClick={() => void navigate('')} aria-label="HollowData workspace list">
        <span className="ws-brand-mark"><Box size={19} strokeWidth={1.8} /></span><strong>HollowData</strong>
      </Button>
      <span className="ws-header-separator" /><span className="ws-header-section">Workspaces</span>
      <div className="ws-header-actions">
        {account?.authenticated && <AccountMenu {...profile} />}
      </div>
    </header>}
    {error && <div className="ws-app-notice"><ErrorMessage error={error} clear={account && !expired ? () => setError('') : undefined} />
      {expired && <div className="ws-inline"><LinkButton href={login} target="_blank" rel="noreferrer">Sign in</LinkButton>
        <Button onClick={() => { setError(''); setCheck(value => value + 1) }}>Check session</Button></div>}</div>}
    {account === undefined ? error ? <main className="ws-login"><Button onClick={() => { setError(''); setCheck(value => value + 1) }}>Try again</Button></main> : <Loading block label="Loading…" />
      : !account.authenticated ? <main className="ws-login">
        <div className="ws-login-content">
          <span className="ws-login-mark"><Box size={32} strokeWidth={1.4} /></span>
          <h1>Workspaces</h1>
          {new URLSearchParams(location.search).has('login') && <ErrorMessage error="Sign-in did not finish. Try again." />}
          <LinkButton primary href={login}>Continue with BasaltPass <ArrowRight size={16} /></LinkButton>
        </div>
      </main> : selected
        ? <Workspace key={selected} id={selected} office={account.office} leave={() => void navigate('')} dirtyChanged={markDirty} account={profile} />
        : <WorkspaceList open={id => void navigate(id)} />}
  </div>
}
