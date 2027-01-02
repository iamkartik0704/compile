import assert from 'node:assert/strict'
import test from 'node:test'
import { arrangeGraph } from '../src/renderer/src/components/diagramArrange.mjs'
import { diagramForAgent, restoreProject, serializeProject } from '../src/renderer/src/components/diagramDocument.mjs'
import { renderDiagramSVG } from '../src/renderer/src/components/diagramSVG.mjs'
import { DIAGRAM_TEMPLATES, TEMPLATE_BY_ID } from '../src/renderer/src/components/diagramTemplates.mjs'

test('a first-version flowchart migrates without losing content or links', () => {
  const old = JSON.stringify({
    version: 1,
    nodes: [
      { id: 'a', kind: 'step', label: 'Do work', notes: 'Use a queue', position: { x: -32, y: 18 } },
      { id: 'b', kind: 'data', label: 'Save work', notes: '', position: { x: 215, y: 18 } },
    ],
    edges: [{ id: 'old-link', source: 'a', target: 'b', label: 'On success' }],
  })
  const migrated = restoreProject(old)
  assert.equal(migrated.boards.length, 1)
  assert.equal(migrated.boards[0].kind, 'flow')
  assert.deepEqual(migrated.boards[0].graph.nodes[0].position, { x: -32, y: 18 })
  assert.equal(migrated.boards[0].graph.nodes[0].data.notes, 'Use a queue')
  assert.equal(migrated.boards[0].graph.edges[0].label, 'On success')
  assert.deepEqual(restoreProject(serializeProject(migrated)), migrated)
})

test('built-in templates keep all diagram elements in a portable project', () => {
  const boards = DIAGRAM_TEMPLATES.map(({ id, name, kind, create }) => ({ id, name, kind, graph: create() }))
  const project = { active: 'cache-sequence', boards }
  const reloaded = restoreProject(serializeProject(project))
  assert.deepEqual(reloaded, project)
  for (const board of reloaded.boards.filter(({ id }) => id !== 'blank')) {
    const svg = renderDiagramSVG(board)
    assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg"/)
    assert.equal(Array.from(svg.matchAll(/marker-end=/g)).length, board.graph.edges.length)
    assert.doesNotMatch(svg, /<foreignObject|<image|<script/)
  }
})

test('SVG treats imported markup as label text and embeds the actual technology symbol', () => {
  const graph = TEMPLATE_BY_ID['web-stack'].create()
  graph.nodes.find(({ id }) => id === 'cache').data.label = '<script>alert(1)</script> & Redis'
  const svg = renderDiagramSVG({ name: 'Project <Alpha>', graph })
  assert.match(svg, /Project &lt;Alpha&gt;/)
  assert.match(svg, /&lt;script&gt;alert\(1\)&lt;\/script&gt; &amp; Redis/)
  assert.match(svg, /<g transform="translate\(/)
  assert.doesNotMatch(svg, /<script|<foreignObject/)
})

test('sequence messages retain their order and reply status in the code-generation context', () => {
  const { kind, create } = TEMPLATE_BY_ID['cache-sequence']
  const graph = create()
  const data = diagramForAgent({ kind, graph })
  assert.equal(data.type, 'Sequence')
  assert.equal(data.nodes[1].technology, 'Redis')
  assert.deepEqual(data.connections.map(({ order }) => order), [1, 2, 3, 4, 5])
  assert.equal(data.connections[1].reply, true)
  assert.deepEqual(arrangeGraph({ kind, graph }).edges, graph.edges)
})
