import { useMemo, useState, type ReactNode } from 'react'
import { Check, ChevronDown, ChevronRight, CircleX, File, FileSearch, Pencil, SquareTerminal } from 'lucide-react'
import { DiffView } from './DiffView'
import type { Task } from './DoCodePanel'
import { countChanges, formatDuration, splitDiff, stepFailed, stepLabel, stepsSummary, taskParts, type TaskEvent } from './taskView'
import { ErrorMessage, IconButton } from './ui'

interface Props { task: Task; events: TaskEvent[]; now: number; latest: boolean; openFile: (path: string) => void }

export function TaskRecord({ task, events, now, latest, openFile }: Props) {
  const running = task.status === 'queued' || task.status === 'running'
  const { parts, pending } = useMemo(() => taskParts(events), [events])
  const time = formatDuration((task.completed_at ? Date.parse(task.completed_at) : now) - Date.parse(task.created_at))
  const heading = task.status === 'queued' ? 'Waiting to start' : task.status === 'running' ? 'Working for ' + time
    : (task.status === 'failed' ? 'Failed after ' : task.status === 'stopped' ? 'Stopped after ' : 'Worked for ') + time
  return <article className="ws-task">
    <p className="ws-task-request">{task.instruction}</p>
    <details className="ws-task-work" open={latest}>
      <summary><span role="status">{heading}</span><ChevronDown size={14} className="ws-task-chevron" /></summary>
      <div className="ws-task-parts">
        {parts.map(part => part.kind === 'text' ? <p key={part.key} className="ws-task-text"><Inline text={part.text} /></p>
          : <Steps key={part.key} steps={part.steps} />)}
        {running && <p className="ws-task-now"><span className="ws-truncate">{pending ? 'Running ' + pending : task.status === 'queued' ? 'Waiting' : 'Thinking'}</span></p>}
        {!running && pending && <p className="ws-task-step"><SquareTerminal size={14} /><span>Did not finish <code>{pending}</code></span></p>}
      </div>
    </details>
    {task.summary && <p className="ws-task-text"><Inline text={task.summary} /></p>}
    {task.error && <ErrorMessage error={task.error} />}
    {task.changed_files?.length > 0 && <ChangedFiles task={task} openFile={openFile} />}
    {task.checks?.length ? <div className="ws-task-checks">{task.checks.map((check, index) =>
      <Fold key={index} icon={check.exit_code === 0 ? <Check size={14} className="ws-task-ok" /> : <CircleX size={14} className="ws-task-bad" />}
        label={<><code>{check.command}</code> {check.exit_code === 0 ? 'passed' : 'failed'}</>} detail={check.output} />)}</div> : null}
    {task.status === 'succeeded' && !task.verified && task.changed_files?.length > 0 && !task.checks?.some(check => check.exit_code !== 0) &&
      <p className="ws-task-note">No check confirmed this change.</p>}
  </article>
}

function Steps({ steps }: { steps: TaskEvent[] }) {
  const Icon = steps.some(step => step.type === 'edit') ? Pencil : steps.some(step => step.type !== 'read') ? SquareTerminal : FileSearch
  return <details className="ws-task-steps">
    <summary><Icon size={14} /><span>{stepsSummary(steps)}</span><ChevronRight size={13} className="ws-task-chevron" /></summary>
    <div className="ws-task-step-list">{steps.map(step => {
      const { verb, title } = stepLabel(step)
      return <Fold key={step.index} label={<>{verb && verb + ' '}<code>{title}</code>{stepFailed(step) && <span className="ws-task-failed">failed</span>}</>} detail={step.detail} />
    })}</div>
  </details>
}

/** One line that opens to its output when it has one. */
function Fold({ icon, label, detail }: { icon?: ReactNode; label: ReactNode; detail: string }) {
  if (!detail.trim()) return <p className="ws-task-step">{icon}<span>{label}</span></p>
  return <details className="ws-task-fold">
    <summary className="ws-task-step">{icon}<span>{label}</span><ChevronRight size={13} className="ws-task-chevron" /></summary>
    <pre className="ws-task-log">{detail}</pre>
  </details>
}

function ChangedFiles({ task, openFile }: { task: Task; openFile: (path: string) => void }) {
  const [open, setOpen] = useState<string>()
  const files = useMemo(() => {
    const sections = new Map(splitDiff(task.diff ?? '').map(section => [section.title, section.lines]))
    return task.changed_files.map(file => {
      const lines = sections.get(file.path)
      const start = lines?.findIndex(line => line.startsWith('@@')) ?? -1
      return { ...file, ...countChanges(lines ?? []), diff: lines && start >= 0 ? lines.slice(start).join('\n').trimEnd() : '' }
    })
  }, [task.changed_files, task.diff])
  const sum = (key: 'added' | 'removed') => files.reduce((total, file) => total + file[key], 0)
  return <section className="ws-task-files" aria-label="Changed files">
    <h3>{files.length === 1 ? '1 file changed' : files.length + ' files changed'}<Changes added={sum('added')} removed={sum('removed')} /></h3>
    {files.map(file => {
      const cut = file.path.lastIndexOf('/') + 1
      const name = <><File size={14} /><span className="ws-truncate"><span className="ws-task-file-name">{file.path.slice(cut)}</span>
        {cut > 0 && <span className="ws-task-folder">{file.path.slice(0, cut - 1)}</span>}</span></>
      return <div key={file.path} className="ws-task-file">
        <div className="ws-task-file-row">
          {file.status === 'D' ? <span className="ws-task-file-open" title={file.path}>{name}</span>
            : <button type="button" className="ws-task-file-open" title={'Open ' + file.path} onClick={() => openFile(file.path)}>{name}</button>}
          {file.status !== 'M' && <span className="ws-task-badge">{file.status === 'A' ? 'New' : 'Deleted'}</span>}
          <Changes added={file.added} removed={file.removed} />
          {file.diff && <IconButton icon={open === file.path ? ChevronDown : ChevronRight} label={'Changes in ' + file.path}
            aria-expanded={open === file.path} onClick={() => setOpen(current => current === file.path ? undefined : file.path)} />}
        </div>
        {open === file.path && <DiffView diff={file.diff} />}
      </div>
    })}
    {task.diff_truncated && <p className="ws-task-note">The list of changes is too long to show in full.</p>}
  </section>
}

function Changes({ added, removed }: { added: number; removed: number }) {
  if (!added && !removed) return null
  return <span className="ws-task-changes" aria-label={added + ' lines added, ' + removed + ' removed'}>
    <span className="ws-task-ok">+{added}</span> <span className="ws-task-bad">−{removed}</span></span>
}

/** `code` and **strong** are the only marks the AI uses in short text. */
function Inline({ text }: { text: string }) {
  return <>{text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/).map((piece, index) => index % 2 === 0 ? piece
    : piece.startsWith('`') ? <code key={index}>{piece.slice(1, -1)}</code> : <strong key={index}>{piece.slice(2, -2)}</strong>)}</>
}
