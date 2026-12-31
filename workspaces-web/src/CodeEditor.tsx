import { useEffect, useRef } from 'react'
import { basicSetup } from 'codemirror'
import { indentWithTab } from '@codemirror/commands'
import { javascript } from '@codemirror/lang-javascript'
import { json } from '@codemirror/lang-json'
import { python } from '@codemirror/lang-python'
import { Compartment, EditorState, type Extension } from '@codemirror/state'
import { EditorView, keymap } from '@codemirror/view'

function mode(path: string): Extension {
  if (/\.tsx?$/.test(path)) return javascript({ typescript: true, jsx: path.endsWith('.tsx') })
  if (/\.(mjs|cjs|jsx?)$/.test(path)) return javascript({ jsx: path.endsWith('.jsx') })
  if (path.endsWith('.json')) return json()
  if (path.endsWith('.py')) return python()
  return []
}

const theme = EditorView.theme({
  '&': { height: '100%', backgroundColor: '#ffffff', color: '#242924', fontSize: '14px' },
  '.cm-content': { padding: '14px 0', fontFamily: 'var(--mono)', lineHeight: '1.65' },
  '.cm-gutters': { backgroundColor: '#f7f8f5', borderRight: '1px solid #edf0ea', color: '#6b756d' },
  '.cm-activeLine, .cm-activeLineGutter': { backgroundColor: '#eff4ee' },
  '.cm-line': { padding: '0 14px' },
  '&.cm-focused': { outline: 'none' },
})

type Props = {
  path: string
  initial: string
  onChange: (content: string) => void
  onSave: () => void
}

export function CodeEditor({ path, initial, onChange, onSave }: Props) {
  const element = useRef<HTMLDivElement>(null)
  const callbacks = useRef({ onChange, onSave })
  const initialContent = useRef(initial)
  useEffect(() => { callbacks.current = { onChange, onSave } }, [onChange, onSave])

  useEffect(() => {
    if (!element.current) return
    const language = new Compartment()
    const editor = new EditorView({
      parent: element.current,
      state: EditorState.create({
        doc: initialContent.current,
        extensions: [
          basicSetup, language.of(mode(path)), theme,
          EditorView.contentAttributes.of({ 'aria-label': `Edit ${path}`, spellcheck: 'false' }),
          keymap.of([{
            key: 'Mod-s', run: () => { callbacks.current.onSave(); return true },
          }, indentWithTab]),
          EditorView.updateListener.of(update => {
            if (update.docChanged) callbacks.current.onChange(update.state.doc.toString())
          }),
        ],
      }),
    })
    return () => editor.destroy()
  }, [path])

  return <div className="code-editor" ref={element} />
}
