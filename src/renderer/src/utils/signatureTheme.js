export const SIGNATURE_THEME = { id: '4d453337', label: '4D453337' }

const palette = {
  ground: '#121a17',
  surface: '#1a2620',
  raised: '#24332a',
  line: '#3a4d42',
  ink: '#f4f2e9',
  muted: '#bdcbbf',
  sage: '#a9c49f',
  amber: '#f0c584',
  coral: '#eaa59b',
  teal: '#a9d1cb',
  lilac: '#d1b8d4',
  dim: '#8fa595'
}

export const signatureMono = "'Compile JetBrains Mono'"
export const signatureMonoStack = `${signatureMono}, 'JetBrains Mono', monospace`

const prismCode = { color: palette.ink, background: palette.ground, fontFamily: signatureMonoStack }

export const signaturePrism = {
  'pre[class*="language-"]': prismCode,
  'code[class*="language-"]': prismCode,
  comment: { color: palette.dim },
  prolog: { color: palette.dim },
  punctuation: { color: palette.muted },
  keyword: { color: palette.coral },
  operator: { color: palette.coral },
  tag: { color: palette.coral },
  string: { color: palette.sage },
  'attr-value': { color: palette.sage },
  function: { color: palette.amber },
  number: { color: palette.amber },
  boolean: { color: palette.amber },
  'class-name': { color: palette.teal },
  'attr-name': { color: palette.teal }
}

export const signatureTerminal = {
  background: palette.ground,
  foreground: palette.ink,
  cursor: palette.amber,
  cursorAccent: palette.ground,
  selectionBackground: '#546b58',
  black: palette.ground,
  red: palette.coral,
  green: palette.sage,
  yellow: palette.amber,
  blue: '#a5c6de',
  magenta: palette.lilac,
  cyan: palette.teal,
  white: palette.muted,
  brightBlack: palette.dim,
  brightRed: '#f6bcb4',
  brightGreen: '#c4dfbd',
  brightYellow: '#ffdfa8',
  brightBlue: '#c2deef',
  brightMagenta: '#e2cce4',
  brightCyan: '#c7eae1',
  brightWhite: palette.ink
}

export const signatureMonaco = {
  base: 'vs-dark',
  inherit: true,
  rules: [
    { token: '', foreground: 'F4F2E9' },
    { token: 'comment', foreground: '8FA595' },
    { token: 'keyword', foreground: 'EAA59B' },
    { token: 'keyword.control', foreground: 'EAA59B' },
    { token: 'storage', foreground: 'EAA59B' },
    { token: 'string', foreground: 'BFD8AF' },
    { token: 'number', foreground: 'F0C584' },
    { token: 'constant', foreground: 'F0C584' },
    { token: 'regexp', foreground: 'EAA59B' },
    { token: 'type', foreground: 'A9D1CB' },
    { token: 'type.identifier', foreground: 'A9D1CB' },
    { token: 'identifier', foreground: 'F4F2E9' },
    { token: 'function', foreground: 'F0C584' },
    { token: 'delimiter', foreground: 'BDCBBF' },
    { token: 'tag', foreground: 'EAA59B' },
    { token: 'attribute.name', foreground: 'A9D1CB' },
    { token: 'attribute.value', foreground: 'BFD8AF' }
  ],
  colors: {
    'editor.background': palette.ground,
    'editor.foreground': palette.ink,
    'editorGutter.background': palette.ground,
    'editorLineNumber.foreground': palette.dim,
    'editorLineNumber.activeForeground': palette.amber,
    'editorCursor.foreground': palette.amber,
    'editor.lineHighlightBackground': '#1d2a23',
    'editor.lineHighlightBorder': '#1d2a23',
    'editor.selectionBackground': '#385441',
    'editor.inactiveSelectionBackground': '#293c31',
    'editor.selectionHighlightBackground': '#52755a5c',
    'editor.wordHighlightBackground': '#52755a5c',
    'editor.findMatchBackground': '#f0c58460',
    'editor.findMatchHighlightBackground': '#f0c58430',
    'editorBracketMatch.background': '#385441',
    'editorBracketMatch.border': palette.sage,
    'editorBracketHighlight.foreground1': palette.amber,
    'editorBracketHighlight.foreground2': palette.sage,
    'editorBracketHighlight.foreground3': palette.coral,
    'editorBracketHighlight.foreground4': palette.teal,
    'editorBracketHighlight.foreground5': palette.lilac,
    'editorBracketHighlight.foreground6': palette.ink,
    'editorIndentGuide.background1': '#2a392f',
    'editorIndentGuide.activeBackground1': '#52755a',
    'editorWidget.background': palette.surface,
    'editorWidget.border': palette.line,
    'editorSuggestWidget.background': palette.surface,
    'editorSuggestWidget.selectedBackground': palette.raised,
    'editorSuggestWidget.foreground': palette.ink,
    'editorSuggestWidget.highlightForeground': palette.amber,
    'editorHoverWidget.background': palette.surface,
    'editorHoverWidget.border': palette.line,
    'input.background': palette.ground,
    'input.foreground': palette.ink,
    'input.border': palette.line,
    'focusBorder': palette.amber,
    'list.activeSelectionBackground': palette.raised,
    'list.activeSelectionForeground': palette.ink,
    'list.hoverBackground': palette.raised,
    'diffEditor.insertedTextBackground': '#a9c49f36',
    'diffEditor.removedTextBackground': '#eaa59b42',
    'diffEditor.insertedLineBackground': '#a9c49f1c',
    'diffEditor.removedLineBackground': '#eaa59b1d'
  }
}

export function workbenchMonacoTheme(theme) {
  if (theme === SIGNATURE_THEME.id) return SIGNATURE_THEME.id
  return theme === 'light-modern' ? 'vs' : 'vs-dark'
}
