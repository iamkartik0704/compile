import { getSmoothStepPath, getStraightPath, Position } from '@xyflow/react'
import { MESSAGE_ROWS, entityFields, nodeLabel, nodeSize } from './diagramDocument.mjs'
import { TECHNOLOGIES } from './diagramStack.mjs'

const palette = {
  background: '#f7f9fc',
  surface: '#ffffff',
  lane: '#edf2fa',
  line: '#61718a',
  border: '#b3c0d3',
  ink: '#142035',
  secondary: '#435773',
  accent: '#2553a1',
  decision: '#8b580a',
  technology: '#08616f',
}

const esc = (value) => String(value).replace(/[&<>"'\u0000-\u001f\uD800-\uDFFF]/gu, (char) => {
  const entity = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&apos;' }[char]
  return entity || (/\s/u.test(char) ? ' ' : '\uFFFD')
})
const trimLabel = (value, limit) => {
  const characters = Array.from(value)
  return characters.length > limit ? characters.slice(0, limit - 1).join('') + '…' : value
}
const n = (value) => Math.round(value * 10) / 10
const rect = (x, y, w, h, fill, stroke, radius = 6) =>
  '<rect x="' + n(x) + '" y="' + n(y) + '" width="' + n(w) + '" height="' + n(h) +
  '" rx="' + radius + '" fill="' + fill + '" stroke="' + stroke + '"/>'
const line = (x1, y1, x2, y2, stroke, extra = '') =>
  '<path d="M' + n(x1) + ' ' + n(y1) + 'L' + n(x2) + ' ' + n(y2) + '" stroke="' + stroke + '" ' + extra + '/>'
const label = (x, y, value, { color = palette.ink, size = 14, weight = 500, anchor = 'start' } = {}) =>
  '<text x="' + n(x) + '" y="' + n(y) + '" fill="' + color + '" font-size="' + size +
  '" font-weight="' + weight + '" text-anchor="' + anchor + '">' + esc(value) + '</text>'

function glyph(data, x, y) {
  const entry = TECHNOLOGIES[data.technology]
  if (!entry) return ''
  const paint = entry.outlined
    ? 'fill="none" stroke="' + palette.technology + '" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"'
    : 'fill="' + palette.technology + '"'
  return '<g transform="translate(' + n(x) + ' ' + n(y) + ') scale(.83)"><path d="' + esc(entry.path) + '" ' + paint + '/></g>'
}

function port(node, handle) {
  const { x, y } = node.position
  const { width, height } = nodeSize(node.data)
  if (node.data.kind === 'participant') {
    const sending = handle.startsWith('send-')
    const row = MESSAGE_ROWS[Number(handle.slice(sending ? 5 : 8))] ?? MESSAGE_ROWS[0]
    return { x: x + width / 2 + (sending ? 5 : -5), y: y + row, side: sending ? Position.Right : Position.Left }
  }
  const points = {
    'out-bottom': { x: x + width / 2, y: y + height, side: Position.Bottom },
    'in-top': { x: x + width / 2, y, side: Position.Top },
    'in-left': { x, y: y + height / 2, side: Position.Left },
  }
  return points[handle] ?? { x: x + width, y: y + height / 2, side: Position.Right }
}

function vectorNode({ position: { x, y }, data }) {
  const { width, height } = nodeSize(data)
  const title = nodeLabel(data)
  if (data.kind === 'lane') {
    return rect(x, y, width, height, palette.lane, palette.border) +
      label(x + 14, y + 23, trimLabel(title, 70), { size: 13, weight: 650, color: palette.secondary })
  }
  if (data.kind === 'participant') {
    return line(x + width / 2, y + 45, x + width / 2, y + height, palette.line, 'stroke-dasharray="5 5"') +
      rect(x, y, width, 46, palette.surface, palette.border) +
      glyph(data, x + 10, y + 13) +
      label(x + (data.technology ? 36 : 13), y + 28, trimLabel(title, data.technology ? 15 : 17), { weight: 650 })
  }
  if (data.kind === 'entity') {
    const fields = entityFields(data.notes)
    return rect(x, y, width, height, palette.surface, palette.border) +
      label(x + 13, y + 25, trimLabel(title, 25), { weight: 650 }) +
      line(x, y + 38, x + width, y + 38, palette.border) +
      fields.map((field, i) => label(x + 13, y + 56 + i * 21, trimLabel(field, 29), {
        size: 12, color: palette.secondary,
      })).join('')
  }

  const accent = data.kind === 'decision' ? palette.decision : data.kind === 'technology' ? palette.technology : palette.accent
  return rect(x, y, width, height, palette.surface, palette.border, data.kind === 'data' ? 13 : 6) +
    line(x + 2, y + 7, x + 2, y + height - 7, accent, 'stroke-width="3" stroke-linecap="round"') +
    glyph(data, x + 13, y + (height - 20) / 2) +
    label(x + (data.technology ? 41 : 13), y + height / 2 + 5, trimLabel(title, data.technology ? 17 : 21), { weight: 650 })
}

function namedNode(node) {
  const detail = node.data.kind === 'entity' ? ' · ' + entityFields(node.data.notes).join(' · ') : ''
  return '<g><title>' + esc(nodeLabel(node.data) + detail) + '</title>' + vectorNode(node) + '</g>'
}

function vectorEdge(edge, byId) {
  const start = byId.get(edge.source)
  const end = byId.get(edge.target)
  if (!start || !end) return ''
  const source = port(start, edge.sourceHandle || 'out-right')
  const target = port(end, edge.targetHandle || 'in-left')
  const route = { sourceX: source.x, sourceY: source.y, targetX: target.x, targetY: target.y }
  const [path, labelX, labelY] = edge.type === 'message' ? getStraightPath(route)
    : getSmoothStepPath({ ...route, sourcePosition: source.side, targetPosition: target.side, offset: 13 })
  const arrow = '<path d="' + esc(path) + '" fill="none" stroke="' + palette.line +
    '" stroke-width="1.6" marker-end="url(#arrow)"' +
    (edge.data?.dashed ? ' stroke-dasharray="6 5"' : '') + '/>'
  if (!edge.label) return arrow
  const title = trimLabel(edge.label, 48)
  const width = Array.from(title).length * 6.3 + 12
  const textY = edge.type === 'message' ? labelY - 11 : labelY
  return '<g><title>' + esc(edge.label) + '</title>' + arrow +
    rect(labelX - width / 2, textY - 9, width, 18, palette.background, 'none', 4) +
    label(labelX, textY + 3.5, title, { size: 11, color: palette.secondary, anchor: 'middle' }) + '</g>'
}

export function renderDiagramSVG({ name, graph }) {
  const { nodes, edges } = graph
  if (!nodes.length) throw new Error('Add a block before exporting this diagram.')
  const sizes = nodes.map((node) => ({ ...node.position, ...nodeSize(node.data) }))
  const left = Math.min(...sizes.map(({ x }) => x)) - 42
  const top = Math.min(...sizes.map(({ y }) => y)) - 77
  const width = Math.max(...sizes.map(({ x, width }) => x + width)) - left + 42
  const height = Math.max(...sizes.map(({ y, height }) => y + height)) - top + 42
  const byId = new Map(nodes.map((node) => [node.id, node]))
  return [
    '<svg xmlns="http://www.w3.org/2000/svg" width="' + n(width) + '" height="' + n(height) +
      '" viewBox="' + [left, top, width, height].map(n).join(' ') + '" role="img" aria-labelledby="name">',
    '<title id="name">' + esc(name) + '</title>',
    '<defs><marker id="arrow" markerWidth="7" markerHeight="7" refX="6" refY="3.5" orient="auto">' +
      '<path d="M0 0L7 3.5L0 7Z" fill="' + palette.line + '"/></marker></defs>',
    rect(left, top, width, height, palette.background, 'none', 0),
    '<g font-family="Inter, Segoe UI, Arial, sans-serif">',
    label(left + 24, top + 38, trimLabel(name, Math.max(12, Math.floor((width - 43) / 11))), { size: 19, weight: 700 }),
    ...nodes.filter(({ data }) => data.kind === 'lane').map(namedNode),
    ...edges.map((edge) => vectorEdge(edge, byId)),
    ...nodes.filter(({ data }) => data.kind !== 'lane').map(namedNode),
    '</g></svg>',
  ].join('\n')
}
