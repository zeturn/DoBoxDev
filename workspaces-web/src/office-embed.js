/**
 * @typedef {'edit' | 'view'} OfficeMode
 * @typedef {'zh' | 'en'} OfficeLanguage
 * @typedef {'light' | 'dark'} OfficeTheme
 * @typedef {'docx' | 'xlsx' | 'pptx' | 'md' | 'tex'} OfficeFormat
 * @typedef {'owner' | 'editor' | 'viewer'} OfficeRole
 *
 * @typedef {object} OfficeDocumentInfo
 * @property {string} id
 * @property {string} title
 * @property {OfficeFormat} format
 * @property {number} version
 * @property {OfficeRole} role
 *
 * @typedef {object} OfficeReadyInfo
 * @property {OfficeDocumentInfo} document
 * @property {OfficeMode} mode
 *
 * @typedef {object} OfficeStateInfo
 * @property {boolean} dirty
 * @property {boolean} saving
 * @property {OfficeMode} mode
 *
 * @typedef {object} OfficeSavedInfo
 * @property {number} version
 *
 * @typedef {object} OfficeErrorInfo
 * @property {string} code
 * @property {string} [message]
 *
 * @typedef {object} OfficeCloudTarget
 * @property {string} provider
 * @property {string} key
 *
 * @typedef {object} OfficeFile
 * @property {string} name File name with its extension, which decides the format.
 * @property {ArrayBuffer | Uint8Array} bytes
 *
 * @typedef {object} MountOfficeOptions
 * @property {string} origin Office origin, for example `https://office.example.com`.
 * @property {string} [document] Office document UUID. Use this, `cloud` or `file`.
 * @property {OfficeCloudTarget} [cloud] Objectary file.
 * @property {OfficeFile} [file] A file of your own. It never reaches the Office server and needs no sign-in.
 * @property {(bytes: Uint8Array) => void | Promise<void>} [onFileSave] Stores the edited `file`. Throw to report a failure.
 * @property {OfficeMode} [mode] Default `view`.
 * @property {OfficeLanguage} [language] Default `zh`.
 * @property {OfficeTheme} [theme] Default `light`.
 * @property {boolean} [header] Default `true`.
 * @property {() => string | Promise<string>} [getToken] Omit to use the same-site session.
 * @property {(info: OfficeReadyInfo) => void} [onReady]
 * @property {(info: OfficeStateInfo) => void} [onState]
 * @property {(info: OfficeSavedInfo) => void} [onSaved]
 * @property {() => void} [onSignInNeeded]
 * @property {(error: OfficeErrorInfo) => void} [onError]
 *
 * @typedef {object} OfficeHandle
 * @property {() => Promise<void>} save
 * @property {(theme: OfficeTheme) => void} setTheme
 * @property {(language: OfficeLanguage) => void} setLanguage
 * @property {() => boolean} isDirty
 * @property {() => void} destroy
 */

const HELLO = 'basalt-office:hello'
const CONNECT = 'basalt-office:connect'
const VERSION = 1
const REQUEST_MS = 20000
const SAVE_MS = 60000
const TOKEN_RETRY_MS = [1000, 3000, 10000]

/** @param {unknown} value @returns {value is Record<string, unknown>} */
function isRecord(value) {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** @param {unknown} value @returns {value is string} */
function isString(value) {
  return typeof value === 'string'
}

/** @param {unknown} data */
function isHello(data) {
  return isRecord(data) && data.type === HELLO && data.version === VERSION
}

/** @param {unknown} data */
function parseResult(data) {
  if (!isRecord(data) || data.type !== 'result' || !isString(data.id) || !data.id || typeof data.ok !== 'boolean') return null
  if (data.ok) return { id: data.id, ok: true }
  if (!isString(data.code) || !data.code || !isString(data.message)) return null
  return { id: data.id, ok: false, code: data.code, message: data.message }
}

/** @param {ArrayBuffer | Uint8Array} bytes @returns {ArrayBuffer} */
function toBuffer(bytes) {
  return ArrayBuffer.isView(bytes) ? /** @type {ArrayBuffer} */ (bytes.slice().buffer) : bytes
}

/** @param {string} code @param {string} message */
function fail(code, message) {
  const error = new Error(message)
  error.code = code
  return error
}

/**
 * @param {HTMLElement} element
 * @param {MountOfficeOptions} options
 * @returns {OfficeHandle}
 */
export function mountOffice(element, options) {
  const origin = options.origin.replace(/\/$/, '')
  let language = options.language === 'en' ? 'en' : 'zh'
  let mode = options.mode === 'edit' ? 'edit' : 'view'
  let theme = options.theme === 'dark' ? 'dark' : 'light'
  const header = options.header !== false
  const iframe = document.createElement('iframe')
  /** What the page gets when it loads again: the last bytes the host stored.
   * @type {{ name: string, bytes: ArrayBuffer } | null} */
  let file = options.file ? { name: options.file.name, bytes: toBuffer(options.file.bytes) } : null
  iframe.src = file ? origin + '/embed/file' : options.document
    ? origin + '/embed/d/' + encodeURIComponent(options.document)
    : origin + '/embed/open?provider=' + encodeURIComponent(options.cloud ? options.cloud.provider : '') + '&key=' + encodeURIComponent(options.cloud ? options.cloud.key : '')
  iframe.title = language === 'en' ? 'Document' : '文档'
  iframe.setAttribute('allow', 'clipboard-read; clipboard-write; fullscreen')
  iframe.referrerPolicy = 'strict-origin'
  iframe.style.width = '100%'
  iframe.style.height = '100%'
  iframe.style.border = 'none'
  element.appendChild(iframe)

  let destroyed = false
  let connecting = false
  let helloQueued = false
  let connected = false
  let epoch = 0
  let connectedEpoch = -1
  /** @type {MessagePort | null} */
  let port = null
  let dirty = false
  let seq = 0
  let refreshing = false
  /** @type {Promise<string> | null} */
  let tokenWait = null
  /** @type {Map<string, { resolve: () => void, reject: (error: Error) => void, timer: ReturnType<typeof setTimeout> }>} */
  const pending = new Map()

  function report(code, message) {
    if (options.onError) options.onError({ code, message })
  }

  function dropPending(code, message) {
    for (const [id, item] of pending) {
      clearTimeout(item.timer)
      pending.delete(id)
      item.reject(fail(code, message))
    }
  }

  function closePort() {
    if (!port) return
    port.removeEventListener('message', onPortMessage)
    port.close()
    port = null
    connected = false
  }

  /** @returns {Promise<string | undefined>} */
  async function fetchToken() {
    if (!options.getToken) return undefined
    if (tokenWait) return tokenWait
    tokenWait = (async () => {
      let last = fail('token_failed', language === 'en' ? 'Could not get a token.' : '无法获取令牌。')
      for (let attempt = 0; attempt <= TOKEN_RETRY_MS.length; attempt++) {
        if (destroyed) throw fail('destroyed', language === 'en' ? 'The editor was closed.' : '编辑器已关闭。')
        try {
          const token = await options.getToken()
          if (!isString(token) || !token) throw last
          return token
        } catch {
          if (attempt === TOKEN_RETRY_MS.length) {
            report('token_failed', last.message)
            throw last
          }
          await new Promise(resolve => setTimeout(resolve, TOKEN_RETRY_MS[attempt]))
        }
      }
      throw last
    })().finally(() => { tokenWait = null })
    return tokenWait
  }

  /** @param {string} type @param {Record<string, unknown>} extra @param {number} timeout */
  function request(type, extra, timeout) {
    if (destroyed) return Promise.reject(fail('destroyed', language === 'en' ? 'The editor was closed.' : '编辑器已关闭。'))
    const current = port
    if (!current) return Promise.reject(fail('not_connected', language === 'en' ? 'The editor is not connected.' : '编辑器尚未连接。'))
    const id = String(++seq)
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(id)
        reject(fail('timeout', language === 'en' ? 'The request timed out.' : '请求超时。'))
      }, timeout)
      pending.set(id, { resolve, reject, timer })
      current.postMessage({ type, id, ...extra })
    })
  }

  /** @param {MessageEvent} event */
  function onPortMessage(event) {
    const result = parseResult(event.data)
    if (result) {
      const item = pending.get(result.id)
      if (!item) return
      clearTimeout(item.timer)
      pending.delete(result.id)
      if (result.ok) item.resolve()
      else item.reject(fail(result.code, result.message))
      return
    }
    if (!isRecord(event.data) || !isString(event.data.type)) return
    const data = event.data
    if (data.type === 'ready') {
      const formats = ['docx', 'xlsx', 'pptx', 'md', 'tex']
      const roles = ['owner', 'editor', 'viewer']
      if (!isRecord(data.document) || !isString(data.document.id) || !data.document.id || !isString(data.document.title) || !formats.includes(data.document.format) || typeof data.document.version !== 'number' || !Number.isFinite(data.document.version) || !roles.includes(data.document.role) || (data.mode !== 'edit' && data.mode !== 'view')) return
      if (options.onReady) options.onReady({
        document: { id: data.document.id, title: data.document.title, format: /** @type {OfficeFormat} */ (data.document.format), version: data.document.version, role: /** @type {OfficeRole} */ (data.document.role) },
        mode: data.mode,
      })
      return
    }
    if (data.type === 'state') {
      if (typeof data.dirty !== 'boolean' || typeof data.saving !== 'boolean' || (data.mode !== 'edit' && data.mode !== 'view')) return
      dirty = data.dirty
      if (options.onState) options.onState({ dirty: data.dirty, saving: data.saving, mode: data.mode })
      return
    }
    if (data.type === 'saved') {
      if (typeof data.version !== 'number' || !Number.isFinite(data.version) || !options.onSaved) return
      options.onSaved({ version: data.version })
      return
    }
    if (data.type === 'file-saved') {
      if (file && Object.prototype.toString.call(data.bytes) === '[object ArrayBuffer]') void storeFile(data.bytes)
      return
    }
    if (data.type === 'token-needed') {
      void sendFreshToken()
      return
    }
    if (data.type === 'sign-in-needed') {
      if (options.onSignInNeeded) options.onSignInNeeded()
      return
    }
    if (data.type === 'error') {
      if (!isString(data.code) || !isString(data.message)) return
      report(data.code, data.message)
    }
  }

  /** @param {ArrayBuffer} bytes */
  async function storeFile(bytes) {
    /** @type {{ ok: boolean, message?: string }} */
    let outcome = { ok: true }
    try {
      if (!options.onFileSave) throw new Error(language === 'en' ? 'This file cannot be saved here.' : '此处不能保存文件。')
      await options.onFileSave(new Uint8Array(bytes))
      if (file) file = { name: file.name, bytes }
    } catch (error) {
      outcome = { ok: false, message: error instanceof Error ? error.message : '' }
    }
    if (destroyed) return
    await request('file-stored', outcome, REQUEST_MS).catch(error => {
      if (!destroyed) report(error.code, error.message)
    })
  }

  async function sendFreshToken() {
    if (destroyed || refreshing || !options.getToken) return
    refreshing = true
    try {
      const token = await fetchToken()
      if (destroyed || !token) return
      await request('token', { token }, REQUEST_MS)
    } catch (error) {
      if (destroyed) return
      if (error && typeof error === 'object' && 'code' in error && error.code === 'token_failed') return
      const code = error && typeof error === 'object' && 'code' in error && isString(error.code) ? error.code : 'token_failed'
      const message = error instanceof Error ? error.message : (language === 'en' ? 'Could not get a token.' : '无法获取令牌。')
      report(code, message)
    } finally {
      refreshing = false
    }
  }

  async function connectPage() {
    if (destroyed || connecting) return
    connecting = true
    const target = iframe.contentWindow
    const startedEpoch = epoch
    try {
      if (connected) {
        dropPending('disconnected', language === 'en' ? 'The editor reloaded.' : '编辑器已重新加载。')
        closePort()
      }
      /** @type {Record<string, unknown>} */
      const connectOptions = { mode, language, theme, header }
      if (file) connectOptions.file = file
      if (options.getToken) {
        const token = await fetchToken()
        if (destroyed || !token || iframe.contentWindow !== target) return
        connectOptions.token = token
      }
      if (destroyed || !iframe.contentWindow) return
      const channel = new MessageChannel()
      iframe.contentWindow.postMessage({ type: CONNECT, version: VERSION, options: connectOptions }, origin, [channel.port2])
      port = channel.port1
      port.addEventListener('message', onPortMessage)
      port.start()
      connected = true
      connectedEpoch = startedEpoch
    } catch {
      // Token failure is reported in fetchToken.
    } finally {
      connecting = false
      if (helloQueued && !destroyed) {
        helloQueued = false
        if (!connected || connectedEpoch !== epoch) void connectPage()
      }
    }
  }

  /** @param {MessageEvent} event */
  function onWindowMessage(event) {
    if (destroyed) return
    if (event.source !== iframe.contentWindow || event.origin !== origin) return
    if (!isHello(event.data)) return
    if (connecting) {
      helloQueued = true
      return
    }
    // Retry hellos from the same document must not replace a live port.
    if (connected && connectedEpoch === epoch) return
    void connectPage()
  }

  function onFrameLoad() {
    epoch += 1
    if (epoch === 1 && connected) connectedEpoch = epoch
  }

  iframe.addEventListener('load', onFrameLoad)
  window.addEventListener('message', onWindowMessage)

  return {
    save() { return request('save', {}, SAVE_MS) },
    setTheme(next) {
      if (next !== 'light' && next !== 'dark') return
      theme = next
      if (destroyed || !port) return
      void request('theme', { theme: next }, REQUEST_MS).catch(error => {
        if (!destroyed) report(error && error.code ? error.code : 'error', error && error.message ? error.message : '')
      })
    },
    setLanguage(next) {
      if (next !== 'zh' && next !== 'en') return
      language = next
      iframe.title = next === 'en' ? 'Document' : '文档'
      if (destroyed || !port) return
      void request('language', { language: next }, REQUEST_MS).catch(error => {
        if (!destroyed) report(error && error.code ? error.code : 'error', error && error.message ? error.message : '')
      })
    },
    isDirty() { return dirty },
    destroy() {
      if (destroyed) return
      destroyed = true
      iframe.removeEventListener('load', onFrameLoad)
      window.removeEventListener('message', onWindowMessage)
      dropPending('destroyed', language === 'en' ? 'The editor was closed.' : '编辑器已关闭。')
      closePort()
      iframe.remove()
    },
  }
}
