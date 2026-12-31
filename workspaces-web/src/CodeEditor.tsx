import { useEffect, useRef } from 'react'
import { basicSetup } from 'codemirror'
import { indentWithTab } from '@codemirror/commands'
import { openSearchPanel } from '@codemirror/search'
import { Compartment, EditorState } from '@codemirror/state'
import { EditorView, keymap } from '@codemirror/view'
import { oneDarkHighlightStyle } from '@codemirror/theme-one-dark'
import { syntaxHighlighting } from '@codemirror/language'
import { loadLanguage } from './languages'

const editorTheme = EditorView.theme({
  '&': { height: '100%', backgroundColor: 'var(--wc-surface-canvas)', color: 'var(--wc-text-primary)', fontSize: '13px' },
  '.cm-content': { padding: '10px 0', fontFamily: 'var(--wc-font-mono, ui-monospace, monospace)', lineHeight: '1.65', caretColor: 'var(--wc-text-primary)' },
  '.cm-gutters': { backgroundColor: 'var(--wc-surface-subtle)', borderRight: '1px solid var(--wc-border-default)', color: 'var(--wc-text-secondary)' },
  '.cm-activeLine, .cm-activeLineGutter': { backgroundColor: 'var(--wc-surface-subtle)' },
  '.cm-line': { padding: '0 12px' },
  '.cm-cursor': { borderLeftColor: 'var(--wc-text-primary)' },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground': { backgroundColor: 'var(--wc-accent-subtle)' },
  '.cm-panels, .cm-panel': { backgroundColor: 'var(--wc-surface-subtle)', color: 'var(--wc-text-primary)', borderColor: 'var(--wc-border-default)' },
  '.cm-panel input, .cm-panel button': { background: 'var(--wc-surface-canvas)', color: 'var(--wc-text-primary)', borderColor: 'var(--wc-border-strong)' },
  '&.cm-focused': { outline: 'none' },
})

export interface Position { line: number; column: number }

interface Props {
  path: string
  initial: string
  visible: boolean
  wrap: boolean
  dark: boolean
  jump?: { line: number; sequence: number }
  find?: number
  onChange: (content: string) => void
  onPosition: (position: Position) => void
}

export default function CodeEditor(props: Props) {
  const element = useRef<HTMLDivElement>(null)
  const editor = useRef<EditorView>(null)
  const callbacks = useRef(props)
  callbacks.current = props
  const config = useRef({ language: new Compartment(), wrap: new Compartment(), highlight: new Compartment(), attributes: new Compartment() }).current
  const lastJump = useRef(0)
  const lastFind = useRef(props.find)

  useEffect(() => {
    if (!element.current) return
    const view = new EditorView({
      parent: element.current,
      state: EditorState.create({ doc: callbacks.current.initial, extensions: [
        basicSetup, editorTheme, config.language.of([]), config.wrap.of([]),
        config.highlight.of([]), config.attributes.of([]), keymap.of([indentWithTab]),
        EditorView.updateListener.of(update => {
          if (update.docChanged) callbacks.current.onChange(update.state.doc.toString())
          if (update.docChanged || update.selectionSet) {
            const head = update.state.selection.main.head
            const line = update.state.doc.lineAt(head)
            callbacks.current.onPosition({ line: line.number, column: head - line.from + 1 })
          }
        }),
      ] }),
    })
    editor.current = view
    return () => { editor.current = null; view.destroy() }
  }, [config])

  useEffect(() => {
    let valid = true
    editor.current?.dispatch({ effects: [
      config.language.reconfigure([]),
      config.attributes.reconfigure(EditorView.contentAttributes.of({ 'aria-label': 'Edit ' + props.path, spellcheck: 'false' })),
    ] })
    void loadLanguage(props.path).then(mode => {
      if (valid) editor.current?.dispatch({ effects: config.language.reconfigure(mode) })
    }).catch(() => { /* Plain text remains editable if a language chunk fails to load. */ })
    return () => { valid = false }
  }, [config, props.path])

  useEffect(() => {
    editor.current?.dispatch({ effects: [
      config.wrap.reconfigure(props.wrap ? EditorView.lineWrapping : []),
      config.highlight.reconfigure(props.dark ? syntaxHighlighting(oneDarkHighlightStyle) : []),
    ] })
  }, [config, props.dark, props.wrap])

  useEffect(() => {
    const view = editor.current
    if (!view || !props.visible) return
    view.requestMeasure()
    if (props.jump && props.jump.sequence !== lastJump.current) {
      lastJump.current = props.jump.sequence
      const line = view.state.doc.line(Math.max(1, Math.min(props.jump.line, view.state.doc.lines)))
      view.dispatch({ selection: { anchor: line.from }, effects: EditorView.scrollIntoView(line.from, { y: 'center' }) })
      view.focus()
    }
    if (props.find !== undefined && props.find !== lastFind.current) {
      lastFind.current = props.find
      openSearchPanel(view)
    }
  }, [props.find, props.jump, props.visible])

  return <div className="ws-code-editor" ref={element} />
}
