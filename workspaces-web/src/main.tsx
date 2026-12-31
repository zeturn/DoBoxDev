import { createRoot } from 'react-dom/client'
import { App } from './App'
import { ConfirmProvider, ThemeProvider, ToastProvider } from './ui'
import { themeConfig } from './theme'
import '@zeturn/watercolor-react/style.css'
import './shell.css'

createRoot(document.getElementById('root')!).render(
  <ThemeProvider config={themeConfig} defaultMode="system" storageKey="workspaces.theme">
    <ToastProvider><ConfirmProvider><App /></ConfirmProvider></ToastProvider>
  </ThemeProvider>,
)
