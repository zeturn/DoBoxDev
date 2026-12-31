export interface TaskEvent {
  index: number
  type: 'message' | 'read' | 'edit' | 'command' | 'check' | 'error'
  title: string
  detail: string
  exit_code: number | null
  at: string
}

/** What the AI said, or the work it did between two such messages. */
export type TaskPart = { kind: 'text'; key: number; text: string } | { kind: 'steps'; key: number; steps: TaskEvent[] }

const started = 'Running '

/** "Running X" is only news until the result of X arrives. */
export function taskParts(events: TaskEvent[]): { parts: TaskPart[]; pending?: string } {
  const parts: TaskPart[] = []
  let pending: string | undefined
  events.forEach((event, position) => {
    if (event.type === 'error') return
    if (event.type === 'message') {
      const next = events[position + 1]
      const command = event.title.startsWith(started) ? event.title.slice(started.length) : undefined
      if (command !== undefined && next && next.title === command && (next.type === 'command' || next.type === 'check')) return
      if (command !== undefined && !next) { pending = command; return }
      parts.push({ kind: 'text', key: event.index, text: event.title })
      return
    }
    const last = parts.at(-1)
    if (last?.kind === 'steps') last.steps.push(event)
    else parts.push({ kind: 'steps', key: event.index, steps: [event] })
  })
  return { parts, pending }
}

const failed = (event: TaskEvent) => event.exit_code !== null && event.exit_code !== 0

function amount(count: number, one: string, many: string) {
  return count === 1 ? one : count + ' ' + many
}

/** "Read 2 files, edited a file, ran 3 commands" */
export function stepsSummary(steps: TaskEvent[]) {
  const of = (type: TaskEvent['type']) => steps.filter(step => step.type === type)
  const edits = of('edit')
  const reads = new Set(of('read').map(step => step.title)).size
  const edited = new Set(edits.filter(step => !failed(step)).map(step => step.title)).size
  const commands = of('command').length
  const checks = of('check').length
  const text = [
    reads && 'read ' + amount(reads, 'a file', 'files'),
    edited ? 'edited ' + amount(edited, 'a file', 'files') : edits.length && 'tried to edit',
    commands && 'ran ' + amount(commands, 'a command', 'commands'),
    checks && 'ran ' + amount(checks, 'a check', 'checks'),
  ].filter(Boolean).join(', ')
  return text.charAt(0).toUpperCase() + text.slice(1)
}

export function stepLabel(step: TaskEvent) {
  const title = step.title.replace(/^\/workspace\//, '')
  if (step.type === 'read') return { verb: /^(Git|List|Search|Read) /.test(title) || title === 'Search' ? '' : 'Read', title }
  if (step.type === 'edit') return { verb: title === 'Apply patch' ? '' : 'Edited', title }
  return { verb: 'Ran', title }
}

export function stepFailed(step: TaskEvent) { return failed(step) }

export function formatDuration(milliseconds: number) {
  const seconds = Number.isFinite(milliseconds) ? Math.max(0, Math.round(milliseconds / 1000)) : 0
  const minutes = Math.floor(seconds / 60)
  return minutes ? minutes + 'm ' + seconds % 60 + 's' : seconds + 's'
}

export interface DiffSection { title: string; lines: string[] }

export function splitDiff(diff: string): DiffSection[] {
  const groups: DiffSection[] = []
  let section: DiffSection = { title: '', lines: [] }
  for (const line of diff.split('\n')) {
    if (line.startsWith('diff --git ')) {
      if (section.lines.length) groups.push(section)
      const names = line.slice('diff --git '.length)
      const marker = names.lastIndexOf(' b/')
      section = { title: marker >= 0 ? names.slice(marker + 3) : names, lines: [] }
    }
    section.lines.push(line)
  }
  if (section.lines.length) groups.push(section)
  return groups
}

/** Added and removed lines. The lines before the first "@@" name the file and do not count. */
export function countChanges(lines: string[]) {
  const start = lines.findIndex(line => line.startsWith('@@'))
  const body = start < 0 ? [] : lines.slice(start)
  return { added: body.filter(line => line.startsWith('+')).length, removed: body.filter(line => line.startsWith('-')).length }
}

export interface Chat {
  id: string
  title: string
  turns: number
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'stopped'
  updated_at: string
}

export function relativeTime(milliseconds: number) {
  const minutes = Math.floor(milliseconds / 60_000)
  if (!(minutes >= 1)) return 'now'
  if (minutes < 60) return minutes + ' min'
  if (minutes < 1440) return Math.floor(minutes / 60) + ' h'
  return Math.floor(minutes / 1440) + ' d'
}
