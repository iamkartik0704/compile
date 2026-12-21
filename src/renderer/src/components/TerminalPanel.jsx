import React, { useEffect, useRef, useState, forwardRef, useImperativeHandle } from 'react'
import { Terminal } from 'xterm'
import { FitAddon } from 'xterm-addon-fit'
import 'xterm/css/xterm.css'
import '../assets/terminal.css'
import { useAppStore } from '../store/appStore'
import { SIGNATURE_THEME, signatureMonoStack, signatureTerminal } from '../utils/signatureTheme'
import { getMonacoPalette } from '../utils/workbenchSyntax'

const DEFAULT_MONO = '"JetBrains Mono", "Fira Code", monospace'

const darkAnsi = {
  red: '#f1a19c', green: '#a7c995', yellow: '#e3c68a', blue: '#8cc5f4',
  magenta: '#c4a8d7', cyan: '#9ccfd4'
}

const lightAnsi = {
  red: '#9d3035', green: '#286642', yellow: '#80510e', blue: '#005e9c',
  magenta: '#644399', cyan: '#12676f'
}

const draculaAnsi = {
  red: '#f4a6ba', green: '#a0dcaa', yellow: '#f1e1a2', blue: '#a3def0',
  magenta: '#c8a7fa', cyan: '#a3e4d7'
}

function getXtermTheme(theme) {
  if (theme === SIGNATURE_THEME.id) return signatureTerminal
  const palette = getMonacoPalette(theme)
  const ansi = theme === 'light-modern' ? lightAnsi : theme === 'dracula' ? draculaAnsi : darkAnsi
  return {
    background: palette.ground, foreground: palette.text, cursor: palette.cursor,
    cursorAccent: palette.ground, selectionBackground: palette.selection,
    black: '#292929', white: theme === 'light-modern' ? '#4c5968' : palette.text,
    brightBlack: palette.muted,
    ...ansi,
    brightRed: ansi.red, brightGreen: ansi.green, brightYellow: ansi.yellow,
    brightBlue: ansi.blue, brightMagenta: ansi.magenta, brightCyan: ansi.cyan,
    brightWhite: theme === 'light-modern' ? '#364657' : '#ffffff'
  }
}

export const TerminalPanel = forwardRef(({ height, cwd, onFixWithAi, hideHeader }, ref) => {
  const terminalRef = useRef(null)
  const terminalInstance = useRef(null)
  const fitAddon = useRef(null)

  // xterm throws ("reading 'dimensions'") if fit() runs while the panel is hidden or mid-teardown.
  const safeFit = () => {
    const host = terminalRef.current
    if (!fitAddon.current || !terminalInstance.current || !host || host.offsetParent === null || host.clientWidth === 0) return
    try {
      fitAddon.current.fit()
    } catch (err) {
      // Renderer not attached yet; the next resize will fit it.
    }
  }
  const terminalId = useRef(null)
  const commandQueue = useRef([])
  const [isTerminalReady, setIsTerminalReady] = useState(false)
  const { activeTheme } = useAppStore()

  useEffect(() => {
    // Initialize xterm.js
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: activeTheme === SIGNATURE_THEME.id ? signatureMonoStack : DEFAULT_MONO,
      fontSize: 14,
      theme: getXtermTheme(activeTheme)
    })
    
    const fit = new FitAddon()
    term.loadAddon(fit)

    term.open(terminalRef.current)
    fit.fit()

    terminalInstance.current = term
    fitAddon.current = fit

    let mounted = true

    // Request backend to spawn a pty
    window.api.createTerminal({
      cols: term.cols,
      rows: term.rows,
      cwd
    }).then(id => {
      if (!mounted) {
        window.api.killTerminal(id)
        return
      }
      terminalId.current = id
      setIsTerminalReady(true)

      // Listen for data from the backend pty and write to xterm.
      // After unmount the pty is killed and xterm disposed; late chunks must be dropped,
      // otherwise xterm schedules a render on a torn-down renderer and throws.
      window.api.onTerminalData(id, (data) => {
        if (mounted) term.write(data)
      })

      // Flush any queued commands
      if (commandQueue.current.length > 0) {
        commandQueue.current.forEach(cmd => {
          window.api.sendTerminalData(id, cmd + '\r')
        })
        commandQueue.current = []
      }

      // Listen for data from xterm (user typing) and send to backend pty
      term.onData((data) => {
        window.api.sendTerminalData(id, data)
      })

      let lastPasteTime = 0
      
      // Handle Ctrl+V for paste and Ctrl+C for copy (if selection exists)
      term.attachCustomKeyEventHandler((e) => {
        if (e.ctrlKey && e.type === 'keydown') {
          if (e.key === 'c' && term.hasSelection()) {
            navigator.clipboard.writeText(term.getSelection())
            term.clearSelection()
            return false // prevent sending SIGINT
          }
          if (e.key === 'v') {
            e.preventDefault()
            e.stopPropagation()
            const now = Date.now()
            if (now - lastPasteTime > 100) {
              lastPasteTime = now
              navigator.clipboard.readText().then(text => {
                if (text) {
                  window.api.sendTerminalData(id, text)
                }
              }).catch(err => console.error('Failed to read clipboard', err))
            }
            return false // prevent xterm from sending ^V
          }
        }
        return true
      })

      // Listen for right-click to paste or copy
      const handleContextMenu = async (e) => {
        e.preventDefault()
        try {
          if (term.hasSelection()) {
            await navigator.clipboard.writeText(term.getSelection())
            term.clearSelection()
          } else {
            const now = Date.now()
            if (now - lastPasteTime > 100) {
              lastPasteTime = now
              const text = await navigator.clipboard.readText()
              if (text) {
                window.api.sendTerminalData(id, text)
              }
            }
          }
        } catch (err) {
          console.error('Failed to access clipboard', err)
        }
      }
      term.element.addEventListener('contextmenu', handleContextMenu)

      // Handle resize events
      term.onResize(({ cols, rows }) => {
        window.api.resizeTerminal(id, cols, rows)
      })

      window.api.onTerminalExit(id, () => {
        if (mounted) term.write('\r\n[Process exited]\r\n')
      })
    })

    const handleWindowResize = () => safeFit()
    window.addEventListener('resize', handleWindowResize)

    return () => {
      mounted = false
      window.removeEventListener('resize', handleWindowResize)
      if (terminalId.current !== null) {
        window.api.killTerminal(terminalId.current)
      }
      // xterm's open() leaves a setTimeout and an animation frame pending (viewport sync /
      // refresh). Disposing before they fire makes them throw "reading 'dimensions'", which
      // happens on every dev double-mount. Let them settle, then tear down (with a fallback
      // timer in case the window is hidden and frames never come).
      let disposed = false
      const disposeTerm = () => {
        if (disposed) return
        disposed = true
        try { term.dispose() } catch (err) { /* already torn down */ }
      }
      const fallback = setTimeout(disposeTerm, 300)
      requestAnimationFrame(() => { clearTimeout(fallback); setTimeout(disposeTerm, 0) })
    }
  }, []) // Empty dep array for init

  // Update theme when activeTheme changes
  useEffect(() => {
    const term = terminalInstance.current
    if (!term) return
    term.options.theme = getXtermTheme(activeTheme)
    const fontFamily = activeTheme === SIGNATURE_THEME.id ? signatureMonoStack : DEFAULT_MONO
    if (term.options.fontFamily !== fontFamily) term.options.fontFamily = fontFamily
    const frame = requestAnimationFrame(safeFit)
    return () => cancelAnimationFrame(frame)
  }, [activeTheme])

  useImperativeHandle(ref, () => ({
    executeCommand: (cmd) => {
      if (terminalId.current !== null) {
        window.api.sendTerminalData(terminalId.current, cmd + '\r')
      } else {
        commandQueue.current.push(cmd)
      }
    },
    getBuffer: () => {
      if (!terminalInstance.current) return ''
      const term = terminalInstance.current
      let bufferText = ''
      for (let i = 0; i < term.buffer.active.length; i++) {
        bufferText += term.buffer.active.getLine(i).translateToString(true) + '\n'
      }
      return bufferText
    },
    write: (text) => {
      if (terminalInstance.current) {
        terminalInstance.current.write(text)
      }
    }
  }))

  // Refit when height changes
  useEffect(() => {
    if (isTerminalReady && fitAddon.current) {
      const timer = setTimeout(safeFit, 50)
      return () => clearTimeout(timer)
    }
  }, [height, isTerminalReady])

  // Handle CWD change
  const prevCwd = useRef(cwd)
  useEffect(() => {
    if (isTerminalReady && terminalId.current !== null && cwd && cwd !== prevCwd.current) {
      prevCwd.current = cwd
      // Use cd command and then clear to keep the terminal clean
      window.api.sendTerminalData(terminalId.current, `cd "${cwd}"\r`)
    }
  }, [cwd, isTerminalReady])

  return (
    <div className="terminal-container" style={{ height: height ? (typeof height === 'number' ? `${height}px` : height) : '100%', display: 'flex', flexDirection: 'column' }}>
      {!hideHeader && (
        <div className="terminal-header" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', paddingRight: '12px' }}>
          <span className="terminal-title">Terminal</span>
          {onFixWithAi && (
            <button type="button" className="workbench-action" onClick={onFixWithAi}>
              Fix with AI
            </button>
          )}
        </div>
      )}
      <div className="terminal-wrapper" ref={terminalRef} style={{ flex: 1, overflow: 'hidden' }}></div>
    </div>
  )
})

// force hmr 2
