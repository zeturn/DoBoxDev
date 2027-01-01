export type OfficeMode = 'edit' | 'view'
export type OfficeLanguage = 'zh' | 'en'
export type OfficeTheme = 'light' | 'dark'
export type OfficeFormat = 'docx' | 'xlsx' | 'pptx' | 'md' | 'tex'
export type OfficeRole = 'owner' | 'editor' | 'viewer'

export interface OfficeDocumentInfo {
  id: string
  title: string
  format: OfficeFormat
  version: number
  role: OfficeRole
}

export interface OfficeReadyInfo {
  document: OfficeDocumentInfo
  mode: OfficeMode
}

export interface OfficeStateInfo {
  dirty: boolean
  saving: boolean
  mode: OfficeMode
}

export interface OfficeSavedInfo {
  version: number
}

export interface OfficeErrorInfo {
  code: string
  message?: string
}

export interface OfficeCloudTarget {
  provider: string
  key: string
}

export interface OfficeFile {
  /** With its extension, which decides the format. */
  name: string
  bytes: ArrayBuffer | Uint8Array
}

export interface MountOfficeOptions {
  origin: string
  document?: string
  cloud?: OfficeCloudTarget
  /** A file of your own. It never reaches the Office server and needs no sign-in. */
  file?: OfficeFile
  /** Stores the edited `file`. Throw to report a failure. */
  onFileSave?: (bytes: Uint8Array) => void | Promise<void>
  mode?: OfficeMode
  language?: OfficeLanguage
  theme?: OfficeTheme
  header?: boolean
  getToken?: () => string | Promise<string>
  onReady?: (info: OfficeReadyInfo) => void
  onState?: (info: OfficeStateInfo) => void
  onSaved?: (info: OfficeSavedInfo) => void
  onSignInNeeded?: () => void
  onError?: (error: OfficeErrorInfo) => void
}

export interface OfficeHandle {
  save(): Promise<void>
  setTheme(theme: OfficeTheme): void
  setLanguage(language: OfficeLanguage): void
  isDirty(): boolean
  destroy(): void
}

export function mountOffice(element: HTMLElement, options: MountOfficeOptions): OfficeHandle
