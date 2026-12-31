import { Braces, Code2, File, FileArchive, FileImage, FileText, Folder, FolderOpen, Settings2 } from 'lucide-react'

export function isImage(path: string) {
  return /\.(avif|bmp|gif|ico|jpe?g|png|svg|webp)$/i.test(path)
}

export function fileIcon(path: string, directory = false, expanded = false) {
  if (directory) return expanded ? FolderOpen : Folder
  if (isImage(path)) return FileImage
  if (/\.(zip|tar|gz|7z|rar)$/i.test(path)) return FileArchive
  if (/\.(json|jsonc)$/i.test(path)) return Braces
  if (/\.(toml|ya?ml|ini|env)$/i.test(path)) return Settings2
  if (/\.(tsx?|jsx?|mjs|cjs|py|go|rs|html?|css|sh|java)$/i.test(path)) return Code2
  if (/\.(md|txt|log|csv)$/i.test(path)) return FileText
  return File
}
