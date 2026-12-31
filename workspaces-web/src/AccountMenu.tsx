import { Check, LogOut, Monitor, Moon, Sun } from 'lucide-react'
import { Menu, useTheme } from './ui'

const modes = [
  { key: 'light', label: 'Light', icon: Sun }, { key: 'dark', label: 'Dark', icon: Moon }, { key: 'system', label: 'Same as system', icon: Monitor },
] as const

export interface AccountActions { name: string; signOut: () => void }

export function AccountMenu({ name, signOut }: AccountActions) {
  const theme = useTheme()
  return <Menu label="Account" className="ws-account-menu"
    trigger={<button type="button" className="ws-avatar" aria-label={'Account: ' + name} title={name} aria-haspopup="menu">
      {[...name.trim()][0]?.toUpperCase() ?? '?'}</button>}
    items={[
      { key: 'name', label: <span className="ws-account-title ws-truncate">{name}</span>, disabled: true },
      { key: 'line-1', divider: true },
      ...modes.map(({ key, label, icon: Icon }) => ({
        key, icon: <Icon size={15} />, onSelect: () => theme.setMode(key),
        label: <span className="ws-menu-choice">{label}{theme.mode === key && <Check size={14} aria-label="selected" />}</span>,
      })),
      { key: 'line-2', divider: true },
      { key: 'sign-out', label: 'Sign out', icon: <LogOut size={15} />, onSelect: signOut },
    ]} />
}
