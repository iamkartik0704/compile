import dagre from 'dagre'
import { nodeSize } from './diagramDocument.mjs'

export function arrangeGraph({ kind, graph }) {
  if (kind === 'sequence') {
    const participants = graph.nodes.filter(({ data }) => data.kind === 'participant')
      .sort((left, right) => left.position.x - right.position.x)
    if (!participants.length) return graph
    const startX = participants[0].position.x
    const top = Math.min(...participants.map(({ position }) => position.y))
    const positions = new Map(participants.map(({ id }, index) => [id, { x: startX + index * 258, y: top }]))
    return { ...graph, nodes: graph.nodes.map((node) => positions.has(node.id) ? { ...node, position: positions.get(node.id) } : node) }
  }
  if (kind === 'process' || graph.nodes.length < 2) return graph

  const layout = new dagre.graphlib.Graph({ multigraph: true })
  layout.setGraph({ rankdir: 'LR', nodesep: 58, ranksep: 125, marginx: 16, marginy: 16 })
  layout.setDefaultEdgeLabel(() => ({}))
  const positions = new Map()
  for (const node of graph.nodes) {
    if (node.data.kind !== 'lane') layout.setNode(node.id, nodeSize(node.data))
  }
  for (const edge of graph.edges) {
    if (layout.hasNode(edge.source) && layout.hasNode(edge.target)) layout.setEdge(edge.source, edge.target, {}, edge.id)
  }
  dagre.layout(layout)
  for (const id of layout.nodes()) {
    const { x, y, width, height } = layout.node(id)
    positions.set(id, { x: x - width / 2, y: y - height / 2 })
  }
  return { ...graph, nodes: graph.nodes.map((node) => positions.has(node.id) ? { ...node, position: positions.get(node.id) } : node) }
}
