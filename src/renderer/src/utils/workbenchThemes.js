import { SIGNATURE_THEME } from './signatureTheme.js'

export const DEFAULT_THEME = 'compile-dark'

export const WORKBENCH_THEMES = [
  {
    id: DEFAULT_THEME, label: 'comπle Dark', keywords: 'compile dark',
    description: 'Charcoal surfaces and a muted amber accent.',
    swatches: ['#111111', '#191919', '#edd7a1']
  },
  {
    id: 'dark-plus', label: 'Dark Plus', keywords: 'dark+',
    description: 'Neutral grays with a blue focus accent.',
    swatches: ['#1e1e1e', '#252526', '#8cc5f4']
  },
  {
    id: 'light-modern', label: 'Light Modern',
    description: 'Cool off-white surfaces and a deep blue accent.',
    swatches: ['#ffffff', '#f2f4f7', '#005e9c']
  },
  {
    id: 'dracula', label: 'Dracula',
    description: 'Deep violet surfaces and lavender accents.',
    swatches: ['#282a36', '#21222c', '#c8a7fa']
  },
  {
    ...SIGNATURE_THEME,
    description: 'Forest-green surfaces, cream text, and amber controls inspired by the Compile website.',
    swatches: ['#121a17', '#24332a', '#f0c584']
  }
]

export const THEME_EXTENSIONS = WORKBENCH_THEMES.map(theme => ({
  id: `theme-${theme.id}`,
  themeId: theme.id,
  name: theme.label,
  keywords: theme.keywords,
  category: 'theme',
  description: theme.description,
  swatches: theme.swatches,
  author: 'Compile',
  installed: true,
  enabled: theme.id === DEFAULT_THEME
}))

export function resolveThemeId(themeId) {
  if (themeId === '4d453337') return SIGNATURE_THEME.id
  return WORKBENCH_THEMES.some(theme => theme.id === themeId) ? themeId : DEFAULT_THEME
}

export function activateThemeExtensions(extensions, themeId) {
  return extensions.map(extension => extension.themeId
    ? { ...extension, enabled: extension.themeId === themeId }
    : extension)
}
