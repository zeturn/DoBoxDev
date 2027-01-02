import { useCallback, useEffect, useRef, useState } from 'react'
import { Box } from 'lucide-react'
import { api, APIError, type Account } from './api'
import { currentWorkspace, workspaceURL } from './session'
import { useText } from './text'
import { Button, ErrorMessage, LinkButton, Loading, useConfirm } from './ui'
import { Workspace } from './Workspace'
import { WorkspaceList } from './WorkspaceList'

export function App() {
  const { t, failure } = useText()
  const [account, setAccount] = useState<Account>()
  const [selected, setSelected] = useState(currentWorkspace)
  const [error, setError] = useState<unknown>()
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
      setError(new APIError(401, (event as CustomEvent<string>).detail || 'Your session expired. Sign in to continue.'))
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
    }).catch(error => { if (!controller.signal.aborted) setError(error) })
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
    } catch (error) { setError(error) }
  }

  const login = '/auth/login?' + new URLSearchParams({ return: workspaceURL(selected) })
  const profile = { name: account?.name || t.accountFallback, signOut: () => void signOut() }
  const retry = () => { setError(undefined); setCheck(value => value + 1) }
  const notice = error !== undefined && <div className="ws-app-notice">
    <ErrorMessage error={failure(error)} clear={account && !expired ? () => setError(undefined) : undefined} clearLabel={t.dismiss} />
    {expired && <div className="ws-inline"><LinkButton href={login} target="_blank" rel="noreferrer">{t.signIn}</LinkButton>
      <Button onClick={retry}>{t.checkSession}</Button></div>}
  </div>

  if (account?.authenticated && !selected) return <WorkspaceList account={profile} apps={account.apps} notice={notice} open={id => void navigate(id)} />
  if (account?.authenticated) return <div className="ws-app">{notice}
    <Workspace key={selected} id={selected} office={account.office} objectary={account.objectary} leave={() => void navigate('')} dirtyChanged={markDirty} account={profile} />
  </div>
  return <main className="ws-login">
    {!account && !notice ? <Loading block label={t.loading} /> : <div className="ws-login-card">
      <span className="ws-login-mark"><Box size={26} strokeWidth={1.6} /></span>
      <h1>{t.workspaces}</h1>
      {notice}
      {account ? <>
        {!notice && new URLSearchParams(location.search).has('login') && <ErrorMessage error={t.signInFailed} />}
        <LinkButton primary href={login}>{t.signInWith}</LinkButton>
      </> : <Button onClick={retry}>{t.tryAgain}</Button>}
    </div>}
  </main>
}
