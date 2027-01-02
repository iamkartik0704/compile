// [M4 ADDED] Adapter that maps Electron's window.api IPC surface onto Wails v3 Go services.
// This lets App.jsx and all existing React components run natively in WebView2
// without rewriting component-level IPC calls during Milestone 4.
import { Events } from "@wailsio/runtime";
import { withHostedCredits } from "./aiCredits";
import {
  FSService,
  DistributionService,
  DAPService,
  AIService,
  CIReplayService,
  GitService,
  SandboxService,
  WatcherService,
  ToolsService,
  LSPService,
  KeyringService,
  WindowService,
  PTYService,
} from "../bindings/compile-sidecar/internal/wailsapp";

const CUSTOM_CONFIG_KEY = "compile-wails-custom-config";

// Tracks which unmigrated stub warnings have already been logged so DevTools stays readable.
const warnedFeatures = new Set();

function warnNotMigrated(feature) {
  if (!warnedFeatures.has(feature)) {
    warnedFeatures.add(feature);
    console.warn(
      `[wails-bridge] "${feature}" is not migrated to Go yet (scheduled for Milestone 5).`,
    );
  }
}

// Joins a workspace root (e.g. "C:\proj") with a relative forward-slash TreeEntry path ("src/app.js")
// using the root's native path separator so Windows paths stay consistent with Electron's path.join().
function joinWorkspacePath(rootDir, relSlashPath) {
  if (!rootDir) return relSlashPath;
  const sep = rootDir.includes("\\") ? "\\" : "/";
  const cleanRoot = rootDir.replace(/[\\/]+$/, "");
  const cleanRel = relSlashPath.replace(/^\/+/, "").replace(/\//g, sep);
  return `${cleanRoot}${sep}${cleanRel}`;
}

// Normalizes path comparison on Windows (case-insensitive + slash-insensitive).
function samePath(a, b) {
  if (!a || !b) return false;
  const norm = (p) =>
    p
      .replace(/[\\/]+$/, "")
      .replace(/\//g, "\\")
      .toLowerCase();
  return norm(a) === norm(b);
}

// Ensures Go's os.Root is mounted if App.jsx restores a saved folder path from localStorage on startup.
async function ensureWorkspaceMounted(dirPath) {
  let root = await FSService.GetWorkspaceDir();
  if (!root && dirPath) {
    root = await FSService.OpenWorkspace(dirPath);
  }
  return root;
}

// Helper for event listeners not yet wired to Wails Events (returns an unsubscribe no-op).
function noopListener(feature) {
  return () => {
    warnNotMigrated(feature);
    return () => {};
  };
}

export function installWailsApiBridge() {
  // Do nothing if Electron's preload script already injected window.api.
  if (typeof window === "undefined" || window.api) return;

  // Lightweight fallback in case any renderer component checks window.electron.process.platform.
  if (!window.electron) {
    const isWin = navigator.userAgent.includes("Windows");
    const isMac = navigator.userAgent.includes("Macintosh");
    window.electron = {
      process: {
        platform: isWin ? "win32" : isMac ? "darwin" : "linux",
      },
    };
  }
  const terminalDataListeners = new Map();
  const terminalExitListeners = new Map();
  const pendingTerminalOutput = new Map();

  Events.Off("terminal:data");
  Events.On("terminal:data", (ev) => {
    const payload = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
    if (!payload || payload.id == null) return;

    const cb = terminalDataListeners.get(payload.id);
    if (cb) {
      cb(payload.data);
    } else {
      const buf = pendingTerminalOutput.get(payload.id) || [];
      buf.push(payload.data);
      pendingTerminalOutput.set(payload.id, buf);
    }
  });

  Events.Off("terminal:exit");
  Events.On("terminal:exit", (ev) => {
    const payload = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
    if (!payload || payload.id == null) return;

    const cb = terminalExitListeners.get(payload.id);
    if (cb) cb({ exitCode: payload.exitCode });

    terminalDataListeners.delete(payload.id);
    terminalExitListeners.delete(payload.id);
    pendingTerminalOutput.delete(payload.id);
  });
  const bindSingleEvent = (eventName, callback) => {
    Events.Off(eventName);
    return Events.On(eventName, (ev) => {
      const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
      callback(data);
    });
  };
  const api = {
    // ============================================================
    // 1. WINDOW CONTROLS (Live — backed by Go WindowService)
    // ============================================================
    //getAppVersion: () => WindowService.GetAppVersion(),//
    getAppVersion: () => DistributionService.GetAppVersion(),
    openUrl: (url) => WindowService.OpenURL(url),
    minimizeWindow: () => WindowService.Minimise(),
    maximizeWindow: () => WindowService.ToggleMaximise(),
    closeWindow: () => WindowService.Close(),
    toggleDevTools: () => WindowService.ToggleDevTools(),

    checkForUpdates: () => DistributionService.CheckForUpdates(),
    newWindow: async () => {
      warnNotMigrated("newWindow");
      return {
        success: false,
        error: "Multi-window not yet implemented in Wails",
      };
    },
    send: (channel, data) => {
      if (channel === "lsp:document-open") {
        LSPService.DocumentOpen(
          data?.filePath || "",
          data?.text ?? "",
          data?.languageId || "plaintext",
        );
        return;
      }
      if (channel === "lsp:document-change") {
        LSPService.DocumentChange(
          data?.filePath || "",
          data?.text ?? "",
          data?.languageId || "plaintext",
        );
        return;
      }
      if (channel === "lsp:document-close") {
        LSPService.DocumentClose(
          data?.filePath || "",
          data?.languageId || "plaintext",
        );
        return;
      }
      console.warn(`[wails-bridge] Unhandled send channel: ${channel}`);
    },
    invoke: async (channel, ...args) => {
      if (channel === "lsp:get-cached-diagnostics") {
        const filePath = args[0]?.filePath || "";
        return (await LSPService.GetCachedDiagnostics(filePath)) || [];
      }
      if (channel === "lsp-status") {
        return await LSPService.GetStatus(args[0] || "");
      }
      console.warn(`[wails-bridge] Unhandled invoke channel: ${channel}`);
      return null;
    },
    on: (channel, cb) => {
      if (!channel || typeof cb !== "function") return () => {};
      return Events.On(channel, (ev) => {
        const payload =
          ev && typeof ev === "object" && "data" in ev ? ev.data : ev;
        cb(
          Array.isArray(payload) && payload.length === 1 ? payload[0] : payload,
        );
      });
    },
    // ============================================================
    // 2. FILE OPERATIONS (Live — backed by Go os.Root FSService)
    // ============================================================
    getStartupWorkspace: async () => {
      try {
        const dir = await DistributionService.GetStartupWorkspace();
        return dir || null;
      } catch {
        return null;
      }
    },

    selectFolder: async () => {
      const selected = await FSService.SelectFolder();
      // Match Electron's dialog contract: canceled returns null (not empty string).
      return selected || null;
    },

    selectFile: async () => {
      const selected = await FSService.SelectFile();
      return selected || null;
    },

    // Converts Go's []TreeEntry{path, isDir} -> Electron's [{name, path, isDirectory}]
    // sorted folders-first, then files alphabetically.
    readDirectory: async (dirPath) => {
      try {
        const root = await ensureWorkspaceMounted(dirPath);
        const target = !dirPath || samePath(dirPath, root) ? "" : dirPath;
        const entries = (await FSService.ReadDir(target)) || [];

        const folders = [];
        const files = [];

        for (const entry of entries) {
          const name = entry.path.split("/").pop();
          const item = {
            name,
            path: joinWorkspacePath(root, entry.path),
            isDirectory: Boolean(entry.isDir),
          };
          if (item.isDirectory) folders.push(item);
          else files.push(item);
        }

        return [
          ...folders.sort((a, b) => a.name.localeCompare(b.name)),
          ...files.sort((a, b) => a.name.localeCompare(b.name)),
        ];
      } catch (error) {
        console.error("[wails-bridge] readDirectory failed:", error);
        return [];
      }
    },

    // Converts Go's recursive []TreeEntry -> Electron's flat string[] of file paths only.
    getProjectTree: async (dirPath) => {
      try {
        const root = await ensureWorkspaceMounted(dirPath);
        const entries = (await FSService.GetTree()) || [];
        return entries
          .filter((entry) => !entry.isDir)
          .map((entry) => joinWorkspacePath(root, entry.path));
      } catch (error) {
        console.error("[wails-bridge] getProjectTree failed:", error);
        return [];
      }
    },

    getFileContents: async (filePath) => {
      try {
        const content = await FSService.ReadFile(filePath);
        return { success: true, content };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    saveFileContents: async (filePath, content) => {
      try {
        await FSService.WriteFile(filePath, content);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    createFile: async (filePath) => {
      try {
        await FSService.CreateFile(filePath);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    createFolder: async (folderPath) => {
      try {
        await FSService.CreateFolder(folderPath);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    // workspaceRoot arg is ignored here because Go's os.Root enforces the jail at the OS level.
    renameItem: async (oldPath, newPath) => {
      try {
        await FSService.RenameItem(oldPath, newPath);
        return { success: true, oldPath, newPath };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    deleteItem: async (itemPath) => {
      try {
        await FSService.DeleteItem(itemPath);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    deleteItemPermanent: async (itemPath) => {
      try {
        await FSService.DeleteItem(itemPath);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    // Browser Clipboard API works natively inside WebView2
    writeClipboardText: async (text) => {
      try {
        await navigator.clipboard.writeText(text);
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    readClipboardText: async () => {
      try {
        return await navigator.clipboard.readText();
      } catch {
        return "";
      }
    },

    // Remaining FS helpers (to be wired in Milestone 5)
    showSaveDialog: async (options = {}) => {
      try {
        const selected = await FSService.SaveFileDialog(
          options?.title || "Save File",
          options?.defaultPath || "",
        );
        return selected || null;
      } catch {
        return null;
      }
    },
    openRecent: async () => {
      try {
        return JSON.parse(localStorage.getItem("recentFolders") || "[]");
      } catch {
        return [];
      }
    },
    revealInExplorer: async (itemPath) => {
      try {
        await FSService.RevealInExplorer(itemPath || "");
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    pasteFromOsClipboard: async () => ({ success: false }),
    copyItem: async (srcPath, destPath, _rootPath, mode = "copy") => {
      try {
        await FSService.CopyOrMoveItem(
          srcPath || "",
          destPath || "",
          mode || "copy",
        );
        return { success: true };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    watchProject: async (rootPath) => {
      try {
        await WatcherService.WatchProject(rootPath || "");
        return { success: true };
      } catch (error) {
        console.error("[wails-bridge] watchProject failed:", error);
        return { success: false, error: String(error) };
      }
    },
    onFsChanged: (callback) => {
      Events.Off("fs-changed");
      return Events.On("fs-changed", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        callback(data);
      });
    },
    getWasmContent: async (filePath) => {
      try {
        const res = await ToolsService.GetWasmContent(filePath || "");
        if (!res?.success) {
          return {
            success: false,
            error: res?.error || "Failed to read WASM file",
          };
        }
        const binary = atob(res.contentBase64 || "");
        const bytes = new Uint8Array(binary.length);
        for (let i = 0; i < binary.length; i++) {
          bytes[i] = binary.charCodeAt(i);
        }
        return { success: true, content: bytes };
      } catch (error) {
        return { success: false, error: String(error) };
      }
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
    // getCustomConfig: async () => {
    //   try {
    //     const raw = localStorage.getItem(CUSTOM_CONFIG_KEY);
    //     return raw ? JSON.parse(raw) : {};
    //   } catch {
    //     return {};
    //   }
    // },
    // saveCustomConfig: async (config) => {
    //   try {
    //     localStorage.setItem(CUSTOM_CONFIG_KEY, JSON.stringify(config || {}));
    //     return { success: true };
    //   } catch (error) {
    //     return { success: false, error: String(error) };
    //   }
    // },

    // Custom Config Persistence (Live — backed by Go KeyringService)
    getCustomConfig: async () => {
      try {
        return await KeyringService.GetCustomConfig();
      } catch {
        return null;
      }
    },
    saveCustomConfig: async (config) => {
      try {
        return await KeyringService.SaveCustomConfig(config || {});
      } catch {
        return false;
      }
    },

    // ============================================================
    // 5. MILESTONE 5 STUBS (Prevent startup crashes in App.jsx)
    // ============================================================

    // Git
    gitStatus: async (cwd) => {
      try {
        const res = await GitService.Status(cwd || "");
        if (res?.error) return { error: res.error };
        return { status: res?.status || "" };
      } catch (error) {
        return { error: String(error) };
      }
    },
    gitAction: async (cwd, action, ...args) => {
      try {
        const stringArgs = args.map((a) => String(a ?? ""));
        const res = await GitService.Action(cwd || "", action, stringArgs);
        if (res?.error) return { error: res.error };
        return {
          success: true,
          stdout: res?.stdout || "",
          stderr: res?.stderr || "",
        };
      } catch (error) {
        return { error: String(error) };
      }
    },

    // LSP
    // startLanguageServer: async () => {
    //   warnNotMigrated("startLanguageServer");
    //   return { success: false, error: "LSP migration pending" };
    // },
    // listAvailableLsp: async () => [],
    // killLsp: async () => ({ success: true }),
    // sendLspMessage: () => {},
    // Language Server Protocol (Live — backed by Go LSPService)
    startLanguageServer: async (language, rootUri) => {
      try {
        return await LSPService.StartLanguageServer(
          language || "",
          rootUri || "",
        );
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    listAvailableLsp: async () => {
      try {
        return (await LSPService.ListAvailableLSP()) || {};
      } catch {
        return {};
      }
    },
    killLsp: async (language) => {
      try {
        return await LSPService.KillLanguageServer(language || "");
      } catch {
        return false;
      }
    },
    sendLspMessage: (language, message) => {
      const raw =
        typeof message === "string" ? message : JSON.stringify(message);
      LSPService.SendMessage(language || "", raw).catch((err) =>
        console.error("[wails-bridge] sendLspMessage failed:", err),
      );
    },
    onLspDiagnostics: (callback) =>
      bindSingleEvent("lsp:diagnostics", callback),
    removeLspDiagnostics: () => Events.Off("lsp:diagnostics"),
    onLspMessage: (callback) => {
      Events.Off("lsp-server-message");
      return Events.On("lsp-server-message", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        if (data) callback(data.language, data.message);
      });
    },
    onLspStatusChange: (callback) => {
      Events.Off("lsp-status-change");
      return Events.On("lsp-status-change", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        if (data) callback(data.language, data.status);
      });
    },
    onLspServerReset: (callback) => {
      return Events.On("lsp-server-reset", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        if (data) callback(data.language);
      });
    },
    getCppCompilers: async () => {
      try {
        return await LSPService.GetCppCompilers();
      } catch {
        return {
          compilers: [],
          config: { manualOverride: "", selectedCompiler: null },
        };
      }
    },
    setCppCompiler: async (config) => {
      try {
        return await LSPService.SetCppCompiler(config || {});
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    ensureCompilationDb: async (args) => {
      try {
        return await LSPService.EnsureCompilationDB(
          args?.filepath || "",
          args?.workspaceRoot || "",
        );
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    recheckToolchainStatus: async (language) => {
      try {
        return await LSPService.RecheckToolchainStatus(language || "cpp");
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    onShowMissingToolchainModal: (callback) =>
      bindSingleEvent("show-missing-toolchain-modal", callback),
    // getCppCompilers: async () => [], //
    // setCppCompiler: async () => ({ success: false }), //
    // ensureCompilationDb: async () => ({ success: false }), //
    // recheckToolchainStatus: async () => ({ installed: false }), //
    // onLspDiagnostics: noopListener("onLspDiagnostics"),
    // removeLspDiagnostics: () => {},
    // onLspMessage: noopListener("onLspMessage"),
    // onLspStatusChange: noopListener("onLspStatusChange"),
    // onLspServerReset: noopListener("onLspServerReset"),
    ////////////
    // onShowMissingToolchainModal: noopListener("onShowMissingToolchainModal"),
    //cancelToolchainDownload: async () => ({ success: true }),
    //onToolchainDownloadProgress: noopListener("onToolchainDownloadProgress"),
    //onToolchainDownloadError: noopListener("onToolchainDownloadError"),
    startToolchainDownload: () => DistributionService.StartToolchainDownload(),
    cancelToolchainDownload: () =>
      DistributionService.CancelToolchainDownload(),
    onUpdateAvailable: (cb) => bindSingleEvent("update-available", cb),
    onToolchainDownloadProgress: (cb) =>
      bindSingleEvent("toolchain-download-progress", cb),
    onToolchainDownloadError: (cb) =>
      bindSingleEvent("toolchain-download-error", cb),
    onAuthCallback: (cb) => bindSingleEvent("auth-callback", cb),

    // AI & Credentials (never store raw keys in localStorage; wait for Go OS keyring in M5)
    // sendAIPrompt: async () => {
    //   warnNotMigrated("sendAIPrompt");
    //   return { success: false, error: "AI service migration pending" };
    // },
    // extractFileText: async () => ({
    //   success: false,
    //   error: "Not migrated yet",
    // }),
    // exportChat: async () => ({ success: false, canceled: true }),
    // selectFilesForChat: async () => [],
    // readImageBase64: async () => ({
    //   success: false,
    //   error: "Not migrated yet",
    // }),
    // onAIStream: noopListener("onAIStream"),
    // sendInlineAiPrompt: async () => ({
    //   success: false,
    //   error: "AI service migration pending",
    // }),
    // onInlineAiStreamChunk: noopListener("onInlineAiStreamChunk"),
    // getAiCompletion: async () => ({ success: false, completion: "" }),
    // streamAiDebugger: async () => ({
    //   success: false,
    //   error: "AI service migration pending",
    // }),
    // onAiDebuggerStream: noopListener("onAiDebuggerStream"),
    // onPostmanDebuggerStream: noopListener("onPostmanDebuggerStream"),
    // onModelResolved: noopListener("onModelResolved"),

    chooseCIReplay: () => CIReplayService.ChooseBundle(),
    investigateCIReplay: (id, test, image, includeOutput) =>
      CIReplayService.Investigate(id, test, image, includeOutput),
    runWorkspaceTask: (id, workspace, request, config) =>
      AIService.RunWorkspaceTask(id, workspace, request, config),
    cloudWorkspaceTask: (origin, token, action, id, workspace, request, byok) =>
      AIService.CloudWorkspaceTask(origin, token, action, id, workspace, request, byok),
    applyWorkspaceEdit: (workspace, edit) => AIService.ApplyWorkspaceEdit(workspace, edit),
    onWorkspaceTaskProgress: (callback) => Events.On("workspace-task-progress", ({ data }) => {
      if (Array.isArray(data)) callback(data[0], data[1]);
    }),

    // AI Streaming & Dynamic Model Discovery (Live — backed by Go AIService)
    sendAIPrompt: async (prompt, config = {}) => {
      try {
        return await AIService.SendAIPrompt(prompt || "", await withHostedCredits(config || {}));
      } catch (error) {
        return {
          status: "error",
          model: config?.model || "auto",
          error: String(error),
        };
      }
    },
    sendInlineAiPrompt: async (prompt, config = {}) => {
      try {
        return await AIService.SendInlineAIPrompt(prompt || "", await withHostedCredits(config || {}));
      } catch (error) {
        return {
          status: "error",
          model: config?.model || "auto",
          error: String(error),
        };
      }
    },
    generateDiagramCode: async (prompt, config, signal) => {
      const emitEvent = 'diagram-code:' + crypto.randomUUID();
      const options = await withHostedCredits({ ...config, emitEvent });
      signal.throwIfAborted();

      let text = '';
      let call;
      const unsubscribe = bindSingleEvent(emitEvent, (chunk) => {
        if (typeof chunk === 'string') text += chunk;
      });
      const cancel = () => { void Promise.resolve(call?.cancel()).catch(() => {}); };
      try {
        call = AIService.SendInlineAIPrompt(prompt, options);
        signal.addEventListener('abort', cancel, { once: true });
        const result = await call;
        signal.throwIfAborted();
        if (result?.status !== 'done') {
          throw new Error(result?.error || 'The AI provider could not generate code.');
        }
        const notice = text.match(/^\/\/ [⚠ℹ]\uFE0F?\s*(.*)/);
        if (notice) throw new Error(notice[1] || 'Choose a configured AI model in the AI Agent.');
        return text;
      } finally {
        signal.removeEventListener('abort', cancel);
        unsubscribe();
      }
    },
    getAiCompletion: async (prompt, config = {}) => {
      try {
        return await AIService.GetAICompletion(prompt || "", await withHostedCredits(config || {}));
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    streamAiDebugger: async (prompt, config = {}) => {
      try {
        return await AIService.StreamAIDebugger(prompt || "", await withHostedCredits(config || {}));
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    onAIStream: (callback) => bindSingleEvent("ai-stream-chunk", callback),
    onHostedAIQueue: (id, callback) => bindSingleEvent(`hosted-ai-queue:${id}`, callback),
    onModelResolved: (callback) =>
      bindSingleEvent("ai-model-resolved", callback),
    onInlineAiStream: (callback) =>
      bindSingleEvent("inline-ai-stream-chunk", callback),
    onAiDebuggerStream: (callback) =>
      bindSingleEvent("ai-debugger-stream", callback),
    onPostmanDebuggerStream: (callback) =>
      bindSingleEvent("postman-debugger-stream", callback),

    // Live Model Discovery (New in Go — keeps model dropdown up to date)
    listProviderModels: async (provider, forceRefresh = false) => {
      try {
        return (
          (await AIService.ListProviderModels(
            provider || "",
            !!forceRefresh,
          )) || []
        );
      } catch {
        return [];
      }
    },
    listAllModels: async (forceRefresh = false) => {
      try {
        return (await AIService.ListAllModels(!!forceRefresh)) || {};
      } catch {
        return {};
      }
    },

    // Chat Attachments & Export (Live — backed by Go AIService + Wails Dialogs)
    extractFileText: async (filePath) => {
      try {
        return await AIService.ExtractFileText(filePath || "");
      } catch (error) {
        return { error: String(error) };
      }
    },
    readImageBase64: async (filePath) => {
      try {
        return await AIService.ReadImageBase64(filePath || "");
      } catch (error) {
        return { error: String(error) };
      }
    },
    selectFilesForChat: async () => {
      try {
        return await AIService.SelectFilesForChat();
      } catch {
        return { canceled: true, files: [] };
      }
    },
    exportChat: async (defaultFilename, content) => {
      try {
        return await AIService.ExportChat(
          defaultFilename || "chat-export.md",
          content || "",
        );
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    // saveApiKey: async () => {
    //   warnNotMigrated("saveApiKey");
    //   return { success: false, error: "Secure keyring migration pending" };
    // },
    // getAllKeys: async () => ({}),
    // deleteApiKey: async () => ({ success: false }),

    // Secure API Key Storage (Live — Windows Credential Manager + AES-256-GCM)
    saveApiKey: async (provider, key) => {
      try {
        return await KeyringService.SaveAPIKey(provider || "", key || "");
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    getAllKeys: async () => {
      try {
        return (await KeyringService.GetAllKeys()) || {};
      } catch {
        return {};
      }
    },
    deleteApiKey: async (provider) => {
      try {
        return await KeyringService.DeleteAPIKey(provider || "");
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    // // Terminal (PTY)
    // createTerminal: async () => {
    //   warnNotMigrated("createTerminal");
    //   return { success: false, error: "Go PTY terminal migration pending" };
    // },
    // resizeTerminal: async () => ({ success: false }),
    // sendTerminalData: async () => ({ success: false }),
    // killTerminal: async () => ({ success: true }),
    // onTerminalData: noopListener("onTerminalData"),
    // onTerminalExit: noopListener("onTerminalExit"),
    // Terminal (Live — backed by Go ConPTY PTYService)
    createTerminal: async (options = {}) => {
      try {
        return await PTYService.Create({
          shell: options?.shell || "",
          cols: options?.cols || 80,
          rows: options?.rows || 24,
          cwd: options?.cwd || "",
        });
      } catch (error) {
        console.error("[wails-bridge] createTerminal failed:", error);
        return null;
      }
    },
    resizeTerminal: async (id, cols, rows) => {
      try {
        await PTYService.Resize(id, cols, rows);
      } catch (error) {
        console.error("[wails-bridge] resizeTerminal failed:", error);
      }
    },
    sendTerminalData: async (id, data) => {
      try {
        await PTYService.Write(id, data);
      } catch (error) {
        console.error("[wails-bridge] sendTerminalData failed:", error);
      }
    },
    killTerminal: async (id) => {
      terminalDataListeners.delete(id);
      terminalExitListeners.delete(id);
      pendingTerminalOutput.delete(id);
      try {
        await PTYService.Kill(id);
      } catch (error) {
        console.error("[wails-bridge] killTerminal failed:", error);
      }
    },
    onTerminalData: (id, callback) => {
      terminalDataListeners.set(id, callback);
      // Flush any startup banner/prompt emitted before React attached this listener.
      const buffered = pendingTerminalOutput.get(id);
      if (buffered && buffered.length > 0) {
        pendingTerminalOutput.delete(id);
        for (const chunk of buffered) {
          callback(chunk);
        }
      }
      return () => terminalDataListeners.delete(id);
    },
    onTerminalExit: (id, callback) => {
      terminalExitListeners.set(id, callback);
      return () => terminalExitListeners.delete(id);
    },
    // Extension Commands & Auth
    runCommand: async (command, cwd = "") => {
      try {
        return await ToolsService.RunCommand(command || "", cwd || "");
      } catch (error) {
        return {
          success: false,
          stdout: "",
          stderr: String(error),
          error: String(error),
        };
      }
    },
    // runCommand: async () => {
    //   warnNotMigrated("runCommand");
    //   return {
    //     success: false,
    //     error: "Use SandboxService or wait for M5 terminal",
    //   };
    // },
    // startLiveServer: async () => ({
    //   success: false,
    //   error: "Live server migration pending",
    // }),
    // stopLiveServer: async () => ({ success: true }),
    // postmanRequest: async () => ({
    //   success: false,
    //   error: "HTTP proxy migration pending",
    // }),
    // Live Server & HTTP/Postman Proxy (Live — backed by Go ToolsService)
    startLiveServer: async (rootPath, openPath = "") => {
      try {
        return await ToolsService.StartLiveServer(
          rootPath || "",
          openPath || "",
        );
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    stopLiveServer: async () => {
      try {
        return await ToolsService.StopLiveServer();
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    postmanRequest: async (url, options = {}) => {
      try {
        const headers = {};
        if (options?.headers && typeof options.headers === "object") {
          for (const [k, v] of Object.entries(options.headers)) {
            if (v !== undefined && v !== null) headers[k] = String(v);
          }
        }
        let body = "";
        if (options?.body !== undefined && options?.body !== null) {
          body =
            typeof options.body === "string"
              ? options.body
              : JSON.stringify(options.body);
        }
        return await ToolsService.PostmanRequest(url || "", {
          method: options?.method || "GET",
          headers,
          body,
        });
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    exportCppReplay: (format, content) => ToolsService.ExportCppReplay(format, content),
    exportDiagram: (format, name, content) => ToolsService.ExportDiagram(format, name, content),

    // DSA Explainer Runner (Live — backed by Go ToolsService)
    runInstrumentedCode: async (payload = {}) => {
      try {
        return await ToolsService.RunInstrumentedCode({
          language: payload?.language || "",
          code: payload?.code || "",
        });
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    // saveAuthToken: async () => ({ success: false }),
    // getAuthToken: async () => null,
    // deleteAuthToken: async () => ({ success: false }),
    // saveAuthToken: async () => ({ success: false }),
    // getAuthToken: async () => ({ success: true, value: null }),
    // deleteAuthToken: async () => ({ success: true }),

    // Secure Auth Token Storage (Live — Windows Credential Manager + AES-256-GCM)
    saveAuthToken: async (key, value) => {
      try {
        return await KeyringService.SaveAuthToken(key || "", value || "");
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    getAuthToken: async (key) => {
      try {
        const res = await KeyringService.GetAuthToken(key || "");
        return res || { success: true, value: null };
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    deleteAuthToken: async (key) => {
      try {
        return await KeyringService.DeleteAuthToken(key || "");
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },

    // onAuthCallback: noopListener("onAuthCallback"),

    // DSA Explainer & DAP Debugger
    // runInstrumentedCode: async () => ({
    //   success: false,
    //   error: "DSA explainer migration pending",
    // }),
    // Debug Adapter Protocol (Live — backed by Go DAPService)
    dapStart: async (filePath, language, breakpoints = []) => {
      try {
        const normalizedBps = Array.isArray(breakpoints)
          ? breakpoints
              .map((b) => Number(b))
              .filter((n) => Number.isInteger(n) && n > 0)
          : [];
        return await DAPService.Start(
          filePath || "",
          language || "",
          normalizedBps,
        );
      } catch (error) {
        return { success: false, error: String(error) };
      }
    },
    dapStop: async () => {
      try {
        return await DAPService.Stop();
      } catch {
        return true;
      }
    },
    dapStep: async () => {
      try {
        return await DAPService.Step();
      } catch {
        return false;
      }
    },
    dapStepIn: async () => {
      try {
        return await DAPService.StepIn();
      } catch {
        return false;
      }
    },
    dapStepOut: async () => {
      try {
        return await DAPService.StepOut();
      } catch {
        return false;
      }
    },
    dapContinue: async () => {
      try {
        return await DAPService.Continue();
      } catch {
        return false;
      }
    },
    dapEvaluate: async (expression) => {
      try {
        return await DAPService.Evaluate(expression || "");
      } catch {
        return "error";
      }
    },
    dapGetVariables: async () => {
      try {
        return (await DAPService.GetVariables()) || [];
      } catch {
        return [];
      }
    },
    onDapPaused: (callback) =>
      Events.On("dap-paused", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        callback(data);
      }),
    onDapOutput: (callback) =>
      Events.On("dap-output", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        callback(data);
      }),
    onDapError: (callback) =>
      Events.On("dap-error", (ev) => {
        const data = Array.isArray(ev?.data) ? ev.data[0] : (ev?.data ?? ev);
        callback(data);
      }),
    onDapExit: (callback) => Events.On("dap-exit", () => callback()),
  };

  window.api = api;
}
// console.log("HMR lice");        testing purpose

// Auto-install during ES module evaluation so window.api exists before App.jsx imports Supabase.
installWailsApiBridge();
// since this is called in another file so calling this pre hand will already trigger this and there will exist no sync error
