import { useMemo } from 'react'

export function DiffView({ diff, grouped = false }: { diff: string; grouped?: boolean }) {
  const sections = useMemo(() => {
    const groups: { title: string; lines: string[] }[] = []
    let section = { title: '', lines: [] as string[] }
    for (const line of diff.split('\n')) {
      if (grouped && line.startsWith('diff --git ')) {
        if (section.lines.length) groups.push(section)
        const names = line.slice('diff --git '.length)
        const marker = names.lastIndexOf(' b/')
        section = { title: marker >= 0 ? names.slice(marker + 3) : names, lines: [] }
      }
      section.lines.push(line)
    }
    if (section.lines.length) groups.push(section)
    return groups
  }, [diff, grouped])
  return <div className="ws-diff-view">{sections.map((section, index) => {
    const code = <pre className="ws-diff-code">{section.lines.map((line, row) =>
      <span key={row} data-change={line.startsWith('+++') || line.startsWith('---') ? 'meta' :
        line.startsWith('+') ? 'add' : line.startsWith('-') ? 'delete' : line.startsWith('@@') ? 'hunk' : undefined}>{line}{'\n'}</span>
    )}</pre>
    return grouped && section.title ? <details key={index} open={index === 0}><summary>{section.title}</summary>{code}</details> : <div key={index}>{code}</div>
  })}</div>
}
