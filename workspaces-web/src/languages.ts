export function languageName(path: string) {
  if (/\.tsx?$/i.test(path)) return 'TypeScript'
  if (/\.(mjs|cjs|jsx?)$/i.test(path)) return 'JavaScript'
  if (/\.jsonc?$/i.test(path)) return 'JSON'
  if (/\.py$/i.test(path)) return 'Python'
  if (/\.html?$/i.test(path)) return 'HTML'
  if (/\.css$/i.test(path)) return 'CSS'
  if (/\.(md|markdown)$/i.test(path)) return 'Markdown'
  if (/\.ya?ml$/i.test(path)) return 'YAML'
  if (/\.go$/i.test(path)) return 'Go'
  return 'Plain text'
}

export async function loadLanguage(path: string) {
  switch (languageName(path)) {
    case 'TypeScript': case 'JavaScript': {
      const { javascript } = await import('@codemirror/lang-javascript')
      return javascript({ typescript: /\.tsx?$/i.test(path), jsx: /\.[jt]sx$/i.test(path) })
    }
    case 'JSON': return (await import('@codemirror/lang-json')).json()
    case 'Python': return (await import('@codemirror/lang-python')).python()
    case 'HTML': return (await import('@codemirror/lang-html')).html({ matchClosingTags: true })
    case 'CSS': return (await import('@codemirror/lang-css')).css()
    case 'Markdown': return (await import('@codemirror/lang-markdown')).markdown()
    case 'YAML': return (await import('@codemirror/lang-yaml')).yaml()
    case 'Go': return (await import('@codemirror/lang-go')).go()
    default: return []
  }
}
