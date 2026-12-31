import { Component, Suspense, type ReactNode } from 'react'
import { EmptyState, Loading } from './feedback'

class PanelBoundary extends Component<{ children: ReactNode; label: string }, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  render() {
    return this.state.failed
      ? <EmptyState title={this.props.label + ' could not load'} description="Check your connection and reload this page." />
      : this.props.children
  }
}

export function AsyncPanel({ label, children }: { label: string; children: ReactNode }) {
  return <PanelBoundary label={label}>
    <Suspense fallback={<Loading block label={'Loading ' + label.toLowerCase() + '…'} />}>{children}</Suspense>
  </PanelBoundary>
}
