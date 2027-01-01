import assert from 'node:assert/strict'
import test from 'node:test'
import { ancestors, isHiddenPath, isWithin, joinPath, movedPath, parseOSC7, relativeWorkspaceDir, validName } from '../src/paths.ts'
import { invalidateListings, moveExpansion, removeExpansion, visibleRows } from '../src/tree.ts'
import { countChanges, formatDuration, relativeTime, splitDiff, stepsSummary, taskParts, type TaskEvent } from '../src/taskView.ts'
import { changedSince, deleteTabs, isDirty, nextActive, renameTabs, type DocumentTab } from '../src/documents.ts'

test('workspace paths preserve segment boundaries and reject invalid names', () => {
  assert.equal(joinPath('.', 'README.md'), 'README.md')
  assert.equal(joinPath('src', 'a.ts'), 'src/a.ts')
  assert.deepEqual(ancestors('src/lib/a.ts'), ['.', 'src', 'src/lib'])
  assert.equal(movedPath('src/a.ts', 'src', 'lib'), 'lib/a.ts')
  assert.equal(isWithin('src-old/a.ts', 'src'), false)
  assert.equal(isHiddenPath('src/.dobox/config'), true)
  for (const name of ['../a', '/a', 'a//b', 'a\\b', 'a/.dobox/x']) assert.equal(validName(name, true), false)
  assert.equal(validName('src/new.ts', true), true)
  assert.equal(validName('src/new.ts'), false)
})

test('tree sorts directories first and exposes only loaded, visible descendants', () => {
  const cache = {
    '.': [{ name: 'z.ts', dir: false }, { name: 'src', dir: true }, { name: '.env', dir: false }, { name: '.dobox', dir: true }],
    src: [{ name: 'b.ts', dir: false }, { name: 'a.ts', dir: false }],
  }
  const open = new Set(['src', '.dobox'])
  const result = visibleRows(cache, open, false)
  assert.deepEqual(result.map(row => row.path), ['src', 'src/a.ts', 'src/b.ts', 'z.ts'])
  assert.deepEqual(result.map(row => [row.level, row.position, row.siblings]), [[1, 1, 2], [2, 1, 2], [2, 2, 2], [1, 2, 2]])
  assert.deepEqual(visibleRows(cache, new Set(), true).map(row => row.path), ['src', '.env', 'z.ts'])
  assert.deepEqual([...moveExpansion(new Set(['src', 'src/lib', 'src2']), 'src', 'pkg')], ['pkg', 'pkg/lib', 'src2'])
  assert.deepEqual([...removeExpansion(open, 'src')], ['.dobox'])
  assert.deepEqual(Object.keys(invalidateListings(cache, ['src'])), ['.'])
})

function document(id: number, path: string, text = 'saved'): DocumentTab {
  return { id, path, text, saved: 'saved', kind: 'text', version: 1 }
}

test('moving open tabs keeps their identity, version and unsaved text', () => {
  const tab = document(1, 'src/a.ts', 'draft')
  assert.deepEqual(renameTabs([tab, document(2, 'src2/b.ts')], 'src', 'lib'),
    [{ ...tab, path: 'lib/a.ts' }, document(2, 'src2/b.ts')])
})

test('deleting tabs retains edits made after confirmation and selects an adjacent tab', () => {
  const original = [document(1, 'src/a.ts', 'draft'), document(2, 'src/b.ts'), document(3, 'src/c.ts', 'new draft'), document(4, 'README.md')]
  const confirmed = new Map([[1, original[0]], [2, original[1]], [3, document(3, 'src/c.ts')]])
  const remaining = deleteTabs(original, 'src', confirmed)
  assert.deepEqual(remaining.map(tab => [tab.id, tab.missing, tab.text]), [[3, true, 'new draft'], [4, undefined, 'saved']])
  assert.equal(nextActive(remaining, original, 1), 3)
  assert.equal(nextActive(remaining, original, 4), 4)
})

test('an Office tab is unsaved while its frame has edits and survives deletion with newer ones', () => {
  const tab: DocumentTab = { ...document(1, 'src/report.docx', ''), saved: '', kind: 'office', bytes: new Uint8Array([1]) }
  assert.equal(isDirty(tab), false)
  const edited = { ...tab, edited: true }
  assert.equal(isDirty(edited), true)
  assert.equal(isDirty({ ...tab, missing: true }), true)
  assert.equal(changedSince(edited, tab), true)
  assert.equal(changedSince({ ...tab, edited: false }, tab), false)
  assert.deepEqual(deleteTabs([edited], 'src', new Map([[1, tab]])).map(item => item.missing), [true])
  assert.deepEqual(deleteTabs([edited], 'src', new Map([[1, edited]])), [])
})

test('OSC 7 reads encoded and shell paths and reveals only workspace directories', () => {
  assert.equal(parseOSC7('file:///workspace/a%20b/'), '/workspace/a b')
  assert.equal(parseOSC7('file://sandbox/workspace/src#notes'), '/workspace/src#notes')
  assert.equal(parseOSC7('file:///workspace/100%'), '/workspace/100%')
  assert.equal(parseOSC7('file:///workspace/%00'), undefined)
  assert.equal(parseOSC7('https://example.org/workspace'), undefined)
  assert.equal(relativeWorkspaceDir('/workspace'), '.')
  assert.equal(relativeWorkspaceDir('/workspace/src'), 'src')
  assert.equal(relativeWorkspaceDir('/workspace-old'), undefined)
})

test('AI steps between two messages become one line, and a started command disappears once it is done', () => {
  const events = ([
    ['message', 'I will look at the tests first.', null], ['read', '/workspace/a.py', 0], ['read', '/workspace/a.py', 0],
    ['message', 'Running ls', null], ['command', 'ls', 0], ['message', 'Running tests need a fix.', null],
    ['edit', 'Apply patch', 2], ['edit', '/workspace/a.py', 0], ['message', 'Running pytest', null], ['check', 'pytest', 0], ['message', 'Running make', null],
  ] as const).map(([type, title, exit_code], index): TaskEvent => ({ index, type, title, exit_code, detail: '', at: '' }))
  const { parts, pending } = taskParts(events)
  assert.deepEqual(parts.map(part => part.kind === 'text' ? part.text : stepsSummary(part.steps)), [
    'I will look at the tests first.', 'Read a file, ran a command', 'Running tests need a fix.', 'Edited a file, ran a check',
  ])
  assert.equal(pending, 'make')
  assert.equal(stepsSummary([events[6]]), 'Tried to edit')
  assert.equal(formatDuration(160_000), '2m 40s')
  assert.equal(formatDuration(NaN), '0s')
  assert.deepEqual([-5000, NaN, 59_000, 61_000, 3_600_000, 86_400_000 * 2.5].map(relativeTime), ['now', 'now', 'now', '1 min', '1 h', '2 d'])
})

test('changed lines are counted per file without the file header', () => {
  const diff = 'diff --git a/x.sql b/x.sql\n--- a/x.sql\n+++ b/x.sql\n@@ -1,2 +1,2 @@\n--- old comment\n+++ new\n+more\n same\ndiff --git a/n b/n\nnew file mode 100644\n'
  const sections = splitDiff(diff)
  assert.deepEqual(sections.map(section => section.title), ['x.sql', 'n'])
  assert.deepEqual(countChanges(sections[0].lines), { added: 2, removed: 1 })
  assert.deepEqual(countChanges(sections[1].lines), { added: 0, removed: 0 })
})
