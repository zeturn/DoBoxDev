import { useMemo } from 'react'

export function DiffView({ diff }: { diff: string }) {
  const lines = useMemo(() => diff.split('\n'), [diff])
  return <div className="ws-diff-view"><pre className="ws-diff-code">{lines.map((line, row) =>
    <span key={row} data-change={line.startsWith('+++') || line.startsWith('---') ? 'meta' :
      line.startsWith('+') ? 'add' : line.startsWith('-') ? 'delete' : line.startsWith('@@') ? 'hunk' : undefined}>{line}{'\n'}</span>
  )}</pre></div>
}
