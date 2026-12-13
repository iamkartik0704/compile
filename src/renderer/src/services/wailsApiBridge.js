// [M4 ADDED] Adapter that maps Electron's window.api IPC surface onto Wails v3 Go services.
// This lets App.jsx and all existing React components run natively in WebView2
// without rewriting component-level IPC calls during Milestone 4.

import {
  FSService,
  SandboxService,
  WindowService
} from '../bindings/compile-sidecar/internal/wailsapp'

const CUSTOM_CONFIG_KEY = 'compile-wails-custom-config'

// Tracks which unmigrated stub warnings have already been logged so DevTools stays readable.
const warnedFeatures = new Set()

function warnNotMigrated(feature) {
  if (!warnedFeatures.has(feature)) {
    warnedFeatures.add(feature)
    console.warn(`[wails-bridge] "${feature}" is not migrated to Go yet (scheduled for Milestone 5).`)
  }
}

// Joins a workspace root (e.g. "C:\proj") with a relative forward-slash TreeEntry path ("src/app.js")
// using the root's native path separator so Windows paths stay consistent with Electron's path.join().
function joinWorkspacePath(rootDir, relSlashPath) {
  if (!rootDir) return relSlashPath
  const sep = rootDir.includes('\\') ? '\\' : '/'
  const cleanRoot = rootDir.replace(/[\\/]+$/, '')
  const cleanRel = relSlashPath.replace(/^\/+/, '').replace(/\//g, sep)
  return `${cleanRoot}${sep}${cleanRel}`
}

// Normalizes path comparison on Windows (case-insensitive + slash-insensitive).
function samePath(a, b) {
  if (!a || !b) return false
  const norm = (p) => p.replace(/[\\/]+$/, '').replace(/\//g, '\\').toLowerCase()
  return norm(a) === norm(b)
}

// Ensures Go's os.Root is mounted if App.jsx restores a saved folder path from localStorage on startup.
async function ensureWorkspaceMounted(dirPath) {
  let root = await FSService.GetWorkspaceDir()
  if (!root && dirPath) {
    root = await FSService.OpenWorkspace(dirPath)
  }
  return root
}

// Helper for event listeners not yet wired to Wails Events (returns an unsubscribe no-op).
function noopListener(feature) {
  return () => {
    warnNotMigrated(feature)
    return () => {}
  }
}

export function installWailsApiBridge() {
  // Do nothing if Electron's preload script already injected window.api.
  if (typeof window === 'undefined' || window.api) return

  // Lightweight fallback in case any renderer component checks window.electron.process.platform.
  if (!window.electron) {
    const isWin = navigator.userAgent.includes('Windows')
    const isMac = navigator.userAgent.includes('Macintosh')
    window.electron = {
      process: {
        platform: isWin ? 'win32' : isMac ? 'darwin' : 'linux'
      }
    }
  }

  const api = {
    // ============================================================
    // 1. WINDOW CONTROLS (Live — backed by Go WindowService)
    // ============================================================
    getAppVersion: () => WindowService.GetAppVersion(),
    openUrl: (url) => WindowService.OpenURL(url),
    minimizeWindow: () => WindowService.Minimise(),
    maximizeWindow: () => WindowService.ToggleMaximise(),
    closeWindow: () => WindowService.Close(),
    toggleDevTools: () => WindowService.ToggleDevTools(),

    // Auto-updater & raw Electron IPC (not applicable / pending)
    checkForUpdates: async () => ({ updateAvailable: false }),
    installUpdate: () => warnNotMigrated('installUpdate'),
    onUpdateDownloaded: noopListener('onUpdateDownloaded'),
    onUpdateAvailableMacos: noopListener('onUpdateAvailableMacos'),
    newWindow: async () => {
      warnNotMigrated('newWindow')
      return { success: false, error: 'Multi-window not yet implemented in Wails' }
    },
    send: (channel) => warnNotMigrated(`send:${channel}`),
    invoke: async (channel) => {
      warnNotMigrated(`invoke:${channel}`)
      return null
    },
    on: (channel) => {
      warnNotMigrated(`on:${channel}`)
      return () => {}
    },

    // ============================================================
    // 2. FILE OPERATIONS (Live — backed by Go os.Root FSService)
    // ============================================================
    getStartupWorkspace: async () => {
      const dir = await FSService.GetWorkspaceDir()
      return dir || null
    },

    selectFolder: async () => {
      const selected = await FSService.SelectFolder()
      // Match Electron's dialog contract: canceled returns null (not empty string).
      return selected || null
    },

    selectFile: async () => {
      const selected = await FSService.SelectFile()
      return selected || null
    },

    // Converts Go's []TreeEntry{path, isDir} -> Electron's [{name, path, isDirectory}]
    // sorted folders-first, then files alphabetically.
    readDirectory: async (dirPath) => {
      try {
        const root = await ensureWorkspaceMounted(dirPath)
        const target = !dirPath || samePath(dirPath, root) ? '' : dirPath
        const entries = (await FSService.ReadDir(target)) || []

        const folders = []
        const files = []

        for (const entry of entries) {
          const name = entry.path.split('/').pop()
          const item = {
            name,
            path: joinWorkspacePath(root, entry.path),
            isDirectory: Boolean(entry.isDir)
          }
          if (item.isDirectory) folders.push(item)
          else files.push(item)
        }

        return [
          ...folders.sort((a, b) => a.name.localeCompare(b.name)),
          ...files.sort((a, b) => a.name.localeCompare(b.name))
        ]
      } catch (error) {
        console.error('[wails-bridge] readDirectory failed:', error)
        return []
      }
    },

    // Converts Go's recursive []TreeEntry -> Electron's flat string[] of file paths only.
    getProjectTree: async (dirPath) => {
      try {
        const root = await ensureWorkspaceMounted(dirPath)
        const entries = (await FSService.GetTree()) || []
        return entries
          .filter((entry) => !entry.isDir)
          .map((entry) => joinWorkspacePath(root, entry.path))
      } catch (error) {
        console.error('[wails-bridge] getProjectTree failed:', error)
        return []
      }
    },

    getFileContents: async (filePath) => {
      try {
        const content = await FSService.ReadFile(filePath)
        return { success: true, content }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    saveFileContents: async (filePath, content) => {
      try {
        await FSService.WriteFile(filePath, content)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    createFile: async (filePath) => {
      try {
        await FSService.CreateFile(filePath)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    createFolder: async (folderPath) => {
      try {
        await FSService.CreateFolder(folderPath)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    // workspaceRoot arg is ignored here because Go's os.Root enforces the jail at the OS level.
    renameItem: async (oldPath, newPath) => {
      try {
        await FSService.RenameItem(oldPath, newPath)
        return { success: true, oldPath, newPath }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    deleteItem: async (itemPath) => {
      try {
        await FSService.DeleteItem(itemPath)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    deleteItemPermanent: async (itemPath) => {
      try {
        await FSService.DeleteItem(itemPath)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    // Browser Clipboard API works natively inside WebView2
    writeClipboardText: async (text) => {
      try {
        await navigator.clipboard.writeText(text)
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    readClipboardText: async () => {
      try {
        return await navigator.clipboard.readText()
      } catch {
        return ''
      }
    },

    // Remaining FS helpers (to be wired in Milestone 5)
    showSaveDialog: async () => {
      warnNotMigrated('showSaveDialog')
      return null
    },
    openRecent: async () => {
      warnNotMigrated('openRecent')
      return []
    },
    revealInExplorer: async () => {
      warnNotMigrated('revealInExplorer')
      return { success: false }
    },
    pasteFromOsClipboard: async () => {
      warnNotMigrated('pasteFromOsClipboard')
      return { success: false }
    },
    copyItem: async () => {
      warnNotMigrated('copyItem')
      return { success: false }
    },
    watchProject: async () => {
      warnNotMigrated('watchProject')
      return { success: true }
    },
    onFsChanged: noopListener('onFsChanged'),
    getWasmContent: async () => {
      warnNotMigrated('getWasmContent')
      return { success: false, error: 'Binary WASM reader not migrated yet' }
    },

    // ============================================================
    // 3. DOCKER SANDBOX (Live — backed by Go SandboxService)
    // ============================================================
    sandboxIsDockerAvailable: () => SandboxService.IsDockerAvailable(),
    sandboxGetRuntimes: () => SandboxService.GetRuntimes(),
    sandboxRun: (req) => SandboxService.Run(req),
    sandboxRunWorkspace: (req) => SandboxService.RunWorkspace(req),

    // ============================================================
    // 4. CUSTOM CONFIG PERSISTENCE (LocalStorage fallback for now)
    // ============================================================
    getCustomConfig: async () => {
      try {
        const raw = localStorage.getItem(CUSTOM_CONFIG_KEY)
        return raw ? JSON.parse(raw) : {}
      } catch {
        return {}
      }
    },
    saveCustomConfig: async (config) => {
      try {
        localStorage.setItem(CUSTOM_CONFIG_KEY, JSON.stringify(config || {}))
        return { success: true }
      } catch (error) {
        return { success: false, error: String(error) }
      }
    },

    // ============================================================
    // 5. MILESTONE 5 STUBS (Prevent startup crashes in App.jsx)
    // ============================================================

    // Git
    gitStatus: async () => ({ isRepo: false, files: [] }),
    gitAction: async () => {
      warnNotMigrated('gitAction')
      return { success: false, error: 'Git service migration pending' }
    },

    // LSP
    startLanguageServer: async () => {
      warnNotMigrated('startLanguageServer')
      return { success: false, error: 'LSP migration pending' }
    },
    listAvailableLsp: async () => [],
    killLsp: async () => ({ success: true }),
    sendLspMessage: () => {},
    getCppCompilers: async () => [],
    setCppCompiler: async () => ({ success: false }),
    ensureCompilationDb: async () => ({ success: false }),
    recheckToolchainStatus: async () => ({ installed: false }),
    onLspDiagnostics: noopListener('onLspDiagnostics'),
    removeLspDiagnostics: () => {},
    onLspMessage: noopListener('onLspMessage'),
    onLspStatusChange: noopListener('onLspStatusChange'),
    onLspServerReset: noopListener('onLspServerReset'),
    onShowMissingToolchainModal: noopListener('onShowMissingToolchainModal'),
    cancelToolchainDownload: async () => ({ success: true }),
    onToolchainDownloadProgress: noopListener('onToolchainDownloadProgress'),
    onToolchainDownloadError: noopListener('onToolchainDownloadError'),

    // AI & Credentials (never store raw keys in localStorage; wait for Go OS keyring in M5)
    sendAIPrompt: async () => {
      warnNotMigrated('sendAIPrompt')
      return { success: false, error: 'AI service migration pending' }
    },
    extractFileText: async () => ({ success: false, error: 'Not migrated yet' }),
    exportChat: async () => ({ success: false, canceled: true }),
    selectFilesForChat: async () => [],
    readImageBase64: async () => ({ success: false, error: 'Not migrated yet' }),
    onAIStream: noopListener('onAIStream'),
    sendInlineAiPrompt: async () => ({ success: false, error: 'AI service migration pending' }),
    onInlineAiStreamChunk: noopListener('onInlineAiStreamChunk'),
    getAiCompletion: async () => ({ success: false, completion: '' }),
    streamAiDebugger: async () => ({ success: false, error: 'AI service migration pending' }),
    onAiDebuggerStream: noopListener('onAiDebuggerStream'),
    onPostmanDebuggerStream: noopListener('onPostmanDebuggerStream'),
    onModelResolved: noopListener('onModelResolved'),
    saveApiKey: async () => {
      warnNotMigrated('saveApiKey')
      return { success: false, error: 'Secure keyring migration pending' }
    },
    getAllKeys: async () => ({}),
    deleteApiKey: async () => ({ success: false }),

    // Terminal (PTY)
    createTerminal: async () => {
      warnNotMigrated('createTerminal')
      return { success: false, error: 'Go PTY terminal migration pending' }
    },
    resizeTerminal: async () => ({ success: false }),
    sendTerminalData: async () => ({ success: false }),
    killTerminal: async () => ({ success: true }),
    onTerminalData: noopListener('onTerminalData'),
    onTerminalExit: noopListener('onTerminalExit'),

    // Extension Commands & Auth
    runCommand: async () => {
      warnNotMigrated('runCommand')
      return { success: false, error: 'Use SandboxService or wait for M5 terminal' }
    },
    startLiveServer: async () => ({ success: false, error: 'Live server migration pending' }),
    stopLiveServer: async () => ({ success: true }),
    postmanRequest: async () => ({ success: false, error: 'HTTP proxy migration pending' }),
    // saveAuthToken: async () => ({ success: false }),
    // getAuthToken: async () => null,
    // deleteAuthToken: async () => ({ success: false }),
    saveAuthToken: async () => ({ success: false }),
    getAuthToken: async () => ({ success: true, value: null }),
    deleteAuthToken: async () => ({ success: true }),
    onAuthCallback: noopListener('onAuthCallback'),

    // DSA Explainer & DAP Debugger
    runInstrumentedCode: async () => ({ success: false, error: 'DSA explainer migration pending' }),
    dapStart: async () => ({ success: false, error: 'DAP migration pending' }),
    dapStop: async () => ({ success: true }),
    dapStep: async () => ({ success: false }),
    dapStepIn: async () => ({ success: false }),
    dapStepOut: async () => ({ success: false }),
    dapContinue: async () => ({ success: false }),
    dapEvaluate: async () => ({ success: false }),
    dapGetVariables: async () => [],
    onDapPaused: noopListener('onDapPaused'),
    onDapOutput: noopListener('onDapOutput'),
    onDapExit: noopListener('onDapExit'),
    onDapError: noopListener('onDapError')
  }

  window.api = api
}


// Auto-install during ES module evaluation so window.api exists before App.jsx imports Supabase.
installWailsApiBridge()
// since this is called in another file so calling this pre hand will already trigger this and there will exist no sync error