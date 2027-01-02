import { diagramConnection, diagramNode, emptyDiagram } from './diagramDocument.mjs'
import { TECHNOLOGIES } from './diagramStack.mjs'

const block = (id, label, x, y, kind = 'step', notes = '') => diagramNode(id, kind, label, x, y, { notes })
const tech = (id, technology, x, y, notes = '') =>
  diagramNode(id, 'technology', TECHNOLOGIES[technology].label, x, y, { technology, notes })
const link = (source, target, label = '', sourceHandle, targetHandle, dashed = false) =>
  ({ source, target, label, sourceHandle, targetHandle, dashed })
const down = (source, target, label) => link(source, target, label, 'out-bottom', 'in-top')
const message = (source, target, row, label, dashed = false) =>
  link(source, target, label, 'send-' + row, 'receive-' + row, dashed)

function graph(nodes, links) {
  const edges = links.map((attributes, index) => diagramConnection(nodes, { ...attributes, id: 'link-' + index }))
  return { nodes, edges }
}

export const DIAGRAM_TEMPLATES = [
  { id: 'blank', name: 'Blank diagram', kind: 'architecture', description: 'Start with an empty board.', create: emptyDiagram },
  {
    id: 'order-flow', name: 'Order flow', kind: 'flow', description: 'Steps, a decision, and labeled branches.',
    create: () => graph([
      block('request', 'Create order', 0, 25),
      block('stock', 'In stock?', 232, 25, 'decision'),
      block('saved', 'Save order', 464, 25, 'data'),
      block('reject', 'Return sold out', 232, 183),
    ], [link('request', 'stock'), link('stock', 'saved', 'Yes'), down('stock', 'reject', 'No')]),
  },
  {
    id: 'web-stack', name: 'Web app with Redis', kind: 'architecture', description: 'React, a Node API, a Redis cache, and PostgreSQL.',
    create: () => graph([
      tech('web', 'react', 0, 100),
      tech('api', 'nodejs', 273, 100, 'Apply request validation before calling storage.'),
      tech('db', 'postgresql', 576, 12, 'Source of truth for orders.'),
      tech('cache', 'redis', 576, 188, 'Cache frequent reads and set a TTL.'),
    ], [link('web', 'api', 'HTTPS'), link('api', 'db', 'SQL'), link('api', 'cache', 'Cache lookup')]),
  },
  {
    id: 'event-pipeline', name: 'Event pipeline', kind: 'architecture', description: 'Publish to Kafka, process in Go, and monitor with Grafana.',
    create: () => graph([
      tech('api', 'fastapi', 0, 25),
      tech('broker', 'kafka', 259, 25),
      tech('worker', 'go', 518, 25, 'Consume each event idempotently.'),
      tech('db', 'postgresql', 518, 188),
      tech('metrics', 'grafana', 259, 188),
    ], [link('api', 'broker', 'Publish'), link('broker', 'worker', 'Consume'),
      down('worker', 'db', 'Write'), link('metrics', 'db', 'Read metrics')]),
  },
  {
    id: 'deployment', name: 'Container deployment', kind: 'deployment', description: 'Ship from CI through a container runtime and a public edge.',
    create: () => graph([
      tech('ci', 'github-actions', 0, 20),
      tech('image', 'docker', 264, 20),
      tech('runtime', 'cloud-run', 528, 20),
      tech('edge', 'cloudflare', 528, 169),
    ], [link('ci', 'image', 'Build'), link('image', 'runtime', 'Deploy'), down('runtime', 'edge', 'Expose')]),
  },
  {
    id: 'orders-data', name: 'Orders data model', kind: 'data', description: 'Editable entities, columns, keys, and cardinality labels.',
    create: () => graph([
      block('customer', 'Customer', 0, 18, 'entity', 'id UUID PK\nemail text UNIQUE\ncreated_at timestamp'),
      block('order', 'Order', 312, 18, 'entity', 'id UUID PK\ncustomer_id UUID FK\nstatus text'),
      block('line', 'Order item', 624, 18, 'entity', 'id UUID PK\norder_id UUID FK\nsku text\nquantity integer'),
    ], [link('customer', 'order', '1 : many'), link('order', 'line', '1 : many')]),
  },
  {
    id: 'cache-sequence', name: 'Redis cache lookup', kind: 'sequence', description: 'Request and reply arrows across API, cache, and database lifelines.',
    create: () => graph([
      diagramNode('api', 'participant', 'Orders API', 0, 10, { technology: 'nodejs' }),
      diagramNode('cache', 'participant', 'Redis', 275, 10, { technology: 'redis' }),
      diagramNode('db', 'participant', 'PostgreSQL', 550, 10, { technology: 'postgresql' }),
    ], [
      message('api', 'cache', 0, 'GET order:42'), message('cache', 'api', 1, 'Cache miss', true),
      message('api', 'db', 2, 'SELECT order'), message('db', 'api', 3, 'Order row', true),
      message('api', 'cache', 4, 'SET order:42 with TTL'),
    ]),
  },
  {
    id: 'approval-lanes', name: 'Approval process', kind: 'process', description: 'Separate request and review work with editable swimlanes.',
    create: () => graph([
      block('requester-lane', 'Requester', 0, 3, 'lane'),
      block('approver-lane', 'Reviewer', 0, 174, 'lane'),
      block('draft', 'Submit request', 108, 55),
      block('review', 'Approve request?', 344, 223, 'decision'),
      block('approved', 'Publish decision', 586, 223),
    ], [down('draft', 'review', 'Request'), link('review', 'approved', 'Approved')]),
  },
]

export const TEMPLATE_BY_ID = Object.fromEntries(DIAGRAM_TEMPLATES.map((template) => [template.id, template]))
