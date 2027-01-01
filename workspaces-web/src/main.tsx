import { createRoot } from 'react-dom/client'
import { App } from './App'
import { WorkspaceProvider } from '@zeturn/watercolor-workspace'
import { ConfirmProvider, ToastProvider } from './ui'
import '@zeturn/watercolor-react/style.css'
import '@zeturn/watercolor-workspace/style.css'
import './shell.css'

createRoot(document.getElementById('root')!).render(
  <WorkspaceProvider>
    <ToastProvider><ConfirmProvider><App /></ConfirmProvider></ToastProvider>
  </WorkspaceProvider>,
)
