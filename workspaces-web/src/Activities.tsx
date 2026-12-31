import { useMemo, useState } from 'react'
import { ArrowLeft, FileSearch, FolderTree, GitBranch, GitCompare, RefreshCw, Search } from 'lucide-react'
import { endpoint } from './api'
import { DiffView } from './DiffView'
import { fileIcon } from './fileKinds'
import type { GitStatus } from './git'
import { basename, isHiddenPath } from './paths'
import { useQuery } from './queries'
import { Button, EmptyState, ErrorMessage, IconButton, Loading, TextField } from './ui'
import './activities.css'

export const activities = [
  { key: 'files', label: 'Files', icon: FolderTree },
  { key: 'search', label: 'Search', icon: Search },
  { key: 'source', label: 'Source control', icon: GitBranch },
] as const
export type Activity = typeof activities[number]['key']

interface Match { path: string; line: number; text: string }

export function SearchPanel({ id, visible, open }: { id: string; visible: boolean; open: (path: string, line: number) => void }) {
  const [query, setQuery] = useState('')
  const text = query.trim()
  const path = visible && text ? endpoint(id, '/search', { q: text, path: '.' }) : undefined
  const { result, error, loading } = useQuery<{ matches: Match[]; truncated: boolean }>(path, 270)
  const entries = useMemo(() => {
    const groups = new Map<string, Match[]>()
    for (const match of result?.matches ?? []) {
      if (isHiddenPath(match.path)) continue
      const group = groups.get(match.path)
      if (group) group.push(match)
      else groups.set(match.path, [match])
    }
    return [...groups]
  }, [result])
  return <div className="ws-activity-pane">
    <header className="ws-pane-heading"><h2>Search</h2></header>
    <div className="ws-activity-field"><TextField type="search" value={query} onChange={setQuery} placeholder="Search in files" aria-label="Search in files" startAdornment={<Search size={14} />} /></div>
    <div className="ws-activity-results">
      {error && <ErrorMessage error={error} />}
      {loading && <Loading block label="Searching…" />}
      {!text && <EmptyState icon={FileSearch} title="Search file contents" />}
      {result && !entries.length && <EmptyState title="No matches" />}
      {result?.truncated && <p className="ws-activity-note">Showing the first matches. Narrow your search.</p>}
      {entries.map(([path, matches]) => <details className="ws-search-group" key={path} open>
        <summary className="ws-truncate" title={path}>{path} <span>{matches.length}</span></summary>
        {matches.map((item, index) => <Button key={item.line + ':' + index} tone="ghost" className="ws-search-result" onClick={() => open(path, item.line)}
          title={path + ':' + item.line + ' · ' + item.text}><span>{item.line}</span><code className="ws-truncate">{item.text.trim()}</code></Button>)}
      </details>)}
    </div>
  </div>
}

export function SourcePanel({ git, error, refresh, open }: { git?: GitStatus; error: string; refresh: () => void; open: (path: string) => void }) {
  const files = git?.files?.filter(file => !isHiddenPath(file.path)) ?? []
  return <div className="ws-activity-pane">
    <header className="ws-pane-heading"><h2>Source control</h2><IconButton icon={RefreshCw} label="Refresh source control" onClick={refresh} /></header>
    <div className="ws-activity-results">
      {error && <ErrorMessage error={error} />}
      {!git && !error && <Loading block label="Reading Git status…" />}
      {git && !git.repo && <EmptyState icon={GitBranch} title="No Git repository" />}
      {git?.repo && <>
        <div className="ws-source-branch"><GitBranch size={14} /><span className="ws-truncate">{git.branch || 'Detached HEAD'}</span><span>{files.length} changes</span></div>
        {files.length === 0 && <EmptyState title="No changes" />}
        {files.map(file => {
          const Icon = fileIcon(file.path)
          return <Button key={file.path} tone="ghost" className="ws-source-entry" icon={Icon} title={file.path} onClick={() => open(file.path)}>
            <span className="ws-truncate">{file.path}</span><span className="ws-git-letter" data-status={file.status}>{file.status}</span>
          </Button>
        })}
      </>}
    </div>
  </div>
}

export function SourceDiff({ id, file, revision, close, open }: { id: string; file: string; revision: number; close: () => void; open: () => void }) {
  const { result, error, loading } = useQuery<{ diff: string }>(endpoint(id, '/git/diff', { path: file }), 0, revision)
  return <section className="ws-source-diff" aria-label="Git diff">
    <header className="ws-editor-toolbar">
      <IconButton icon={ArrowLeft} label="Back to editor" onClick={close} />
      <GitCompare size={16} /><span className="ws-truncate" title={file}>{file}</span>
      <Button tone="ghost" className="ws-diff-open" onClick={open}>Open file</Button>
    </header>
    <div className="ws-diff-scroll">
      {loading && <Loading block label="Loading diff…" />}
      {error && <ErrorMessage error={error} />}
      {result?.diff ? <DiffView diff={result.diff} /> : result && <EmptyState icon={GitCompare} title={'No diff for ' + basename(file)} />}
    </div>
  </section>
}
