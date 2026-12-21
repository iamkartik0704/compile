import { vs, vscDarkPlus } from 'react-syntax-highlighter/dist/esm/styles/prism'
import { SIGNATURE_THEME, signatureMonaco, signaturePrism } from './signatureTheme'
import { DEFAULT_THEME, resolveThemeId } from './workbenchThemes'

const draculaRules = [
  { token: '', foreground: 'F8F8F2' },
  { token: 'comment', foreground: 'A5ADD0' },
  { token: 'keyword', foreground: 'FF9ABD' },
  { token: 'keyword.control', foreground: 'FF9ABD' },
  { token: 'number', foreground: 'C8A7FA' },
  { token: 'constant', foreground: 'C8A7FA' },
  { token: 'string', foreground: 'F1E1A2' },
  { token: 'type', foreground: 'A3DEF0' },
  { token: 'type.identifier', foreground: 'A3DEF0' },
  { token: 'function', foreground: 'A0DCAA' }
]

const monacoPalette = {
  'compile-dark': {
    base: 'vs-dark', ground: '#111111', text: '#e0e0e0', surface: '#222222', line: '#43413d',
    cursor: '#edd7a1', muted: '#a7a49c', active: '#302b22', selection: '#5e5036', highlight: '#1d1c18'
  },
  'dark-plus': {
    base: 'vs-dark', ground: '#1e1e1e', text: '#d4d4d4', surface: '#2d2d2d', line: '#484a4c',
    cursor: '#8cc5f4', muted: '#a5a5a5', active: '#263747', selection: '#264f78', highlight: '#26292c'
  },
  'light-modern': {
    base: 'vs', ground: '#ffffff', text: '#252c36', surface: '#f5f7fa', line: '#cbd3dd',
    cursor: '#005e9c', muted: '#536171', active: '#dceaf5', selection: '#b8d9f4', highlight: '#f3f6fa'
  },
  dracula: {
    base: 'vs-dark', ground: '#282a36', text: '#f8f8f2', surface: '#343648', line: '#515571',
    cursor: '#c8a7fa', muted: '#bdc0d7', active: '#45425d', selection: '#55466c', highlight: '#303344',
    rules: draculaRules
  }
}

export function registerWorkbenchMonacoThemes(monaco) {
  monaco.editor.defineTheme(SIGNATURE_THEME.id, signatureMonaco)
  for (const [id, theme] of Object.entries(monacoPalette)) {
    monaco.editor.defineTheme(id, {
      base: theme.base,
      inherit: true,
      rules: theme.rules || [],
      colors: {
        'editor.background': theme.ground,
        'editor.foreground': theme.text,
        'editorLineNumber.foreground': theme.muted,
        'editorLineNumber.activeForeground': theme.cursor,
        'editorCursor.foreground': theme.cursor,
        'editor.lineHighlightBackground': theme.highlight,
        'editor.lineHighlightBorder': theme.highlight,
        'editor.selectionBackground': theme.selection,
        'editor.inactiveSelectionBackground': theme.active,
        'editorWidget.background': theme.surface,
        'editorWidget.border': theme.line,
        'editorSuggestWidget.background': theme.surface,
        'editorSuggestWidget.selectedBackground': theme.active,
        'editorSuggestWidget.foreground': theme.text,
        'editorSuggestWidget.highlightForeground': theme.cursor,
        'editorHoverWidget.background': theme.surface,
        'editorHoverWidget.border': theme.line,
        'focusBorder': theme.cursor
      }
    })
  }
}

export const workbenchMonacoTheme = resolveThemeId

const draculaCode = { color: '#f8f8f2', background: '#282a36' }
const draculaPrism = {
  ...vscDarkPlus,
  'pre[class*="language-"]': { ...vscDarkPlus['pre[class*="language-"]'], ...draculaCode },
  'code[class*="language-"]': { ...vscDarkPlus['code[class*="language-"]'], ...draculaCode },
  comment: { color: '#a5add0' },
  keyword: { color: '#ff9abd' },
  string: { color: '#f1e1a2' },
  number: { color: '#c8a7fa' },
  function: { color: '#a0dcaa' },
  'class-name': { color: '#a3def0' }
}

const signatureWorkbenchPrism = {
  ...signaturePrism,
  'pre[class*="language-"]': { ...vscDarkPlus['pre[class*="language-"]'], ...signaturePrism['pre[class*="language-"]'] },
  'code[class*="language-"]': { ...vscDarkPlus['code[class*="language-"]'], ...signaturePrism['code[class*="language-"]'] }
}

export function workbenchPrismTheme(theme) {
  switch (theme) {
    case SIGNATURE_THEME.id: return signatureWorkbenchPrism
    case 'light-modern': return vs
    case 'dracula': return draculaPrism
    default: return vscDarkPlus
  }
}

export const getMonacoPalette = theme => monacoPalette[theme] || monacoPalette[DEFAULT_THEME]
