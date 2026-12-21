import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { activateThemeExtensions, DEFAULT_THEME, resolveThemeId, THEME_EXTENSIONS, WORKBENCH_THEMES } from '../src/renderer/src/utils/workbenchThemes.js'

test('every theme is bundled as an independently selectable extension', () => {
  assert.equal(THEME_EXTENSIONS.length, WORKBENCH_THEMES.length)
  assert.equal(new Set(THEME_EXTENSIONS.map(extension => extension.id)).size, WORKBENCH_THEMES.length)
  assert.ok(THEME_EXTENSIONS.every(extension => extension.installed))
  const other = { id: 'ext-fixture', enabled: true }
  for (const theme of WORKBENCH_THEMES) {
    const oldFlags = THEME_EXTENSIONS.map(extension => ({ ...extension, enabled: true }))
    const extensions = activateThemeExtensions([...oldFlags, other], resolveThemeId(theme.id))
    assert.deepEqual(extensions.filter(extension => extension.themeId && extension.enabled).map(extension => extension.id), [`theme-${theme.id}`])
    assert.equal(extensions.at(-1), other)
  }
  assert.equal(resolveThemeId('missing-theme'), DEFAULT_THEME)
  assert.equal(resolveThemeId(undefined), DEFAULT_THEME)
})

test('saved green theme selections resolve to the renamed theme extension', () => {
  const themeId = resolveThemeId('4d453337')
  assert.equal(themeId, '0x43423035')
  const enabledThemes = activateThemeExtensions(THEME_EXTENSIONS, themeId).filter(extension => extension.enabled)
  assert.deepEqual(enabledThemes.map(extension => [extension.id, extension.name]), [
    ['theme-0x43423035', '0x43423035']
  ])
})

const sheets = readFileSync(new URL('../src/renderer/src/assets/themes.css', import.meta.url), 'utf8')

function luminance(color) {
  const channel = color.slice(1).match(/../g).map(hex => parseInt(hex, 16) / 255)
  const linear = channel.map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4)
  return .2126 * linear[0] + .7152 * linear[1] + .0722 * linear[2]
}

function contrast(a, b) {
  const levels = [luminance(a), luminance(b)].sort((a, b) => b - a)
  return (levels[0] + .05) / (levels[1] + .05)
}

test('workbench text and controls meet 4.5:1 contrast on their main surfaces', () => {
  for (const { id, swatches } of WORKBENCH_THEMES) {
    const block = sheets.match(new RegExp(`body\\.theme-${id}\\s*\\{([^}]*)\\}`))?.[1]
    assert.ok(block, `missing palette for ${id}`)
    const color = Object.fromEntries([...block.matchAll(/--([\w-]+):\s*(#[\da-f]{6})\s*;/gi)].map(([, token, hex]) => [token, hex]))
    assert.equal(swatches[0], color['bg-deep'], `${id} swatch background`)
    assert.equal(swatches[2], color['accent-color'], `${id} swatch accent`)
    for (const surface of ['bg-deep', 'bg-sidebar', 'bg-elevated', 'bg-active']) {
      for (const tone of ['text-primary', 'text-secondary', 'text-muted', 'accent-color']) {
        const ratio = contrast(color[tone], color[surface])
        assert.ok(ratio >= 4.5, `${id} ${tone} on ${surface} is ${ratio.toFixed(2)}:1`)
      }
    }
    assert.ok(contrast(color['accent-text'], color['accent-color']) >= 4.5, `${id} filled button`)
  }
})
